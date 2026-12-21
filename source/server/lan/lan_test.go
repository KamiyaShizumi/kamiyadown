package lan

import (
	"bytes"
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/bilibili"
	"kamiyadown/danmaku"
	"kamiyadown/task"
	"kamiyadown/util"

	_ "modernc.org/sqlite"
)

func lanTestDB(t *testing.T) (*sql.DB, string) {
	t.Helper()
	util.CloseDatabase()
	root := t.TempDir()
	db, err := util.OpenDatabase(filepath.Join(root, "data.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		GlobalManager.CancelAllStreams()
		GlobalManager.mu.Lock()
		GlobalManager.db = nil
		GlobalManager.claimBaseURL = ""
		GlobalManager.directSources = make(map[int64]DirectSource)
		GlobalManager.canceledTasks = make(map[int64]time.Time)
		GlobalManager.mu.Unlock()
		_ = db.Close()
		util.CloseDatabase()
	})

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
			create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE lan_claim(
			code TEXT PRIMARY KEY NOT NULL, task_id INTEGER NOT NULL, mode TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active',
			expires_at TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, confirmed_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '', transferred_bytes INTEGER NOT NULL DEFAULT 0, total_bytes INTEGER NOT NULL DEFAULT 0,
			resumable INTEGER NOT NULL DEFAULT 0, download_token TEXT NOT NULL DEFAULT ''
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	dlDir := filepath.Join(root, "downloads")
	_ = os.MkdirAll(dlDir, 0755)
	if err := util.SaveDownloadFolder(db, dlDir); err != nil {
		t.Fatal(err)
	}
	GlobalManager.mu.Lock()
	GlobalManager.db = db
	GlobalManager.claimBaseURL = "http://127.0.0.1:8099"
	GlobalManager.mu.Unlock()
	return db, dlDir
}

func makeSyncedAVFixtures(t *testing.T, dir string) ([]byte, []byte) {
	t.Helper()
	ffmpeg, err := util.GetFFmpegPath()
	if err != nil {
		t.Fatalf("ffmpeg required for mux test: %v", err)
	}
	vPath := filepath.Join(dir, "src_v.mp4")
	aPath := filepath.Join(dir, "src_a.m4a")
	if out, err := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "testsrc2=size=160x90:rate=10:duration=2",
		"-c:v", "libx264", "-pix_fmt", "yuv420p", "-g", "10", "-movflags", "+faststart", vPath,
	).CombinedOutput(); err != nil {
		t.Fatalf("generate video fixture: %v %s", err, string(out))
	}
	if out, err := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=2",
		"-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", aPath,
	).CombinedOutput(); err != nil {
		t.Fatalf("generate audio fixture: %v %s", err, string(out))
	}
	vb, err := os.ReadFile(vPath)
	if err != nil {
		t.Fatal(err)
	}
	ab, err := os.ReadFile(aPath)
	if err != nil {
		t.Fatal(err)
	}
	return vb, ab
}

func TestLANConfigDefaultsAndBindIPValidation(t *testing.T) {
	db, _ := lanTestDB(t)
	cfg := LoadConfig(db)
	if cfg.Enabled {
		t.Fatal("expected LAN to be disabled by default")
	}
	if err := ValidateConfig(Config{Enabled: true, BindIP: "0.0.0.0", Port: 8099, StageTTLHours: 24, StageMaxMB: 100, ClaimTTLMinutes: 30}, 8098); err == nil {
		t.Fatal("expected 0.0.0.0 to be rejected")
	}
	if err := ValidateConfig(Config{Enabled: true, BindIP: "8.8.8.8", Port: 8099, StageTTLHours: 24, StageMaxMB: 100, ClaimTTLMinutes: 30}, 8098); err == nil {
		t.Fatal("expected public IP 8.8.8.8 to be rejected")
	}
	if err := ValidateConfig(Config{Enabled: true, BindIP: "127.0.0.1", Port: 8098, StageTTLHours: 24, StageMaxMB: 100, ClaimTTLMinutes: 30}, 8098); err == nil {
		t.Fatal("expected collision with main port 8098 to be rejected")
	}
	if err := ValidateConfig(Config{Enabled: true, BindIP: "127.0.0.1", Port: 8099, StageTTLHours: 24, StageMaxMB: 100, ClaimTTLMinutes: 30}, 8098); err != nil {
		t.Fatalf("expected 127.0.0.1:8099 to be valid, got %v", err)
	}
	if !IsAllowedRemoteAddr("192.168.1.50:12345") || !IsAllowedRemoteAddr("10.0.0.5:9999") || !IsAllowedRemoteAddr("127.0.0.1:5555") {
		t.Fatal("expected RFC1918 and loopback remote addrs to be allowed")
	}
	if IsAllowedRemoteAddr("8.8.8.8:443") || IsAllowedRemoteAddr("1.1.1.1:80") {
		t.Fatal("expected public remote addrs to be rejected")
	}
}

