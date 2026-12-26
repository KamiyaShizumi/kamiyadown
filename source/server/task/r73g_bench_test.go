// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestR73GSyntheticRangeBenchmark_1_4_8_16(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R73G_BENCH") != "1" {
		t.Skip("set KAMIYADOWN_R73G_BENCH=1 to run 1/4/8/16 synthetic range benchmark")
	}
	const payloadSize = 16 * 1024 * 1024 // 16 MiB deterministic synthetic payload
	payload := make([]byte, payloadSize)
	for i := range payload {
		payload[i] = byte((i*31 + 17) & 0xff)
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	var inFlight, peak atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inFlight.Add(1)
		defer inFlight.Add(-1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"r73g-bench-16m"`)
		rng := strings.TrimSpace(r.Header.Get("Range"))
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		start, _ := strconv.Atoi(parts[0])
		end := len(payload) - 1
		if len(parts) == 2 && parts[1] != "" {
			end, _ = strconv.Atoi(parts[1])
		}
		if start < 0 || end >= len(payload) || start > end {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		chunk := payload[start : end+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(chunk)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(chunk)
	}))
	defer srv.Close()

	tiers := []int{1, 4, 8, 16}
	const iters = 3
	t.Logf("Synthetic 16 MiB strong-ETag loopback benchmark (wantSHA=%s):", wantSHA)
	t.Logf("%-8s %-10s %-10s %-12s %-8s %-12s", "Threads", "MedianMs", "MeanMs", "MiB/s(med)", "PeakIn", "SHA256")
	for _, threads := range tiers {
		durs := make([]time.Duration, 0, iters)
		peak.Store(0)
		var lastSHA string
		for iter := 0; iter < iters; iter++ {
			resetOriginThrottlesForTest()
			tk := newTestTask(t)
			tk.ctx, tk.cancel = context.WithCancel(context.Background())
			target := filepath.Join(tk.Folder, fmt.Sprintf("bench-%d-%d.bin", threads, iter))
			t0 := time.Now()
			err := DownloadMediaWithOptions(&bilibili.BiliClient{}, []string{srv.URL + "/p.bin"}, tk, "video", DownloadOptions{
				Threads:     threads,
				TargetPath:  target,
				NoOverwrite: true,
			})
			elapsed := time.Since(t0)
			tk.cancel()
			if err != nil {
				t.Fatalf("threads=%d iter=%d failed: %v", threads, iter, err)
			}
			got, rerr := os.ReadFile(target)
			if rerr != nil || len(got) != payloadSize {
				t.Fatalf("threads=%d iter=%d size mismatch: err=%v len=%d", threads, iter, rerr, len(got))
			}
			gs := sha256.Sum256(got)
			lastSHA = hex.EncodeToString(gs[:])
			if lastSHA != wantSHA {
				t.Fatalf("threads=%d iter=%d SHA mismatch: got=%s want=%s", threads, iter, lastSHA, wantSHA)
			}
			durs = append(durs, elapsed)
		}
		sort.Slice(durs, func(i, j int) bool { return durs[i] < durs[j] })
		med := durs[len(durs)/2]
		var total time.Duration
		for _, d := range durs {
			total += d
		}
		mean := total / time.Duration(len(durs))
		mibPerSec := float64(payloadSize) / (1024.0 * 1024.0) / med.Seconds()
		t.Logf("%-8d %-10.2f %-10.2f %-12.2f %-8d %-12s", threads, float64(med.Microseconds())/1000.0, float64(mean.Microseconds())/1000.0, mibPerSec, peak.Load(), lastSHA[:12])
	}
}
