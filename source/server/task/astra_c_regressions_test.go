// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"bytes"
	"context"
	"fmt"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAstraR73CCooldownLongerThanIdle(t *testing.T) {
	old := downloadIdleTimeout
	downloadIdleTimeout = 400 * time.Millisecond
	t.Cleanup(func() { downloadIdleTimeout = old })
	for _, code := range []int{429, 503} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			resetOriginThrottlesForTest()
			var n atomic.Int32
			data := bytes.Repeat([]byte{0x63}, 16*1024)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if n.Add(1) == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(code)
					return
				}
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				_, _ = w.Write(data)
			}))
			defer srv.Close()
			tk := newTestTask(t)
			start := time.Now()
			err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
			if err != nil {
				t.Fatalf("retry after 1s was cut by configured 400ms idle timer; status=%d retry hits=%d elapsed=%v err=%v", code, n.Load(), time.Since(start), err)
			}
			got, e := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
			if e != nil || !bytes.Equal(got, data) {
				t.Fatalf("output mismatch: %v", e)
			}
			if n.Load() != 2 || time.Since(start) < time.Second {
				t.Fatalf("retry timing/hits wrong: %d %v", n.Load(), time.Since(start))
			}
		})
	}
}

func TestAstraR73CProbeNeverWritesPastDeclaredRange(t *testing.T) {
	resetOriginThrottlesForTest()
	const total = 2 * 1024 * 1024
	const actual = 4 * 1024 * 1024
	body := bytes.Repeat([]byte{0x53}, actual)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"probe"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", probeChunkBytes-1, total))
		w.WriteHeader(206)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		_, _ = w.Write(body)
	}))
	defer srv.Close()
	var highest atomic.Int64
	restore := SetWriteAtHookForTest(func(path string, off int64, n int) error {
		next := off + int64(n)
		for {
			last := highest.Load()
			if next <= last || highest.CompareAndSwap(last, next) {
				break
			}
		}
		return nil
	})
	defer restore()
	tk := newTestTask(t)
	err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4, MaxFileBytes: total})
	if err == nil {
		t.Fatal("expected malformed probe failure")
	}
	if highest.Load() > probeChunkBytes {
		t.Fatalf("malformed probe wrote %d bytes despite declared range %d and max file size %d", highest.Load(), probeChunkBytes, total)
	}
	entries, e := os.ReadDir(tk.Folder)
	if e != nil || len(entries) != 0 {
		t.Fatalf("residue: %v %v", entries, e)
	}
}

func TestAstraR73CRealStallAndUserCancelPreserved(t *testing.T) {
	old := downloadIdleTimeout
	downloadIdleTimeout = 250 * time.Millisecond
	t.Cleanup(func() { downloadIdleTimeout = old })

	// 1. Real stall with no bytes and no cooldown MUST cancel promptly.
	t.Run("real_stall_times_out", func(t *testing.T) {
		resetOriginThrottlesForTest()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(http.StatusOK)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
		}))
		defer srv.Close()
		tk := newTestTask(t)
		start := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
		if err == nil {
			t.Fatal("expected stall timeout error")
		}
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("stall timeout took too long: %v", elapsed)
		}
	})

	// 2. User cancel interrupts an active cooldown wait immediately.
	t.Run("user_cancel_during_cooldown", func(t *testing.T) {
		resetOriginThrottlesForTest()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		tk := newTestTask(t)
		ctx, cancel := context.WithCancel(context.Background())
		tk.ctx, tk.cancel = ctx, cancel
		go func() {
			time.Sleep(100 * time.Millisecond)
			cancel()
		}()
		start := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
		if err == nil {
			t.Fatal("expected cancel error")
		}
		if elapsed := time.Since(start); elapsed > time.Second {
			t.Fatalf("user cancel did not abort cooldown promptly: %v", elapsed)
		}
	})

	// 3. Long explicit Retry-After (> maxWaitableRetryAfter) fails fast without waiting.
	t.Run("long_retry_after_fails_fast", func(t *testing.T) {
		resetOriginThrottlesForTest()
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Retry-After", "180")
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		defer srv.Close()
		tk := newTestTask(t)
		start := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
		if err == nil {
			t.Fatal("expected long Retry-After error")
		}
		if hits.Load() != 1 || time.Since(start) > time.Second {
			t.Fatalf("long Retry-After should fail fast with 1 hit: hits=%d elapsed=%v err=%v", hits.Load(), time.Since(start), err)
		}
	})
}

