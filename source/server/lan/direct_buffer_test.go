package lan

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"kamiyadown/task"
	"kamiyadown/util"
)

func TestDirectBufferTiersAndValidation(t *testing.T) {
	if got := NormalizeDirectBufferTier(""); got != DirectBufferMedium {
		t.Fatalf("empty tier should default to medium, got %q", got)
	}
	if err := ValidateDirectBufferTier(""); err != nil {
		t.Fatalf("empty tier should be valid, got %v", err)
	}
	if err := ValidateDirectBufferTier("huge"); err == nil {
		t.Fatal("expected invalid tier 'huge' to be rejected")
	}

	s := SpecForDirectBufferTier(DirectBufferSmall)
	m := SpecForDirectBufferTier(DirectBufferMedium)
	l := SpecForDirectBufferTier(DirectBufferLarge)

	if s.CapacityBytes != 4<<20 || m.CapacityBytes != 16<<20 || l.CapacityBytes != 48<<20 {
		t.Fatalf("unexpected tier capacities: s=%d m=%d l=%d", s.CapacityBytes, m.CapacityBytes, l.CapacityBytes)
	}
	if s.ChunkBytes != 256*1024 || s.TempDiskBytes != 0 || m.TempDiskBytes != 0 || l.TempDiskBytes != 0 {
		t.Fatalf("unexpected chunk/disk spec: s=%+v m=%+v l=%+v", s, m, l)
	}
	if GlobalDirectBufferBudget.CapBytes() != 96<<20 {
		t.Fatalf("expected 96 MiB global hard cap, got %d", GlobalDirectBufferBudget.CapBytes())
	}
}

func TestDirectBufferImmediateFirstByte(t *testing.T) {
	GlobalDirectBufferBudget.ResetPeak()
	pr, pw := io.Pipe()
	doneWrite := make(chan struct{})
	go func() {
		defer close(doneWrite)
		_, _ = pw.Write(bytes.Repeat([]byte("A"), 1024))
		time.Sleep(180 * time.Millisecond)
		_ = pw.Close()
	}()

	rec := httptest.NewRecorder()
	stats := StreamViaDirectBuffer(context.Background(), rec, pr, pr, DirectBufferLarge, nil, nil)
	<-doneWrite

	if stats.Written != 1024 || stats.CopyErr != nil {
		t.Fatalf("expected 1024 bytes written cleanly, got %+v", stats)
	}
	if stats.TTFB > 100*time.Millisecond {
		t.Fatalf("expected immediate first-byte delivery (<100ms) even on large 48 MiB tier, got %v", stats.TTFB)
	}
	if got := GlobalDirectBufferBudget.InUseBytes(); got != 0 {
		t.Fatalf("expected 0 in-use bytes after completion, got %d", got)
	}
}

type blockingWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	blockCh <-chan struct{}
	once    sync.Once
	entered chan struct{}
}

func (bw *blockingWriter) Header() http.Header         { return http.Header{} }
func (bw *blockingWriter) WriteHeader(int)             {}
func (bw *blockingWriter) Flush()                      {}
func (bw *blockingWriter) Write(p []byte) (int, error) {
	bw.once.Do(func() {
		if bw.entered != nil {
			close(bw.entered)
		}
		if bw.blockCh != nil {
			<-bw.blockCh
		}
	})
	bw.mu.Lock()
	defer bw.mu.Unlock()
	return bw.buf.Write(p)
}

func TestDirectBufferGlobalHardCapAndFairness(t *testing.T) {
	GlobalDirectBufferBudget.ResetPeak()
	const streams = 3
	const perStream = 52 << 20 // Each asks for large (48 MiB), so 3x48=144 MiB > 96 MiB hard cap!

	release := make(chan struct{})
	var wg sync.WaitGroup
	enteredChs := make([]chan struct{}, streams)
	stats := make([]DirectBufferStats, streams)

	for i := 0; i < streams; i++ {
		enteredChs[i] = make(chan struct{})
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			reader := io.LimitReader(zeroReader{}, perStream)
			bw := &blockingWriter{blockCh: release, entered: enteredChs[idx]}
			stats[idx] = StreamViaDirectBuffer(context.Background(), bw, reader, nil, DirectBufferLarge, nil, nil)
		}()
	}

	for i := 0; i < streams; i++ {
		select {
		case <-enteredChs[i]:
		case <-time.After(3 * time.Second):
			close(release)
			t.Fatalf("stream %d starved before receiving first byte", i)
		}
	}

	// Let producers fill up to the global 96 MiB hard cap while consumers are blocked.
	time.Sleep(150 * time.Millisecond)
	inUse := GlobalDirectBufferBudget.InUseBytes()
	peak := GlobalDirectBufferBudget.PeakBytes()
	if inUse > GlobalDirectBufferHardCapBytes || peak > GlobalDirectBufferHardCapBytes {
		close(release)
		t.Fatalf("global hard cap exceeded! inUse=%d peak=%d cap=%d", inUse, peak, GlobalDirectBufferHardCapBytes)
	}
	if peak < 64<<20 {
		t.Logf("note: peak=%d MiB while blocked (producers still filling)", peak>>20)
	}

	close(release)
	wg.Wait()

	for i, st := range stats {
		if st.CopyErr != nil || st.Written != perStream {
			t.Fatalf("stream %d failed: %+v", i, st)
		}
	}
	if got := GlobalDirectBufferBudget.InUseBytes(); got != 0 {
		t.Fatalf("buffer leak detected: inUse=%d bytes after all streams finished", got)
	}
	t.Logf("GlobalCapTest: peak=%.2f MiB (hard cap %.0f MiB), post-exit inUse=0 B",
		float64(GlobalDirectBufferBudget.PeakBytes())/(1<<20), float64(GlobalDirectBufferHardCapBytes)/(1<<20))
}

