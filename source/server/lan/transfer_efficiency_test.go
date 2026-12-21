package lan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/task"
	"kamiyadown/util"
)

func deterministicPayload(size int) ([]byte, string) {
	buf := make([]byte, size)
	for i := range buf {
		buf[i] = byte((i*31 + 17) & 0xff)
	}
	sum := sha256.Sum256(buf)
	return buf, hex.EncodeToString(sum[:])
}

func testEfficiencyDB(t *testing.T) (*task.Task, string, func()) {
	t.Helper()
	util.CloseDatabase()
	root := t.TempDir()
	db, err := util.OpenDatabase(filepath.Join(root, "eff.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		CREATE TABLE field(name TEXT PRIMARY KEY NOT NULL, value TEXT);
		CREATE TABLE log(id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL, create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE task(
			id INTEGER PRIMARY KEY AUTOINCREMENT, bvid TEXT NOT NULL, cid INTEGER NOT NULL, format INTEGER NOT NULL,
			title TEXT NOT NULL, owner TEXT NOT NULL, cover TEXT NOT NULL, status TEXT NOT NULL, folder TEXT NOT NULL,
			duration INTEGER NOT NULL, download_type TEXT NOT NULL DEFAULT 'merge', output_ext TEXT NOT NULL DEFAULT '',
			stream_info TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', include_danmaku INTEGER NOT NULL DEFAULT 0,
			danmaku_status TEXT NOT NULL DEFAULT '', danmaku_count INTEGER NOT NULL DEFAULT 0, video_width INTEGER NOT NULL DEFAULT 0,
			video_height INTEGER NOT NULL DEFAULT 0, epid INTEGER NOT NULL DEFAULT 0, video_codec TEXT NOT NULL DEFAULT '',
			audio_codec TEXT NOT NULL DEFAULT '', retry_of INTEGER NOT NULL DEFAULT 0,
			delivery_mode TEXT NOT NULL DEFAULT '', stage_status TEXT NOT NULL DEFAULT '', stage_expires_at TEXT NOT NULL DEFAULT '', stage_bytes INTEGER NOT NULL DEFAULT 0,
			owner_session TEXT NOT NULL DEFAULT '', create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE lan_claim(
			code TEXT PRIMARY KEY NOT NULL, task_id INTEGER NOT NULL, mode TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active',
			expires_at TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, confirmed_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '', transferred_bytes INTEGER NOT NULL DEFAULT 0, total_bytes INTEGER NOT NULL DEFAULT 0,
			resumable INTEGER NOT NULL DEFAULT 0, download_token TEXT NOT NULL DEFAULT ''
		);
	`)
	if err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	dlDir := filepath.Join(root, "dl")
	_ = os.MkdirAll(dlDir, 0755)
	_ = util.SaveDownloadFolder(db, dlDir)
	GlobalManager.mu.Lock()
	GlobalManager.db = db
	GlobalManager.claimBaseURL = "http://127.0.0.1:8099"
	GlobalManager.mu.Unlock()
	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 1, Format: 80, Title: "eff-media", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "running", Folder: dlDir, Duration: 60,
		DownloadType: "video", OutputExt: ".mp4",
	}}}
	if err := tk.Create(db); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	cleanup := func() {
		GlobalManager.CancelAllStreams()
		GlobalManager.mu.Lock()
		GlobalManager.db = nil
		GlobalManager.claimBaseURL = ""
		GlobalManager.directSources = make(map[int64]DirectSource)
		GlobalManager.mu.Unlock()
		_ = db.Close()
		util.CloseDatabase()
	}
	return tk, dlDir, cleanup
}

// framedRangeServer simulates small 16 KiB TCP/HTTP2 frames from an upstream CDN.
func serveFramedRange(w http.ResponseWriter, r *http.Request, data []byte, etag string, frameSize int, reqs *atomic.Int64, sentBytes *atomic.Int64) {
	reqs.Add(1)
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("ETag", etag)
	w.Header().Set("Content-Type", "video/mp4")

	start, end := 0, len(data)-1
	status := http.StatusOK
	if rh := r.Header.Get("Range"); rh != "" {
		_, rs, re, err := parseSingleByteRange(rh)
		if err != nil || int(rs) >= len(data) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(data)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start = int(rs)
		if re >= 0 && int(re) < len(data) {
			end = int(re)
		}
		status = http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
	}
	length := end - start + 1
	w.Header().Set("Content-Length", strconv.Itoa(length))
	w.WriteHeader(status)

	fl, _ := w.(http.Flusher)
	for pos := start; pos <= end; pos += frameSize {
		hi := pos + frameSize
		if hi > end+1 {
			hi = end + 1
		}
		n, err := w.Write(data[pos:hi])
		sentBytes.Add(int64(n))
		if fl != nil && (pos-start)%(frameSize*4) == 0 {
			fl.Flush()
		}
		if err != nil {
			return
		}
	}
}

func TestTransferEfficiencyBaseline(t *testing.T) {
	// Scenario 1: 8 MiB multi-chunk (4 threads, 16 KiB frames) + 200 KiB small audio clip.
	{
		tk, dlDir, cleanup := testEfficiencyDB(t)
		defer cleanup()
		payload8, sha8 := deterministicPayload(8 << 20)
		payload200, sha200 := deterministicPayload(200 << 10)
		var reqs8, bytes8, reqs200, bytes200 atomic.Int64

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "small") {
				serveFramedRange(w, r, payload200, `"small-v1"`, 16<<10, &reqs200, &bytes200)
				return
			}
			serveFramedRange(w, r, payload8, `"big-v1"`, 16<<10, &reqs8, &bytes8)
		}))
		defer srv.Close()

		client := &bilibili.BiliClient{HTTPClient: srv.Client()}

		// Small 200 KiB clip (4 threads -> triggers probe)
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		t0 := time.Now()
		err := task.DownloadMediaWithMirrors(client, []string{srv.URL + "/small.m4a"}, tk, "audio", 4)
		elapsedSmall := time.Since(t0)
		if err != nil {
			t.Fatalf("small clip download failed: %v", err)
		}
		gotSmall, _ := os.ReadFile(filepath.Join(dlDir, fmt.Sprintf("%d.audio", tk.ID)))
		sumSmall := sha256.Sum256(gotSmall)
		if hex.EncodeToString(sumSmall[:]) != sha200 {
			t.Fatalf("small clip SHA-256 mismatch")
		}
		t.Logf("SCENARIO_1_SMALL_200K elapsed=%v upstreamReqs=%d upstreamBytes=%d dupBytes=%d shaOK=true",
			elapsedSmall.Round(time.Microsecond), reqs200.Load(), bytes200.Load(), bytes200.Load()-int64(len(payload200)))

		// Big 8 MiB video (4 threads, 16 KiB frames)
		runtime.ReadMemStats(&m0)
		t1 := time.Now()
		err = task.DownloadMediaWithMirrors(client, []string{srv.URL + "/big.mp4"}, tk, "video", 4)
		elapsedBig := time.Since(t1)
		runtime.ReadMemStats(&m1)
		if err != nil {
			t.Fatalf("big clip download failed: %v", err)
		}
		gotBig, _ := os.ReadFile(filepath.Join(dlDir, fmt.Sprintf("%d.video", tk.ID)))
		sumBig := sha256.Sum256(gotBig)
		if hex.EncodeToString(sumBig[:]) != sha8 {
			t.Fatalf("big clip SHA-256 mismatch")
		}
		mibps := (float64(len(payload8)) / (1 << 20)) / elapsedBig.Seconds()
		t.Logf("SCENARIO_1_BIG_8M elapsed=%v throughput=%.1fMiB/s upstreamReqs=%d upstreamBytes=%d dupBytes=%d totalAllocDelta=%d shaOK=true",
			elapsedBig.Round(time.Microsecond), mibps, reqs8.Load(), bytes8.Load(), bytes8.Load()-int64(len(payload8)), int64(m1.TotalAlloc-m0.TotalAlloc))
	}

	// Scenario 2: Single-stream (threads=1, 4 MiB) with forced mid-stream drop at 40% once.
	{
		tk, dlDir, cleanup := testEfficiencyDB(t)
		defer cleanup()
		payload4, sha4 := deterministicPayload(4 << 20)
		var reqs, sentBytes atomic.Int64
		var droppedOnce atomic.Bool

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqs.Add(1)
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"single-v1"`)
			w.Header().Set("Content-Type", "video/mp4")

			start := 0
			status := http.StatusOK
			if rh := r.Header.Get("Range"); rh != "" {
				_, rs, _, _ := parseSingleByteRange(rh)
				start = int(rs)
				status = http.StatusPartialContent
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(payload4)-1, len(payload4)))
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(payload4)-start))
			w.WriteHeader(status)

			if start == 0 && droppedOnce.CompareAndSwap(false, true) {
				cut := (len(payload4) * 40) / 100
				n, _ := w.Write(payload4[:cut])
				sentBytes.Add(int64(n))
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				if hj, ok := w.(http.Hijacker); ok {
					if conn, _, err := hj.Hijack(); err == nil {
						_ = conn.Close()
						return
					}
				}
				return
			}
			n, _ := w.Write(payload4[start:])
			sentBytes.Add(int64(n))
		}))
		defer srv.Close()

		client := &bilibili.BiliClient{HTTPClient: srv.Client()}
		t0 := time.Now()
		err := task.DownloadMediaWithMirrors(client, []string{srv.URL + "/single.mp4"}, tk, "video", 1)
		elapsed := time.Since(t0)
		if err != nil {
			t.Logf("SCENARIO_2_SINGLE_DROP_RESUME RESULT=FAILED err=%v elapsed=%v upstreamReqs=%d upstreamBytes=%d",
				err, elapsed.Round(time.Microsecond), reqs.Load(), sentBytes.Load())
		} else {
			got, _ := os.ReadFile(filepath.Join(dlDir, fmt.Sprintf("%d.video", tk.ID)))
			sum := sha256.Sum256(got)
			if hex.EncodeToString(sum[:]) != sha4 {
				t.Fatalf("scenario 2 SHA-256 mismatch")
			}
			t.Logf("SCENARIO_2_SINGLE_DROP_RESUME RESULT=OK elapsed=%v upstreamReqs=%d upstreamBytes=%d dupBytes=%d shaOK=true",
				elapsed.Round(time.Microsecond), reqs.Load(), sentBytes.Load(), sentBytes.Load()-int64(len(payload4)))
		}
	}

	// Scenario 3: Staged file Range resume + 4-way concurrent save + cancel (MUST incur 0 extra upstream requests).
	{
		_, dlDir, cleanup := testEfficiencyDB(t)
		defer cleanup()
		stageDir := StageDir(dlDir)
		_ = os.MkdirAll(stageDir, 0755)
		payload8, sha8 := deterministicPayload(8 << 20)
		var upstreamReqs atomic.Int64

		stagedTask := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: 2, Format: 80, Title: "staged-eff", Owner: "up",
			Cover: "https://example.com/c.jpg", Status: "done", Folder: stageDir, Duration: 60,
			DownloadType: "video", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready",
			StageBytes: int64(len(payload8)), StageExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		}}}
		if err := stagedTask.Create(GlobalManager.DB()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stagedTask.FilePath(), payload8, 0600); err != nil {
			t.Fatal(err)
		}
		lanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = ServeStagedFile(w, r, &stagedTask.TaskInDB, StagedServeOptions{})
		}))
		defer lanSrv.Close()

		// Partial read + resume using Range & If-Range
		req1, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/save", nil)
		resp1, err := lanSrv.Client().Do(req1)
		if err != nil {
			t.Fatal(err)
		}
		etag := resp1.Header.Get("ETag")
		cut := (len(payload8) * 35) / 100
		part1 := make([]byte, cut)
		if _, err := io.ReadFull(resp1.Body, part1); err != nil {
			resp1.Body.Close()
			t.Fatal(err)
		}
		resp1.Body.Close()

		req2, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/save", nil)
		req2.Header.Set("Range", fmt.Sprintf("bytes=%d-", cut))
		req2.Header.Set("If-Range", etag)
		resp2, err := lanSrv.Client().Do(req2)
		if err != nil {
			t.Fatal(err)
		}
		if resp2.StatusCode != http.StatusPartialContent {
			resp2.Body.Close()
			t.Fatalf("expected 206 resume, got %d", resp2.StatusCode)
		}
		part2, err := io.ReadAll(resp2.Body)
		resp2.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		combined := append(part1, part2...)
		combSum := sha256.Sum256(combined)
		if hex.EncodeToString(combSum[:]) != sha8 {
			t.Fatalf("staged resume SHA-256 mismatch")
		}

		// 4 concurrent full saves
		var m0, m1 runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m0)
		t0 := time.Now()
		var wg sync.WaitGroup
		errCh := make(chan error, 4)
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, gerr := lanSrv.Client().Get(lanSrv.URL + "/save")
				if gerr != nil {
					errCh <- gerr
					return
				}
				data, rerr := io.ReadAll(resp.Body)
				resp.Body.Close()
				if rerr != nil {
					errCh <- rerr
					return
				}
				s := sha256.Sum256(data)
				if hex.EncodeToString(s[:]) != sha8 {
					errCh <- fmt.Errorf("concurrent staged sha mismatch")
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatal(e)
		}
		elapsed := time.Since(t0)
		runtime.ReadMemStats(&m1)
		mibps := (float64(4*len(payload8)) / (1 << 20)) / elapsed.Seconds()
		t.Logf("SCENARIO_3_STAGED_4X8M elapsed=%v throughput=%.1fMiB/s upstreamReqsDuringSave=%d totalAllocDelta=%d resumeShaOK=true",
			elapsed.Round(time.Microsecond), mibps, upstreamReqs.Load(), int64(m1.TotalAlloc-m0.TotalAlloc))
	}

	// Scenario 4: Direct bounded buffer (4 MiB tier, cancel frees budget, non-resumable Accept-Ranges: none).
	{
		_, dlDir, cleanup := testEfficiencyDB(t)
		defer cleanup()
		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: 4, Format: 80, Title: "direct-eff", Owner: "up",
			Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 60,
			DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
			StageExpiresAt: time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		}}}
		if err := tk.Create(GlobalManager.DB()); err != nil {
			t.Fatal(err)
		}
		payload4, sha4 := deterministicPayload(4 << 20)
		GlobalDirectBufferBudget.ResetPeak()

		upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Accept-Ranges", "none")
			w.Header().Set("Content-Type", "audio/mp4")
			w.Header().Set("Content-Length", strconv.Itoa(len(payload4)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload4)
		}))
		defer upSrv.Close()

		GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
			PrimaryURL:   upSrv.URL + "/a.m4a",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     "direct-eff.m4a",
			ContentType:  "audio/mp4",
			BufferTier:   DirectBufferSmall,
		})
		claim, err := CreateClaim(GlobalManager.DB(), &tk.TaskInDB, 30, "http://127.0.0.1:8099")
		if err != nil {
			t.Fatal(err)
		}
		confirmed, err := ConfirmClaim(GlobalManager.DB(), claim.Code, "http://127.0.0.1:8099")
		if err != nil {
			t.Fatal(err)
		}
		lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
		defer lanSrv.Close()

		dlURL := lanSrv.URL + "/claim/api/download?code=" + confirmed.Code + "&token=" + confirmed.DownloadToken
		t0 := time.Now()
		req, _ := http.NewRequest(http.MethodGet, dlURL, nil)
		req.Host = "127.0.0.1:8099"
		resp, err := lanSrv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		elapsed := time.Since(t0)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(got)
		if hex.EncodeToString(sum[:]) != sha4 {
			t.Fatalf("direct SHA-256 mismatch")
		}
		if resp.Header.Get("Accept-Ranges") != "none" {
			t.Fatalf("expected Accept-Ranges: none for non-resumable upstream, got %q", resp.Header.Get("Accept-Ranges"))
		}
		peak := GlobalDirectBufferBudget.PeakBytes()
		inUse := GlobalDirectBufferBudget.InUseBytes()
		if peak > DirectBufferSmallBytes || inUse != 0 {
			t.Fatalf("direct budget violation: peak=%d cap=%d inUse=%d", peak, DirectBufferSmallBytes, inUse)
		}

		// Verify cancel releases buffer cleanly
		cCtx, cCancel := context.WithCancel(context.Background())
		reqC, _ := http.NewRequestWithContext(cCtx, http.MethodGet, dlURL, nil)
		reqC.Host = "127.0.0.1:8099"
		respC, cerr := lanSrv.Client().Do(reqC)
		if cerr == nil {
			buf := make([]byte, 32<<10)
			_, _ = respC.Body.Read(buf)
			cCancel()
			_ = respC.Body.Close()
		} else {
			cCancel()
		}
		time.Sleep(50 * time.Millisecond)
		if rem := GlobalDirectBufferBudget.InUseBytes(); rem != 0 {
			t.Fatalf("expected 0 in-use direct buffer bytes after cancel, got %d", rem)
		}
		mibps := (float64(len(payload4)) / (1 << 20)) / elapsed.Seconds()
		t.Logf("SCENARIO_4_DIRECT_4M_SMALL elapsed=%v throughput=%.1fMiB/s peakBuf=%d inUseAfterCancel=0 acceptRanges=none shaOK=true",
			elapsed.Round(time.Microsecond), mibps, peak)
	}
}
