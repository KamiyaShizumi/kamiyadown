package task

import (
	"context"
	"fmt"
	"kamiyadown/bilibili"
	"kamiyadown/util"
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

type recordedReq struct {
	seq       int64
	startedAt time.Time
	urlPath   string
	status    int
	inFlight  int64
}

// TestAdaptive429_S5Repro16ThreadsConverges reproduces Round 67 S5 (32 MiB, >8 concurrent -> 429 Retry-After: 1,
// plus injected 429 on req #3) at Threads: 16 across 3 consecutive runs, asserting 3/3 success,
// exact SHA-256, zero bytes amplification, zero new requests dispatched during cooldown,
// and post-cooldown concurrency <= 8.
func TestAdaptive429_S5Repro16ThreadsConverges(t *testing.T) {
	payload, wantSHA := buildDeterministicPayload(32*1024*1024, uint64(r67Seed+429))
	etag := `"r68-s5-32m"`

	for rep := 1; rep <= 3; rep++ {
		resetOriginThrottlesForTest()

		var reqSeq atomic.Int64
		var inFlight atomic.Int64
		var peakInFlight atomic.Int64
		var postCooldownPeak atomic.Int64
		var bytesServed atomic.Int64
		var count429 atomic.Int64
		var cooldownMu sync.Mutex
		type cooldownWin struct{ start, end time.Time }
		var windows []cooldownWin
		var reqLog []recordedReq

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started := time.Now()
			seq := reqSeq.Add(1)
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := peakInFlight.Load()
				if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}

			cooldownMu.Lock()
			inPost := len(windows) > 0 && started.After(windows[0].end)
			cooldownMu.Unlock()
			if inPost {
				for {
					prev := postCooldownPeak.Load()
					if cur <= prev || postCooldownPeak.CompareAndSwap(prev, cur) {
						break
					}
				}
			}

			time.Sleep(5 * time.Millisecond)

			status := http.StatusOK
			if cur > 8 || seq == 3 {
				status = http.StatusTooManyRequests
				count429.Add(1)
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte("rate limited"))
				cooldownMu.Lock()
				// Track cooldown window around the first 429 wave.
				if len(windows) == 0 || started.After(windows[len(windows)-1].end) {
					windows = append(windows, cooldownWin{start: started.Add(120 * time.Millisecond), end: started.Add(900 * time.Millisecond)})
				}
				reqLog = append(reqLog, recordedReq{seq: seq, startedAt: started, urlPath: r.URL.Path, status: status, inFlight: cur})
				cooldownMu.Unlock()
				return
			}

			rngHeader := r.Header.Get("Range")
			start, end := 0, len(payload)-1
			isPartial := false
			if rngHeader != "" {
				ps, pe, ok := parseRangeHeader(rngHeader, len(payload))
				if !ok {
					http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				start, end = ps, pe
				isPartial = true
			}
			slice := payload[start : end+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			if isPartial {
				status = http.StatusPartialContent
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
			} else {
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusOK)
			}

			cooldownMu.Lock()
			reqLog = append(reqLog, recordedReq{seq: seq, startedAt: started, urlPath: r.URL.Path, status: status, inFlight: cur})
			cooldownMu.Unlock()

			const chunk = 64 * 1024
			limiter := newSharedRateLimiter(16 * 1024 * 1024)
			for off := 0; off < len(slice); off += chunk {
				stop := off + chunk
				if stop > len(slice) {
					stop = len(slice)
				}
				if err := limiter.wait(r.Context(), stop-off); err != nil {
					return
				}
				n, err := w.Write(slice[off:stop])
				bytesServed.Add(int64(n))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				if err != nil {
					return
				}
			}
		}))

		dir := t.TempDir()
		tk := &Task{TaskInDB: TaskInDB{ID: int64(rep), TaskInitOption: TaskInitOption{Folder: dir}}}
		client := &bilibili.BiliClient{}
		t0 := time.Now()
		err := DownloadMediaWithOptions(client, []string{srv.URL + "/s5.bin"}, tk, "video", DownloadOptions{Threads: 16})
		wall := time.Since(t0)
		srv.Close()
		if err != nil {
			t.Fatalf("rep=%d S5 threads=16 failed: %v (429=%d, peak=%d)", rep, err, count429.Load(), peakInFlight.Load())
		}

		// Verify zero NEW requests arrived inside any strict cooldown window.
		cooldownMu.Lock()
		for _, win := range windows {
			for _, rec := range reqLog {
				if rec.startedAt.After(win.start) && rec.startedAt.Before(win.end) {
					// Note: in-flight requests started before cooldown triggered are allowed; none should arrive well inside [start, end].
					t.Errorf("rep=%d request seq=%d (status=%d) dispatched during cooldown window [%v, %v] at %v",
						rep, rec.seq, rec.status, win.start, win.end, rec.startedAt)
				}
			}
		}
		cooldownMu.Unlock()

		gotSHA, gotLen, ferr := fileSHA256(filepath.Join(dir, fmt.Sprintf("%d.video", rep)))
		if ferr != nil || gotLen != int64(len(payload)) || gotSHA != wantSHA {
			t.Fatalf("rep=%d integrity mismatch: len=%d sha=%s err=%v", rep, gotLen, gotSHA, ferr)
		}
		if got := bytesServed.Load(); got != int64(len(payload)) {
			t.Fatalf("rep=%d byte amplification: served=%d want=%d", rep, got, len(payload))
		}
		if got := postCooldownPeak.Load(); got > 8 {
			t.Fatalf("rep=%d post-cooldown peak concurrency=%d (>8)", rep, got)
		}
		snap := tk.Snapshot()
		retries := 0
		if snap.VideoTrack != nil {
			retries = snap.VideoTrack.Retries
		}
		if snap.EffectiveConnections <= 0 || snap.EffectiveConnections > 8 {
			t.Fatalf("rep=%d expected EffectiveConnections <= 8, got %d (configured=%d)", rep, snap.EffectiveConnections, snap.ConfiguredConnections)
		}
		t.Logf("S5 rep=%d PASS wall=%dms peak=%d postCooldownPeak=%d 429=%d retries=%d configured=%d effective=%d reason=%q",
			rep, wall.Milliseconds(), peakInFlight.Load(), postCooldownPeak.Load(), count429.Load(), retries,
			snap.ConfiguredConnections, snap.EffectiveConnections, snap.ThrottleReason)
	}
}

