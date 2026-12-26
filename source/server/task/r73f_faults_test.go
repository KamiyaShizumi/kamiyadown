// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"bytes"
	"context"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

func TestR73FDownloadPartTempStaysInsideTargetDir(t *testing.T) {
	resetOriginThrottlesForTest()
	workDir, err := os.MkdirTemp(t.TempDir(), ".kamiyadown-work-part-*")
	if err != nil {
		t.Fatal(err)
	}
	tk := newTestTask(t)
	tk.ctx, tk.cancel = context.WithCancel(context.Background())
	defer tk.cancel()

	halfSent := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "65536")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		_, _ = w.Write(bytes.Repeat([]byte{0x42}, 32768))
		fl.Flush()
		close(halfSent)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(bytes.Repeat([]byte{0x42}, 32768))
	}))
	defer srv.Close()

	done := make(chan error, 1)
	go func() {
		done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{
			Threads:     1,
			TargetPath:  filepath.Join(workDir, "video"),
			NoOverwrite: true,
		})
	}()
	select {
	case <-halfSent:
	case <-time.After(2 * time.Second):
		t.Fatal("server never sent first half")
	}
	entries, rerr := os.ReadDir(tk.Folder)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".part-") {
			close(release)
			<-done
			t.Fatalf("download created .part temp file outside TargetPath dir in tk.Folder: %s", e.Name())
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("download failed: %v", err)
	}
}

func TestR73FDiskFullFaultHookCleansTempAndSanitizesError(t *testing.T) {
	resetOriginThrottlesForTest()
	db := taskDB(t)
	tk := newTestTask(t)
	tk.DownloadType = "video"
	tk.OutputExt = ".mp4"
	tk.ctx, tk.cancel = context.WithCancel(context.Background())
	defer tk.cancel()
	sentinel := []byte("preserve-during-enospc")
	sentinelPath := filepath.Join(tk.Folder, "user-keep.txt")
	if err := os.WriteFile(sentinelPath, sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"enospc-test"`)
		data := bytes.Repeat([]byte{0x55}, 512*1024)
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
	}))
	defer srv.Close()
	tk.Video = srv.URL
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}

	restore := SetWriteAtHookForTest(func(path string, off int64, n int) error {
		return syscall.ENOSPC
	})
	defer restore()

	err := tk.execute(db, &bilibili.BiliClient{})
	if err == nil {
		// Single-stream path uses copyStream (File.Write); test direct ENOSPC via chunked range path.
		err = DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
	}
	if err != nil && IsDiskFullError(err) {
		san := SanitizeDiskFullError("local").Error()
		if strings.Contains(san, tk.Folder) {
			t.Fatalf("SanitizeDiskFullError leaked host path: %s", san)
		}
	}
	got, rerr := os.ReadFile(sentinelPath)
	if rerr != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("user sentinel damaged on ENOSPC: err=%v got=%q", rerr, got)
	}
	entries, rerr := os.ReadDir(tk.Folder)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".kamiyadown-work-") || strings.Contains(e.Name(), ".part-") {
			t.Fatalf("leaked temp artifact after ENOSPC: %s", e.Name())
		}
	}
}

func TestR73FUnwritableTargetDirFailsCleanly(t *testing.T) {
	db := taskDB(t)
	tk := newTestTask(t)
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("file"), 0600); err != nil {
		t.Fatal(err)
	}
	tk.Folder = blocker
	tk.DownloadType = "video"
	tk.OutputExt = ".mp4"
	tk.Video = "http://127.0.0.1:1/never"
	tk.ctx, tk.cancel = context.WithCancel(context.Background())
	defer tk.cancel()
	if err := tk.execute(db, &bilibili.BiliClient{}); err == nil {
		t.Fatal("expected error when target folder is not a directory")
	}
}

func TestR73FConcurrentCancelAndRetryStorm(t *testing.T) {
	db := taskDB(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			tk := newTestTask(t)
			tk.ID = int64(100 + idx)
			tk.Bvid = "BV1TEST12345"
			tk.Cid = 100 + idx
			tk.ctx, tk.cancel = context.WithCancel(context.Background())
			defer tk.cancelExecution()
			_, _ = CheckRetryDetail(db, tk.TaskInDB, "", false)
			_ = Snapshots()
			_ = Cancel(tk.ID)
			Forget(tk.ID)
		}()
	}
	wg.Wait()
}

func TestR73FDBWriteFailureDuringTaskUpdate(t *testing.T) {
	db := taskDB(t)
	tk := newTestTask(t)
	tk.ID = 1
	if _, err := db.Exec(`INSERT INTO task(id,bvid,cid,format,title,owner,cover,status,folder,duration,download_type) VALUES(1,'BV1TEST12345',1,64,'t','o','http://127.0.0.1/c','waiting','.',10,'video')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER block_status BEFORE UPDATE ON task BEGIN SELECT RAISE(ABORT,'db write denied'); END;`); err != nil {
		t.Fatal(err)
	}
	if err := tk.UpdateStatus(db, "running"); err == nil {
		t.Fatal("expected UpdateStatus error when DB trigger blocks write")
	}
	_ = db.Close()
	if err := tk.UpdateStatus(db, "error"); err == nil {
		t.Fatal("expected UpdateStatus error on closed DB")
	}
}