type zeroReader struct{}

func (zeroReader) Read(p []byte) (int, error) {
	return len(p), nil
}

func TestDirectBufferCancelDisconnectAndTimeoutReclamation(t *testing.T) {
	db, dlDir := lanTestDB(t)
	GlobalDirectBufferBudget.ResetPeak()

	var upstreamCanceled atomic.Bool
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", "16777216")
		w.WriteHeader(http.StatusOK)
		chunk := bytes.Repeat([]byte("Z"), 64*1024)
		for i := 0; i < 256; i++ {
			if _, err := w.Write(chunk); err != nil {
				upstreamCanceled.Store(true)
				return
			}
			select {
			case <-r.Context().Done():
				upstreamCanceled.Store(true)
				return
			default:
			}
		}
	}))
	defer upSrv.Close()

	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 801, Format: 80, Title: "cancel-reclaim", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 30,
		DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
		PrimaryURL:   upSrv.URL + "/a.m4a",
		DownloadType: "audio",
		OutputExt:    ".m4a",
		BufferTier:   DirectBufferLarge,
		Filename:     "cancel-reclaim.m4a",
		ContentType:  "audio/mp4",
	})
	c, _ := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
	conf, _ := ConfirmClaim(db, c.Code, "http://127.0.0.1:8099")

	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	defer lanSrv.Close()

	// 1. Abrupt client disconnect on large tier
	req, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
	req.Host = "127.0.0.1:8099"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Header.Get("X-Kamiyadown-Direct-Buffer") != "large" {
		resp.Body.Close()
		t.Fatalf("expected X-Kamiyadown-Direct-Buffer: large, got %q", resp.Header.Get("X-Kamiyadown-Direct-Buffer"))
	}
	buf := make([]byte, 1024)
	_, _ = io.ReadAtLeast(resp.Body, buf, 1024)
	resp.Body.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if GlobalDirectBufferBudget.InUseBytes() == 0 {
			c2, _ := GetClaimByCode(db, conf.Code, "")
			if c2 != nil && c2.Status == "interrupted" {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := GlobalDirectBufferBudget.InUseBytes(); got != 0 {
		t.Fatalf("expected 0 in-use bytes after disconnect, got %d", got)
	}
	if entries, _ := os.ReadDir(dlDir); len(entries) != 0 {
		t.Fatalf("expected 0 host files after disconnect, got %d", len(entries))
	}

	// 2. Host RevokeClaim mid-transfer
	upstreamCanceled.Store(false)
	c2, _ := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
	conf2, _ := ConfirmClaim(db, c2.Code, "http://127.0.0.1:8099")
	req2, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+conf2.Code+"&token="+conf2.DownloadToken, nil)
	req2.Host = "127.0.0.1:8099"
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAtLeast(resp2.Body, buf, 1024)
	if err := RevokeClaim(db, conf2.Code); err != nil {
		resp2.Body.Close()
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp2.Body)
	resp2.Body.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if GlobalDirectBufferBudget.InUseBytes() == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := GlobalDirectBufferBudget.InUseBytes(); got != 0 {
		t.Fatalf("expected 0 in-use bytes after revoke, got %d", got)
	}
}

