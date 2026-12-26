// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package util_test

import (
	"kamiyadown/common"
	"kamiyadown/util"
	"context"
	"encoding/json"
	"math"
	_ "modernc.org/sqlite"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRandomStringLengthAndDistinctness(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		value := common.RandomString(24)
		if len(value) != 24 || seen[value] {
			t.Fatal("random ID collision or incorrect length")
		}
		seen[value] = true
	}
}
func TestRedirectUsesLocalFixture(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/target", http.StatusFound) }))
	defer server.Close()
	result, err := util.GetRedirectedLocation(server.URL)
	if err != nil || result != server.URL+"/target" {
		t.Fatalf("redirect resolution failed: %s %v", result, err)
	}
}
func TestInputValidation(t *testing.T) {
	for _, valid := range []string{"BV1KX4y1V7sA", "BV1234567890"} {
		if !util.CheckBvidFormat(valid) {
			t.Error("valid BV rejected")
		}
	}
	for _, invalid := range []string{"BV1", "BV1KX4y1V7sA/extra", "BV1KX4y1V7sA?x=1", ""} {
		if util.CheckBvidFormat(invalid) {
			t.Errorf("invalid BV accepted: %s", invalid)
		}
	}
	for _, invalid := range []string{"file:///data.db", "javascript:alert(1)", "http://user:pass@example.com/video", "/relative", "ftp://example.com"} {
		if util.IsValidURL(invalid) {
			t.Errorf("non-web URL accepted: %s", invalid)
		}
	}
	if !util.IsValidURL("https://example.com/video?sign=1") {
		t.Error("valid HTTP URL rejected")
	}
	if result := util.FilterFileName("../a\\b:\x00\n ."); result != "..ab" {
		t.Errorf("invalid filename filtering: %q", result)
	}
}
func TestDatabaseTransactionsFolderAndConcurrency(t *testing.T) {
	root := t.TempDir()
	db, err := util.OpenDatabase(filepath.Join(root, "database.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE field(name TEXT PRIMARY KEY,value TEXT CHECK(value!='reject'))`); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(root, "new-folder")
	if err := util.SaveDownloadFolder(db, folder); err != nil {
		t.Fatal(err)
	}
	fields, err := util.GetFields(db, "download_folder")
	if err != nil || fields["download_folder"] != folder {
		t.Fatal("created folder was not persisted")
	}
	if err := util.SaveFields(db, [][2]string{{"first", "valid"}, {"second", "reject"}}); err == nil {
		t.Fatal("constraint error lost")
	}
	fields, err = util.GetFields(db, "first")
	if err != nil || len(fields) != 0 {
		t.Fatal("partial transaction committed")
	}
	var group sync.WaitGroup
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			for j := 0; j < 20; j++ {
				if err := util.SaveFields(db, [][2]string{{"shared", "value"}}); err != nil {
					t.Error(err)
				}
				if _, err := util.GetFields(db, "shared"); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	group.Wait()
	if db.Stats().InUse != 0 || db.Stats().OpenConnections != 1 {
		t.Fatalf("unexpected pool state: %+v", db.Stats())
	}
	file := filepath.Join(root, "file")
	os.WriteFile(file, []byte("keep"), 0600)
	if err := util.SaveDownloadFolder(db, file); err == nil {
		t.Fatal("file accepted as folder")
	}
}
func TestJSONFailureWritesOneResponse(t *testing.T) {
	recorder := httptest.NewRecorder()
	util.Res{Success: true, Data: math.NaN()}.Write(recorder)
	var result map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &result); err != nil {
		t.Fatal("invalid fallback JSON")
	}
	if recorder.Code != 500 || result["success"] != false {
		t.Fatal("serialization failure reported success")
	}
	if recorder.Header().Get("Content-Type") == "" {
		t.Fatal("missing JSON content type")
	}
}
func TestSemaphoreCancellationReleasesCapacity(t *testing.T) {
	semaphore := util.NewSemaphore(1)
	semaphore.Acquire()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := semaphore.AcquireContext(ctx); err == nil {
		t.Fatal("occupied semaphore ignored cancellation")
	}
	semaphore.Release()
	if err := semaphore.AcquireContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	semaphore.Release()
	semaphore.Wait()
}

func TestGetFFmpegPathHandlesUnmatchedQuoteInPATH(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("windows PATH quote handling test")
	}
	dir := t.TempDir()
	fakeFFmpeg := filepath.Join(dir, "ffmpeg.exe")
	if err := os.WriteFile(fakeFFmpeg, []byte("MZ"), 0755); err != nil {
		t.Fatal(err)
	}
	origCfg := util.GetConfiguredFFmpegPath()
	util.SetConfiguredFFmpegPath("")
	defer util.SetConfiguredFFmpegPath(origCfg)
	t.Setenv("KAMIYADOWN_FFMPEG", "")
	t.Setenv("BILIDOWN_FFMPEG", "")
	t.Setenv("PATH", `C:\Bad"Entry;`+dir)
	got, err := util.GetFFmpegPath()
	if err != nil {
		t.Fatalf("expected GetFFmpegPath to find %s despite unmatched quote in PATH, got err: %v", fakeFFmpeg, err)
	}
	if !strings.EqualFold(filepath.Clean(got), filepath.Clean(fakeFFmpeg)) {
		t.Fatalf("got %q, want %q", got, fakeFFmpeg)
	}
}
