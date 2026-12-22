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

// TestR68Boundary_SingleStream200ShortReadResumeAndFallback200 reproduces Bug 1:
// when the initial 200 OK (or 206->200 fallback) response closes/drops unexpectedly mid-stream,
// streamSingleResponse must close and release the initial response and ALL permits (origin + task + global)
// before re-acquiring for the Range resume request, preventing self-deadlock.
func TestR68Boundary_SingleStream200ShortReadResumeAndFallback200(t *testing.T) {
	t.Run("SingleStream_200_ShortRead_Resume", func(t *testing.T) {
		resetOriginThrottlesForTest()
		payload, wantSHA := buildDeterministicPayload(2*1024*1024, uint64(r67Seed+681))
		etag := `"r68-b1-2m"`
		const dropAt = 512 * 1024

		var reqCount atomic.Int64
		var rangeReqs atomic.Int64
		var inFlight atomic.Int64
		var peak atomic.Int64
		var bytesServed atomic.Int64
		var gotResumeStart atomic.Int64
		gotResumeStart.Store(-1)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqNum := reqCount.Add(1)
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				prev := peak.Load()
				if cur <= prev || peak.CompareAndSwap(prev, cur) {
					break
				}
			}

			rng := r.Header.Get("Range")
			if reqNum == 1 && rng == "" {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				n, _ := w.Write(payload[:dropAt])
				bytesServed.Add(int64(n))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}

			rangeReqs.Add(1)
			if ifRange := strings.TrimSpace(r.Header.Get("If-Range")); ifRange != etag {
				t.Errorf("expected If-Range=%s on resume, got %q", etag, ifRange)
			}
			ps, pe, ok := parseRangeHeader(rng, len(payload))
			if !ok {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			gotResumeStart.Store(int64(ps))
			slice := payload[ps : pe+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ps, pe, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			n, _ := w.Write(slice)
			bytesServed.Add(int64(n))
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		dir := t.TempDir()
		tk := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}, ctx: ctx, cancel: cancel}

		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/single.bin"}, tk, "video", DownloadOptions{Threads: 1})
		if err != nil {
			t.Fatalf("single-stream 200+short-read resume failed: %v", err)
		}
		if peak.Load() != 1 {
			t.Fatalf("expected peakInFlight=1, got %d", peak.Load())
		}
		if rangeReqs.Load() != 1 || gotResumeStart.Load() != dropAt {
			t.Fatalf("expected 1 range resume at %d, got rangeReqs=%d start=%d", dropAt, rangeReqs.Load(), gotResumeStart.Load())
		}
		if bytesServed.Load() != int64(len(payload)) {
			t.Fatalf("expected zero duplicate bytes (%d), served=%d", len(payload), bytesServed.Load())
		}
		gotSHA, gotLen, ferr := fileSHA256(filepath.Join(dir, "1.video"))
		if ferr != nil || gotLen != int64(len(payload)) || gotSHA != wantSHA {
			t.Fatalf("integrity mismatch: len=%d sha=%s err=%v", gotLen, gotSHA, ferr)
		}
	})

	t.Run("Fallback_206_to_200_ShortRead_Resume", func(t *testing.T) {
		resetOriginThrottlesForTest()
		payload, wantSHA := buildDeterministicPayload(384*1024, uint64(r67Seed+682))
		etag := `"r68-b1-384k"`
		const dropAt = 192 * 1024

		var full200Served atomic.Int64
		var resumeBytes atomic.Int64
		var resumeStart atomic.Int64
		resumeStart.Store(-1)
		var sawFallback200 atomic.Bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rng := r.Header.Get("Range")
			if rng != "" && !sawFallback200.Load() {
				// Probe [0, 262143] on 384 KiB (< minConcurrentRangeFileBytes=512 KiB) -> forces fallback 200 GET.
				ps, pe, ok := parseRangeHeader(rng, len(payload))
				if !ok {
					http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
					return
				}
				slice := payload[ps : pe+1]
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ps, pe, len(payload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(slice)
				return
			}
			if rng == "" && sawFallback200.CompareAndSwap(false, true) {
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("ETag", etag)
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				n, _ := w.Write(payload[:dropAt])
				full200Served.Add(int64(n))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
				return
			}
			ps, pe, ok := parseRangeHeader(rng, len(payload))
			if !ok {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			resumeStart.Store(int64(ps))
			slice := payload[ps : pe+1]
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", ps, pe, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			n, _ := w.Write(slice)
			resumeBytes.Add(int64(n))
		}))
		defer srv.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		dir := t.TempDir()
		tk := &Task{TaskInDB: TaskInDB{ID: 2, TaskInitOption: TaskInitOption{Folder: dir}}, ctx: ctx, cancel: cancel}

		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/fallback.bin"}, tk, "video", DownloadOptions{
			Threads:     4,
			TaskConnSem: util.NewSemaphore(1),
		})
		if err != nil {
			t.Fatalf("fallback 206->200 short-read resume failed: %v", err)
		}
		if resumeStart.Load() != dropAt {
			t.Fatalf("expected resume at %d, got %d", dropAt, resumeStart.Load())
		}
		if got := full200Served.Load() + resumeBytes.Load(); got != int64(len(payload)) {
			t.Fatalf("expected exact 200+resume bytes %d, got %d", len(payload), got)
		}
		gotSHA, gotLen, ferr := fileSHA256(filepath.Join(dir, "2.video"))
		if ferr != nil || gotLen != int64(len(payload)) || gotSHA != wantSHA {
			t.Fatalf("integrity mismatch: len=%d sha=%s err=%v", gotLen, gotSHA, ferr)
		}
	})
}