func TestValidateDirectModeStreamingMuxRules(t *testing.T) {
	// Allowed: single stream, fMP4 merge (no danmaku), MKV mux (with or without danmaku)
	for _, tc := range []struct {
		dt, ext string
		dm      bool
		wantMux bool
	}{
		{"audio", ".m4a", false, false},
		{"audio", ".flac", false, false},
		{"video", ".mp4", false, false},
		{"merge", ".mp4", false, true},
		{"merge", ".mkv", false, true},
		{"merge", ".mkv", true, true},
		{"video", ".mkv", true, true},
	} {
		if err := ValidateDirectMode(tc.dt, tc.ext, tc.dm); err != nil {
			t.Fatalf("expected %+v allowed, got %v", tc, err)
		}
		if got := DirectNeedsMux(tc.dt, tc.ext, tc.dm); got != tc.wantMux {
			t.Fatalf("DirectNeedsMux(%+v)=%v want %v", tc, got, tc.wantMux)
		}
	}
	// Rejected: MP4 + danmaku (no silent degradation!), audio + MKV, audio + danmaku
	for _, tc := range []struct {
		dt, ext string
		dm      bool
	}{
		{"merge", ".mp4", true},
		{"video", ".mp4", true},
		{"merge", "", true},
		{"audio", ".mkv", false},
		{"audio", ".m4a", true},
	} {
		if err := ValidateDirectMode(tc.dt, tc.ext, tc.dm); err == nil {
			t.Fatalf("expected %+v rejected, got nil", tc)
		}
	}
}

func TestDirectStreamBoundedDisconnectAndResumability(t *testing.T) {
	db, dlDir := lanTestDB(t)
	payload := bytes.Repeat([]byte("SYNTHETIC_AUDIO_CHUNK_"), 8192)
	var upstreamHits atomic.Int32
	var upstreamCanceled atomic.Bool

	for _, sendAcceptRanges := range []bool{true, false} {
		upstreamHits.Store(0)
		upstreamCanceled.Store(false)

		upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			upstreamHits.Add(1)
			if sendAcceptRanges {
				w.Header().Set("Accept-Ranges", "bytes")
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload[:4096])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-r.Context().Done():
				upstreamCanceled.Store(true)
			case <-time.After(2 * time.Second):
			}
		}))
		defer upSrv.Close()

		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: 101, Format: 80, Title: "direct-disconnect", Owner: "up",
			Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 10,
			DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
			StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
		}}}
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
			PrimaryURL:   upSrv.URL + "/a",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     "direct.m4a",
			ContentType:  "audio/mp4",
		})
		claim, err := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
		if err != nil {
			t.Fatal(err)
		}
		if upstreamHits.Load() != 0 {
			t.Fatalf("expected 0 upstream hits before download, got %d", upstreamHits.Load())
		}
		confirmed, err := ConfirmClaim(db, claim.Code, "http://127.0.0.1:8099")
		if err != nil {
			t.Fatal(err)
		}

		lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
		defer lanSrv.Close()

		req, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+confirmed.Code+"&token="+confirmed.DownloadToken, nil)
		req.Host = "127.0.0.1:8099"
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		buf := make([]byte, 1024)
		_, _ = io.ReadAtLeast(resp.Body, buf, 1024)
		resp.Body.Close()

		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			c2, _ := GetClaimByCode(db, confirmed.Code, "")
			if c2 != nil && c2.Status == "interrupted" {
				break
			}
			time.Sleep(30 * time.Millisecond)
		}
		c2, _ := GetClaimByCode(db, confirmed.Code, "")
		if c2 == nil || c2.Status != "interrupted" {
			t.Fatalf("expected claim status=interrupted, got %+v", c2)
		}
		if c2.Resumable != sendAcceptRanges || !c2.Recoverable {
			t.Fatalf("expected resumable=%v recoverable=true, got %v %v", sendAcceptRanges, c2.Resumable, c2.Recoverable)
		}
		if !upstreamCanceled.Load() {
			t.Fatal("expected upstream request to be canceled promptly on client disconnect")
		}
		entries, _ := os.ReadDir(dlDir)
		if len(entries) != 0 {
			t.Fatalf("expected 0 files on host disk in direct mode, found %d", len(entries))
		}
	}
}

