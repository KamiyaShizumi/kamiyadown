package task

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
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

func serveThrottledRange(t *testing.T, payload []byte, etag string, ttfb time.Duration, bpsPerConn int64, onReq func(r *http.Request)) (*httptest.Server, *atomic.Int64, *atomic.Int64, *atomic.Int64) {
	t.Helper()
	var reqCount atomic.Int64
	var bytesServed atomic.Int64
	var inFlight atomic.Int64
	var peakInFlight atomic.Int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peakInFlight.Load()
			if cur <= prev || peakInFlight.CompareAndSwap(prev, cur) {
				break
			}
		}
		if onReq != nil {
			onReq(r)
		}
		if ttfb > 0 {
			timer := time.NewTimer(ttfb)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		rng := r.Header.Get("Range")
		start, end := 0, len(payload)-1
		isPartial := false
		if rng != "" {
			s, e, ok := parseRangeHeader(rng, len(payload))
			if !ok {
				http.Error(w, "invalid range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			start, end = s, e
			isPartial = true
		}
		slice := payload[start : end+1]
		w.Header().Set("Accept-Ranges", "bytes")
		if etag != "" {
			w.Header().Set("ETag", etag)
		}
		if isPartial {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusOK)
		}
		const chunk = 64 * 1024
		for off := 0; off < len(slice); off += chunk {
			if r.Context().Err() != nil {
				return
			}
			stop := off + chunk
			if stop > len(slice) {
				stop = len(slice)
			}
			n, err := w.Write(slice[off:stop])
			bytesServed.Add(int64(n))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			if err != nil {
				return
			}
			if bpsPerConn > 0 {
				wait := time.Duration(float64(n) / float64(bpsPerConn) * float64(time.Second))
				timer := time.NewTimer(wait)
				select {
				case <-r.Context().Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &reqCount, &bytesServed, &peakInFlight
}

func TestConcurrentRangeBenchmarkComparison(t *testing.T) {
	const fileSize = 8 * 1024 * 1024 // 8 MiB synthetic sample
	payload := deterministicPayload(fileSize)
	wantHash := sha256Hex(payload)
	const perConnBPS int64 = 2 * 1024 * 1024 // 2 MiB/s per connection
	const ttfb = 25 * time.Millisecond

	type benchResult struct {
		threads  int
		elapsed  time.Duration
		mibps    float64
		requests int64
		peak     int64
		bytes    int64
	}
	var results []benchResult
	for _, threads := range []int{1, 2, 4} {
		srv, reqs, served, peak := serveThrottledRange(t, payload, `"bench-v1"`, ttfb, perConnBPS, nil)
		tk := newTestTask(t)
		start := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{
			Threads: threads,
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("threads=%d failed: %v", threads, err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil {
			t.Fatal(err)
		}
		if sha256Hex(got) != wantHash {
			t.Fatalf("threads=%d SHA-256 mismatch", threads)
		}
		if served.Load() != int64(fileSize) {
			t.Fatalf("threads=%d served=%d want=%d (duplicate bytes detected)", threads, served.Load(), fileSize)
		}
		mibps := (float64(fileSize) / (1024 * 1024)) / elapsed.Seconds()
		res := benchResult{
			threads:  threads,
			elapsed:  elapsed,
			mibps:    mibps,
			requests: reqs.Load(),
			peak:     peak.Load(),
			bytes:    served.Load(),
		}
		results = append(results, res)
		t.Logf("BENCH threads=%d elapsed=%dms throughput=%.2f MiB/s requests=%d peak_conc=%d bytes=%d sha256_ok=true",
			res.threads, res.elapsed.Milliseconds(), res.mibps, res.requests, res.peak, res.bytes)
	}
	// Verify threads=4 achieves meaningfully higher peak concurrency and faster completion than threads=1 under per-conn throttle.
	if results[2].peak < 2 {
		t.Fatalf("expected threads=4 peak concurrency >= 2, got %d", results[2].peak)
	}
	if results[2].elapsed >= results[0].elapsed {
		t.Fatalf("expected threads=4 (%v) faster than threads=1 (%v) under per-conn throttle", results[2].elapsed, results[0].elapsed)
	}
}

func TestConcurrentRangeFallbacksAndSafetyBoundaries(t *testing.T) {
	t.Run("200_ignores_range_reuses_single_stream", func(t *testing.T) {
		payload := deterministicPayload(1024 * 1024)
		var reqs atomic.Int64
		var served atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqs.Add(1)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			n, _ := w.Write(payload)
			served.Add(int64(n))
		}))
		defer srv.Close()

		tk := newTestTask(t)
		if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4}); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != sha256Hex(payload) {
			t.Fatalf("content mismatch: err=%v", err)
		}
		if reqs.Load() != 1 || served.Load() != int64(len(payload)) {
			t.Fatalf("expected 1 reused 200 request (%d bytes), got reqs=%d served=%d", len(payload), reqs.Load(), served.Load())
		}
	})

	t.Run("missing_and_weak_etag_atomic_full_get_fallback", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			etag string
		}{
			{name: "missing_etag", etag: ""},
			{name: "weak_etag", etag: `W/"weak-v1"`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				payload := deterministicPayload(3 * 1024 * 1024)
				srv, reqs, _, peak := serveThrottledRange(t, payload, tc.etag, 0, 0, nil)
				tk := newTestTask(t)
				if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4}); err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
				if err != nil || sha256Hex(got) != sha256Hex(payload) {
					t.Fatalf("content mismatch: err=%v", err)
				}
				// Discards bounded probe and issues one fresh full GET (never splices unvalidated 206 + range).
				if peak.Load() != 1 || reqs.Load() != 2 {
					t.Fatalf("expected atomic full-GET fallback (peak=1, reqs=2), got peak=%d reqs=%d", peak.Load(), reqs.Load())
				}
			})
		}
	})

	t.Run("short_file_and_unknown_length_stay_single", func(t *testing.T) {
		small := deterministicPayload(300 * 1024)
		srv, reqs, _, peak := serveThrottledRange(t, small, `"small-v1"`, 0, 0, nil)
		tk := newTestTask(t)
		if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4}); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != sha256Hex(small) {
			t.Fatalf("small file mismatch: err=%v", err)
		}
		if peak.Load() != 1 || reqs.Load() != 2 {
			t.Fatalf("expected atomic small file fallback (peak=1 reqs=2), got peak=%d reqs=%d", peak.Load(), reqs.Load())
		}

		chunkedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(small)
		}))
		defer chunkedSrv.Close()
		tk2 := newTestTask(t)
		if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{chunkedSrv.URL}, tk2, "video", DownloadOptions{Threads: 4}); err != nil {
			t.Fatal(err)
		}
		got2, err := os.ReadFile(filepath.Join(tk2.Folder, "1.video"))
		if err != nil || sha256Hex(got2) != sha256Hex(small) {
			t.Fatalf("chunked file mismatch: err=%v", err)
		}
	})

	t.Run("object_version_change_and_bad_range_abort_no_partial", func(t *testing.T) {
		payload := deterministicPayload(5 * 1024 * 1024)
		for _, mode := range []string{"changed_etag", "downgraded_weak", "bad_total", "http_200_mid"} {
			t.Run(mode, func(t *testing.T) {
				var count atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					n := count.Add(1)
					s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
					if !ok {
						http.Error(w, "bad", http.StatusBadRequest)
						return
					}
					if n == 1 {
						w.Header().Set("Accept-Ranges", "bytes")
						w.Header().Set("ETag", `"v1"`)
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
						w.Header().Set("Content-Length", strconv.Itoa(e-s+1))
						w.WriteHeader(http.StatusPartialContent)
						_, _ = w.Write(payload[s : e+1])
						return
					}
					switch mode {
					case "changed_etag":
						w.Header().Set("ETag", `"v2"`)
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
						w.WriteHeader(http.StatusPartialContent)
						_, _ = w.Write(payload[s : e+1])
					case "downgraded_weak":
						w.Header().Set("ETag", `W/"v1"`)
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
						w.WriteHeader(http.StatusPartialContent)
						_, _ = w.Write(payload[s : e+1])
					case "bad_total":
						w.Header().Set("ETag", `"v1"`)
						w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)+999))
						w.WriteHeader(http.StatusPartialContent)
						_, _ = w.Write(payload[s : e+1])
					case "http_200_mid":
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write(payload)
					}
				}))
				defer srv.Close()

				tk := newTestTask(t)
				err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
				if err == nil {
					t.Fatalf("mode=%s expected error on unsafe upstream response", mode)
				}
				if _, serr := os.Stat(filepath.Join(tk.Folder, "1.video")); !os.IsNotExist(serr) {
					t.Fatalf("mode=%s must not publish partial file", mode)
				}
				parts, _ := filepath.Glob(filepath.Join(tk.Folder, "*.part-*"))
				if len(parts) != 0 {
					t.Fatalf("mode=%s left temp part files: %v", mode, parts)
				}
			})
		}
	})

	t.Run("http_429_retry_after_shared_backoff_and_exhaust", func(t *testing.T) {
		payload := deterministicPayload(5 * 1024 * 1024)
		var rateLimitedOnce atomic.Bool
		var first429At atomic.Int64
		var nextAfter429Delay atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad", http.StatusBadRequest)
				return
			}
			if s > 0 && rateLimitedOnce.CompareAndSwap(false, true) {
				first429At.Store(time.Now().UnixNano())
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if s > 0 && first429At.Load() > 0 && nextAfter429Delay.Load() == 0 {
				nextAfter429Delay.Store(time.Since(time.Unix(0, first429At.Load())).Milliseconds())
			}
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"rl-v1"`)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(e-s+1))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(payload[s : e+1])
		}))
		defer srv.Close()

		tk := newTestTask(t)
		start := time.Now()
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
		if err != nil {
			t.Fatalf("expected recovery after 429 Retry-After: %v", err)
		}
		if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
			t.Fatalf("expected shared Retry-After backoff >= 900ms, got %v", elapsed)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != sha256Hex(payload) {
			t.Fatalf("429 recovery hash mismatch: err=%v", err)
		}
	})

	t.Run("short_read_and_503_retry_only_missing_tail", func(t *testing.T) {
		payload := deterministicPayload(3 * 1024 * 1024)
		var truncatedOnce atomic.Bool
		var s503Once atomic.Bool
		var mu sync.Mutex
		var bytesServed int64

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				http.Error(w, "bad", http.StatusBadRequest)
				return
			}
			if s > 0 && s503Once.CompareAndSwap(false, true) {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"sr-v1"`)
			slice := payload[s : e+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			if s > 0 && len(slice) > 512*1024 && truncatedOnce.CompareAndSwap(false, true) {
				half := len(slice) / 2
				n, _ := w.Write(slice[:half])
				mu.Lock()
				bytesServed += int64(n)
				mu.Unlock()
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				return
			}
			n, _ := w.Write(slice)
			mu.Lock()
			bytesServed += int64(n)
			mu.Unlock()
		}))
		defer srv.Close()

		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
		if err != nil {
			t.Fatalf("expected tail retry success, got %v", err)
		}
		got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		if err != nil || sha256Hex(got) != sha256Hex(payload) {
			t.Fatalf("tail retry hash mismatch: err=%v", err)
		}
		mu.Lock()
		served := bytesServed
		mu.Unlock()
		if served != int64(len(payload)) {
			t.Fatalf("expected zero duplicate bytes (%d), got %d", len(payload), served)
		}
	})

	t.Run("shared_rate_limit_disk_budget_and_no_overwrite", func(t *testing.T) {
		payload := deterministicPayload(2 * 1024 * 1024)
		srv, _, _, _ := serveThrottledRange(t, payload, `"lim-v1"`, 0, 0, nil)

		// 1. MaxFileBytes budget enforced before publishing
		tkBudget := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tkBudget, "video", DownloadOptions{
			Threads:      4,
			MaxFileBytes: 1024 * 1024,
		})
		if err == nil {
			t.Fatal("expected MaxFileBytes rejection")
		}
		if _, serr := os.Stat(filepath.Join(tkBudget.Folder, "1.video")); !os.IsNotExist(serr) {
			t.Fatal("MaxFileBytes failure must not leave output file")
		}

		// 2. NoOverwrite preserves existing complete file
		tkNoOv := newTestTask(t)
		dest := filepath.Join(tkNoOv.Folder, "1.video")
		sentinel := []byte("existing-complete-file")
		if err := os.WriteFile(dest, sentinel, 0644); err != nil {
			t.Fatal(err)
		}
		if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tkNoOv, "video", DownloadOptions{
			Threads:     4,
			NoOverwrite: true,
		}); err == nil {
			t.Fatal("expected NoOverwrite error")
		}
		gotSentinel, _ := os.ReadFile(dest)
		if !bytes.Equal(gotSentinel, sentinel) {
			t.Fatal("NoOverwrite modified existing file")
		}

		// 3. Shared aggregate rate limit enforced across concurrent workers
		tkRate := newTestTask(t)
		start := time.Now()
		err = DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tkRate, "video", DownloadOptions{
			Threads:           4,
			MaxBytesPerSecond: 2 * 1024 * 1024, // 2 MiB/s aggregate cap; 2 MiB minus 256 KiB initial burst => ~875ms
		})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("rate-limited download failed: %v", err)
		}
		if elapsed < 650*time.Millisecond {
			t.Fatalf("shared aggregate rate limit not enforced: elapsed=%v", elapsed)
		}
	})
}

