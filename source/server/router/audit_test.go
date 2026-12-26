package router

import (
	"kamiyadown/task"
	"kamiyadown/util"
	"bytes"
	"encoding/json"
	"fmt"
	_ "modernc.org/sqlite"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func routerFixture(t *testing.T) string {
	t.Helper()
	util.CloseDatabase()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err = os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { util.CloseDatabase(); os.Chdir(old) })
	db := util.MustGetDB()
	_, err = db.Exec(`CREATE TABLE field(name TEXT PRIMARY KEY,value TEXT);CREATE TABLE log(id INTEGER PRIMARY KEY,content TEXT);CREATE TABLE task(id INTEGER PRIMARY KEY AUTOINCREMENT,bvid TEXT,cid INTEGER,format INTEGER,title TEXT,owner TEXT,cover TEXT,status TEXT,folder TEXT,duration INTEGER,download_type TEXT,create_at TEXT DEFAULT CURRENT_TIMESTAMP)`)
	if err != nil {
		t.Fatal(err)
	}
	if err = util.SaveDownloadFolder(db, filepath.Join(root, "downloads")); err != nil {
		t.Fatal(err)
	}
	return root
}
func requestJSON(t *testing.T, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	method := "GET"
	var data []byte
	if body != nil {
		method = "POST"
		data, _ = json.Marshal(body)
	}
	request := httptest.NewRequest(method, "http://127.0.0.1:8098"+path, bytes.NewReader(data))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	ProtectAPI(API()).ServeHTTP(response, request)
	return response
}
func decoded(t *testing.T, response *httptest.ResponseRecorder) util.Res {
	t.Helper()
	var result util.Res
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}
func fixtureTask(t *testing.T, status task.TaskStatus) *task.Task {
	t.Helper()
	folder, _ := util.GetCurrentFolder(util.MustGetDB())
	item := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{Bvid: "BV1KX4y1V7sA", Cid: 123, Format: 80, Title: "fixture", Owner: "fixture", Cover: "https://example.com/cover", Folder: folder, Duration: 1, Status: status, DownloadType: "merge", Audio: "http://example.com/audio", Video: "http://example.com/video"}}}
	if err := item.Create(util.MustGetDB()); err != nil {
		t.Fatal(err)
	}
	return item
}
func TestArbitraryLocalFileAccessBlocked(t *testing.T) {
	root := routerFixture(t)
	secret := filepath.Join(root, "secret.txt")
	os.WriteFile(secret, []byte("private-data"), 0600)
	response := requestJSON(t, "/downloadVideo?path="+secret, nil)
	if response.Code != 404 || strings.Contains(response.Body.String(), "private-data") {
		t.Fatal("arbitrary file served")
	}
	item := fixtureTask(t, "done")
	os.WriteFile(item.FilePath(), []byte("media-content"), 0600)
	response = requestJSON(t, fmt.Sprintf("/downloadVideo?id=%d", item.ID), nil)
	if response.Code != 200 || response.Body.String() != "media-content" {
		t.Fatal("completed media unavailable")
	}
	request := httptest.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:8098/downloadVideo?id=%d", item.ID), nil)
	request.Header.Set("Range", "bytes=1-3")
	ranged := httptest.NewRecorder()
	downloadVideo.ServeHTTP(ranged, request)
	if ranged.Code != 206 || ranged.Body.String() != "edi" {
		t.Fatal("media seeking range broken")
	}
}
func TestActiveTaskCannotBeDeleted(t *testing.T) {
	routerFixture(t)
	item := fixtureTask(t, "running")
	os.WriteFile(item.FilePath(), []byte("keep"), 0600)
	response := requestJSON(t, fmt.Sprintf("/deleteTask?id=%d", item.ID), nil)
	if decoded(t, response).Success {
		t.Fatal("active task deletion allowed")
	}
	if _, err := os.Stat(item.FilePath()); err != nil {
		t.Fatal("active media removed")
	}
}
func TestInvalidBatchCreatesNoTasks(t *testing.T) {
	routerFixture(t)
	first := fixtureTask(t, "done")
	util.MustGetDB().Exec(`DELETE FROM task`)
	first.Status = "waiting"
	second := first.TaskInDB
	second.Bvid = "invalid"
	response := requestJSON(t, "/createTask", []task.TaskInDB{first.TaskInDB, second})
	if decoded(t, response).Success {
		t.Fatal("invalid batch accepted")
	}
	var count int
	util.MustGetDB().QueryRow(`SELECT COUNT(*) FROM task`).Scan(&count)
	if count != 0 {
		t.Fatal("partial batch inserted")
	}
	response = requestJSON(t, "/createTask", []task.TaskInDB{})
	if decoded(t, response).Success {
		t.Fatal("empty batch accepted")
	}
}
func TestNativeActionsRejectForeignOriginAndDNSHost(t *testing.T) {
	var called bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
	for _, kind := range []string{"origin", "host", "fetch-site"} {
		request := httptest.NewRequest("POST", "http://127.0.0.1:8098/createTask", nil)
		switch kind {
		case "origin":
			request.Header.Set("Origin", "https://untrusted.example")
		case "host":
			request.Host = "attacker.invalid:8098"
		case "fetch-site":
			request.Header.Set("Sec-Fetch-Site", "cross-site")
		}
		response := httptest.NewRecorder()
		called = false
		ProtectAPI(next).ServeHTTP(response, request)
		if called || response.Code != 403 {
			t.Errorf("foreign request accepted: %s", kind)
		}
	}
}
func TestFolderRejectsExistingFile(t *testing.T) {
	root := routerFixture(t)
	file := filepath.Join(root, "existing-file")
	os.WriteFile(file, []byte("keep"), 0600)
	response := requestJSON(t, "/saveFields", [][2]string{{"download_folder", file}})
	if decoded(t, response).Success {
		t.Fatal("file saved as directory")
	}
}
func TestEmptyProgressResponseIsValidJSON(t *testing.T) {
	response := requestJSON(t, "/getActiveTask", nil)
	if response.Code != 200 || !decoded(t, response).Success {
		t.Fatal("progress endpoint failed")
	}
}