func TestDirectSingleStreamRangeResumeSafetyAndRetry(t *testing.T) {
	db, dlDir := lanTestDB(t)
	payload := bytes.Repeat([]byte("RESUME_DIRECT_PAYLOAD_"), 8192) // 180224 bytes
	var etag atomic.Value
	etag.Store(`"v1-direct"`)
	var failFirst atomic.Bool
	var ignoreRange atomic.Bool
	var statusOverride atomic.Int32
	var seenHits atomic.Int32

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHits.Add(1)
		if code := statusOverride.Load(); code > 0 {
			w.WriteHeader(int(code))
			return
		}
		if failFirst.CompareAndSwap(true, false) {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		curETag := etag.Load().(string)
		w.Header().Set("ETag", curETag)
		w.Header().Set("Content-Type", "audio/mp4")
		if ignoreRange.Load() {
			w.Header().Set("Accept-Ranges", "none")
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
			return
		}
		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeContent(w, r, "a.m4a", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	defer upSrv.Close()

	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 201, Format: 80, Title: "direct-resume", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 10,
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
		Filename:     "direct-resume.m4a",
		ContentType:  "audio/mp4",
	})
	c, _ := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
	conf, _ := ConfirmClaim(db, c.Code, "http://127.0.0.1:8099")
	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	defer lanSrv.Close()
	dlURL := lanSrv.URL + "/claim/api/download?code=" + conf.Code + "&token=" + conf.DownloadToken

	oldBackoff := directRetryBackoff
	directRetryBackoff = 10 * time.Millisecond
	defer func() { directRetryBackoff = oldBackoff }()

	// 1. Transient 503 retries once and serves chunk 1 (0-65535)
	failFirst.Store(true)
	req1, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	req1.Host = "127.0.0.1:8099"
	req1.Header.Set("Range", "bytes=0-65535")
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	part1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusPartialContent || len(part1) != 65536 {
		t.Fatalf("expected 206 65536 bytes, got %d %d", resp1.StatusCode, len(part1))
	}
	if seenHits.Load() < 2 {
		t.Fatalf("expected transient retry, hits=%d", seenHits.Load())
	}

	// 2. Clean chunk 1 keeps claim confirmed & resumable
	afterPart1, _ := GetClaimByCode(db, conf.Code, "")
	if afterPart1.Status != "confirmed" || !afterPart1.Resumable || afterPart1.TransferredBytes != 65536 {
		t.Fatalf("unexpected claim state after chunk 1: %+v", afterPart1)
	}

	// 3. Out-of-range propagates 416
	req416, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	req416.Host = "127.0.0.1:8099"
	req416.Header.Set("Range", "bytes=99999999-")
	resp416, _ := http.DefaultClient.Do(req416)
	resp416.Body.Close()
	if resp416.StatusCode != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416, got %d", resp416.StatusCode)
	}

	// 4. Chunk 2 with matching ETag finishes byte-identically
	req2, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	req2.Host = "127.0.0.1:8099"
	req2.Header.Set("Range", "bytes=65536-")
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	part2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusPartialContent {
		t.Fatalf("expected 206 for part2, got %d", resp2.StatusCode)
	}
	if !bytes.Equal(append(part1, part2...), payload) {
		t.Fatal("reassembled direct range download mismatch")
	}

	// 5. Upstream ignores Range -> returns 200 OK with Accept-Ranges: none
	ignoreRange.Store(true)
	reqIgn, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	reqIgn.Host = "127.0.0.1:8099"
	reqIgn.Header.Set("Range", "bytes=4096-")
	respIgn, _ := http.DefaultClient.Do(reqIgn)
	_, _ = io.ReadAll(respIgn.Body)
	respIgn.Body.Close()
	if respIgn.StatusCode != http.StatusOK || respIgn.Header.Get("Accept-Ranges") != "none" {
		t.Fatalf("expected 200 Accept-Ranges:none when upstream ignores Range, got %d %q", respIgn.StatusCode, respIgn.Header.Get("Accept-Ranges"))
	}
	ignoreRange.Store(false)

	// 6. Upstream ETag mutated mid-stream -> returns 412 (no corrupt splice)
	etag.Store(`"v2-mutated"`)
	reqMut, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	reqMut.Host = "127.0.0.1:8099"
	reqMut.Header.Set("Range", "bytes=65536-")
	reqMut.Header.Set("If-Range", `"v2-mutated"`)
	respMut, _ := http.DefaultClient.Do(reqMut)
	respMut.Body.Close()
	if respMut.StatusCode != http.StatusPreconditionFailed {
		t.Fatalf("expected 412 when upstream ETag changed, got %d", respMut.StatusCode)
	}

	// 7. Upstream 410 -> marks non-recoverable & removes source
	statusOverride.Store(http.StatusGone)
	req410, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	req410.Host = "127.0.0.1:8099"
	resp410, _ := http.DefaultClient.Do(req410)
	resp410.Body.Close()
	if resp410.StatusCode != http.StatusGone {
		t.Fatalf("expected 410, got %d", resp410.StatusCode)
	}
	after410, _ := GetClaimByCode(db, conf.Code, "")
	if after410.CanDownload || after410.Recoverable {
		t.Fatalf("expected claim non-recoverable after 410, got %+v", after410)
	}
	if entries, _ := os.ReadDir(dlDir); len(entries) != 0 {
		t.Fatalf("expected 0 host files after direct resume tests, got %d", len(entries))
	}
}