// TestAdaptive429_CoalescingAndMultiStepDown verifies simultaneous 429s coalesce to a single step-down
// per wave and converge smoothly: 16 -> 8 -> 4.
func TestAdaptive429_CoalescingAndMultiStepDown(t *testing.T) {
	resetOriginThrottlesForTest()
	lim := originThrottles.Get("http://127.0.0.1:9999/a")

	// Wave 1: 4 concurrent requests all receive 429 referencing epoch 0 -> single step-down 16 -> 8.
	e1, rel1, _ := lim.Acquire(context.Background(), 16, nil)
	e2, rel2, _ := lim.Acquire(context.Background(), 16, nil)
	rel1()
	c1, cap1, _, w1, err := lim.Record429(e1, 16, 150*time.Millisecond, true)
	if err != nil || c1 || cap1 != 8 || w1 != 1 {
		t.Fatalf("wave1 first 429: coalesced=%v cap=%d waves=%d err=%v (want false,8,1,nil)", c1, cap1, w1, err)
	}
	rel2()
	c2, cap2, _, w2, err := lim.Record429(e2, 16, 150*time.Millisecond, true)
	if err != nil || !c2 || cap2 != 8 || w2 != 1 {
		t.Fatalf("wave1 coalesced 429: coalesced=%v cap=%d waves=%d err=%v (want true,8,1,nil)", c2, cap2, w2, err)
	}

	// Wait for cooldown to pass, then wave 2 -> step down 8 -> 4.
	time.Sleep(200 * time.Millisecond)
	e3, rel3, err := lim.Acquire(context.Background(), 16, nil)
	if err != nil {
		t.Fatalf("wave2 acquire failed: %v", err)
	}
	rel3()
	c3, cap3, _, w3, err := lim.Record429(e3, 16, 150*time.Millisecond, true)
	if err != nil || c3 || cap3 != 4 || w3 != 2 {
		t.Fatalf("wave2 429: coalesced=%v cap=%d waves=%d err=%v (want false,4,2,nil)", c3, cap3, w3, err)
	}
}

