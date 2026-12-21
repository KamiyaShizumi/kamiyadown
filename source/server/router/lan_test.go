package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/lan"
	"kamiyadown/task"
	"kamiyadown/util"
)

func lanRouterFixture(t *testing.T) {
	t.Helper()
	_ = routerFixture(t)
	db := util.MustGetDB()
	_, err := db.Exec(`DROP TABLE task;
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
		);`)
	if err != nil {
		t.Fatal(err)
	}
	_ = lan.GlobalManager.InitFromDB(db, 18999)
	t.Cleanup(func() {
		_ = lan.GlobalManager.ApplyConfig(db, lan.DefaultConfig())
	})
}

func loopbackRequestJSON(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	method := http.MethodGet
	var data []byte
	if body != nil {
		method = http.MethodPost
		data, _ = json.Marshal(body)
	}
	req := httptest.NewRequest(method, "http://127.0.0.1:8098"+path, bytes.NewReader(data))
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	ProtectAPI(API()).ServeHTTP(rec, req)
	return rec
}

func TestRouterLANConfigAndCreateTaskModes(t *testing.T) {
	lanRouterFixture(t)
	db := util.MustGetDB()

	// 1. Default LAN OFF rejects direct/staged createTask
	resOff := requestJSON(t, "/createTask", []map[string]any{{
		"bvid": "BV1KX4y1V7sA", "cid": 101, "format": 80, "title": "direct-when-off", "owner": "up",
		"cover": "https://example.com/c.jpg", "audio": "http://127.0.0.1:9/a", "duration": 10,
		"downloadType": "audio", "deliveryMode": "direct",
	}})
	if decoded(t, resOff).Success {
		t.Fatal("expected direct createTask to fail when LAN is OFF")
	}

	// 2. Non-loopback host control & status rejected
	nonLoop := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8098/lan/config", bytes.NewReader([]byte(`{"enabled":true,"bindIp":"127.0.0.1","port":18998,"stageTtlHours":24,"stageMaxMb":512,"claimTtlMinutes":30}`)))
	nonLoop.RemoteAddr = "192.168.1.50:4444"
	nonLoopRec := httptest.NewRecorder()
	ProtectAPI(API()).ServeHTTP(nonLoopRec, nonLoop)
	if decoded(t, nonLoopRec).Success {
		t.Fatal("expected non-loopback /lan/config to be rejected")
	}
	nonLoopStatus := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8098/lan/status?refresh=1", nil)
	nonLoopStatus.RemoteAddr = "192.168.1.50:4444"
	nonLoopStatusRec := httptest.NewRecorder()
	ProtectAPI(API()).ServeHTTP(nonLoopStatusRec, nonLoopStatus)
	if decoded(t, nonLoopStatusRec).Success {
		t.Fatal("expected non-loopback /lan/status to be rejected")
	}

	// 3. Enable LAN on 127.0.0.1:18998 and verify loopback /lan/status?refresh=1 metadata
	cfgRes := loopbackRequestJSON(t, "/lan/config", lan.Config{
		Enabled: true, BindIP: "127.0.0.1", Port: 18998, StageTTLHours: 24, StageMaxMB: 512, ClaimTTLMinutes: 30,
	})
	if !decoded(t, cfgRes).Success {
		t.Fatalf("expected lan/config to succeed: %s", cfgRes.Body.String())
	}
	stRec := loopbackRequestJSON(t, "/lan/status?refresh=1", nil)
	stBody := stRec.Body.String()
	for _, field := range []string{`"activeInterface"`, `"activeConnections"`, `"transferStatus"`, `"updatedAt"`, `"linkSpeedDisplay"`, `"directBufferCapBytes"`} {
		if !strings.Contains(stBody, field) {
			t.Fatalf("expected %s in /lan/status response, got %s", field, stBody)
		}
	}

	// 4. Reject direct mode for MP4 + danmaku and invalid directBufferTier
	badTier := requestJSON(t, "/createTask", []map[string]any{{
		"bvid": "BV1KX4y1V7sA", "cid": 102, "format": 80, "title": "bad-tier", "owner": "up",
		"cover": "https://example.com/c.jpg", "audio": "http://127.0.0.1:9/a", "duration": 10,
		"downloadType": "audio", "outputExt": ".m4a", "deliveryMode": "direct", "directBufferTier": "huge",
	}})
	if decoded(t, badTier).Success {
		t.Fatal("expected invalid directBufferTier to be rejected")
	}
	badDirectDM := requestJSON(t, "/createTask", []map[string]any{{
		"bvid": "BV1KX4y1V7sA", "cid": 102, "format": 80, "title": "bad-direct-mp4-dm", "owner": "up",
		"cover": "https://example.com/c.jpg", "audio": "http://127.0.0.1:9/a", "video": "http://127.0.0.1:9/v", "duration": 10,
		"downloadType": "merge", "outputExt": ".mp4", "includeDanmaku": true, "deliveryMode": "direct",
	}})
	if decoded(t, badDirectDM).Success {
		t.Fatal("expected direct merge .mp4 + danmaku to be rejected")
	}

	// 5. Accept direct merge .mp4 (fMP4, no danmaku) and direct merge .mkv + danmaku with 0 upstream hits
	var upHits atomic.Int32
	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("DIRECT_OK"))
	}))
	defer upSrv.Close()

	okDirectFMP4 := requestJSON(t, "/createTask", []map[string]any{{
		"bvid": "BV1KX4y1V7sA", "cid": 103, "format": 80, "title": "good-direct-fmp4", "owner": "up",
		"cover": "https://example.com/c.jpg", "audio": upSrv.URL + "/a", "video": upSrv.URL + "/v", "duration": 10,
		"downloadType": "merge", "outputExt": ".mp4", "deliveryMode": "direct",
	}})
	if !decoded(t, okDirectFMP4).Success {
		t.Fatalf("expected direct merge .mp4 (fMP4) to succeed: %s", okDirectFMP4.Body.String())
	}
	okDirectMKVDM := requestJSON(t, "/createTask", []map[string]any{{
		"bvid": "BV1KX4y1V7sA", "cid": 104, "format": 80, "title": "good-direct-mkv-dm", "owner": "up",
		"cover": "https://example.com/c.jpg", "audio": upSrv.URL + "/a", "video": upSrv.URL + "/v", "duration": 10,
		"downloadType": "merge", "outputExt": ".mkv", "includeDanmaku": true, "deliveryMode": "direct",
	}})
	if !decoded(t, okDirectMKVDM).Success {
		t.Fatalf("expected direct merge .mkv + danmaku to succeed: %s", okDirectMKVDM.Body.String())
	}
	if upHits.Load() != 0 {
		t.Fatalf("expected 0 upstream hits before target confirms claim, got %d", upHits.Load())
	}

	// 6. saveStaged serves completed staged artifact with ETag & Range 206
	dlDir, _ := util.GetCurrentFolder(db)
	stageDir := lan.StageDir(dlDir)
	_ = os.MkdirAll(stageDir, 0755)
	st := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 105, Format: 80, Title: "staged-ok", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: stageDir, Duration: 10,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: 11,
	}}}
	if err := st.Create(db); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(st.FilePath(), []byte("STAGED_DATA"), 0600)

	saveReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8098/saveStaged?id="+strconv.FormatInt(st.ID, 10), nil)
	saveReq.RemoteAddr = "127.0.0.1:12345"
	saveReq.Header.Set("Range", "bytes=0-5")
	saveRec := httptest.NewRecorder()
	ProtectAPI(API()).ServeHTTP(saveRec, saveReq)
	if saveRec.Code != http.StatusPartialContent || saveRec.Body.String() != "STAGED" || saveRec.Header().Get("ETag") == "" {
		t.Fatalf("expected /saveStaged 206 STAGED with ETag, got %d %q etag=%q", saveRec.Code, saveRec.Body.String(), saveRec.Header().Get("ETag"))
	}

	cleanRec := loopbackRequestJSON(t, "/lan/stage/clean", map[string]any{"taskId": st.ID})
	if !decoded(t, cleanRec).Success {
		t.Fatalf("expected clean to succeed: %s", cleanRec.Body.String())
	}
	if _, err := os.Stat(st.FilePath()); !os.IsNotExist(err) {
		t.Fatal("expected staged file to be removed")
	}
}