func TestDirectStreamingMuxFMP4AndMKVDanmaku(t *testing.T) {
	db, dlDir := lanTestDB(t)
	tmpFix := t.TempDir()
	vBytes, aBytes := makeSyncedAVFixtures(t, tmpFix)
	ffmpeg, _ := util.GetFFmpegPath()

	var vHits, aHits, dmHits atomic.Int32
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v.mp4":
			vHits.Add(1)
			w.Header().Set("Content-Type", "video/mp4")
			http.ServeContent(w, r, "v.mp4", time.Unix(1700000000, 0), bytes.NewReader(vBytes))
		case "/a.m4a":
			aHits.Add(1)
			w.Header().Set("Content-Type", "audio/mp4")
			http.ServeContent(w, r, "a.m4a", time.Unix(1700000000, 0), bytes.NewReader(aBytes))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upSrv.Close()

	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	defer lanSrv.Close()

	// 1. fMP4 streaming mux (merge, .mp4, no danmaku)
	tkMP4 := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 301, Format: 80, Title: "mux-fmp4", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 2,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
	}}}
	if err := tkMP4.Create(db); err != nil {
		t.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tkMP4.ID, DirectSource{
		VideoURL:     upSrv.URL + "/v.mp4",
		AudioURL:     upSrv.URL + "/a.m4a",
		DownloadType: "merge",
		OutputExt:    ".mp4",
		Bvid:         tkMP4.Bvid,
		Owner:        tkMP4.Owner,
		Duration:     2,
		Filename:     "mux-fmp4.mp4",
		ContentType:  "video/mp4",
	})
	c1, _ := CreateClaim(db, &tkMP4.TaskInDB, 30, "http://127.0.0.1:8099")
	if !c1.StreamingMux || c1.Resumable {
		t.Fatalf("expected streamingMux=true resumable=false, got %+v", c1)
	}
	if vHits.Load() != 0 || aHits.Load() != 0 {
		t.Fatal("expected 0 upstream hits before peer confirms fMP4 claim")
	}
	conf1, _ := ConfirmClaim(db, c1.Code, "http://127.0.0.1:8099")
	req1, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+conf1.Code+"&token="+conf1.DownloadToken, nil)
	req1.Host = "127.0.0.1:8099"
	resp1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatal(err)
	}
	mp4Out, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if resp1.StatusCode != http.StatusOK || resp1.Header.Get("Accept-Ranges") != "none" || resp1.Header.Get("X-Kamiyadown-Stream-Mux") != "fmp4" {
		t.Fatalf("unexpected fMP4 headers: code=%d ar=%q mux=%q", resp1.StatusCode, resp1.Header.Get("Accept-Ranges"), resp1.Header.Get("X-Kamiyadown-Stream-Mux"))
	}
	if entries, _ := os.ReadDir(dlDir); len(entries) != 0 {
		t.Fatalf("expected 0 host files for fMP4 direct mux, got %d", len(entries))
	}
	mp4File := filepath.Join(tmpFix, "peer_fmp4.mp4")
	_ = os.WriteFile(mp4File, mp4Out, 0600)
	probeMP4, perr := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-i", mp4File, "-f", "null", "-").CombinedOutput()
	if perr != nil {
		t.Fatalf("ffmpeg decode fMP4 failed: %v %s", perr, string(probeMP4))
	}
	sMP4 := string(probeMP4)
	if !strings.Contains(sMP4, "Video: h264") || !strings.Contains(sMP4, "Audio: aac") {
		t.Fatalf("fMP4 missing synced h264/aac streams: %s", sMP4)
	}
	durRe := regexp.MustCompile(`Duration: 00:00:0(\d+\.\d+)`)
	if m := durRe.FindStringSubmatch(sMP4); m == nil {
		t.Fatalf("could not parse fMP4 duration from: %s", sMP4)
	} else if d, _ := strconv.ParseFloat(m[1], 64); d < 1.8 || d > 2.3 {
		t.Fatalf("unexpected fMP4 duration %.2fs (expected ~2.0s)", d)
	}

	// 2. MKV streaming mux with embedded ASS danmaku (normal + special chars + Mode 7)
	vHits.Store(0)
	aHits.Store(0)
	tkMKV := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 302, Format: 80, Title: "mux-mkv-dm", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 2,
		DownloadType: "merge", OutputExt: ".mkv", IncludeDanmaku: true, DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
	}}}
	if err := tkMKV.Create(db); err != nil {
		t.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tkMKV.ID, DirectSource{
		VideoURL:       upSrv.URL + "/v.mp4",
		AudioURL:       upSrv.URL + "/a.m4a",
		DownloadType:   "merge",
		OutputExt:      ".mkv",
		IncludeDanmaku: true,
		Bvid:           tkMKV.Bvid,
		Cid:            tkMKV.Cid,
		Owner:          tkMKV.Owner,
		Duration:       2,
		VideoWidth:     160,
		VideoHeight:    90,
		Filename:       "mux-mkv-dm.mkv",
		ContentType:    "video/x-matroska",
		DanmakuFetcher: func(ctx context.Context, client *bilibili.BiliClient) ([]danmaku.Elem, danmaku.FetchStats, error) {
			dmHits.Add(1)
			return []danmaku.Elem{
				{ID: 1, Progress: 200, Mode: 1, FontSize: 25, Color: 0xFFFFFF, Content: "你好世界 {special}\\line"},
				{ID: 2, Progress: 600, Mode: 5, FontSize: 25, Color: 0x00FF00, Content: "顶部固定弹幕"},
				{ID: 3, Progress: 1000, Mode: 7, FontSize: 30, Color: 0xFF0000, Content: `[0.5,0.5,"1-0",1,"高级弹幕测试",0,0]`},
			}, danmaku.FetchStats{TotalSegs: 1, DoneSegs: 1, UniqueCount: 3, Mode7Count: 1}, nil
		},
	})
	c2, _ := CreateClaim(db, &tkMKV.TaskInDB, 30, "http://127.0.0.1:8099")
	if vHits.Load() != 0 || aHits.Load() != 0 || dmHits.Load() != 0 {
		t.Fatal("expected 0 media/danmaku hits before peer confirms MKV claim")
	}
	conf2, _ := ConfirmClaim(db, c2.Code, "http://127.0.0.1:8099")
	req2, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+conf2.Code+"&token="+conf2.DownloadToken, nil)
	req2.Host = "127.0.0.1:8099"
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	mkvOut, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || resp2.Header.Get("X-Kamiyadown-Stream-Mux") != "matroska" {
		t.Fatalf("unexpected MKV mux response: %d %q", resp2.StatusCode, resp2.Header.Get("X-Kamiyadown-Stream-Mux"))
	}
	if entries, _ := os.ReadDir(dlDir); len(entries) != 0 {
		t.Fatalf("expected 0 host files for MKV direct mux, got %d", len(entries))
	}
	mkvFile := filepath.Join(tmpFix, "peer_mkv.mkv")
	_ = os.WriteFile(mkvFile, mkvOut, 0600)
	probeMKV, mperr := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-i", mkvFile, "-f", "null", "-").CombinedOutput()
	if mperr != nil {
		t.Fatalf("ffmpeg decode MKV failed: %v %s", mperr, string(probeMKV))
	}
	sMKV := string(probeMKV)
	if !strings.Contains(sMKV, "Video: h264") || !strings.Contains(sMKV, "Audio: aac") || !strings.Contains(sMKV, "Subtitle: ass") || !strings.Contains(sMKV, "title           : danmaku") {
		t.Fatalf("MKV missing expected video/audio/danmaku subtitle track: %s", sMKV)
	}
	extractedASS := filepath.Join(tmpFix, "extracted.ass")
	if out, eerr := exec.Command(ffmpeg, "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", mkvFile, "-map", "0:s:0", "-f", "ass", extractedASS).CombinedOutput(); eerr != nil {
		t.Fatalf("extract ASS from MKV failed: %v %s", eerr, string(out))
	}
	validCount, verr := danmaku.ValidateASSFile(extractedASS)
	if verr != nil || validCount != 3 {
		t.Fatalf("expected 3 valid ASS events in extracted track, got count=%d err=%v", validCount, verr)
	}
	assText, _ := os.ReadFile(extractedASS)
	if !strings.Contains(string(assText), "你好世界") || !strings.Contains(string(assText), "顶部固定弹幕") || !strings.Contains(string(assText), "高级弹幕测试") {
		t.Fatalf("extracted ASS missing expected danmaku content: %s", string(assText))
	}

	// 3. Empty danmaku in direct MKV fails BEFORE HTTP 200 (never silently drops subtitles!)
	tkEmpty := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 303, Format: 80, Title: "mux-empty-dm", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 2,
		DownloadType: "merge", OutputExt: ".mkv", IncludeDanmaku: true, DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
	}}}
	if err := tkEmpty.Create(db); err != nil {
		t.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tkEmpty.ID, DirectSource{
		VideoURL:       upSrv.URL + "/v.mp4",
		AudioURL:       upSrv.URL + "/a.m4a",
		DownloadType:   "merge",
		OutputExt:      ".mkv",
		IncludeDanmaku: true,
		Bvid:           tkEmpty.Bvid,
		Cid:            tkEmpty.Cid,
		Owner:          tkEmpty.Owner,
		Duration:       2,
		Filename:       "mux-empty.mkv",
		DanmakuFetcher: func(ctx context.Context, client *bilibili.BiliClient) ([]danmaku.Elem, danmaku.FetchStats, error) {
			return nil, danmaku.FetchStats{Warning: "该视频暂无弹幕"}, nil
		},
	})
	c3, _ := CreateClaim(db, &tkEmpty.TaskInDB, 30, "http://127.0.0.1:8099")
	conf3, _ := ConfirmClaim(db, c3.Code, "http://127.0.0.1:8099")
	req3, _ := http.NewRequest(http.MethodGet, lanSrv.URL+"/claim/api/download?code="+conf3.Code+"&token="+conf3.DownloadToken, nil)
	req3.Host = "127.0.0.1:8099"
	resp3, _ := http.DefaultClient.Do(req3)
	resp3.Body.Close()
	if resp3.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 when danmaku empty in direct MKV mux, got %d", resp3.StatusCode)
	}
}

