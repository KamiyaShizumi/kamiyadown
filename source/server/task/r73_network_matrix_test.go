// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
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

	"kamiyadown/bilibili"
)

type matrixRow struct {
	Label         string  `json:"label,omitempty"`
	Rep           int     `json:"rep,omitempty"`
	Scenario      string  `json:"scenario"`
	Tier          int     `json:"tier"`
	SizeBytes     int     `json:"size_bytes"`
	RTTMs         int     `json:"rtt_ms"`
	ElapsedMs     float64 `json:"elapsed_ms"`
	CPUMs         float64 `json:"cpu_ms"`
	PeakRSSMiB    float64 `json:"peak_rss_mib"`
	ThroughputMiB float64 `json:"throughput_mib_s"`
	Requests      int64   `json:"requests"`
	PeakInFlight  int64   `json:"peak_in_flight"`
	BytesServed   int64   `json:"bytes_served"`
	Amplification float64 `json:"amplification"`
	SHAOK         bool    `json:"sha_ok"`
	Err           string  `json:"err,omitempty"`
}

type faultResult struct {
	FaultClass string `json:"fault_class"`
	Passed     bool   `json:"passed"`
	Detail     string `json:"detail"`
}

func runBenchWorkload(t *testing.T, label string, rep int, scenario string, tier int) matrixRow {
	t.Helper()
	var size int
	var rttMs int
	var ratePerConnBytesPerSec int64
	var multiMirror bool

	switch scenario {
	case "W1_32MiB_lowRTT":
		size = 32 * 1024 * 1024
		rttMs = 0
	case "W2_48MiB_rtt25ms_4MiBsPerConn":
		size = 48 * 1024 * 1024
		rttMs = 25
		ratePerConnBytesPerSec = 4 * 1024 * 1024
	case "W3_48MiB_multiMirror_distinctETag":
		size = 48 * 1024 * 1024
		rttMs = 10
		multiMirror = true
	default:
		t.Fatalf("unknown scenario %q", scenario)
	}

	payload := deterministicPayload(size)
	wantHash := sha256Hex(payload)

	var reqs, served, inFlight, peak atomic.Int64
	makeHandler := func(etag string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			reqs.Add(1)
			cur := inFlight.Add(1)
			defer inFlight.Add(-1)
			for {
				p := peak.Load()
				if cur <= p || peak.CompareAndSwap(p, cur) {
					break
				}
			}
			if rttMs > 0 {
				time.Sleep(time.Duration(rttMs) * time.Millisecond)
			}
			rng := r.Header.Get("Range")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", etag)

			writeSlice := func(slice []byte) {
				if ratePerConnBytesPerSec <= 0 {
					_, _ = w.Write(slice)
					return
				}
				const block = 128 * 1024
				start := time.Now()
				sent := 0
				for sent < len(slice) {
					end := sent + block
					if end > len(slice) {
						end = len(slice)
					}
					n, err := w.Write(slice[sent:end])
					if err != nil {
						return
					}
					sent += n
					if f, ok := w.(http.Flusher); ok {
						f.Flush()
					}
					target := time.Duration(float64(sent) / float64(ratePerConnBytesPerSec) * float64(time.Second))
					if sleep := target - time.Since(start); sleep > 0 {
						time.Sleep(sleep)
					}
				}
			}

			if rng == "" {
				served.Add(int64(len(payload)))
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				writeSlice(payload)
				return
			}
			s, e, ok := parseRangeHeader(rng, len(payload))
			if !ok {
				http.Error(w, "bad range", http.StatusRequestedRangeNotSatisfiable)
				return
			}
			slice := payload[s : e+1]
			served.Add(int64(len(slice)))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			writeSlice(slice)
		}
	}

	var urls []string
	var srvs []*httptest.Server
	if multiMirror {
		s1 := httptest.NewServer(makeHandler(`"mirror-A-etag-v1"`))
		s2 := httptest.NewServer(makeHandler(`"mirror-B-etag-v2"`))
		srvs = []*httptest.Server{s1, s2}
		urls = []string{s1.URL, s2.URL}
	} else {
		s1 := httptest.NewServer(makeHandler(fmt.Sprintf(`"r73-%s"`, scenario)))
		srvs = []*httptest.Server{s1}
		urls = []string{s1.URL}
	}
	defer func() {
		for _, s := range srvs {
			s.Close()
		}
	}()

	tk := newTestTask(t)
	pmBefore := readProcMetrics()
	start := time.Now()
	err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, urls, tk, "video", tier)
	elapsed := time.Since(start)
	pmAfter := readProcMetrics()
	cpuDelta := pmAfter.CPUMs - pmBefore.CPUMs
	if cpuDelta < 0 {
		cpuDelta = 0
	}
	peakRSS := float64(0)
	if pmAfter.PeakWorkingSetBytes > 0 {
		peakRSS = float64(pmAfter.PeakWorkingSetBytes) / (1024 * 1024)
	}

	row := matrixRow{
		Label:        label,
		Rep:          rep,
		Scenario:     scenario,
		Tier:         tier,
		SizeBytes:    size,
		RTTMs:        rttMs,
		ElapsedMs:    float64(elapsed.Microseconds()) / 1000.0,
		CPUMs:        cpuDelta,
		PeakRSSMiB:   peakRSS,
		Requests:     reqs.Load(),
		PeakInFlight: peak.Load(),
		BytesServed:  served.Load(),
	}
	if elapsed > 0 {
		row.ThroughputMiB = (float64(size) / (1024 * 1024)) / elapsed.Seconds()
	}
	if size > 0 {
		row.Amplification = float64(served.Load()) / float64(size)
	}
	if err != nil {
		row.Err = err.Error()
	} else {
		got, rerr := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		row.SHAOK = rerr == nil && len(got) == size && sha256Hex(got) == wantHash
	}
	return row
}

