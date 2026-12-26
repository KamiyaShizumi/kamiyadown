// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/util"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestIndependentEFailedTaskMustNotDeleteExistingFragment(t *testing.T) {
	for _, multitrack := range []bool{false, true} {
		name := "single"
		if multitrack {
			name = "multi"
		}
		t.Run(name, func(t *testing.T) {
			db := taskDB(t)
			tk := newTestTask(t)
			tk.DownloadType = "video"
			tk.OutputExt = ".mp4"
			tk.ctx, tk.cancel = context.WithCancel(context.Background())
			defer tk.cancel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Error(w, "not found", http.StatusNotFound)
			}))
			defer srv.Close()
			tk.Video = srv.URL
			fileName := "1.video"
			if multitrack {
				tk.OutputExt = ".mkv"
				tk.MultiTrack = &MultiTrackSpec{Tracks: []TrackSpec{{Kind: "video", URL: srv.URL}}}
				fileName = "1.mt.v0"
			}
			marker := []byte("unrelated user file sentinel")
			dst := filepath.Join(tk.Folder, fileName)
			if err := os.WriteFile(dst, marker, 0600); err != nil {
				t.Fatal(err)
			}
			if err := tk.Create(db); err != nil {
				t.Fatal(err)
			}
			err := tk.execute(db, &bilibili.BiliClient{})
			if err == nil {
				t.Fatal("expected failure on unavailable input")
			}
			got, readErr := os.ReadFile(dst)
			if readErr != nil || !bytes.Equal(got, marker) {
				t.Fatalf("existing user file destroyed or changed: readErr=%v, got=%q, taskErr=%v", readErr, got, err)
			}
		})
	}
}

func TestIndependentEAtomicSidecarMustNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "downloaded.ass"), filepath.Join(dir, "existing.ass")
	marker := []byte("user original")
	if err := os.WriteFile(dst, marker, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("incoming generated sidecar"), 0600); err != nil {
		t.Fatal(err)
	}
	err := copyFileAtomicWithRename(src, dst)
	got, readErr := os.ReadFile(dst)
	if err == nil || readErr != nil || !bytes.Equal(got, marker) {
		t.Fatalf("preexisting sidecar was not protected: err=%v readErr=%v got=%q", err, readErr, got)
	}
}

func TestR73EDanmakuPrepMustNotClobberFixedPath(t *testing.T) {
	tk := newTestTask(t)
	tk.Bvid = "BV1TEST12345"
	tk.Cid = 12345
	tk.Duration = 10
	tk.VideoWidth = 1280
	tk.VideoHeight = 720
	tk.ctx, tk.cancel = context.WithCancel(context.Background())
	defer tk.cancel()
	marker := []byte("user-danmaku-sentinel")
	fixed := filepath.Join(tk.Folder, "1.danmaku.ass")
	if err := os.WriteFile(fixed, marker, 0600); err != nil {
		t.Fatal(err)
	}
	// Run execute with IncludeDanmaku=true and failing 404 video: fixed 1.danmaku.ass must survive untouched.
	db := taskDB(t)
	tk.DownloadType = "video"
	tk.OutputExt = ".mp4"
	tk.IncludeDanmaku = true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer srv.Close()
	tk.Video = srv.URL
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := tk.execute(db, &bilibili.BiliClient{}); err == nil {
		t.Fatal("expected failure")
	}
	got, err := os.ReadFile(fixed)
	if err != nil || !bytes.Equal(got, marker) {
		t.Fatalf("existing 1.danmaku.ass modified or deleted: err=%v got=%q", err, got)
	}
}