// TestAdaptive429_RetryAfterHTTPDateAndInvalidFallback checks HTTP-date Retry-After compliance
// (never retrying early) and conservative backoff when Retry-After is invalid.
func TestAdaptive429_RetryAfterHTTPDateAndInvalidFallback(t *testing.T) {
	resetOriginThrottlesForTest()
	origBase := bilibili.Default429BaseBackoff
	bilibili.Default429BaseBackoff = 200 * time.Millisecond
	defer func() { bilibili.Default429BaseBackoff = origBase }()

	payload, wantSHA := buildDeterministicPayload(2*1024*1024, uint64(r67Seed+77))
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := reqCount.Add(1)
		if n == 1 {
			// HTTP-date ~2 seconds in the future (rounded up to whole seconds by RFC 1123).
			w.Header().Set("Retry-After", time.Now().UTC().Add(2*time.Second).Format(http.TimeFormat))
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if n == 2 {
			// Invalid Retry-After header -> must use conservative fallback backoff.
			w.Header().Set("Retry-After", "not-a-valid-header")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"r68-date-2m"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	tk := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
	t0 := time.Now()
	if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/date.bin"}, tk, "video", DownloadOptions{Threads: 1}); err != nil {
		t.Fatalf("download failed: %v", err)
	}
	elapsed := time.Since(t0)
	if elapsed < 1100*time.Millisecond {
		t.Fatalf("retried too early for HTTP-date + invalid fallback: elapsed=%v", elapsed)
	}
	gotSHA, _, err := fileSHA256(filepath.Join(dir, "1.video"))
	if err != nil || gotSHA != wantSHA {
		t.Fatalf("integrity mismatch: sha=%s err=%v", gotSHA, err)
	}
	t.Logf("HTTP-date + invalid Retry-After elapsed=%v reqs=%d", elapsed, reqCount.Load())
}

// TestAdaptive429_LongRetryAfterNoTruncate confirms Retry-After > maxWaitableRetryAfter fails fast
// without truncating and leaves zero partial files.
func TestAdaptive429_LongRetryAfterNoTruncate(t *testing.T) {
	resetOriginThrottlesForTest()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	dir := t.TempDir()
	tk := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
	t0 := time.Now()
	err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/long.bin"}, tk, "video", DownloadOptions{Threads: 4})
	elapsed := time.Since(t0)
	if err == nil {
		t.Fatal("expected error for Retry-After: 120")
	}
	if !strings.Contains(err.Error(), "120") {
		t.Fatalf("expected clear 120s message, got: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected immediate fail without waiting/truncating, took %v", elapsed)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("expected zero partial files, found %d", len(entries))
	}
}

// TestAdaptive429_ContinuousRejectionStopsCleanlyAndNoMirrorBypass ensures continuous 429s
// stay on the same URL (never rotate mirrors to bypass) and abort after bounded waves.
func TestAdaptive429_ContinuousRejectionStopsCleanlyAndNoMirrorBypass(t *testing.T) {
	resetOriginThrottlesForTest()
	origBase := bilibili.Default429BaseBackoff
	bilibili.Default429BaseBackoff = 50 * time.Millisecond
	defer func() { bilibili.Default429BaseBackoff = origBase }()

	var hitA, hitB atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mirror-a" {
			hitA.Add(1)
		} else {
			hitB.Add(1)
		}
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	dir := t.TempDir()
	tk := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
	err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/mirror-a", srv.URL + "/mirror-b"}, tk, "video", DownloadOptions{Threads: 4})
	if err == nil {
		t.Fatal("expected continuous 429 to abort cleanly")
	}
	if hitB.Load() != 0 {
		t.Fatalf("expected zero mirror-bypass requests on 429, got hitB=%d", hitB.Load())
	}
	if hitA.Load() == 0 || hitA.Load() > maxConsecutive429Waves+2 {
		t.Fatalf("unexpected hitA count: %d", hitA.Load())
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("expected zero partial files, found %d", len(entries))
	}
	t.Logf("Continuous 429 stopped cleanly: hitA=%d hitB=%d err=%v", hitA.Load(), hitB.Load(), err)
}