func TestStagedSingleTrackRealPathWithConcurrentRange(t *testing.T) {
	videoBytes, err := os.ReadFile(filepath.Join("testdata", "video.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	srv, reqs, served, _ := serveThrottledRange(t, videoBytes, `"staged-v1"`, 0, 0, nil)
	outDir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(outDir, "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE task(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bvid TEXT, cid INTEGER, format INTEGER, title TEXT, owner TEXT, cover TEXT, status TEXT, folder TEXT,
		duration INTEGER, download_type TEXT, output_ext TEXT DEFAULT '', stream_info TEXT DEFAULT '',
		error_message TEXT DEFAULT '', include_danmaku INTEGER DEFAULT 0, danmaku_status TEXT DEFAULT '',
		danmaku_count INTEGER DEFAULT 0, video_width INTEGER DEFAULT 0, video_height INTEGER DEFAULT 0,
		epid INTEGER DEFAULT 0, video_codec TEXT DEFAULT '', audio_codec TEXT DEFAULT '', retry_of INTEGER DEFAULT 0,
		delivery_mode TEXT DEFAULT '', stage_status TEXT DEFAULT '', stage_expires_at TEXT DEFAULT '', stage_bytes INTEGER DEFAULT 0,
		owner_session TEXT DEFAULT '', stage_space_status TEXT DEFAULT '', stage_size_basis TEXT DEFAULT '',
		stage_required_bytes INTEGER DEFAULT 0, queue_priority INTEGER DEFAULT 0,
		create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatal(err)
	}
	origThreads := GetDownloadThreads()
	SetDownloadThreads(4)
	defer SetDownloadThreads(origThreads)

	tk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 9101, Format: 80, Title: "staged-range-test", Owner: "fixture",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: outDir, Duration: 1,
		DownloadType: "video", OutputExt: ".mp4", DeliveryMode: "staged", Video: srv.URL,
	}}}
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := tk.execute(db, &bilibili.BiliClient{}); err != nil {
		t.Fatalf("staged Task.execute failed: %v", err)
	}
	got, err := GetTask(db, int(tk.ID))
	if err != nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if got.Status != "done" || got.StageStatus != "ready" {
		t.Fatalf("expected done+ready, got status=%s stage=%s", got.Status, got.StageStatus)
	}
	if info, serr := os.Stat(tk.FilePath()); serr != nil || info.Size() == 0 {
		t.Fatalf("expected valid staged output file, err=%v", serr)
	}
	if reqs.Load() < 1 || served.Load() != int64(len(videoBytes)) {
		t.Fatalf("unexpected upstream metrics: reqs=%d served=%d want=%d", reqs.Load(), served.Load(), len(videoBytes))
	}
	_ = io.Discard
	_ = context.Background
}