func TestDirectMuxConcurrencyAndDuplicateGuards(t *testing.T) {
	db, dlDir := lanTestDB(t)
	release := make(chan struct{})
	started := make(chan struct{}, 2)
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Length", "1048576")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(bytes.Repeat([]byte("X"), 4096))
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer upSrv.Close()

	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 401, Format: 80, Title: "dup-guard", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 10,
		DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
		PrimaryURL:   upSrv.URL + "/a",
		DownloadType: "audio",
		OutputExt:    ".m4a",
		Filename:     "dup.m4a",
	})
	c, _ := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
	conf, _ := ConfirmClaim(db, c.Code, "http://127.0.0.1:8099")

	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	defer lanSrv.Close()
	dlURL := lanSrv.URL + "/claim/api/download?code=" + conf.Code + "&token=" + conf.DownloadToken

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		req, _ := http.NewRequest(http.MethodGet, dlURL, nil)
		req.Host = "127.0.0.1:8099"
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			buf := make([]byte, 512)
			_, _ = resp.Body.Read(buf)
			<-release
			resp.Body.Close()
		}
	}()
	<-started
	time.Sleep(30 * time.Millisecond)

	// Duplicate direct pull on same code returns 409 Conflict
	reqDup, _ := http.NewRequest(http.MethodGet, dlURL, nil)
	reqDup.Host = "127.0.0.1:8099"
	respDup, err := http.DefaultClient.Do(reqDup)
	if err != nil {
		t.Fatal(err)
	}
	respDup.Body.Close()
	if respDup.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for duplicate direct pull, got %d", respDup.StatusCode)
	}

	GlobalManager.CancelStreamsByTask(tk.ID)
	close(release)
	wg.Wait()
	_ = errors.New
}

