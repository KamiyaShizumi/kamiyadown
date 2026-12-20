package lan

import (
	"bytes"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/bilibili"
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
	return db, dlDir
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

func TestValidateDirectModeRejectsMuxedFormats(t *testing.T) {
	if err := ValidateDirectMode("merge", ".mp4", false); err == nil {
		t.Fatal("expected merge to be rejected for direct mode")
	}
	if err := ValidateDirectMode("video", ".mp4", true); err == nil {
		t.Fatal("expected includeDanmaku to be rejected for direct mode")
	}
	if err := ValidateDirectMode("video", ".mkv", false); err == nil {
		t.Fatal("expected .mkv to be rejected for direct mode")
	}
	if err := ValidateDirectMode("audio", ".m4a", false); err != nil {
		t.Fatalf("expected audio .m4a without danmaku to be allowed, got %v", err)
	}
	if err := ValidateDirectMode("video", ".mp4", false); err != nil {
		t.Fatalf("expected video .mp4 without danmaku to be allowed, got %v", err)
	}
}

func TestDirectStreamBoundedDisconnectAndResumability(t *testing.T) {
	db, dlDir := lanTestDB(t)
	payload := bytes.Repeat([]byte("SYNTHETIC_AUDIO_CHUNK_"), 8192) // ~180 KB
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
			w.Header().Set("Content-Length", "180224")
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
			PrimaryURL:  upSrv.URL + "/a",
			Filename:    "direct.m4a",
			ContentType: "audio/mp4",
		})
		claim, err := CreateClaim(db, &tk.TaskInDB, 30, "http://127.0.0.1:8099")
		if err != nil {
			t.Fatal(err)
		}
		// 0 upstream requests before confirm/download!
		if upstreamHits.Load() != 0 {
			t.Fatalf("expected 0 upstream hits before download, got %d", upstreamHits.Load())
		}
		confirmed, err := ConfirmClaim(db, claim.Code, "http://127.0.0.1:8099")
		if err != nil {
			t.Fatal(err)
		}

		// Simulate client disconnect after reading first bytes
		GlobalManager.mu.Lock()
		GlobalManager.db = db
		GlobalManager.mu.Unlock()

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
		resp.Body.Close() // Disconnect abruptly!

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
		if c2.Resumable != sendAcceptRanges {
			t.Fatalf("expected resumable=%v, got %v", sendAcceptRanges, c2.Resumable)
		}
		if !upstreamCanceled.Load() {
			t.Fatal("expected upstream request to be canceled promptly on client disconnect")
		}
		// Ensure NO files were written to host downloads or staging dir
		entries, _ := os.ReadDir(dlDir)
		if len(entries) != 0 {
			t.Fatalf("expected 0 files on host disk in direct mode, found %d", len(entries))
		}
	}
}

func TestLANSecurityBoundariesAndTLS(t *testing.T) {
	db, dlDir := lanTestDB(t)
	GlobalManager.mu.Lock()
	GlobalManager.db = db
	GlobalManager.claimBaseURL = "http://127.0.0.1:8099"
	GlobalManager.mu.Unlock()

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

	// 6. Range 206 download on staged file works, then RevokeClaim blocks further download
	r6 := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8099/claim/api/download?code="+conf.Code+"&token="+conf.DownloadToken, nil)
	r6.RemoteAddr = "192.168.1.20:55555"
	r6.Header.Set("Range", "bytes=0-5")
	w6 := httptest.NewRecorder()
	handler.ServeHTTP(w6, r6)
	if w6.Code != http.StatusPartialContent || w6.Body.String() != "STAGED" {
		t.Fatalf("expected 206 STAGED, got %d %q", w6.Code, w6.Body.String())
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

	// 7. Self-signed TLS config generation
	tlsCfg, fp, err := GenerateSelfSignedTLSConfig("127.0.0.1")
	if err != nil || tlsCfg == nil || fp == "" || tlsCfg.MinVersion < tls.VersionTLS12 {
		t.Fatalf("invalid TLS config: err=%v fp=%q", err, fp)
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

	// Quota check with 1 MB cap should refuse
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
	// Avoid unused import warning for bilibili if needed
	_ = json.Marshal
	_ = bilibili.BiliClient{}
}