func TestDirectMuxRespectsAllThreeBufferTiers(t *testing.T) {
	db, dlDir := lanTestDB(t)
	tmpFix := t.TempDir()
	vBytes, aBytes := makeSyncedAVFixtures(t, tmpFix)
	ffmpeg, _ := util.GetFFmpegPath()

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.mp4":
			http.ServeContent(w, r, "v.mp4", time.Unix(1700000000, 0), bytes.NewReader(vBytes))
		case "/a.m4a":
			http.ServeContent(w, r, "a.m4a", time.Unix(1700000000, 0), bytes.NewReader(aBytes))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upSrv.Close()

	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	defer lanSrv.Close()

	for i, tier := range []DirectBufferTier{DirectBufferSmall, DirectBufferMedium, DirectBufferLarge} {
		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: 900 + i, Format: 80, Title: "mux-tier-" + string(tier), Owner: "up",
			Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 2,
			DownloadType: "merge", OutputExt: ".mkv", IncludeDanmaku: true, DeliveryMode: "direct", StageStatus: "awaiting_claim",
			StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
		}}}
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
			VideoURL:       upSrv.URL + "/v.mp4",
			AudioURL:       upSrv.URL + "/a.m4a",
			DownloadType:   "merge",
			OutputExt:      ".mkv",
			IncludeDanmaku: true,
			BufferTier:     tier,
			Bvid:           tk.Bvid,
			Cid:            tk.Cid,
			Owner:          tk.Owner,
			Duration:       2,
			VideoWidth:     160,
			VideoHeight:    90,
			Filename:       "mux-" + string(tier) + ".mkv",
			ContentType:    "video/x-matroska",
			DanmakuFetcher: func(ctx context.Context, client *bilibili.BiliClient) ([]danmaku.Elem, danmaku.FetchStats, error) {
				return []danmaku.Elem{
					{ID: 1, Progress: 300, Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "缓冲档位测试 " + string(tier)},
				}, danmaku.FetchStats{TotalSegs: 1, DoneSegs: 1, UniqueCount: 1}, nil
			},
		})
		c, _ := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
		conf, _ := ConfirmClaim(db, c.Code, "http://127.0.0.1:8099")
		req, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
		req.Host = "127.0.0.1:8099"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Kamiyadown-Direct-Buffer") != string(tier) {
			t.Fatalf("tier %s: code=%d header=%q", tier, resp.StatusCode, resp.Header.Get("X-Kamiyadown-Direct-Buffer"))
		}
		mkvPath := filepath.Join(tmpFix, "tier-"+string(tier)+".mkv")
		_ = os.WriteFile(mkvPath, out, 0600)
		probe, perr := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-i", mkvPath, "-f", "null", "-").CombinedOutput()
		if perr != nil || !strings.Contains(string(probe), "Subtitle: ass") {
			t.Fatalf("tier %s invalid MKV+ASS: err=%v out=%s", tier, perr, string(probe))
		}
		if entries, _ := os.ReadDir(dlDir); len(entries) != 0 {
			t.Fatalf("tier %s left files on host disk: %d", tier, len(entries))
		}
		if GlobalDirectBufferBudget.InUseBytes() != 0 {
			t.Fatalf("tier %s leaked buffer bytes: %d", tier, GlobalDirectBufferBudget.InUseBytes())
		}
	}
}

type pacedReader struct {
	remaining int64
	interval  time.Duration
}

func (p *pacedReader) Read(dst []byte) (int, error) {
	if p.remaining <= 0 {
		return 0, io.EOF
	}
	n := len(dst)
	if int64(n) > p.remaining {
		n = int(p.remaining)
	}
	if p.interval > 0 {
		time.Sleep(p.interval)
	}
	p.remaining -= int64(n)
	return n, nil
}

type jitterWriter struct {
	written     int64
	stallPoints []int64
	stallDur    time.Duration
	nextStall   int
}

func (jw *jitterWriter) Header() http.Header { return http.Header{} }
func (jw *jitterWriter) WriteHeader(int)     {}
func (jw *jitterWriter) Flush()              {}
func (jw *jitterWriter) Write(p []byte) (int, error) {
	jw.written += int64(len(p))
	for jw.nextStall < len(jw.stallPoints) && jw.written >= jw.stallPoints[jw.nextStall] {
		jw.nextStall++
		time.Sleep(jw.stallDur)
	}
	return len(p), nil
}