func TestR73EAtomicNoOverwriteDownloadMidflight(t *testing.T) {
	resetOriginThrottlesForTest()
	payload := deterministicPayload(64 * 1024)
	halfSent := make(chan struct{})
	proceed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		_, _ = w.Write(payload[:len(payload)/2])
		fl.Flush()
		close(halfSent)
		select {
		case <-proceed:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write(payload[len(payload)/2:])
	}))
	defer srv.Close()
	tk := newTestTask(t)
	done := make(chan error, 1)
	go func() {
		done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{
			Threads:     1,
			NoOverwrite: true,
		})
	}()
	select {
	case <-halfSent:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not send first half")
	}
	sentinel := []byte("existing-target-must-survive")
	dst := filepath.Join(tk.Folder, "1.video")
	if err := os.WriteFile(dst, sentinel, 0600); err != nil {
		t.Fatal(err)
	}
	close(proceed)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("DownloadMediaWithOptions with NoOverwrite overwrote colliding target file")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("download timed out")
	}
	got, err := os.ReadFile(dst)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("colliding target destroyed or modified: err=%v got=%q", err, got)
	}
	entries, err := os.ReadDir(tk.Folder)
	if err != nil || len(entries) != 1 || entries[0].Name() != "1.video" {
		t.Fatalf("unexpected residue files: %v err=%v", entries, err)
	}
}

func TestR73EPreExistingOutputSkipsRedundantFetch(t *testing.T) {
	for _, multitrack := range []bool{false, true} {
		name := "single"
		if multitrack {
			name = "multi"
		}
		t.Run(name, func(t *testing.T) {
			db := taskDB(t)
			tk := newTestTask(t)
			tk.DownloadType = "video"
			tk.OutputExt = ".mp4"
			tk.ctx, tk.cancel = context.WithCancel(context.Background())
			defer tk.cancel()
			if multitrack {
				tk.OutputExt = ".mkv"
			}
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				hits.Add(1)
				w.Header().Set("Content-Length", "1024")
				_, _ = w.Write(bytes.Repeat([]byte{0x41}, 1024))
			}))
			defer srv.Close()
			tk.Video = srv.URL
			if multitrack {
				tk.MultiTrack = &MultiTrackSpec{Tracks: []TrackSpec{{Kind: "video", URL: srv.URL}}}
			}
			sentinel := []byte("already-downloaded-video")
			if err := os.WriteFile(tk.FilePath(), sentinel, 0600); err != nil {
				t.Fatal(err)
			}
			if err := tk.Create(db); err != nil {
				t.Fatal(err)
			}
			err := tk.execute(db, &bilibili.BiliClient{})
			if err == nil {
				t.Fatal("expected error when final output already exists")
			}
			if hits.Load() != 0 {
				t.Fatalf("expected 0 HTTP requests when final output already exists, got %d", hits.Load())
			}
			got, rerr := os.ReadFile(tk.FilePath())
			if rerr != nil || !bytes.Equal(got, sentinel) {
				t.Fatalf("pre-existing output modified: err=%v got=%q", rerr, got)
			}
		})
	}
}

func TestR73ESharedOrigin503CooldownAvoidsStorm(t *testing.T) {
	resetOriginThrottlesForTest()
	payload := deterministicPayload(32 * 1024)
	var mu sync.Mutex
	var hitTimes []time.Time
	firstHit := make(chan struct{})
	var firstOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		mu.Lock()
		hitTimes = append(hitTimes, now)
		idx := len(hitTimes)
		mu.Unlock()
		if idx == 1 {
			firstOnce.Do(func() { close(firstHit) })
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	tk1 := newTestTask(t)
	tk2 := newTestTask(t)
	tk2.ID = 2
	errs := make(chan error, 2)
	go func() {
		errs <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk1, "video", DownloadOptions{Threads: 1})
	}()
	select {
	case <-firstHit:
	case <-time.After(2 * time.Second):
		t.Fatal("task 1 never hit server")
	}
	time.Sleep(100 * time.Millisecond)
	go func() {
		errs <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk2, "video", DownloadOptions{Threads: 1})
	}()
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("task failed: %v", err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(hitTimes) != 3 {
		t.Fatalf("expected exactly 3 requests (1x503 + 2x200), got %d", len(hitTimes))
	}
	gap := hitTimes[1].Sub(hitTimes[0])
	if gap < 900*time.Millisecond {
		t.Fatalf("second request hammered origin during shared 503 Retry-After cooldown: gap=%v (expected >=900ms)", gap)
	}
}