func TestLANSecurityBoundariesAndTLS(t *testing.T) {
	db, dlDir := lanTestDB(t)
	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 102, Format: 80, Title: "staged-sec", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: StageDir(dlDir), Duration: 10,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: 12,
		StageExpiresAt: time.Now().UTC().Add(1 * time.Hour).Format(time.RFC3339),
	}}}
	_ = os.MkdirAll(tk.Folder, 0755)
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(tk.FilePath(), []byte("STAGED_BYTES"), 0600)

	c, err := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
	if err != nil {
		t.Fatal(err)
	}
	conf, err := ConfirmClaim(db, c.Code, "http://127.0.0.1:8099")
	if err != nil {
		t.Fatal(err)
	}

	handler := GlobalManager.RoutesForTest("127.0.0.1:8099")

	// 1. Reject public remote addr
	r1 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/info?code="+c.Code, nil)
	r1.RemoteAddr = "8.8.8.8:55555"
	w1 := httptest.NewRecorder()
	handler.ServeHTTP(w1, r1)
	if w1.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for public RemoteAddr, got %d", w1.Code)
	}

	// 2. Reject DNS-rebound Host
	r2 := httptest.NewRequest(http.MethodGet, "http://evil.invalid:8099/claim/api/info?code="+c.Code, nil)
	r2.RemoteAddr = "192.168.1.20:55555"
	w2 := httptest.NewRecorder()
	handler.ServeHTTP(w2, r2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for rebound Host, got %d", w2.Code)
	}

	// 3. Reject cross-site Sec-Fetch-Site
	r3 := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8099/claim/api/confirm", strings.NewReader(`{"code":"`+c.Code+`"}`))
	r3.RemoteAddr = "192.168.1.20:55555"
	r3.Header.Set("Sec-Fetch-Site", "cross-site")
	w3 := httptest.NewRecorder()
	handler.ServeHTTP(w3, r3)
	if w3.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-site request, got %d", w3.Code)
	}

	// 4. Reject admin API path on LAN listener
	r4 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/api/getFields", nil)
	r4.RemoteAddr = "127.0.0.1:55555"
	w4 := httptest.NewRecorder()
	handler.ServeHTTP(w4, r4)
	if w4.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for /api/getFields on LAN listener, got %d", w4.Code)
	}

	// 5. Reject wrong token on download
	r5 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/download?code="+conf.Code+"&token=wrong", nil)
	r5.RemoteAddr = "127.0.0.1:55555"
	w5 := httptest.NewRecorder()
	handler.ServeHTTP(w5, r5)
	if w5.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid token, got %d", w5.Code)
	}

	// 6. Claim API & HTML MUST NEVER expose sensitive NIC metadata
	for _, path := range []string{"/claim", "/claim/api/info?code=" + c.Code, "/claim/api/status?code=" + c.Code} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099"+path, nil)
		req.RemoteAddr = "192.168.1.20:55555"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		body := rec.Body.String()
		for _, forbidden := range []string{"macAddress", "networkName", "linkSpeedDisplay", "rxLinkSpeedMbps", "txLinkSpeedMbps", "activeConnections", `"interfaces"`, "directBufferCapBytes", "directBufferInUseBytes"} {
			if strings.Contains(body, forbidden) {
				t.Fatalf("sensitive field %q leaked on %s", forbidden, path)
			}
		}
	}

	// 7. Staged Range 206 + ETag + stale If-Range + 416 + Revoke
	r6 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
	r6.RemoteAddr = "192.168.1.20:55555"
	r6.Header.Set("Range", "bytes=0-5")
	w6 := httptest.NewRecorder()
	handler.ServeHTTP(w6, r6)
	etag := w6.Header().Get("ETag")
	if w6.Code != http.StatusPartialContent || w6.Body.String() != "STAGED" || etag == "" {
		t.Fatalf("expected 206 STAGED with ETag, got %d %q etag=%q", w6.Code, w6.Body.String(), etag)
	}

	rStale := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
	rStale.RemoteAddr = "192.168.1.20:55555"
	rStale.Header.Set("Range", "bytes=0-5")
	rStale.Header.Set("If-Range", `"stale-etag"`)
	wStale := httptest.NewRecorder()
	handler.ServeHTTP(wStale, rStale)
	if wStale.Code != http.StatusOK || wStale.Body.String() != "STAGED_BYTES" {
		t.Fatalf("expected 200 full file for stale If-Range, got %d %q", wStale.Code, wStale.Body.String())
	}

	rOOB := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
	rOOB.RemoteAddr = "192.168.1.20:55555"
	rOOB.Header.Set("Range", "bytes=999-")
	wOOB := httptest.NewRecorder()
	handler.ServeHTTP(wOOB, rOOB)
	if wOOB.Code != http.StatusRequestedRangeNotSatisfiable {
		t.Fatalf("expected 416 for out-of-range staged request, got %d", wOOB.Code)
	}

	if err := RevokeClaim(db, conf.Code); err != nil {
		t.Fatal(err)
	}
	r7 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
	r7.RemoteAddr = "192.168.1.20:55555"
	w7 := httptest.NewRecorder()
	handler.ServeHTTP(w7, r7)
	if w7.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after revoke, got %d", w7.Code)
	}

	// 8. Self-signed TLS config generation
	tlsCfg, fp, err := GenerateSelfSignedTLSConfig("127.0.0.1")
	if err != nil || tlsCfg == nil || fp == "" || tlsCfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("invalid TLS config: err=%v fp=%q", err, fp)
	}
}