func TestAstraR73CValidProbeAndSingleStreamSubRangeResume(t *testing.T) {
	resetOriginThrottlesForTest()
	payload := deterministicPayload(1024 * 1024)
	wantHash := sha256Hex(payload)

	// 1. Valid 206 multi-chunk succeeds.
	t.Run("valid_206_multi_chunk", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"valid-206"`)
			s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad", 416)
				return
			}
			slice := payload[s : e+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
		defer srv.Close()
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4, MaxFileBytes: int64(len(payload))})
		if err != nil {
			t.Fatalf("valid 206 failed: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != wantHash {
			t.Fatalf("hash mismatch: err=%v", err)
		}
	})

	// 2. Single-stream interrupted mid-way, then resumed via multiple valid short 206 Content-Ranges.
	t.Run("single_stream_short_206_subrange_resume", func(t *testing.T) {
		resetOriginThrottlesForTest()
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"sub-etag"`)
			if n == 1 {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload[:256*1024])
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			s, _, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad", 416)
				return
			}
			e := s + 256*1024 - 1
			if e >= len(payload) {
				e = len(payload) - 1
			}
			slice := payload[s : e+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
		defer srv.Close()
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1, MaxFileBytes: int64(len(payload))})
		if err != nil {
			t.Fatalf("short 206 sub-range resume failed (hits=%d): %v", hits.Load(), err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != wantHash {
			t.Fatalf("hash mismatch: err=%v", err)
		}
		if hits.Load() != 4 {
			t.Fatalf("expected 4 requests (1 initial + 3 sub-ranges), got %d", hits.Load())
		}
	})
}

func TestAstraR73CMergeFallbackTempFileNoLeak(t *testing.T) {
	old := testMP4MoovReserveOverride.Swap(64)
	defer testMP4MoovReserveOverride.Store(old)

	dir := t.TempDir()
	badInput := filepath.Join(dir, "bad.mp4")
	// Invalid media forces initial -moov_size mux to fail AND fallback +faststart mux to fail.
	if err := os.WriteFile(badInput, []byte("not-a-valid-mp4-stream"), 0644); err != nil {
		t.Fatal(err)
	}
	outPath := filepath.Join(dir, "out.mp4")
	tk := newTestTask(t)
	tk.Folder = dir
	tk.Bvid = "BV1TEST"
	tk.Owner = "tester"
	err := tk.MergeMediaWithDanmaku(outPath, "", badInput)
	if err == nil {
		t.Fatal("expected merge failure on invalid input")
	}
	entries, rerr := os.ReadDir(dir)
	if rerr != nil {
		t.Fatal(rerr)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".kamiyadown-merge-") {
			t.Fatalf("leaked fallback merge temp file: %s", e.Name())
		}
	}
}

func TestAstraR73CCancelOnUnterminatedExactProbe(t *testing.T) {
	resetOriginThrottlesForTest()
	data := bytes.Repeat([]byte{0x64}, 32768)
	sent := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"probe-cancel"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
		w.WriteHeader(206)
		fl := w.(http.Flusher)
		fl.Flush()
		_, _ = w.Write(data)
		fl.Flush()
		close(sent)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	tk := newTestTask(t)
	ctx, cancel := context.WithCancel(context.Background())
	tk.ctx = ctx
	tk.cancel = cancel
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
	}()
	select {
	case <-sent:
	case <-time.After(time.Second):
		t.Fatal("server never sent")
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("user cancellation before response EOF was reported successful")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop")
	}
	if _, e := os.Stat(filepath.Join(tk.Folder, "1.video")); !os.IsNotExist(e) {
		t.Fatal("canceled probe promoted final file")
	}
	entries, e := os.ReadDir(tk.Folder)
	if e != nil || len(entries) != 0 {
		t.Fatalf("cancel residues %v %v", entries, e)
	}
}