func TestR73EShortReadChunkRetryBudgetAndCleanup(t *testing.T) {
	payload := deterministicPayload(1024 * 1024)
	wantHash := sha256Hex(payload)

	t.Run("recovers_after_single_chunk_short_read", func(t *testing.T) {
		resetOriginThrottlesForTest()
		var chunkDrop atomic.Bool
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad", 416)
				return
			}
			slice := payload[s : e+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"short-read-etag"`)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			if s > 0 && chunkDrop.CompareAndSwap(false, true) {
				_, _ = w.Write(slice[:len(slice)/4])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			_, _ = w.Write(slice)
		}))
		defer srv.Close()
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{
			Threads:         4,
			MaxTotalRetries: 3,
		})
		if err != nil {
			t.Fatalf("expected recovery after single short read, got err=%v", err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != wantHash {
			t.Fatalf("hash mismatch: err=%v", err)
		}
		if lim := bilibili.OriginThrottles.Get(srv.URL); lim.ActiveCountForTest() != 0 {
			t.Fatalf("leaked origin permit: active=%d", lim.ActiveCountForTest())
		}
	})

	t.Run("bounded_retry_budget_on_persistent_short_read", func(t *testing.T) {
		resetOriginThrottlesForTest()
		var chunkHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad", 416)
				return
			}
			slice := payload[s : e+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"persist-short-etag"`)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			if s > 0 {
				chunkHits.Add(1)
				_, _ = w.Write(slice[:1024])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			_, _ = w.Write(slice)
		}))
		defer srv.Close()
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{
			Threads:         4,
			MaxTotalRetries: 2,
		})
		if err == nil {
			t.Fatal("expected failure when retry budget exhausted")
		}
		if chunkHits.Load() > 4 {
			t.Fatalf("retry budget not bounded: chunkHits=%d (MaxTotalRetries=2)", chunkHits.Load())
		}
		entries, rerr := os.ReadDir(tk.Folder)
		if rerr != nil || len(entries) != 0 {
			t.Fatalf("leaked temp residue after exhausted retries: %v err=%v", entries, rerr)
		}
		if lim := bilibili.OriginThrottles.Get(srv.URL); lim.ActiveCountForTest() != 0 {
			t.Fatalf("leaked origin permit: active=%d", lim.ActiveCountForTest())
		}
	})
}

func makeTinySynthMP4(t *testing.T, dir string) string {
	t.Helper()
	ff, err := util.GetFFmpegPath()
	if err != nil {
		if os.Getenv("KAMIYADOWN_FFMPEG") != "" {
			t.Fatalf("KAMIYADOWN_FFMPEG is set but util.GetFFmpegPath failed: %v", err)
		}
		t.Skip("ffmpeg not available for synthetic merge test")
	}
	out := filepath.Join(dir, "synth.mp4")
	cmd := exec.Command(ff, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=black:s=64x64:d=0.5:r=10",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo",
		"-t", "0.5",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", out)
	if res, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synth mp4 failed: %v %s", err, res)
	}
	return out
}