// TestR68Boundary_LongRetryAfter120sSuppressesOriginNotOther reproduces Bug 2:
// Retry-After: 120 must record the full not-before cooldown on the origin BEFORE returning,
// so subsequent independent tasks/tracks/manual retries on the same origin send ZERO new requests
// and fail fast, while a different origin proceeds normally.
func TestR68Boundary_LongRetryAfter120sSuppressesOriginNotOther(t *testing.T) {
	resetOriginThrottlesForTest()
	var reqA atomic.Int64
	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqA.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srvA.Close()

	payloadB, wantSHAB := buildDeterministicPayload(512*1024, uint64(r67Seed+683))
	var reqB atomic.Int64
	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqB.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"r68-b2-512k"`)
		w.Header().Set("Content-Length", strconv.Itoa(len(payloadB)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payloadB)
	}))
	defer srvB.Close()

	dir := t.TempDir()
	// 1. First task hits Origin A -> gets 429 Retry-After: 120 and fails fast.
	tk1 := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
	t0 := time.Now()
	err1 := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvA.URL + "/a.bin"}, tk1, "video", DownloadOptions{Threads: 4})
	if err1 == nil || !strings.Contains(err1.Error(), "120") {
		t.Fatalf("expected fast 120s error, got: %v", err1)
	}
	if time.Since(t0) > time.Second {
		t.Fatalf("task 1 waited unexpectedly: %v", time.Since(t0))
	}

	// Verify shared not-before deadline is recorded (~120s ahead).
	_, _, until := originThrottles.Get(srvA.URL + "/a.bin").Status(4)
	if until.IsZero() || time.Until(until) < 110*time.Second {
		t.Fatalf("expected Origin A cooldownUntil ~120s ahead, got %v", until)
	}

	// 2. Independent second task AND immediate manual retry against Origin A must NOT hit Origin A.
	for _, id := range []int64{2, 3} {
		tk := &Task{TaskInDB: TaskInDB{ID: id, TaskInitOption: TaskInitOption{Folder: dir}}}
		ts := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvA.URL + "/other-path.bin"}, tk, "audio", DownloadOptions{Threads: 1})
		if err == nil {
			t.Fatalf("task %d expected suppressed cooldown error, got nil", id)
		}
		if time.Since(ts) > time.Second {
			t.Fatalf("task %d waited unexpectedly during 120s cooldown: %v", id, time.Since(ts))
		}
	}
	if got := reqA.Load(); got != 1 {
		t.Fatalf("expected Origin A to receive strictly 1 request total (suppressed after 120s 429), got %d", got)
	}

	// 3. Different origin B must succeed normally.
	tkB := &Task{TaskInDB: TaskInDB{ID: 4, TaskInitOption: TaskInitOption{Folder: dir}}}
	if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvB.URL + "/b.bin"}, tkB, "video", DownloadOptions{Threads: 1}); err != nil {
		t.Fatalf("Origin B task failed: %v", err)
	}
	if reqB.Load() != 1 {
		t.Fatalf("expected Origin B req=1, got %d", reqB.Load())
	}
	gotSHA, _, ferr := fileSHA256(filepath.Join(dir, "4.video"))
	if ferr != nil || gotSHA != wantSHAB {
		t.Fatalf("Origin B integrity mismatch: sha=%s err=%v", gotSHA, ferr)
	}
	// No partial files should remain from suppressed Origin A tasks.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "4.video" {
		t.Fatalf("unexpected files in dir: %v", entries)
	}
}

// TestR68Boundary_QueuedWaiterAnd429ReleaseOrderNoCooldownLeak reproduces Bug 3:
// (A) A waiter already queued in TaskConnSem when Origin A enters 429 cooldown must NOT dispatch
//     a new GET during cooldown and must NOT hold TaskConnSem while sleeping.
// (B) On 429, cooldown must be recorded BEFORE releasing origin permit so woken waiters cannot fire early.
func TestR68Boundary_QueuedWaiterAnd429ReleaseOrderNoCooldownLeak(t *testing.T) {
	t.Run("QueuedInTaskSem_NoGETDuringCooldown_NoSlotHeldWhileSleeping", func(t *testing.T) {
		resetOriginThrottlesForTest()
		payloadA, wantSHAA := buildDeterministicPayload(256*1024, uint64(r67Seed+684))
		payloadB, wantSHAB := buildDeterministicPayload(256*1024, uint64(r67Seed+685))

		req1Entered := make(chan struct{})
		releaseReq1 := make(chan struct{})
		var reqA atomic.Int64
		var cooldownStartMu sync.Mutex
		var cooldownStart time.Time
		var req2After429 time.Time

		srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := reqA.Add(1)
			if n == 1 {
				close(req1Entered)
				<-releaseReq1
				cooldownStartMu.Lock()
				cooldownStart = time.Now()
				cooldownStartMu.Unlock()
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			cooldownStartMu.Lock()
			if req2After429.IsZero() {
				req2After429 = time.Now()
			}
			cooldownStartMu.Unlock()
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r68-b3a"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payloadA)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payloadA)
		}))
		defer srvA.Close()

		srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r68-b3b"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payloadB)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payloadB)
		}))
		defer srvB.Close()

		dir := t.TempDir()
		sharedSem := util.NewSemaphore(1)
		tk1 := &Task{TaskInDB: TaskInDB{ID: 1, TaskInitOption: TaskInitOption{Folder: dir}}}
		tk2 := &Task{TaskInDB: TaskInDB{ID: 2, TaskInitOption: TaskInitOption{Folder: dir}}}
		tkB := &Task{TaskInDB: TaskInDB{ID: 3, TaskInitOption: TaskInitOption{Folder: dir}}}

		done1 := make(chan error, 1)
		go func() {
			done1 <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvA.URL + "/a1.bin"}, tk1, "video", DownloadOptions{
				Threads:     2,
				TaskConnSem: sharedSem,
			})
		}()

		<-req1Entered

		// Start Task 2 on Origin A; wait deterministically until it has acquired its origin permit
		// and is queued waiting on sharedSem(1).
		done2 := make(chan error, 1)
		go func() {
			done2 <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvA.URL + "/a2.bin"}, tk2, "video", DownloadOptions{
				Threads:     2,
				TaskConnSem: sharedSem,
			})
		}()

		limA := originThrottles.Get(srvA.URL + "/a1.bin")
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			limA.mu.Lock()
			act := limA.active
			limA.mu.Unlock()
			if act >= 2 {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Now trigger 429 Retry-After: 1 on Request #1.
		close(releaseReq1)

		// Verify right away (during the 1s cooldown) that Task 2 did NOT send a GET during cooldown
		// AND that Origin B sharing the same TaskConnSem(1) finishes immediately (< 500ms).
		time.Sleep(100 * time.Millisecond)
		if got := reqA.Load(); got != 1 {
			t.Fatalf("queued waiter sent GET during cooldown! expected reqA=1, got %d", got)
		}
		tB := time.Now()
		if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srvB.URL + "/b.bin"}, tkB, "video", DownloadOptions{
			Threads:     1,
			TaskConnSem: sharedSem,
		}); err != nil {
			t.Fatalf("Origin B task sharing TaskConnSem failed: %v", err)
		}
		if d := time.Since(tB); d > 500*time.Millisecond {
			t.Fatalf("Origin B was blocked by sleeping Origin A cooldown waiter: %v", d)
		}
		if shaB, _, err := fileSHA256(filepath.Join(dir, "3.video")); err != nil || shaB != wantSHAB {
			t.Fatalf("Origin B integrity mismatch: sha=%s err=%v", shaB, err)
		}

		if err := <-done1; err != nil {
			t.Fatalf("Task 1 failed: %v", err)
		}
		if err := <-done2; err != nil {
			t.Fatalf("Task 2 failed: %v", err)
		}
		cooldownStartMu.Lock()
		gap := req2After429.Sub(cooldownStart)
		cooldownStartMu.Unlock()
		if gap < 900*time.Millisecond {
			t.Fatalf("next request fired too early after 429 Retry-After:1: gap=%v", gap)
		}
		for _, id := range []int{1, 2} {
			if shaA, _, err := fileSHA256(filepath.Join(dir, fmt.Sprintf("%d.video", id))); err != nil || shaA != wantSHAA {
				t.Fatalf("Task %d integrity mismatch: sha=%s err=%v", id, shaA, err)
			}
		}
	})

	t.Run("RecordBeforeRelease_WokenWaiterRespectsCooldown", func(t *testing.T) {
		resetOriginThrottlesForTest()
		lim := originThrottles.Get("http://127.0.0.1:19999/order")

		// Hold 1 permit on cap=1 (after initial 429 or callerMax=1).
		e1, rel1, err := lim.Acquire(context.Background(), 1, nil)
		if err != nil {
			t.Fatalf("acquire 1 failed: %v", err)
		}
		// Start waiter that blocks inside lim.Acquire waiting for rel1.
		waitDone := make(chan time.Duration, 1)
		var mark time.Time
		go func() {
			_, rel2, werr := lim.Acquire(context.Background(), 1, nil)
			if werr != nil {
				waitDone <- -1
				return
			}
			elapsed := time.Since(mark)
			rel2()
			waitDone <- elapsed
		}()
		time.Sleep(40 * time.Millisecond)
		mark = time.Now()
		// Commit cooldown FIRST, then release permit.
		if _, _, _, _, rerr := lim.Record429(e1, 1, 300*time.Millisecond, true); rerr != nil {
			t.Fatalf("Record429 failed: %v", rerr)
		}
		rel1()
		elapsed := <-waitDone
		if elapsed < 250*time.Millisecond {
			t.Fatalf("woken waiter acquired permit before cooldown elapsed: %v", elapsed)
		}
	})
}