func TestRouterLANDiscoveryHandoffAndQRCode(t *testing.T) {
	lanRouterFixture(t)
	db := util.MustGetDB()

	// Non-loopback requests must be rejected.
	for _, path := range []string{"/lan/devices", "/lan/qrcode"} {
		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8098"+path, nil)
		req.RemoteAddr = "192.168.1.50:4444"
		rec := httptest.NewRecorder()
		ProtectAPI(API()).ServeHTTP(rec, req)
		if path == "/lan/devices" {
			if decoded(t, rec).Success {
				t.Fatalf("expected non-loopback %s to be rejected", path)
			}
		} else if strings.HasPrefix(rec.Body.String(), "\x89PNG") {
			t.Fatalf("expected non-loopback %s not to return PNG", path)
		}
	}

	// Enable LAN on loopback.
	cfgRes := loopbackRequestJSON(t, "/lan/config", lan.Config{
		Enabled: true, BindIP: "127.0.0.1", Port: 18997, StageTTLHours: 24, StageMaxMB: 512, ClaimTTLMinutes: 30,
	})
	if !decoded(t, cfgRes).Success {
		t.Fatalf("enable LAN failed: %s", cfgRes.Body.String())
	}

	// QR code entry PNG.
	qrRec := loopbackRequestJSON(t, "/lan/qrcode", nil)
	if qrRec.Code != http.StatusOK || qrRec.Header().Get("Content-Type") != "image/png" || !bytes.HasPrefix(qrRec.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("expected valid PNG for /lan/qrcode, got code=%d ct=%q len=%d", qrRec.Code, qrRec.Header().Get("Content-Type"), qrRec.Body.Len())
	}

	// QR code bad code -> 400.
	badQR := loopbackRequestJSON(t, "/lan/qrcode?code=bad", nil)
	if badQR.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid code QR, got %d", badQR.Code)
	}

	// Create a staged task and claim code for handoff test.
	dlDir, _ := util.GetCurrentFolder(db)
	stageDir := lan.StageDir(dlDir)
	_ = os.MkdirAll(stageDir, 0755)
	st := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 201, Format: 80, Title: "handoff-demo", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: stageDir, Duration: 10,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: 11,
	}}}
	if err := st.Create(db); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(st.FilePath(), []byte("STAGED_DATA"), 0600)
	claim, err := lan.CreateClaim(db, &st.TaskInDB, 30, lan.GlobalManager.ClaimBaseURL())
	if err != nil {
		t.Fatal(err)
	}

	// QR code with valid claim code -> PNG.
	claimQR := loopbackRequestJSON(t, "/lan/qrcode?code="+claim.Code, nil)
	if claimQR.Code != http.StatusOK || !bytes.HasPrefix(claimQR.Body.Bytes(), []byte("\x89PNG")) {
		t.Fatalf("expected valid PNG for claim QR, got code=%d", claimQR.Code)
	}

	// Announce a synthetic receiver, list via /lan/devices, send handoff via /lan/handoff.
	now := time.Now()
	if _, err := lan.GlobalManager.Discovery().Announce("sess-router-0001", "Phone Router", "mobile", "192.168.2.25:55555", true, now); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lan.GlobalManager.Discovery().Clear() })

	devRec := loopbackRequestJSON(t, "/lan/devices", nil)
	if !strings.Contains(devRec.Body.String(), "Phone Router") || !strings.Contains(devRec.Body.String(), "sess-router-0001") {
		t.Fatalf("expected discovered device in /lan/devices, got %s", devRec.Body.String())
	}

	// Unknown session rejected.
	badHandoff := loopbackRequestJSON(t, "/lan/handoff", map[string]string{"code": claim.Code, "sessionId": "sess-missing-999"})
	if decoded(t, badHandoff).Success {
		t.Fatalf("expected handoff to unknown session to fail")
	}

	// Valid session receives handoff.
	okHandoff := loopbackRequestJSON(t, "/lan/handoff", map[string]string{"code": claim.Code, "sessionId": "sess-router-0001"})
	if !decoded(t, okHandoff).Success {
		t.Fatalf("expected handoff to succeed, got %s", okHandoff.Body.String())
	}
	offer, ok := lan.GlobalManager.Discovery().Heartbeat("sess-router-0001", "192.168.2.25:55555", true, now.Add(time.Second))
	if !ok || offer == nil || offer.Code != claim.Code {
		t.Fatalf("expected queued offer %q on receiver heartbeat, got ok=%v offer=%+v", claim.Code, ok, offer)
	}
}