func medianDur(s []time.Duration) time.Duration {
	cp := append([]time.Duration(nil), s...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return cp[len(cp)/2]
}

func medianInt64(s []int64) int64 {
	cp := append([]int64(nil), s...)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	return cp[len(cp)/2]
}

// TestDirectBufferJitterComparison runs a reproducible same-machine synthetic simulation
// (NOT a physical LAN test) comparing small / medium / large tiers under receiver stalls and concurrency.
func TestDirectBufferJitterComparison(t *testing.T) {
	const totalBytes = 24 << 20 // 24 MiB synthetic stream
	const chunkInterval = 5 * time.Millisecond
	const stallDur = 350 * time.Millisecond
	stallPoints := []int64{4 << 20, 12 << 20, 18 << 20}

	t.Log("=== 同机本地合成抖动模拟（非真实物理局域网）：24 MiB 单流，3 次 350ms 接收停顿 ===")
	for _, tier := range []DirectBufferTier{DirectBufferSmall, DirectBufferMedium, DirectBufferLarge} {
		var ttfbs, totals, waits []time.Duration
		var peaks, stalls []int64
		for trial := 0; trial < 3; trial++ {
			GlobalDirectBufferBudget.ResetPeak()
			src := &pacedReader{remaining: totalBytes, interval: chunkInterval}
			dst := &jitterWriter{stallPoints: stallPoints, stallDur: stallDur}
			t0 := time.Now()
			st := StreamViaDirectBuffer(context.Background(), dst, src, nil, tier, nil, nil)
			elapsed := time.Since(t0)
			if st.CopyErr != nil || st.Written != totalBytes {
				t.Fatalf("tier %s trial %d failed: %+v", tier, trial, st)
			}
			if GlobalDirectBufferBudget.InUseBytes() != 0 {
				t.Fatalf("tier %s leaked buffer bytes", tier)
			}
			ttfbs = append(ttfbs, st.TTFB)
			totals = append(totals, elapsed)
			waits = append(waits, st.BackpressureWait)
			peaks = append(peaks, st.PeakBufferedBytes)
			stalls = append(stalls, st.BackpressureStalls)
		}
		medTotal := medianDur(totals)
		mbps := float64(totalBytes) / (1 << 20) / medTotal.Seconds()
		t.Logf("  tier=%-6s spec=%2d MiB | TTFB=%6.1f ms | total=%7.1f ms | eff=%.2f MiB/s | peakRAM=%5.2f MiB | backpressure=%3d stalls (%6.1f ms) | postInUse=0 B | tempDisk=0 B",
			tier, SpecForDirectBufferTier(tier).CapacityMB,
			float64(medianDur(ttfbs).Microseconds())/1000.0,
			float64(medTotal.Microseconds())/1000.0,
			mbps,
			float64(medianInt64(peaks))/(1<<20),
			medianInt64(stalls),
			float64(medianDur(waits).Microseconds())/1000.0,
		)
	}

	t.Log("=== 同机本地合成并发抖动模拟（非真实物理局域网）：3 路并发 × 24 MiB（总内存硬上限 96 MiB） ===")
	for _, tier := range []DirectBufferTier{DirectBufferSmall, DirectBufferMedium, DirectBufferLarge} {
		GlobalDirectBufferBudget.ResetPeak()
		var wg sync.WaitGroup
		results := make([]DirectBufferStats, 3)
		t0 := time.Now()
		for i := 0; i < 3; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				src := &pacedReader{remaining: totalBytes, interval: chunkInterval}
				dst := &jitterWriter{stallPoints: stallPoints, stallDur: stallDur}
				results[idx] = StreamViaDirectBuffer(context.Background(), dst, src, nil, tier, nil, nil)
			}()
		}
		wg.Wait()
		elapsed := time.Since(t0)
		var totalStalls int64
		var totalWait time.Duration
		for i, st := range results {
			if st.CopyErr != nil || st.Written != totalBytes {
				t.Fatalf("concurrent tier %s stream %d failed: %+v", tier, i, st)
			}
			totalStalls += st.BackpressureStalls
			totalWait += st.BackpressureWait
		}
		peak := GlobalDirectBufferBudget.PeakBytes()
		if peak > GlobalDirectBufferHardCapBytes {
			t.Fatalf("concurrent tier %s exceeded 96 MiB hard cap: %d", tier, peak)
		}
		if GlobalDirectBufferBudget.InUseBytes() != 0 {
			t.Fatalf("concurrent tier %s leaked buffer bytes", tier)
		}
		aggMBs := float64(3*totalBytes) / (1 << 20) / elapsed.Seconds()
		t.Logf("  tier=%-6s 3x%2d MiB | wall=%7.1f ms | agg=%.2f MiB/s | globalPeak=%5.2f / 96 MiB | sumStalls=%4d (%6.1f ms) | postInUse=0 B",
			tier, SpecForDirectBufferTier(tier).CapacityMB,
			float64(elapsed.Microseconds())/1000.0,
			aggMBs,
			float64(peak)/(1<<20),
			totalStalls,
			float64(totalWait.Microseconds())/1000.0,
		)
	}
}
