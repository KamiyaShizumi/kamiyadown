package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kamiyadown/lan"
	"kamiyadown/task"
	"kamiyadown/util"
)

func TestLANPrioritizeTaskAuthOwnershipAndNoLeak(t *testing.T) {
	setupStagingSpaceRouterFixture(t)
	db := util.MustGetDB()
	_, _ = db.Exec(`ALTER TABLE task ADD COLUMN queue_priority INTEGER NOT NULL DEFAULT 0`)

	// Create two sessions.
	sessA, tokA, err := lan.GlobalManager.CreateLANSession(db, "192.168.10.20:10001", "PhoneA", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessB, tokB, err := lan.GlobalManager.CreateLANSession(db, "192.168.10.21:10002", "PhoneB", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	// Insert two tasks owned by A and B.
	tkA := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 1, Format: 80, Title: "A的任务", Owner: "UP", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: t.TempDir(), Duration: 1, DownloadType: "video", DeliveryMode: "staged", OwnerSession: sessA.ID,
	}}}
	tkB := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 2, Format: 80, Title: "B的任务", Owner: "UP", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: t.TempDir(), Duration: 1, DownloadType: "video", DeliveryMode: "staged", OwnerSession: sessB.ID,
	}}}
	if err := task.CreateBatch(db, []*task.Task{tkA, tkB}); err != nil {
		t.Fatal(err)
	}
	task.GlobalTaskMux.Lock()
	orig := task.GlobalTaskList
	task.GlobalTaskList = []*task.Task{tkA, tkB}
	task.GlobalTaskMux.Unlock()
	defer func() {
		task.GlobalTaskMux.Lock()
		task.GlobalTaskList = orig
		task.GlobalTaskMux.Unlock()
	}()

	handler := LANWorkbenchAPI()

	// 1. Unauthenticated -> 401.
	req := httptest.NewRequest(http.MethodPost, "/prioritizeTask?id=1", nil)
	req.RemoteAddr = "192.168.10.20:10001"
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rr.Code)
	}

	// 2. Missing CSRF -> 403.
	req = httptest.NewRequest(http.MethodPost, "/prioritizeTask?id=1", nil)
	req.RemoteAddr = "192.168.10.20:10001"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: tokA})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", rr.Code)
	}

	// 3. Session A cannot prioritize Session B's task -> 403.
	req = httptest.NewRequest(http.MethodPost, "/prioritizeTask?id=2", nil)
	req.RemoteAddr = "192.168.10.20:10001"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: tokA})
	req.Header.Set(lanCSRFHeader, sessA.CSRFToken)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-session task, got %d: %s", rr.Code, rr.Body.String())
	}

	// 4. Session B can prioritize its own task; repeat does not duplicate DB rows.
	req = httptest.NewRequest(http.MethodPost, "/prioritizeTask?id=2", nil)
	req.RemoteAddr = "192.168.10.21:10002"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: tokB})
	req.Header.Set(lanCSRFHeader, sessB.CSRFToken)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var parsed util.Res
	if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil || !parsed.Success {
		t.Fatalf("expected success response, got %s", rr.Body.String())
	}

	// Verify DB row count stayed strictly 2.
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected 2 tasks (no duplicates), got %d (err=%v)", count, err)
	}
	if strings.Contains(rr.Body.String(), sessA.ID) || strings.Contains(rr.Body.String(), "A的任务") {
		t.Fatalf("response leaked other session's task: %s", rr.Body.String())
	}
}

func TestLANHoldResumeAuthAndOwnership(t *testing.T) {
	setupStagingSpaceRouterFixture(t)
	db := util.MustGetDB()
	_, _ = db.Exec(`ALTER TABLE task ADD COLUMN queue_priority INTEGER NOT NULL DEFAULT 0`)

	sessA, tokA, err := lan.GlobalManager.CreateLANSession(db, "192.168.10.22:10001", "PhoneA", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	sessB, tokB, err := lan.GlobalManager.CreateLANSession(db, "192.168.10.23:10002", "PhoneB", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	tkA := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 11, Format: 80, Title: "A等待任务", Owner: "UP", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: t.TempDir(), Duration: 1, DownloadType: "video", DeliveryMode: "staged", OwnerSession: sessA.ID,
	}}}
	tkB := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 12, Format: 80, Title: "B等待任务", Owner: "UP", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: t.TempDir(), Duration: 1, DownloadType: "video", DeliveryMode: "staged", OwnerSession: sessB.ID,
	}}}
	if err := task.CreateBatch(db, []*task.Task{tkA, tkB}); err != nil {
		t.Fatal(err)
	}
	task.GlobalTaskMux.Lock()
	orig := task.GlobalTaskList
	task.GlobalTaskList = []*task.Task{tkA, tkB}
	task.GlobalTaskMux.Unlock()
	defer func() {
		task.GlobalTaskMux.Lock()
		task.GlobalTaskList = orig
		task.GlobalTaskMux.Unlock()
	}()

	handler := LANWorkbenchAPI()

	// Unauthenticated -> 401
	req := httptest.NewRequest(http.MethodPost, "/holdTask?id=1", nil)
	req.RemoteAddr = "192.168.10.22:10001"
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d", rr.Code)
	}
	// Missing CSRF -> 403
	req = httptest.NewRequest(http.MethodPost, "/holdTask?id=1", nil)
	req.RemoteAddr = "192.168.10.22:10001"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: tokA})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without CSRF, got %d", rr.Code)
	}
	// Cross-session hold -> 403
	req = httptest.NewRequest(http.MethodPost, "/holdTask?id=2", nil)
	req.RemoteAddr = "192.168.10.22:10001"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: tokA})
	req.Header.Set(lanCSRFHeader, sessA.CSRFToken)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-session hold, got %d", rr.Code)
	}
	// Cross-session resume -> 403
	req = httptest.NewRequest(http.MethodPost, "/resumeTask?id=1", nil)
	req.RemoteAddr = "192.168.10.23:10002"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: tokB})
	req.Header.Set(lanCSRFHeader, sessB.CSRFToken)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-session resume, got %d", rr.Code)
	}
}
