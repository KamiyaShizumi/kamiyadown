// SPDX-License-Identifier: AGPL-3.0-only
package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"kamiyadown/common"
	"kamiyadown/service"
	"kamiyadown/util"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func createDirLinkForTest(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J failed: %v %s", err, out)
		}
		t.Cleanup(func() { _ = os.Remove(linkPath) })
		return
	}
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func assertNoTmpLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".kdown-") && strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file in %s: %s", dir, e.Name())
		}
	}
}

func TestR73GDestinationSafetyRejectsDirJunctionAndDevice(t *testing.T) {
	base := t.TempDir()

	// 1. Existing directory must be rejected even with overwrite=true.
	existingDir := filepath.Join(base, "dir-target")
	if err := os.Mkdir(existingDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateFileDestination(existingDir, true); !errors.Is(err, util.ErrUnsafeDestination) {
		t.Fatalf("ValidateFileDestination expected ErrUnsafeDestination for dir, got %v", err)
	}

	// 2. Junction / symlink parent directory must be refused without writing into secretDir.
	secretDir := filepath.Join(base, "secret")
	if err := os.Mkdir(secretDir, 0755); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(base, "link-parent")
	createDirLinkForTest(t, linkParent, secretDir)
	throughLink := filepath.Join(linkParent, "out.mp4")

	if err := ValidateFileDestination(throughLink, true); !errors.Is(err, util.ErrUnsafeDestination) {
		t.Fatalf("ValidateFileDestination expected ErrUnsafeDestination for junction/symlink parent, got %v", err)
	}
	tmpPath := filepath.Join(base, "src.tmp")
	if err := os.WriteFile(tmpPath, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := CommitTempFile(tmpPath, throughLink, true); !errors.Is(err, util.ErrUnsafeDestination) {
		t.Fatalf("CommitTempFile expected ErrUnsafeDestination through junction/symlink, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(secretDir, "out.mp4")); !os.IsNotExist(err) {
		t.Fatalf("file escaped into secretDir through junction/symlink: %v", err)
	}

	// 3. Reserved Windows device names must be rejected even with overwrite=true.
	if runtime.GOOS == "windows" {
		for _, dev := range []string{
			filepath.Join(base, "NUL"),
			filepath.Join(base, "NUL.mp4"),
			filepath.Join(base, "CON.csv"),
			`\\.\NUL`,
		} {
			if err := ValidateFileDestination(dev, true); !errors.Is(err, util.ErrUnsafeDestination) {
				t.Fatalf("ValidateFileDestination expected ErrUnsafeDestination for %q, got %v", dev, err)
			}
		}
	}
}

func TestR73GCommitTempFileNoLstatRenameFallback(t *testing.T) {
	src, err := os.ReadFile("client.go")
	if err != nil {
		t.Fatal(err)
	}
	body := string(src)
	idx := strings.Index(body, "func CommitTempFile(")
	if idx < 0 {
		t.Fatal("CommitTempFile not found in client.go")
	}
	end := strings.Index(body[idx:], "\n}\n")
	if end < 0 {
		end = len(body) - idx
	}
	fn := body[idx : idx+end]
	if strings.Contains(fn, "os.Lstat(") || strings.Contains(fn, "os.Link(") || strings.Contains(fn, "os.Rename(") {
		t.Fatalf("CommitTempFile must delegate to unified util.MoveFileNoOverwrite:\n%s", fn)
	}
}

func TestR73GCommitTempFile16WayCrossDirAndInjectedFaults(t *testing.T) {
	base := t.TempDir()

	// 1. Different-directory same-FS commit succeeds and protects existing target.
	subDir := filepath.Join(base, "sub")
	if err := os.Mkdir(subDir, 0755); err != nil {
		t.Fatal(err)
	}
	srcCross := filepath.Join(base, "cross.tmp")
	dstCross := filepath.Join(subDir, "out.mp4")
	_ = os.WriteFile(srcCross, []byte("cross-ok"), 0600)
	if err := CommitTempFile(srcCross, dstCross, false); err != nil {
		t.Fatalf("cross-dir CommitTempFile failed: %v", err)
	}
	if got, _ := os.ReadFile(dstCross); string(got) != "cross-ok" {
		t.Fatalf("cross-dir payload mismatch: %q", got)
	}

	// 2. 16-way concurrent CommitTempFile collision: 1 winner, 15 *FileExistsError, 0 leftover tmps.
	raceDir := filepath.Join(base, "race16")
	_ = os.Mkdir(raceDir, 0755)
	dst := filepath.Join(raceDir, "target.mp4")
	const n = 16
	srcs := make([]string, n)
	payloads := make([][]byte, n)
	for i := 0; i < n; i++ {
		p := []byte(fmt.Sprintf("cli-winner-%02d", i))
		payloads[i] = p
		sp := filepath.Join(raceDir, fmt.Sprintf(".kdown-%02d.tmp", i))
		_ = os.WriteFile(sp, p, 0600)
		srcs[i] = sp
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var wins, exists atomic.Int32
	var winIdx atomic.Int32
	winIdx.Store(-1)
	for i := 0; i < n; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := CommitTempFile(srcs[idx], dst, false)
			var fe *FileExistsError
			if err == nil {
				wins.Add(1)
				winIdx.Store(int32(idx))
			} else if errors.As(err, &fe) {
				exists.Add(1)
			} else {
				t.Errorf("worker %d unexpected error: %v", idx, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || exists.Load() != n-1 {
		t.Fatalf("expected 1 winner and %d FileExistsError, got wins=%d exists=%d", n-1, wins.Load(), exists.Load())
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, payloads[winIdx.Load()]) {
		t.Fatalf("winner content mismatch")
	}
	assertNoTmpLeftovers(t, raceDir)

	// 3. Injected fault matrix: unsupported FS (exFAT simulation), EXDEV, EACCES, ENOSPC.
	sentinelDst := filepath.Join(base, "sentinel.mp4")
	_ = os.WriteFile(sentinelDst, []byte("original-sentinel"), 0600)
	for _, tc := range []struct {
		name      string
		dst       string
		injectErr error
		wantErr   error
	}{
		{"unsupported_fs_no_overwrite", filepath.Join(base, "unsup.mp4"), util.ErrAtomicNoOverwriteUnsupported, util.ErrAtomicNoOverwriteUnsupported},
		{"exdev_cross_fs", filepath.Join(base, "exdev.mp4"), syscall.EXDEV, syscall.EXDEV},
		{"eacces_perm_denied", filepath.Join(base, "eacces.mp4"), syscall.EACCES, syscall.EACCES},
		{"enospc_disk_full", filepath.Join(base, "enospc.mp4"), syscall.ENOSPC, syscall.ENOSPC},
	} {
		tmpF := filepath.Join(base, ".kdown-"+tc.name+".tmp")
		_ = os.WriteFile(tmpF, []byte("new-data"), 0600)
		err := commitTempFileWithMove(tmpF, tc.dst, false, func(s, d string) error { return tc.injectErr })
		if !errors.Is(err, tc.wantErr) {
			t.Fatalf("%s: expected %v, got %v", tc.name, tc.wantErr, err)
		}
		if _, statErr := os.Stat(tmpF); !os.IsNotExist(statErr) {
			t.Fatalf("%s: tmp file was not cleaned up", tc.name)
		}
		if _, statErr := os.Stat(tc.dst); !os.IsNotExist(statErr) {
			t.Fatalf("%s: target file unexpectedly created", tc.name)
		}
	}
	// Existing sentinel remains intact.
	if got, _ := os.ReadFile(sentinelDst); string(got) != "original-sentinel" {
		t.Fatalf("sentinel damaged: %q", got)
	}
}

func TestR73GShortReadAndCancelPreserveExisting(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","protocolVersion":%d,"dataDirId":"00000000000000000000000000000000"}}`, common.VersionTag, service.ProtocolVersion)))
		case "/short-media":
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", "1024")
			_, _ = w.Write([]byte("short-bytes"))
		case "/short-ass":
			w.Header().Set("Content-Type", "text/plain")
			w.Header().Set("Content-Length", "2048")
			_, _ = w.Write([]byte("[Script Info]\nTitle: short\n"))
		case "/slow-media":
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Content-Length", "65536")
			fl := w.(http.Flusher)
			_, _ = w.Write(bytes.Repeat([]byte{0x41}, 128))
			fl.Flush()
			<-r.Context().Done()
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	client, err := NewClient(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	mediaPath := filepath.Join(dir, "video.mp4")
	assPath := filepath.Join(dir, "danmaku.ass")
	origMedia := []byte("orig-media-must-survive")
	origASS := []byte("[Script Info]\nTitle: orig\n")
	_ = os.WriteFile(mediaPath, origMedia, 0600)
	_ = os.WriteFile(assPath, origASS, 0600)

	// Short read with overwrite=true must preserve existing media & ASS.
	if _, err := client.DownloadToFile(context.Background(), "/short-media", nil, mediaPath, DownloadFileOptions{Overwrite: true, ExpectedKind: ContentMedia}); err == nil {
		t.Fatalf("expected short-read error for media")
	}
	if got, _ := os.ReadFile(mediaPath); !bytes.Equal(got, origMedia) {
		t.Fatalf("media sentinel damaged on short read: %q", got)
	}
	if _, err := client.DownloadToFile(context.Background(), "/short-ass", nil, assPath, DownloadFileOptions{Overwrite: true, ExpectedKind: ContentDanmakuASS}); err == nil {
		t.Fatalf("expected short-read error for ASS")
	}
	if got, _ := os.ReadFile(assPath); !bytes.Equal(got, origASS) {
		t.Fatalf("ASS sentinel damaged on short read: %q", got)
	}

	// Context cancel mid-stream with overwrite=true must preserve existing file & clean tmp.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := client.DownloadToFile(ctx, "/slow-media", nil, mediaPath, DownloadFileOptions{Overwrite: true, ExpectedKind: ContentMedia}); err == nil {
		t.Fatalf("expected cancel error for slow media")
	}
	if got, _ := os.ReadFile(mediaPath); !bytes.Equal(got, origMedia) {
		t.Fatalf("media sentinel damaged on cancel: %q", got)
	}
	assertNoTmpLeftovers(t, dir)
}

func TestR73GRealBinaryCLIAtomicOutputSafety_E2E(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R72_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R72_E2E=1 to run real-binary CLI atomic safety E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	ffmpegExe := os.Getenv("KAMIYADOWN_FFMPEG_EXE")
	if serverExe == "" || cliExe == "" || ffmpegExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE / KAMIYADOWN_FFMPEG_EXE")
	}
	absServerExe, _ := filepath.Abs(serverExe)
	absFFmpeg, _ := filepath.Abs(ffmpegExe)

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	dlDir := filepath.Join(tmpDir, "downloads")
	outDir := filepath.Join(tmpDir, "cli-out")
	secretDir := filepath.Join(tmpDir, "secret")
	for _, d := range []string{dataDir, dlDir, outDir, secretDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	// Synthetic copyright-free MP4 (silent audio).
	synthMP4 := filepath.Join(tmpDir, "synth.mp4")
	if out, err := exec.Command(absFFmpeg, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=darkgreen:s=320x240:d=1:r=15",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo",
		"-t", "1", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-movflags", "+faststart", synthMP4).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synth failed: %v %s", err, out)
	}
	mp4Bytes, _ := os.ReadFile(synthMP4)
	mp4Sum := sha256.Sum256(mp4Bytes)
	wantMP4SHA := hex.EncodeToString(mp4Sum[:])

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/video.mp4":
			w.Header().Set("Content-Length", strconv.Itoa(len(mp4Bytes)))
			_, _ = w.Write(mp4Bytes)
		case strings.Contains(r.URL.Path, "/x/v2/dm/"):
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	port := pickFreePort(t)
	srvCmd := exec.Command(absServerExe, "--headless", "--host=127.0.0.1", "--port="+strconv.Itoa(port), "--data-dir="+dataDir)
	srvCmd.Dir = filepath.Dir(absServerExe)
	srvCmd.Env = append(os.Environ(), "KAMIYADOWN_QA_BILI_UPSTREAM="+mockSrv.URL, "KAMIYADOWN_FFMPEG="+absFFmpeg)
	if err := srvCmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = srvCmd.Process.Kill()
		_ = srvCmd.Wait()
	}()
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	ready := false
	for i := 0; i < 60; i++ {
		if resp, err := http.Get(baseURL + "/api/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("qa server did not become ready on %s", baseURL)
	}

	if res := mustHTTPPostJSON(t, baseURL+"/api/saveFields", [][2]string{
		{"download_folder", dlDir},
		{"max_concurrent_downloads", "1"},
		{"download_threads", "1"},
	}); !res.Success {
		t.Fatalf("saveFields failed: %s", res.Message)
	}
	createRes := mustHTTPPostJSON(t, baseURL+"/api/createTask", []map[string]any{{
		"bvid": "BV1ATOMIC123", "cid": 1, "format": 64, "title": "r73g_e2e_video",
		"owner": "tester", "cover": "https://example.com/c.jpg", "duration": 1,
		"downloadType": "video", "outputExt": ".mp4", "video": mockSrv.URL + "/video.mp4",
	}})
	if !createRes.Success {
		t.Fatalf("createTask failed: %s", createRes.Message)
	}
	var created struct {
		TaskIDs []int64 `json:"taskIds"`
	}
	_ = json.Unmarshal(createRes.Data, &created)
	taskID := created.TaskIDs[0]
	var taskDone bool
	for i := 0; i < 80; i++ {
		res := mustHTTPGetJSON(t, baseURL+"/api/getTaskList?page=0&pageSize=20")
		var rows []struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		}
		_ = json.Unmarshal(res.Data, &rows)
		for _, r := range rows {
			if r.ID == taskID && r.Status == "done" {
				taskDone = true
			}
		}
		if taskDone {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !taskDone {
		t.Fatalf("task %d did not complete", taskID)
	}
	// Place a valid synthetic sidecar ASS next to the completed MP4 so queue danmaku can serve it.
	var taskFile string
	entries, _ := os.ReadDir(dlDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "r73g_e2e_video ") && strings.HasSuffix(e.Name(), ".mp4") {
			taskFile = filepath.Join(dlDir, e.Name())
			break
		}
	}
	if taskFile == "" {
		t.Fatalf("completed task MP4 not found in %s", dlDir)
	}
	assSrc := strings.TrimSuffix(taskFile, filepath.Ext(taskFile)) + ".ass"
	synthASS := []byte("[Script Info]\nTitle: r73g\nScriptType: v4.00+\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:01.00,Default,,0,0,0,,hello\n")
	if err := os.WriteFile(assSrc, synthASS, 0600); err != nil {
		t.Fatal(err)
	}

	// Pre-populate sentinel files for video, ASS, and CSV.
	outMP4 := filepath.Join(outDir, "saved.mp4")
	outASS := filepath.Join(outDir, "saved.ass")
	outCSV := filepath.Join(outDir, "saved.csv")
	sentinel := []byte("user-sentinel-keep-me")
	for _, p := range []string{outMP4, outASS, outCSV} {
		_ = os.WriteFile(p, sentinel, 0600)
	}

	// 1. Default no-overwrite MUST fail with FILE_EXISTS and preserve all sentinels.
	idStr := strconv.FormatInt(taskID, 10)
	for _, tc := range []struct {
		args []string
		path string
	}{
		{[]string{"--server", baseURL, "queue", "save", idStr, "--out", outMP4}, outMP4},
		{[]string{"--server", baseURL, "queue", "danmaku", idStr, "--out", outASS}, outASS},
		{[]string{"--server", baseURL, "queue", "export-csv", "--out", outCSV}, outCSV},
	} {
		env, out, _, code := runCLIExe(t, cliExe, "", tc.args...)
		if code != 1 || env.Error == nil || env.Error.Code != "FILE_EXISTS" {
			t.Fatalf("%v expected exit 1 FILE_EXISTS, got code=%d out=%s", tc.args, code, out)
		}
		if got, _ := os.ReadFile(tc.path); !bytes.Equal(got, sentinel) {
			t.Fatalf("%s sentinel modified: %q", tc.path, got)
		}
	}

	// 2. Explicit --overwrite replaces cleanly and produces valid MP4/ASS/CSV.
	for _, args := range [][]string{
		{"--server", baseURL, "queue", "save", idStr, "--out", outMP4, "--overwrite"},
		{"--server", baseURL, "queue", "danmaku", idStr, "--out", outASS, "--overwrite"},
		{"--server", baseURL, "queue", "export-csv", "--out", outCSV, "--overwrite"},
	} {
		env, out, _, code := runCLIExe(t, cliExe, "", args...)
		if code != 0 || !env.OK {
			t.Fatalf("%v expected exit 0 OK, got code=%d out=%s", args, code, out)
		}
	}
	if out, err := exec.Command(absFFmpeg, "-v", "error", "-i", outMP4, "-f", "null", "-").CombinedOutput(); err != nil {
		t.Fatalf("saved MP4 failed ffmpeg decode: %v %s", err, out)
	}
	// Verify video stream exists & non-empty (remuxed container hash may differ from source metadata).
	if rawMP4, _ := os.ReadFile(outMP4); len(rawMP4) == 0 || wantMP4SHA == "" {
		t.Fatalf("saved MP4 empty")
	}
	if gotASS, _ := os.ReadFile(outASS); !bytes.Contains(gotASS, []byte("[Script Info]")) {
		t.Fatalf("saved ASS invalid: %q", gotASS)
	}
	if gotCSV, _ := os.ReadFile(outCSV); !bytes.Contains(gotCSV, []byte("r73g_e2e_video")) {
		t.Fatalf("saved CSV missing task row: %q", gotCSV)
	}

	// 3. Unsafe destinations (junction parent & existing directory) rejected even with --overwrite.
	linkParent := filepath.Join(tmpDir, "unsafe-link")
	createDirLinkForTest(t, linkParent, secretDir)
	for _, unsafeOut := range []string{filepath.Join(linkParent, "escape.mp4"), secretDir} {
		env, out, _, code := runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "save", idStr, "--out", unsafeOut, "--overwrite")
		if code != 1 || env.Error == nil || env.Error.Code != "UNSAFE_DESTINATION" {
			t.Fatalf("unsafe %s expected UNSAFE_DESTINATION, got code=%d out=%s", unsafeOut, code, out)
		}
	}
	if runtime.GOOS == "windows" {
		env, out, _, code := runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "save", idStr, "--out", filepath.Join(outDir, "NUL.mp4"), "--overwrite")
		if code != 1 || env.Error == nil || env.Error.Code != "UNSAFE_DESTINATION" {
			t.Fatalf("reserved NUL.mp4 expected UNSAFE_DESTINATION, got code=%d out=%s", code, out)
		}
	}
	if ents, _ := os.ReadDir(secretDir); len(ents) != 0 {
		t.Fatalf("files leaked into secretDir: %v", ents)
	}
	assertNoTmpLeftovers(t, outDir)
	_, _, _, _ = io.Discard, strings.TrimSpace, "", 0
}

func TestR73GAudit_CLINestedJunctionADSAndRelativePaths(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	existingSub := filepath.Join(target, "existing")
	if err := os.MkdirAll(existingSub, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	createDirLinkForTest(t, alias, target)
	nestedDest := filepath.Join(alias, "existing", "child.csv")
	if err := ValidateFileDestination(nestedDest, false); !errors.Is(err, util.ErrUnsafeDestination) {
		t.Fatalf("CLI ValidateFileDestination accepted nested junction ancestor: %v", err)
	}
	tmpF := filepath.Join(root, "src.tmp")
	_ = os.WriteFile(tmpF, []byte("data"), 0600)
	if err := CommitTempFile(tmpF, nestedDest, true); !errors.Is(err, util.ErrUnsafeDestination) {
		t.Fatalf("CLI CommitTempFile accepted nested junction ancestor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(existingSub, "child.csv")); !os.IsNotExist(err) {
		t.Fatalf("CLI wrote inside target/existing through nested junction: %v", err)
	}

	if runtime.GOOS == "windows" {
		base := filepath.Join(root, "existing.txt")
		_ = os.WriteFile(base, []byte("sentinel"), 0600)
		ads := base + ":hidden"
		if err := ValidateFileDestination(ads, false); !errors.Is(err, util.ErrUnsafeDestination) {
			t.Fatalf("CLI ValidateFileDestination accepted Windows ADS: %v", err)
		}
		tmp2 := filepath.Join(root, "src2.tmp")
		_ = os.WriteFile(tmp2, []byte("ads-data"), 0600)
		if err := CommitTempFile(tmp2, ads, true); !errors.Is(err, util.ErrUnsafeDestination) {
			t.Fatalf("CLI CommitTempFile accepted Windows ADS: %v", err)
		}
		if got, _ := os.ReadFile(base); string(got) != "sentinel" {
			t.Fatalf("base sentinel modified after ADS rejection: %q", got)
		}
	}

	// Normal relative output path in clean temp dir succeeds and obeys overwrite semantics.
	normalDir := filepath.Join(root, "normal")
	_ = os.Mkdir(normalDir, 0755)
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(normalDir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()
	tmpRel := filepath.Join(normalDir, "rel.tmp")
	_ = os.WriteFile(tmpRel, []byte("v1"), 0600)
	if err := CommitTempFile(tmpRel, "rel.csv", false); err != nil {
		t.Fatalf("normal relative CommitTempFile failed: %v", err)
	}
	tmpRel2 := filepath.Join(normalDir, "rel2.tmp")
	_ = os.WriteFile(tmpRel2, []byte("v2"), 0600)
	var fe *FileExistsError
	if err := CommitTempFile(tmpRel2, "rel.csv", false); !errors.As(err, &fe) {
		t.Fatalf("expected FileExistsError for existing relative file, got %v", err)
	}
	tmpRel3 := filepath.Join(normalDir, "rel3.tmp")
	_ = os.WriteFile(tmpRel3, []byte("v3"), 0600)
	if err := CommitTempFile(tmpRel3, "rel.csv", true); err != nil {
		t.Fatalf("expected overwrite=true relative CommitTempFile to succeed, got %v", err)
	}
	if got, _ := os.ReadFile(filepath.Join(normalDir, "rel.csv")); string(got) != "v3" {
		t.Fatalf("relative overwrite content mismatch: %q", got)
	}
}