func TestNICMetadataFormatAndStatusCache(t *testing.T) {
	db, _ := lanTestDB(t)

	if got := FormatLinkSpeed(1000, 1000); got != "1000 Mbps" {
		t.Fatalf("got %q want 1000 Mbps", got)
	}
	if got := FormatLinkSpeed(2500, 2500); got != "2500 Mbps" {
		t.Fatalf("got %q want 2500 Mbps", got)
	}
	if got := FormatLinkSpeed(1201, 866.7); got != "接收 1201 Mbps / 发送 866.7 Mbps" {
		t.Fatalf("got %q want asymmetric Wi-Fi Mbps", got)
	}
	if got := FormatLinkSpeed(0, 0); got != "未知" {
		t.Fatalf("got %q want 未知", got)
	}

	ifaces, err := ListPrivateInterfaces()
	if err != nil || len(ifaces) == 0 {
		t.Fatalf("ListPrivateInterfaces failed: len=%d err=%v", len(ifaces), err)
	}
	foundLoop := false
	for _, it := range ifaces {
		if it.MACAddress == "" || it.NetworkName == "" || it.LinkSpeedDisplay == "" {
			t.Fatalf("missing required metadata fields: %+v", it)
		}
		if it.Loopback {
			foundLoop = true
			if it.ConnectionType != "loopback" || it.LinkSpeedDisplay != "未知" {
				t.Fatalf("loopback should report loopback/未知, got %+v", it)
			}
		}
	}
	if !foundLoop {
		t.Fatal("expected loopback interface option")
	}

	st1 := GlobalManager.StatusWithOptions(db, true)
	if st1.UpdatedAt == "" || st1.TransferStatus == "" || st1.MaxConcurrentTransfers < 1 {
		t.Fatalf("incomplete status: %+v", st1)
	}
	b, _ := json.Marshal(st1)
	if !strings.Contains(string(b), `"linkSpeedDisplay"`) {
		t.Fatal("expected linkSpeedDisplay in status JSON")
	}
}

func TestStagingQuotaAndExpiryCleanup(t *testing.T) {
	db, dlDir := lanTestDB(t)
	stageDir := StageDir(dlDir)
	_ = os.MkdirAll(stageDir, 0755)

	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 103, Format: 80, Title: "staged-expire", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: stageDir, Duration: 10,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: 1024 * 1024,
		StageExpiresAt: time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(tk.FilePath(), bytes.Repeat([]byte("A"), 1024*1024), 0600)

	if err := CheckStagingQuota(dlDir, 1, 0); err == nil {
		t.Fatal("expected quota check to reject when staged usage >= 1 MB")
	}

	cleaned, err := CleanupExpired(db, time.Now().UTC())
	if err != nil || cleaned != 1 {
		t.Fatalf("expected cleaned=1, got %d err=%v", cleaned, err)
	}
	if _, statErr := os.Stat(tk.FilePath()); !os.IsNotExist(statErr) {
		t.Fatal("expected expired staged file to be deleted")
	}
	got, _ := task.GetTask(db, int(tk.ID))
	if got.StageStatus != "expired" || got.StageBytes != 0 {
		t.Fatalf("expected stage_status=expired, stage_bytes=0, got %+v", got)
	}
}