func TestRemovedLANRoutesAndDeliveryModesRejected(t *testing.T) {
	routerFixture(t)
	removedPaths := []string{
		"/lan/status",
		"/lan/config",
		"/lan/claims/create",
		"/lan/claims",
		"/lan/claims/revoke",
		"/lan/stage/clean",
		"/lan/devices",
		"/lan/handoff",
		"/lan/qrcode",
		"/lan/sessions/revoke",
		"/lan/recovery/revoke",
		"/workbench/context",
		"/workbench/staging/check",
		"/saveStaged",
	}
	for _, p := range removedPaths {
		resp := requestJSON(t, p, nil)
		if resp.Code != http.StatusNotFound {
			t.Errorf("removed route %s returned %d, want 404", p, resp.Code)
		}
	}

	// Non-loopback private LAN Host header MUST be rejected with 403.
	req := httptest.NewRequest(http.MethodGet, "http://192.168.1.10:8098/health", nil)
	req.Host = "192.168.1.10:8098"
	rr := httptest.NewRecorder()
	ProtectAPI(API()).ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("non-loopback LAN Host header returned %d, want 403", rr.Code)
	}

	// Delivery modes staged/direct/lan MUST be rejected explicitly.
	for _, dm := range []string{"staged", "direct", "lan"} {
		resp := requestJSON(t, "/createTask", []task.TaskInDB{{
			TaskInitOption: task.TaskInitOption{
				Bvid: "BV1KX4y1V7sA", Cid: 123, Format: 80, Title: "lan-removed", Owner: "up",
				Cover: "https://example.com/c.jpg", Duration: 1, DownloadType: "merge",
				Audio: "http://example.com/a", Video: "http://example.com/v",
				DeliveryMode: dm,
			},
		}})
		res := decoded(t, resp)
		if res.Success || !strings.Contains(res.Message, "移除局域网") {
			t.Fatalf("deliveryMode=%s should be rejected explicitly, got %+v", dm, res)
		}
	}
}