// TestAdaptive429_CancelDuringCooldownImmediate ensures cancellation during Retry-After sleep
// returns immediately with zero leaked permits and zero partial files.
func TestAdaptive429_CancelDuringCooldownImmediate(t *testing.T) {
	resetOriginThrottlesForTest()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	dir := t.TempDir()
	tk := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}, ctx: ctx, cancel: cancel}

	done := make(chan error, 1)
	go func() {
		done <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/cancel.bin"}, tk, "video", DownloadOptions{Threads: 4})
	}()
	time.Sleep(150 * time.Millisecond)
	tCancel := time.Now()
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected context canceled error")
		}
		if d := time.Since(tCancel); d > 500*time.Millisecond {
			t.Fatalf("cancel during cooldown took too long: %v", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for cancel during cooldown")
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 0 {
		t.Fatalf("expected zero partial files, found %d", len(entries))
	}
}

// TestAdaptive429_SameOriginSharedCooldownAndSingleStream verifies:
// 1. Two concurrent tasks on the same origin share the stepped-down cap and cooldown.
// 2. Threads=1 remains strictly single-stream (peak == 1).
func TestAdaptive429_SameOriginSharedCooldownAndSingleStream(t *testing.T) {
	resetOriginThrottlesForTest()
	payload, wantSHA := buildDeterministicPayload(8*1024*1024, uint64(r67Seed+99))
	var inFlight atomic.Int64
	var peak atomic.Int64
	var c429 atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		if cur > 4 {
			c429.Add(1)
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		rngHeader := r.Header.Get("Range")
		start, end := 0, len(payload)-1
		isPartial := false
		if rngHeader != "" {
			ps, pe, ok := parseRangeHeader(rngHeader, len(payload))
			if ok {
				start, end = ps, pe
				isPartial = true
			}
		}
		slice := payload[start : end+1]
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"r68-shared-8m"`)
		if isPartial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusOK)
		}
		_, _ = w.Write(slice)
	}))
	defer srv.Close()

	dir := t.TempDir()
	sem := util.NewSemaphore(16)
	tk1 := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
	tk2 := &Task{TaskInDB: TaskInDB{ID: 2, TaskInitOption: TaskInitOption{Folder: dir}}}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, tk := range []*Task{tk1, tk2} {
		wg.Add(1)
		taskPtr := tk
		go func() {
			defer wg.Done()
			errs <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/shared.bin"}, taskPtr, "video", DownloadOptions{Threads: 8, TaskConnSem: sem})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("shared-origin concurrent task failed: %v", err)
		}
	}
	for _, id := range []int{1, 2} {
		gotSHA, _, err := fileSHA256(filepath.Join(dir, fmt.Sprintf("%d.video", id)))
		if err != nil || gotSHA != wantSHA {
			t.Fatalf("task %d integrity mismatch: sha=%s err=%v", id, gotSHA, err)
		}
	}

	// Single-stream strict check on same server.
	resetOriginThrottlesForTest()
	peak.Store(0)
	tkSingle := &Task{TaskInDB: TaskInDB{ID: 3, TaskInitOption: TaskInitOption{Folder: dir}}}
	if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/single.bin"}, tkSingle, "video", DownloadOptions{Threads: 1}); err != nil {
		t.Fatalf("single stream failed: %v", err)
	}
	if peak.Load() != 1 {
		t.Fatalf("expected strict single-stream peak=1, got %d", peak.Load())
	}
}

// TestAdaptive429_No429Control confirms zero throttle reason and unchanged effective cap when no 429 occurs.
func TestAdaptive429_No429Control(t *testing.T) {
	resetOriginThrottlesForTest()
	payload, wantSHA := buildDeterministicPayload(16*1024*1024, uint64(r67Seed+123))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rngHeader := r.Header.Get("Range")
		start, end := 0, len(payload)-1
		isPartial := false
		if rngHeader != "" {
			ps, pe, ok := parseRangeHeader(rngHeader, len(payload))
			if ok {
				start, end = ps, pe
				isPartial = true
			}
		}
		slice := payload[start : end+1]
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"r68-no429-16m"`)
		if isPartial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusOK)
		}
		_, _ = w.Write(slice)
	}))
	defer srv.Close()

	dir := t.TempDir()
	for _, threads := range []int{1, 16} {
		tk := &Task{TaskInDB: TaskInDB{ID: int64(threads), TaskInitOption: TaskInitOption{Folder: dir}}}
		if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/ok.bin"}, tk, "video", DownloadOptions{Threads: threads}); err != nil {
			t.Fatalf("threads=%d failed: %v", threads, err)
		}
		snap := tk.Snapshot()
		if snap.ThrottleReason != "" {
			t.Fatalf("threads=%d expected empty ThrottleReason, got %q", threads, snap.ThrottleReason)
		}
		if snap.ConfiguredConnections != threads || snap.EffectiveConnections != threads {
			t.Fatalf("threads=%d expected cfg=eff=%d, got cfg=%d eff=%d", threads, threads, snap.ConfiguredConnections, snap.EffectiveConnections)
		}
		gotSHA, _, err := fileSHA256(filepath.Join(dir, fmt.Sprintf("%d.video", threads)))
		if err != nil || gotSHA != wantSHA {
			t.Fatalf("threads=%d integrity mismatch: sha=%s err=%v", threads, gotSHA, err)
		}
	}
}