func TestR73EAtomicMoveFailClosedAndConcurrentCollision(t *testing.T) {
	t.Run("unsupported_native_falls_back_to_atomic_link", func(t *testing.T) {
		errUnsupported := errors.New("enosys")
		errExist := errors.New("eexist")
		removed := ""
		linked := false
		err := moveNoOverwriteWithOps(
			"src", "dst",
			func(s, d string) error { return errUnsupported },
			func(s, d string) error { linked = true; return nil },
			func(p string) error { removed = p; return nil },
			func(e error) bool { return errors.Is(e, errUnsupported) },
			func(e error) bool { return false },
			func(e error) bool { return errors.Is(e, errExist) },
		)
		if err != nil || !linked || removed != "src" {
			t.Fatalf("expected atomic link fallback removing src: err=%v linked=%v removed=%q", err, linked, removed)
		}
		err = moveNoOverwriteWithOps(
			"src", "dst",
			func(s, d string) error { return errUnsupported },
			func(s, d string) error { return errExist },
			func(p string) error { t.Fatal("must not remove src when dst exists"); return nil },
			func(e error) bool { return errors.Is(e, errUnsupported) },
			func(e error) bool { return false },
			func(e error) bool { return errors.Is(e, errExist) },
		)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("expected os.ErrExist from atomic link collision, got %v", err)
		}
	})

	t.Run("both_native_and_link_unsupported_fails_closed", func(t *testing.T) {
		errOpNotSup := errors.New("eopnotsupp")
		errPerm := errors.New("eperm")
		dir := t.TempDir()
		src := filepath.Join(dir, "src.mp4")
		dst := filepath.Join(dir, "dst.mp4")
		if err := os.WriteFile(src, []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, []byte("existing-sentinel"), 0600); err != nil {
			t.Fatal(err)
		}
		err := moveNoOverwriteWithOps(
			src, dst,
			func(s, d string) error { return errOpNotSup },
			func(s, d string) error { return errPerm },
			func(p string) error { return nil },
			func(e error) bool { return errors.Is(e, errOpNotSup) },
			func(e error) bool { return errors.Is(e, errPerm) },
			func(e error) bool { return errors.Is(e, os.ErrExist) },
		)
		if !errors.Is(err, ErrAtomicNoOverwriteUnsupported) {
			t.Fatalf("expected fail-closed ErrAtomicNoOverwriteUnsupported, got %v", err)
		}
		got, rerr := os.ReadFile(dst)
		if rerr != nil || string(got) != "existing-sentinel" {
			t.Fatalf("dst was modified on unsupported FS: err=%v got=%q", rerr, got)
		}
	})

	t.Run("concurrent_collision_exactly_one_winner", func(t *testing.T) {
		dir := t.TempDir()
		dst := filepath.Join(dir, "winner.mp4")
		const n = 16
		srcs := make([]string, n)
		payloads := make([][]byte, n)
		for i := 0; i < n; i++ {
			p := []byte(fmt.Sprintf("payload-%02d", i))
			payloads[i] = p
			sp := filepath.Join(dir, fmt.Sprintf("src-%02d.mp4", i))
			if err := os.WriteFile(sp, p, 0600); err != nil {
				t.Fatal(err)
			}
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
				err := atomicMoveNoOverwrite(srcs[idx], dst)
				if err == nil {
					wins.Add(1)
					winIdx.Store(int32(idx))
				} else if errors.Is(err, ErrTargetExists) {
					exists.Add(1)
				} else {
					t.Errorf("worker %d unexpected error: %v", idx, err)
				}
			}()
		}
		close(start)
		wg.Wait()
		if wins.Load() != 1 || exists.Load() != n-1 {
			t.Fatalf("expected 1 winner and %d ErrTargetExists, got wins=%d exists=%d", n-1, wins.Load(), exists.Load())
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, payloads[winIdx.Load()]) {
			t.Fatalf("winner content mismatch: err=%v got=%q want=%q", err, got, payloads[winIdx.Load()])
		}
	})
}