func TestHealthReportsUnifiedVersionAndFFmpegStatus(t *testing.T) {
	resp := requestJSON(t, "/health", nil)
	if resp.Code != 200 {
		t.Fatalf("health returned %d", resp.Code)
	}
	var payload struct {
		Success bool `json:"success"`
		Data    struct {
			Version string `json:"version"`
			Mode    string `json:"mode"`
			FFmpeg  struct {
				Guidance string `json:"guidance"`
			} `json:"ffmpeg"`
		} `json:"data"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.Success || payload.Data.Mode != "local" || payload.Data.Version != "v2.4.0" || payload.Data.FFmpeg.Guidance == "" {
		t.Fatalf("unexpected health payload: %s", resp.Body.String())
	}
}

func TestDanmakuDownloadAndSidecarDelete(t *testing.T) {
	routerFixture(t)
	item := fixtureTask(t, "done")
	if err := os.WriteFile(item.FilePath(), []byte("stub-mp4"), 0644); err != nil {
		t.Fatal(err)
	}
	assContent := "[Script Info]\nTitle: kamiyadown danmaku\n"
	if err := os.WriteFile(item.SidecarDanmakuPath(), []byte(assContent), 0644); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:8098/downloadDanmaku?id=%d", item.ID), nil)
	rec := httptest.NewRecorder()
	API().ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.String() != assContent {
		t.Fatalf("expected sidecar ass download, got code=%d body=%q", rec.Code, rec.Body.String())
	}

	delReq := httptest.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:8098/deleteTask?id=%d", item.ID), nil)
	delRec := httptest.NewRecorder()
	API().ServeHTTP(delRec, delReq)
	if !decoded(t, delRec).Success {
		t.Fatalf("deleteTask failed: %s", delRec.Body.String())
	}
	if _, err := os.Stat(item.FilePath()); !os.IsNotExist(err) {
		t.Fatalf("expected media file to be deleted with task")
	}
	if _, err := os.Stat(item.SidecarDanmakuPath()); !os.IsNotExist(err) {
		t.Fatalf("expected sidecar .ass to be deleted with task")
	}
}

func TestCreateTaskRetryOnlyFailedAndIdempotent(t *testing.T) {
	routerFixture(t)
	db := util.MustGetDB()
	_, err := db.Exec(`DROP TABLE task;
	CREATE TABLE task(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bvid TEXT NOT NULL,
		cid INTEGER NOT NULL,
		format INTEGER NOT NULL,
		title TEXT NOT NULL,
		owner TEXT NOT NULL,
		cover TEXT NOT NULL,
		status TEXT NOT NULL,
		folder TEXT NOT NULL,
		duration INTEGER NOT NULL,
		download_type TEXT NOT NULL DEFAULT 'merge',
		output_ext TEXT NOT NULL DEFAULT '',
		stream_info TEXT NOT NULL DEFAULT '',
		error_message TEXT NOT NULL DEFAULT '',
		include_danmaku INTEGER NOT NULL DEFAULT 0,
		danmaku_status TEXT NOT NULL DEFAULT '',
		danmaku_count INTEGER NOT NULL DEFAULT 0,
		video_width INTEGER NOT NULL DEFAULT 0,
		video_height INTEGER NOT NULL DEFAULT 0,
		epid INTEGER NOT NULL DEFAULT 0,
		video_codec TEXT NOT NULL DEFAULT '',
		audio_codec TEXT NOT NULL DEFAULT '',
		retry_of INTEGER NOT NULL DEFAULT 0,
		create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	);`)
	if err != nil {
		t.Fatal(err)
	}

	folder, _ := util.GetCurrentFolder(db)
	makeSeed := func(cid int, status task.TaskStatus) *task.Task {
		item := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: cid, Format: 120, Title: fmt.Sprintf("seed-%d", cid),
			Owner: "up", Cover: "https://example.com/c.jpg", Status: status, Folder: folder,
			Duration: 60, DownloadType: "merge", OutputExt: ".mkv", IncludeDanmaku: true,
			Epid: 321, VideoCodec: "avc1.640032", AudioCodec: "ec-3",
		}}}
		if err := item.Create(db); err != nil {
			t.Fatal(err)
		}
		return item
	}
	doneItem := makeSeed(801, "done")
	canceledItem := makeSeed(802, "canceled")
	runningItem := makeSeed(803, "running")
	failedItem := makeSeed(804, "error")

	// 1. Retrying done/canceled/running tasks must create 0 tasks
	nonErrPayload := []task.TaskInDB{
		{TaskInitOption: TaskRetryOptionFrom(doneItem, "http://127.0.0.1:1/a", "http://127.0.0.1:1/v")},
		{TaskInitOption: TaskRetryOptionFrom(canceledItem, "http://127.0.0.1:1/a", "http://127.0.0.1:1/v")},
		{TaskInitOption: TaskRetryOptionFrom(runningItem, "http://127.0.0.1:1/a", "http://127.0.0.1:1/v")},
	}
	resp := requestJSON(t, "/createTask", nonErrPayload)
	res := decoded(t, resp)
	if !res.Success {
		t.Fatalf("expected graceful skip response, got %+v", res)
	}
	var count int
	_ = db.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&count)
	if count != 4 {
		t.Fatalf("expected no new rows for non-error retries, got %d", count)
	}

	// 2. Concurrent retry on failedItem -> exactly 1 created row preserving settings and accurate retryResults
	retryPayload := []task.TaskInDB{
		{TaskInitOption: TaskRetryOptionFrom(failedItem, "http://127.0.0.1:1/a", "http://127.0.0.1:1/v")},
	}
	var wg sync.WaitGroup
	var resMu sync.Mutex
	createdCount := 0
	dupCount := 0
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := requestJSON(t, "/createTask", retryPayload)
			d := decoded(t, r)
			if !d.Success {
				t.Errorf("unexpected error response: %s", r.Body.String())
				return
			}
			var payload struct {
				Created          int `json:"created"`
				SkippedDuplicate int `json:"skippedDuplicate"`
				RetryResults     []struct {
					RetryOf      int64  `json:"retryOf"`
					Outcome      string `json:"outcome"`
					TargetTaskID int64  `json:"targetTaskId"`
				} `json:"retryResults"`
			}
			if raw, err := json.Marshal(d.Data); err == nil {
				_ = json.Unmarshal(raw, &payload)
			}
			if len(payload.RetryResults) != 1 || payload.RetryResults[0].RetryOf != failedItem.ID || payload.RetryResults[0].TargetTaskID <= 0 {
				t.Errorf("expected retryResults with targetTaskId, got %+v", payload)
			}
			resMu.Lock()
			createdCount += payload.Created
			dupCount += payload.SkippedDuplicate
			resMu.Unlock()
		}()
	}
	wg.Wait()
	if createdCount != 1 || dupCount != 3 {
		t.Fatalf("expected created=1 skippedDuplicate=3 across 4 concurrent retries, got created=%d dup=%d", createdCount, dupCount)
	}

	_ = db.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&count)
	if count != 5 {
		t.Fatalf("expected exactly 1 retried row across concurrent calls, got total=%d", count)
	}
	list, err := task.GetTaskList(db, 0, 20)
	if err != nil || len(list) == 0 {
		t.Fatal(err)
	}
	newest := list[0]
	if newest.RetryOf != failedItem.ID || newest.Format != 120 || newest.OutputExt != ".mkv" || !newest.IncludeDanmaku || newest.Epid != 321 || newest.VideoCodec != "avc1.640032" || newest.AudioCodec != "ec-3" {
		t.Fatalf("retried row did not preserve settings: %+v", newest)
	}

	// 3. Canceled task can be deleted via deleteTask
	delResp := requestJSON(t, fmt.Sprintf("/deleteTask?id=%d", canceledItem.ID), nil)
	if !decoded(t, delResp).Success {
		t.Fatalf("expected canceled task deletion to succeed, got %s", delResp.Body.String())
	}
}

func TaskRetryOptionFrom(src *task.Task, audioURL, videoURL string) task.TaskInitOption {
	opt := src.TaskInitOption
	opt.Status = "waiting"
	opt.Audio = audioURL
	opt.Video = videoURL
	opt.RetryOf = src.ID
	return opt
}