func TestNoStrongETagSameLengthAtoBNoCorruption(t *testing.T) {
	const sz = 1024 * 1024
	payloadA := bytes.Repeat([]byte("A"), sz)
	payloadB := bytes.Repeat([]byte("B"), sz)
	wantB := sha256Hex(payloadB)

	for _, etag := range []string{"", `W/"weak-same-len"`} {
		name := "missing_etag"
		if etag != "" {
			name = "weak_etag"
		}
		t.Run(name, func(t *testing.T) {
			var reqs atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := reqs.Add(1)
				if etag != "" {
					w.Header().Set("ETag", etag)
				}
				if n == 1 && r.Header.Get("Range") != "" {
					s, e, ok := parseRangeHeader(r.Header.Get("Range"), sz)
					if !ok {
						http.Error(w, "bad", http.StatusBadRequest)
						return
					}
					w.Header().Set("Accept-Ranges", "bytes")
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, sz))
					w.Header().Set("Content-Length", strconv.Itoa(e-s+1))
					w.WriteHeader(http.StatusPartialContent)
					_, _ = w.Write(payloadA[s : e+1])
					return
				}
				// Object flipped to same-length B after probe -> full GET returns pure B
				w.Header().Set("Content-Length", strconv.Itoa(sz))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payloadB)
			}))
			defer srv.Close()

			tk := newTestTask(t)
			if err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4}); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
			if err != nil {
				t.Fatal(err)
			}
			if sha256Hex(got) != wantB {
				t.Fatalf("expected pure payload B without A+B corruption (first=%q last=%q)", got[0], got[len(got)-1])
			}
		})
	}
}