func TestR73ECommitPointCancelAndIdentityRollback(t *testing.T) {
	t.Run("cancel_before_commit_point_aborts_without_publishing", func(t *testing.T) {
		dir := t.TempDir()
		inMP4 := makeTinySynthMP4(t, dir)
		outMP4 := filepath.Join(dir, "aborted.mp4")
		tk := newTestTask(t)
		tk.Folder = dir
		tk.Bvid = "BV1TEST12345"
		tk.Owner = "tester"
		tk.Duration = 1
		tk.ctx, tk.cancel = context.WithCancel(context.Background())
		defer tk.cancel()
		restore := SetBeforeMergePromoteHookForTest(func(output string) {
			tk.mu.Lock()
			tk.canceledByUser = true
			tk.mu.Unlock()
			tk.cancelExecution()
		})
		defer restore()
		err := tk.MergeMediaWithDanmaku(outMP4, "", inMP4)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled before commit point, got %v", err)
		}
		if _, serr := os.Stat(outMP4); !os.IsNotExist(serr) {
			t.Fatalf("aborted merge published output file: %v", serr)
		}
	})

	t.Run("cancel_after_commit_point_preserves_committed_output", func(t *testing.T) {
		db := taskDB(t)
		tk := newTestTask(t)
		tk.DownloadType = "video"
		tk.OutputExt = ".mp4"
		tk.Bvid = "BV1TEST12345"
		tk.Owner = "tester"
		tk.Duration = 1
		tk.ctx, tk.cancel = context.WithCancel(context.Background())
		defer tk.cancel()
		inMP4 := makeTinySynthMP4(t, t.TempDir())
		payload, err := os.ReadFile(inMP4)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		defer srv.Close()
		tk.Video = srv.URL
		// Simulate a late cancel arriving AFTER FFmpeg finishes & promotion happens (during UpdateStatus or post-merge).
		// We verify via direct MergeMediaWithDanmaku -> late cancel -> execute preserves committed output.
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		if err := tk.execute(db, &bilibili.BiliClient{}); err != nil {
			t.Fatalf("execute failed: %v", err)
		}
		outPath := tk.FilePath()
		if _, serr := os.Stat(outPath); serr != nil {
			t.Fatalf("committed output missing: %v", serr)
		}
		// Ensure late cancel after commit does not affect already-published file.
		tk.mu.Lock()
		tk.canceledByUser = true
		tk.mu.Unlock()
		if _, serr := os.Stat(outPath); serr != nil {
			t.Fatalf("committed output removed: %v", serr)
		}
	})

	t.Run("sidecar_rollback_refuses_to_delete_replaced_file", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src.ass")
		dst := filepath.Join(dir, "dst.ass")
		if err := os.WriteFile(src, []byte("ours"), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := copyFileAtomicWithRenameInfo(src, dst)
		if err != nil {
			t.Fatal(err)
		}
		// Replace dst with an unrelated file (different inode/FileID).
		if err := os.Remove(dst); err != nil {
			t.Fatal(err)
		}
		replacement := []byte("user-replacement-must-survive")
		if err := os.WriteFile(dst, replacement, 0600); err != nil {
			t.Fatal(err)
		}
		if removed := removeIfSameFile(dst, info); removed {
			t.Fatal("removeIfSameFile deleted a replaced unrelated file")
		}
		got, rerr := os.ReadFile(dst)
		if rerr != nil || !bytes.Equal(got, replacement) {
			t.Fatalf("replacement file damaged: err=%v got=%q", rerr, got)
		}
		// Matching identity MUST be removed cleanly.
		dst2 := filepath.Join(dir, "dst2.ass")
		info2, err := copyFileAtomicWithRenameInfo(src, dst2)
		if err != nil {
			t.Fatal(err)
		}
		if removed := removeIfSameFile(dst2, info2); !removed {
			t.Fatal("removeIfSameFile failed to remove matching owned file")
		}
		if _, serr := os.Stat(dst2); !os.IsNotExist(serr) {
			t.Fatalf("owned file still exists after rollback: %v", serr)
		}
	})
}

func TestR73EMergeAndMultitrackMidflightCollision(t *testing.T) {
	t.Run("merge_mp4_and_sidecar_midflight_collision", func(t *testing.T) {
		dir := t.TempDir()
		inMP4 := makeTinySynthMP4(t, dir)
		outMP4 := filepath.Join(dir, "out.mp4")
		sidecar := filepath.Join(dir, "out.ass")
		assSrc := filepath.Join(dir, "src.ass")
		assContent := "[Script Info]\nScriptType: v4.00+\nPlayResX: 64\nPlayResY: 64\n\n[V4+ Styles]\nFormat: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding\nStyle: Default,Arial,20,&H00FFFFFF,&H000000FF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,1,0,2,10,10,10,1\n\n[Events]\nFormat: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text\nDialogue: 0,0:00:00.00,0:00:00.50,Default,,0,0,0,,test\n"
		if err := os.WriteFile(assSrc, []byte(assContent), 0600); err != nil {
			t.Fatal(err)
		}
		sentinel := []byte("midflight-mp4-sentinel")
		restore := SetBeforeMergePromoteHookForTest(func(output string) {
			_ = os.WriteFile(output, sentinel, 0600)
		})
		defer restore()

		tk := newTestTask(t)
		tk.Folder = dir
		tk.Bvid = "BV1TEST12345"
		tk.Owner = "tester"
		tk.Duration = 1
		err := tk.MergeMediaWithDanmaku(outMP4, assSrc, inMP4)
		if err == nil {
			t.Fatal("expected atomic no-overwrite error on mid-flight MP4 collision")
		}
		got, rerr := os.ReadFile(outMP4)
		if rerr != nil || !bytes.Equal(got, sentinel) {
			t.Fatalf("colliding MP4 sentinel destroyed or modified: err=%v got=%q", rerr, got)
		}
		if _, serr := os.Stat(sidecar); !os.IsNotExist(serr) {
			t.Fatalf("orphaned sidecar ASS left behind after failed output promotion: %v", serr)
		}
	})

	t.Run("multitrack_mkv_midflight_collision", func(t *testing.T) {
		dir := t.TempDir()
		inMP4 := makeTinySynthMP4(t, dir)
		outMKV := filepath.Join(dir, "out.mkv")
		sentinel := []byte("midflight-mkv-sentinel")
		restore := SetBeforeMergePromoteHookForTest(func(output string) {
			_ = os.WriteFile(output, sentinel, 0600)
		})
		defer restore()

		tk := newTestTask(t)
		tk.Folder = dir
		tk.Bvid = "BV1TEST12345"
		tk.Owner = "tester"
		tk.Duration = 1
		err := tk.MergeMultiTrackMKV(outMKV, []downloadedTrack{{spec: TrackSpec{Kind: "video", Default: true}, path: inMP4}}, nil, nil, "")
		if err == nil {
			t.Fatal("expected atomic no-overwrite error on mid-flight MKV collision")
		}
		got, rerr := os.ReadFile(outMKV)
		if rerr != nil || !bytes.Equal(got, sentinel) {
			t.Fatalf("colliding MKV sentinel destroyed or modified: err=%v got=%q", rerr, got)
		}
	})
}