// TestR73BenchSingle runs a single isolated workload inside a fresh process so Peak RSS and CPU
// measurements are completely uncontaminated across reps and R72/R73 comparisons.
func TestR73BenchSingle(t *testing.T) {
	sc := strings.TrimSpace(os.Getenv("KAMIYADOWN_BENCH_SCENARIO"))
	if sc == "" {
		t.Skip("set KAMIYADOWN_BENCH_SCENARIO to run isolated benchmark cell")
	}
	tier, err := strconv.Atoi(strings.TrimSpace(os.Getenv("KAMIYADOWN_BENCH_TIER")))
	if err != nil || tier <= 0 {
		t.Fatalf("invalid KAMIYADOWN_BENCH_TIER")
	}
	rep, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("KAMIYADOWN_BENCH_REP")))
	label := strings.TrimSpace(os.Getenv("KAMIYADOWN_BENCH_LABEL"))
	outFile := strings.TrimSpace(os.Getenv("KAMIYADOWN_BENCH_OUT"))

	row := runBenchWorkload(t, label, rep, sc, tier)
	b, _ := json.Marshal(row)
	if outFile != "" {
		if err := os.WriteFile(outFile, append(b, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = io.WriteString(os.Stdout, string(b)+"\n")
}

func TestR73NetworkMatrix(t *testing.T) {
	outDir := strings.TrimSpace(os.Getenv("KAMIYADOWN_R73_MATRIX_OUT"))
	if outDir == "" {
		t.Skip("set KAMIYADOWN_R73_MATRIX_OUT to run R73 fault suite")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 8 Fault Classes
	var faults []faultResult
	recordFault := func(name string, ok bool, detail string) {
		faults = append(faults, faultResult{FaultClass: name, Passed: ok, Detail: detail})
		if !ok {
			t.Errorf("fault %s FAILED: %s", name, detail)
		}
	}

	// F1: TCP reset mid-stream with strong ETag resumes cleanly
	{
		payload := deterministicPayload(256 * 1024)
		wantHash := sha256Hex(payload)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"f1-reset"`)
			if n == 1 {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload[:64*1024])
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						if tc, ok := conn.(*net.TCPConn); ok {
							_ = tc.SetLinger(0)
						}
						_ = conn.Close()
						return
					}
				}
				return
			}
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
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
		srv.Close()
		got, _ := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		recordFault("F1_tcp_reset_resume", err == nil && sha256Hex(got) == wantHash && hits.Load() >= 2,
			fmt.Sprintf("hits=%d err=%v len=%d", hits.Load(), err, len(got)))
	}

	// F2: Idle timeout triggers cleanly when origin stalls
	{
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "1048576")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("a"), 1024))
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}))
		tk := newTestTask(t)
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		tk.ctx, tk.cancel = ctx, cancel
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
		cancel()
		srv.Close()
		recordFault("F2_idle_stall_cancel", err != nil, fmt.Sprintf("err=%v", err))
	}

	// F3: Short-read / excessive sub-range hops capped cleanly
	{
		payload := deterministicPayload(256 * 1024)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"f3-subrange"`)
			rng := r.Header.Get("Range")
			s, _, ok := parseRangeHeader(rng, len(payload))
			if !ok {
				s = 0
			}
			e := s + 1024 - 1
			if e >= len(payload) {
				e = len(payload) - 1
			}
			slice := payload[s : e+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
		srv.Close()
		recordFault("F3_subrange_hop_cap", err != nil && hits.Load() <= 40, fmt.Sprintf("hits=%d err=%v", hits.Load(), err))
	}

	// F4: Transient 503 recovers on retry
	{
		payload := deterministicPayload(128 * 1024)
		wantHash := sha256Hex(payload)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 1})
		srv.Close()
		got, _ := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		recordFault("F4_transient_503_retry", err == nil && sha256Hex(got) == wantHash, fmt.Sprintf("hits=%d err=%v", hits.Load(), err))
	}

	// F5: HTTP 429 + Retry-After steps down and completes cleanly
	{
		payload := deterministicPayload(256 * 1024)
		wantHash := sha256Hex(payload)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"f5-429"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
		srv.Close()
		got, _ := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		recordFault("F5_429_retry_after", err == nil && sha256Hex(got) == wantHash && hits.Load() >= 2, fmt.Sprintf("hits=%d err=%v", hits.Load(), err))
	}

	// F6: ETag mutation mid-download fails safely
	{
		payload := deterministicPayload(3 * 1024 * 1024)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := hits.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			if n == 1 {
				w.Header().Set("ETag", `"v1"`)
			} else {
				w.Header().Set("ETag", `"v2-mutated"`)
			}
			s, e, ok := parseRangeHeader(r.Header.Get("Range"), len(payload))
			if !ok {
				w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(payload)
				return
			}
			slice := payload[s : e+1]
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, e, len(payload)))
			w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(slice)
		}))
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
		srv.Close()
		_, statErr := os.Stat(filepath.Join(tk.Folder, "1.video"))
		recordFault("F6_etag_mutation_rejected", err != nil && os.IsNotExist(statErr), fmt.Sprintf("err=%v outExists=%v", err, statErr == nil))
	}

	// F7: No-range 200 / weak ETag safely falls back to single stream
	{
		payload := deterministicPayload(512 * 1024)
		wantHash := sha256Hex(payload)
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.Header().Set("ETag", `W/"weak-etag"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		}))
		tk := newTestTask(t)
		err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 8})
		srv.Close()
		got, _ := os.ReadFile(filepath.Join(tk.Folder, "1.video"))
		recordFault("F7_weak_etag_200_single_stream", err == nil && hits.Load() == 1 && sha256Hex(got) == wantHash,
			fmt.Sprintf("hits=%d err=%v", hits.Load(), err))
	}

	// F8: User cancel releases resources cleanly
	{
		var started sync.Once
		startedCh := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", "10485760")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("z"), 4096))
			w.(http.Flusher).Flush()
			started.Do(func() { close(startedCh) })
			<-r.Context().Done()
		}))
		tk := newTestTask(t)
		ctx, cancel := context.WithCancel(context.Background())
		tk.ctx, tk.cancel = ctx, cancel
		errCh := make(chan error, 1)
		go func() {
			errCh <- DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL}, tk, "video", DownloadOptions{Threads: 4})
		}()
		<-startedCh
		cancel()
		err := <-errCh
		srv.Close()
		_, statErr := os.Stat(filepath.Join(tk.Folder, "1.video"))
		recordFault("F8_cancel_clean_abort", errors.Is(err, context.Canceled) && os.IsNotExist(statErr),
			fmt.Sprintf("err=%v outExists=%v", err, statErr == nil))
	}

	faultFile, err := os.Create(filepath.Join(outDir, "faults.csv"))
	if err != nil {
		t.Fatal(err)
	}
	cw := csv.NewWriter(faultFile)
	_ = cw.Write([]string{"fault_class", "passed", "detail"})
	for _, f := range faults {
		_ = cw.Write([]string{f.FaultClass, strconv.FormatBool(f.Passed), f.Detail})
	}
	cw.Flush()
	_ = faultFile.Close()

	rawJSON, _ := json.MarshalIndent(map[string]any{"faults": faults}, "", "  ")
	_ = os.WriteFile(filepath.Join(outDir, "faults.json"), rawJSON, 0644)
	_, _ = io.WriteString(os.Stdout, fmt.Sprintf("R73 faults written to %s (%d faults)\n", outDir, len(faults)))
}