func TestLongRetryAfterAbortsInsteadOfTruncating(t *testing.T) {
	var reqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqs.Add(1)
		w.Header().Set("Retry-After", "120")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	tk := newTestTask(t)
	start := time.Now()
	err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected pause error on Retry-After > maxWaitableRetryAfter")
	}
	if !strings.Contains(err.Error(), "120") {
		t.Fatalf("expected error to report 120s wait, got: %v", err)
	}
	if elapsed > 500*time.Millisecond || reqs.Load() != 1 {
		t.Fatalf("must abort immediately without truncating/retrying early: elapsed=%v reqs=%d", elapsed, reqs.Load())
	}
}

func TestNormalTierDualTrackPeakConcurrencyOne(t *testing.T) {
	videoBytes, err := os.ReadFile(filepath.Join("testdata", "video.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	var inFlight atomic.Int64
	var peak atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			prev := peak.Load()
			if cur <= prev || peak.CompareAndSwap(prev, cur) {
				break
			}
		}
		time.Sleep(35 * time.Millisecond)
		w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(videoBytes)
	}))
	defer srv.Close()

	outDir := t.TempDir()
	db, err := sql.Open("sqlite", filepath.Join(outDir, "normal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE task(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bvid TEXT, cid INTEGER, format INTEGER, title TEXT, owner TEXT, cover TEXT, status TEXT, folder TEXT,
		duration INTEGER, download_type TEXT, output_ext TEXT DEFAULT '', stream_info TEXT DEFAULT '',
		error_message TEXT DEFAULT '', include_danmaku INTEGER DEFAULT 0, danmaku_status TEXT DEFAULT '',
		danmaku_count INTEGER DEFAULT 0, video_width INTEGER DEFAULT 0, video_height INTEGER DEFAULT 0,
		epid INTEGER DEFAULT 0, video_codec TEXT DEFAULT '', audio_codec TEXT DEFAULT '', retry_of INTEGER DEFAULT 0,
		delivery_mode TEXT DEFAULT '', stage_status TEXT DEFAULT '', stage_expires_at TEXT DEFAULT '', stage_bytes INTEGER DEFAULT 0,
		owner_session TEXT DEFAULT '', stage_space_status TEXT DEFAULT '', stage_size_basis TEXT DEFAULT '',
		stage_required_bytes INTEGER DEFAULT 0, queue_priority INTEGER DEFAULT 0,
		create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatal(err)
	}
	orig := GetDownloadThreads()
	SetDownloadThreads(1)
	defer SetDownloadThreads(orig)

	tk := &Task{TaskInDB: TaskInDB{TaskInitOption: TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 9201, Format: 80, Title: "normal-seq", Owner: "fixture",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: outDir, Duration: 1,
		DownloadType: "merge", OutputExt: ".mp4", Video: srv.URL + "/v", Audio: srv.URL + "/a",
	}}}
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := tk.execute(db, &bilibili.BiliClient{}); err != nil {
		t.Fatalf("normal tier merge execute failed: %v", err)
	}
	if peak.Load() != 1 {
		t.Fatalf("normal tier dual-track MUST have peak concurrency 1, got %d", peak.Load())
	}
}