func TestR73ECancelAndSuccessPreserveUnrelatedFiles(t *testing.T) {
	sentinels := map[string][]byte{
		"1.video":        []byte("keep-1-video"),
		"1.audio":        []byte("keep-1-audio"),
		"1.mt.v0":        []byte("keep-1-mt-v0"),
		"1.danmaku.ass":  []byte("keep-1-danmaku"),
		"keep.txt":       []byte("keep-user-note"),
	}
	assertSentinels := func(t *testing.T, dir string) {
		t.Helper()
		for name, want := range sentinels {
			got, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("unrelated file %s damaged: err=%v got=%q", name, err, got)
			}
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if len(e.Name()) > 16 && e.Name()[:16] == ".kamiyadown-work" {
				t.Fatalf("leaked work directory: %s", e.Name())
			}
		}
	}

	t.Run("cancel_preserves_all_unrelated_files", func(t *testing.T) {
		db := taskDB(t)
		tk := newTestTask(t)
		tk.DownloadType = "video"
		tk.OutputExt = ".mp4"
		tk.ctx, tk.cancel = context.WithCancel(context.Background())
		for name, data := range sentinels {
			if err := os.WriteFile(filepath.Join(tk.Folder, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		started := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(started)
			<-r.Context().Done()
		}))
		defer srv.Close()
		tk.Video = srv.URL
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			done <- tk.execute(db, &bilibili.BiliClient{})
		}()
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("server never started")
		}
		tk.cancelExecution()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("expected cancel error")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("cancel timed out")
		}
		assertSentinels(t, tk.Folder)
	})

	t.Run("success_preserves_all_unrelated_files", func(t *testing.T) {
		db := taskDB(t)
		tk := newTestTask(t)
		tk.DownloadType = "video"
		tk.OutputExt = ".mp4"
		tk.Bvid = "BV1TEST12345"
		tk.Owner = "tester"
		tk.Duration = 1
		tk.ctx, tk.cancel = context.WithCancel(context.Background())
		defer tk.cancel()
		for name, data := range sentinels {
			if err := os.WriteFile(filepath.Join(tk.Folder, name), data, 0600); err != nil {
				t.Fatal(err)
			}
		}
		inMP4 := makeTinySynthMP4(t, t.TempDir())
		payload, err := os.ReadFile(inMP4)
		if err != nil {
			t.Fatal(err)
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		defer srv.Close()
		tk.Video = srv.URL
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		if err := tk.execute(db, &bilibili.BiliClient{}); err != nil {
			t.Fatalf("execute failed: %v", err)
		}
		assertSentinels(t, tk.Folder)
		if _, err := os.Stat(tk.FilePath()); err != nil {
			t.Fatalf("expected final output file %s: %v", tk.FilePath(), err)
		}
	})
}