func TestAstraR73CCancelOnUnterminatedChunk206(t *testing.T) {
	resetOriginThrottlesForTest()
	const total = 1024 * 1024
	payload := bytes.Repeat([]byte{0x65}, total)
	chunkSent := make(chan struct{})
	var sentOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, e, ok := parseRangeHeader(r.Header.Get("Range"), total)
		if !ok {
			http.Error(w, "bad", 416)
			return
		}
		slice := payload[s : e+1]
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"chunk-cancel"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, total))
		if s == 0 {
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
			return
		}
		// Omit Content-Length to use chunked encoding and hold open without EOF.
		w.WriteHeader(http.StatusPartialContent)
		fl := w.(http.Flusher)
		fl.Flush()
		_, _ = w.Write(slice)
		fl.Flush()
		sentOnce.Do(func() { close(chunkSent) })
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	tk := newTestTask(t)
	ctx, cancel := context.WithCancel(context.Background())
	tk.ctx = ctx
	tk.cancel = cancel
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
	}()
	select {
	case <-chunkSent:
	case <-time.After(2 * time.Second):
		t.Fatal("server never sent chunk")
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("user cancellation before chunk 206 EOF was reported successful")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop chunk download")
	}
	if _, e := os.Stat(filepath.Join(tk.Folder, "1.video")); !os.IsNotExist(e) {
		t.Fatal("canceled chunk 206 promoted final file")
	}
	entries, e := os.ReadDir(tk.Folder)
	if e != nil || len(entries) != 0 {
		t.Fatalf("cancel residues %v %v", entries, e)
	}
}

func TestAstraR73CCancelOnUnterminatedSingleStreamResume206(t *testing.T) {
	resetOriginThrottlesForTest()
	const total = 512 * 1024
	payload := bytes.Repeat([]byte{0x66}, total)
	resumeSent := make(chan struct{})
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"resume-cancel"`)
		if n == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(total))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:256*1024])
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
				}
			}
			return
		}
		// Omit Content-Length to use chunked encoding and hold open without EOF.
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", 256*1024, total-1, total))
		w.WriteHeader(http.StatusPartialContent)
		fl := w.(http.Flusher)
		fl.Flush()
		_, _ = w.Write(payload[256*1024:])
		fl.Flush()
		close(resumeSent)
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer srv.Close()
	tk := newTestTask(t)
	ctx, cancel := context.WithCancel(context.Background())
	tk.ctx = ctx
	tk.cancel = cancel
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
	}()
	select {
	case <-resumeSent:
	case <-time.After(2 * time.Second):
		t.Fatal("server never sent single-stream resume 206")
	}
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("user cancellation before single-stream resume 206 EOF was reported successful")
		}
	case <-time.After(time.Second):
		t.Fatal("cancel did not stop single-stream resume download")
	}
	if _, e := os.Stat(filepath.Join(tk.Folder, "1.video")); !os.IsNotExist(e) {
		t.Fatal("canceled single-stream resume promoted final file")
	}
	entries, e := os.ReadDir(tk.Folder)
	if e != nil || len(entries) != 0 {
		t.Fatalf("cancel residues %v %v", entries, e)
	}
}

func TestAstraR73CNonEOFResetAfterExactProbe206(t *testing.T) {
	resetOriginThrottlesForTest()
	data := bytes.Repeat([]byte{0x65}, 32768)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("ETag", `"probe-reset"`)
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, len(data)))
		w.WriteHeader(http.StatusPartialContent)
		fl := w.(http.Flusher)
		fl.Flush()
		_, _ = w.Write(data)
		fl.Flush()
		// Close raw connection without sending chunked 0\r\n\r\n terminator.
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
			}
		}
	}))
	defer srv.Close()
	tk := newTestTask(t)
	err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
	if err == nil {
		t.Fatal("non-EOF reset after exact 206 probe bytes was reported successful")
	}
	if _, e := os.Stat(filepath.Join(tk.Folder, "1.video")); !os.IsNotExist(e) {
		t.Fatal("truncated-terminator probe promoted final file")
	}
	entries, e := os.ReadDir(tk.Folder)
	if e != nil || len(entries) != 0 {
		t.Fatalf("reset residues %v %v", entries, e)
	}
}