func TestConcurrentRangePinsToProbedMirrorAvoidingCrossMirrorETagMismatch(t *testing.T) {
	payload := deterministicPayload(4 * 1024 * 1024)
	wantHash := sha256Hex(payload)
	var m0Hits, m1Hits atomic.Int64

	serveMirror := func(etag string, counter *atomic.Int64) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			counter.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)
			ifRange := r.Header.Get("If-Range")
			if ifRange != "" && ifRange != etag {
				// RFC 9110: mismatched If-Range returns full 200 OK.
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
				return
			}
			rng := r.Header.Get("Range")
			if rng == "" {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
				return
			}
			s, e, ok := parseRangeHeader(rng, len(payload))
			if !ok {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			slice := payload[s : e+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
	}

	m0 := serveMirror(`"mirror-0-etag"`, &m0Hits)
	defer m0.Close()
	m1 := serveMirror(`"mirror-1-etag"`, &m1Hits)
	defer m1.Close()

	tk := newTestTask(t)
	err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{m0.URL, m1.URL}, tk, "video", 4)
	if err != nil {
		t.Fatalf("expected pinned concurrent Range download to succeed across distinct mirror ETags: %v (m0=%d m1=%d)", err, m0Hits.Load(), m1Hits.Load())
	}
	if m1Hits.Load() != 0 {
		t.Fatalf("expected zero requests to mirror 1 after mirror 0 probe succeeded, got %d", m1Hits.Load())
	}
	got, err := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(payload) || sha256Hex(got) != wantHash {
		t.Fatalf("payload integrity mismatch: len=%d want=%d", len(got), len(payload))
	}
}
