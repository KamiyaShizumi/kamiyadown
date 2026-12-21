package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"kamiyadown/lan"
	"kamiyadown/task"
	"kamiyadown/util"
)

func TestLANWorkbenchFacadeSecurityAndIsolation(t *testing.T) {
	lanRouterFixture(t)
	db := util.MustGetDB()

	// Ensure v5 columns & lan_session table exist in fixture.
	_, _ = db.Exec(`ALTER TABLE task ADD COLUMN owner_session TEXT NOT NULL DEFAULT ''`)
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS lan_session(
		id TEXT PRIMARY KEY NOT NULL, token_hash TEXT NOT NULL, csrf_token TEXT NOT NULL,
		remote_ip TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', expires_at TEXT NOT NULL,
		created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_seen TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	)`)
	if err != nil {
		t.Fatal(err)
	}

	// Setup static SPA dir with index.html.
	staticDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<!doctype html><title>kamiyadown-spa</title>"), 0644); err != nil {
		t.Fatal(err)
	}

	lan.GlobalManager.SetWorkbenchHandlers(LANWorkbenchAPI(), staticDir)
	cfgRes := loopbackRequestJSON(t, "/lan/config", lan.Config{
		Enabled: true, BindIP: "127.0.0.1", Port: 18996, StageTTLHours: 24, StageMaxMB: 512, ClaimTTLMinutes: 30,
	})
	if !decoded(t, cfgRes).Success {
		t.Fatalf("enable LAN failed: %s", cfgRes.Body.String())
	}
	handler := lan.GlobalManager.RoutesForTest("127.0.0.1:18996")

	makeLANReq := func(method, path, remoteIP string, body any, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, "http://127.0.0.1:18996"+path, &buf)
		req.Host = "127.0.0.1:18996"
		req.RemoteAddr = remoteIP + ":50000"
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if csrf != "" {
			req.Header.Set("X-Kamiya-CSRF", csrf)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Root / serves full SPA, /claim still serves claim page.
	rootRec := makeLANReq(http.MethodGet, "/", "192.168.10.20", nil, nil, "")
	if rootRec.Code != http.StatusOK || !strings.Contains(rootRec.Body.String(), "kamiyadown-spa") {
		t.Fatalf("expected SPA at /, got code=%d body=%q", rootRec.Code, rootRec.Body.String())
	}
	claimRec := makeLANReq(http.MethodGet, "/claim", "192.168.10.20", nil, nil, "")
	if claimRec.Code != http.StatusOK || !strings.Contains(claimRec.Body.String(), "kamiyadown") {
		t.Fatalf("expected claim page at /claim, got code=%d", claimRec.Code)
	}

	// 2. Unauthenticated workbench requests get 401.
	if rec := makeLANReq(http.MethodGet, "/api/getTaskList", "192.168.10.20", nil, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/getTaskList, got %d", rec.Code)
	}
	if rec := makeLANReq(http.MethodPost, "/api/createTask", "192.168.10.20", []map[string]any{}, nil, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated /api/createTask, got %d", rec.Code)
	}

	// 3. Consent requires explicit consent:true, sets HttpOnly SameSite=Strict cookie + returns csrfToken.
	badConsent := makeLANReq(http.MethodPost, "/api/workbench/session/consent", "192.168.10.20", map[string]any{"consent": false}, nil, "")
	if badConsent.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when consent=false, got %d", badConsent.Code)
	}
	consentA := makeLANReq(http.MethodPost, "/api/workbench/session/consent", "192.168.10.20", map[string]any{"consent": true, "label": "iPad A"}, nil, "")
	if consentA.Code != http.StatusOK {
		t.Fatalf("expected 200 on consent A, got %d: %s", consentA.Code, consentA.Body.String())
	}
	var cookieA *http.Cookie
	for _, c := range consentA.Result().Cookies() {
		if c.Name == lan.LANSessionCookieName {
			cookieA = c
		}
	}
	if cookieA == nil || !cookieA.HttpOnly || cookieA.SameSite != http.SameSiteStrictMode {
		t.Fatalf("expected HttpOnly SameSite=Strict session cookie, got %+v", cookieA)
	}
	var payloadA struct {
		Data struct {
			SessionID string `json:"sessionId"`
			CSRFToken string `json:"csrfToken"`
		} `json:"data"`
	}
	_ = json.Unmarshal(consentA.Body.Bytes(), &payloadA)
	if payloadA.Data.CSRFToken == "" || payloadA.Data.SessionID == "" {
		t.Fatalf("expected csrfToken and sessionId in consent response")
	}

	// Consent B on another IP.
	consentB := makeLANReq(http.MethodPost, "/api/workbench/session/consent", "192.168.10.21", map[string]any{"consent": true, "label": "Phone B"}, nil, "")
	var cookieB *http.Cookie
	for _, c := range consentB.Result().Cookies() {
		if c.Name == lan.LANSessionCookieName {
			cookieB = c
		}
	}
	var payloadB struct {
		Data struct {
			SessionID string `json:"sessionId"`
			CSRFToken string `json:"csrfToken"`
		} `json:"data"`
	}
	_ = json.Unmarshal(consentB.Body.Bytes(), &payloadB)

	// 4. Missing/wrong CSRF on POST mutation returns 403.
	noCSRF := makeLANReq(http.MethodPost, "/api/createTask", "192.168.10.20", []map[string]any{}, cookieA, "")
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for missing CSRF, got %d", noCSRF.Code)
	}

	// 5. All host admin endpoints return 403 even with valid session + CSRF.
	adminPaths := []struct{ method, path string }{
		{http.MethodGet, "/api/getFields"},
		{http.MethodPost, "/api/saveFields"},
		{http.MethodGet, "/api/getStartup"},
		{http.MethodPost, "/api/setStartup"},
		{http.MethodGet, "/api/lan/status"},
		{http.MethodPost, "/api/lan/config"},
		{http.MethodGet, "/api/lan/devices"},
		{http.MethodPost, "/api/lan/handoff"},
		{http.MethodPost, "/api/lan/stage/clean"},
		{http.MethodPost, "/api/lan/sessions/revoke"},
		{http.MethodGet, "/api/getQRInfo"},
		{http.MethodGet, "/api/getQRStatus"},
		{http.MethodPost, "/api/logout"},
		{http.MethodGet, "/api/showFile?id=1"},
		{http.MethodPost, "/api/quit"},
	}
	for _, ap := range adminPaths {
		rec := makeLANReq(ap.method, ap.path, "192.168.10.20", nil, cookieA, payloadA.Data.CSRFToken)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("admin endpoint %s %s must return 403 on LAN, got %d", ap.method, ap.path, rec.Code)
		}
	}

	// 6. SSRF guard rejects non-Bilibili media/redirect URLs.
	badRedirect := makeLANReq(http.MethodGet, "/api/getRedirectedLocation?url=http://192.168.1.1/", "192.168.10.20", nil, cookieA, "")
	if badRedirect.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-Bilibili redirect, got %d", badRedirect.Code)
	}
	badMedia := makeLANReq(http.MethodPost, "/api/createTask", "192.168.10.20", []map[string]any{{
		"bvid": "BV1KX4y1V7sA", "cid": 11, "format": 80, "title": "ssrf", "owner": "up",
		"cover": "https://example.com/c.jpg", "audio": "http://192.168.1.1/secret", "duration": 10, "downloadType": "audio",
	}}, cookieA, payloadA.Data.CSRFToken)
	if decoded(t, badMedia).Success {
		t.Fatalf("expected non-Bilibili media URL to be rejected on LAN")
	}

	// 7. Session A vs Session B vs Host task isolation + sanitized folder path.
	dlDir, _ := util.GetCurrentFolder(db)
	tkHost := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 1, Format: 80, Title: "host-task", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "done", Folder: dlDir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "local", OwnerSession: "",
	}}}
	tkA := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 2, Format: 80, Title: "session-a-task", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "done", Folder: dlDir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", OwnerSession: payloadA.Data.SessionID,
	}}}
	if err := tkHost.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := tkA.Create(db); err != nil {
		t.Fatal(err)
	}

	listA := makeLANReq(http.MethodGet, "/api/getTaskList", "192.168.10.20", nil, cookieA, "")
	if !strings.Contains(listA.Body.String(), "session-a-task") || strings.Contains(listA.Body.String(), "host-task") {
		t.Fatalf("unexpected task list for A: %s", listA.Body.String())
	}
	if strings.Contains(listA.Body.String(), dlDir) {
		t.Fatalf("LAN task list leaked raw host folder path: %s", listA.Body.String())
	}

	listB := makeLANReq(http.MethodGet, "/api/getTaskList", "192.168.10.21", nil, cookieB, "")
	if strings.Contains(listB.Body.String(), "session-a-task") || strings.Contains(listB.Body.String(), "host-task") {
		t.Fatalf("session B must not see A or host tasks: %s", listB.Body.String())
	}

	// B cannot cancel/delete/download A's task.
	for _, tc := range []struct{ method, path string }{
		{http.MethodPost, "/api/cancelTask?id=" + strconv.FormatInt(tkA.ID, 10)},
		{http.MethodPost, "/api/deleteTask?id=" + strconv.FormatInt(tkA.ID, 10)},
		{http.MethodGet, "/api/saveStaged?id=" + strconv.FormatInt(tkA.ID, 10)},
		{http.MethodGet, "/api/downloadVideo?id=" + strconv.FormatInt(tkA.ID, 10)},
	} {
		rec := makeLANReq(tc.method, tc.path, "192.168.10.21", nil, cookieB, payloadB.Data.CSRFToken)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for cross-session %s %s, got %d", tc.method, tc.path, rec.Code)
		}
	}
}

func TestLANTaskRecoveryCredentialFlowAndSecurity(t *testing.T) {
	lanRouterFixture(t)
	db := util.MustGetDB()

	_, _ = db.Exec(`ALTER TABLE task ADD COLUMN owner_session TEXT NOT NULL DEFAULT ''`)
	for _, ddl := range []string{
		`CREATE TABLE IF NOT EXISTS lan_session(
			id TEXT PRIMARY KEY NOT NULL, token_hash TEXT NOT NULL, csrf_token TEXT NOT NULL,
			remote_ip TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_seen TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE IF NOT EXISTS lan_task_recovery(
			task_id INTEGER PRIMARY KEY NOT NULL, token_hash TEXT NOT NULL DEFAULT '', hint TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_used_at TEXT NOT NULL DEFAULT '', revoked_at TEXT NOT NULL DEFAULT ''
		)`,
	} {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
	}

	staticDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(staticDir, "index.html"), []byte("<!doctype html>"), 0644)
	lan.GlobalManager.SetWorkbenchHandlers(LANWorkbenchAPI(), staticDir)
	cfgRes := loopbackRequestJSON(t, "/lan/config", lan.Config{
		Enabled: true, BindIP: "127.0.0.1", Port: 18995, StageTTLHours: 24, StageMaxMB: 512, ClaimTTLMinutes: 30,
	})
	if !decoded(t, cfgRes).Success {
		t.Fatalf("enable LAN failed: %s", cfgRes.Body.String())
	}
	handler := lan.GlobalManager.RoutesForTest("127.0.0.1:18995")

	req := func(method, path, remoteIP string, body any, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		r := httptest.NewRequest(method, "http://127.0.0.1:18995"+path, &buf)
		r.Host = "127.0.0.1:18995"
		r.RemoteAddr = remoteIP + ":51000"
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if csrf != "" {
			r.Header.Set("X-Kamiya-CSRF", csrf)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	consent := func(ip, label string) (*http.Cookie, string, string) {
		rec := req(http.MethodPost, "/api/workbench/session/consent", ip, map[string]any{"consent": true, "label": label}, nil, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("consent failed: %d %s", rec.Code, rec.Body.String())
		}
		var ck *http.Cookie
		for _, c := range rec.Result().Cookies() {
			if c.Name == lan.LANSessionCookieName {
				ck = c
			}
		}
		var p struct {
			Data struct {
				SessionID string `json:"sessionId"`
				CSRFToken string `json:"csrfToken"`
			} `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &p)
		return ck, p.Data.SessionID, p.Data.CSRFToken
	}

	ckA, sessA, csrfA := consent("192.168.10.30", "Session A")
	ckB, _, csrfB := consent("192.168.10.31", "Session B")

	dlDir, _ := util.GetCurrentFolder(db)
	mkTask := func(cid int, title, owner string) *task.Task {
		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: cid, Format: 80, Title: title, Owner: "up", Cover: "https://example.com/c.jpg",
			Status: "done", Folder: dlDir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
			DeliveryMode: "staged", StageStatus: "ready", OwnerSession: owner,
		}}}
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		return tk
	}
	tkA1 := mkTask(101, "overnight-a1", sessA)
	tkA2 := mkTask(102, "private-a2", sessA)
	_ = mkTask(103, "host-only", "")

	// Session B cannot create/revoke recovery credential for A's task.
	if rec := req(http.MethodPost, "/api/workbench/task/recovery/create", "192.168.10.31", map[string]any{"taskId": tkA1.ID}, ckB, csrfB); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for cross-session recovery create, got %d", rec.Code)
	}

	// Session A creates recovery credential ONLY for tkA1.
	createRec := req(http.MethodPost, "/api/workbench/task/recovery/create", "192.168.10.30", map[string]any{"taskId": tkA1.ID}, ckA, csrfA)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create recovery failed: %d %s", createRec.Code, createRec.Body.String())
	}
	if createRec.Header().Get("Cache-Control") != "no-store" || createRec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("missing no-store/no-referrer headers: cc=%q ref=%q", createRec.Header().Get("Cache-Control"), createRec.Header().Get("Referrer-Policy"))
	}
	var issueResp struct {
		Data lan.TaskRecoveryIssue `json:"data"`
	}
	_ = json.Unmarshal(createRec.Body.Bytes(), &issueResp)
	code := issueResp.Data.Code
	if !strings.HasPrefix(code, "KMR-") {
		t.Fatalf("unexpected recovery code format: %q", code)
	}

	// Status endpoint exposes hint only, never raw secret.
	statusRec := req(http.MethodGet, "/api/workbench/task/recovery/status", "192.168.10.30", nil, ckA, "")
	if strings.Contains(statusRec.Body.String(), code) || !strings.Contains(statusRec.Body.String(), issueResp.Data.Hint) {
		t.Fatalf("recovery status must expose hint only, never code: %s", statusRec.Body.String())
	}

	// Simulate Session A expiring overnight; open brand-new Session C.
	_ = lan.GlobalManager.DeleteLANSession(db, sessA)
	ckC, _, csrfC := consent("192.168.10.32", "Session C")

	// Session C initially sees 0 tasks.
	preList := req(http.MethodGet, "/api/getTaskList", "192.168.10.32", nil, ckC, "")
	if strings.Contains(preList.Body.String(), "overnight-a1") || strings.Contains(preList.Body.String(), "private-a2") {
		t.Fatalf("new session C must start empty: %s", preList.Body.String())
	}

	// Recover ONLY tkA1 into Session C.
	recRes := req(http.MethodPost, "/api/workbench/task/recover", "192.168.10.32", map[string]any{"recoveryCode": code}, ckC, csrfC)
	if recRes.Code != http.StatusOK {
		t.Fatalf("recover failed: %d %s", recRes.Code, recRes.Body.String())
	}
	recBody := recRes.Body.String()
	if !strings.Contains(recBody, "overnight-a1") || strings.Contains(recBody, "private-a2") || strings.Contains(recBody, "host-only") || strings.Contains(recBody, dlDir) || strings.Contains(recBody, code) {
		t.Fatalf("unexpected recover response leakage/scope: %s", recBody)
	}

	// List confirms Session C sees ONLY tkA1.
	postList := req(http.MethodGet, "/api/getTaskList", "192.168.10.32", nil, ckC, "")
	if !strings.Contains(postList.Body.String(), "overnight-a1") || strings.Contains(postList.Body.String(), "private-a2") || strings.Contains(postList.Body.String(), "host-only") {
		t.Fatalf("post-recover list scope wrong: %s", postList.Body.String())
	}

	// Revoke credential from Session C -> Session D must be rejected with 403.
	revRes := req(http.MethodPost, "/api/workbench/task/recovery/revoke", "192.168.10.32", map[string]any{"taskId": tkA1.ID}, ckC, csrfC)
	if revRes.Code != http.StatusOK {
		t.Fatalf("revoke failed: %d %s", revRes.Code, revRes.Body.String())
	}
	ckD, _, csrfD := consent("192.168.10.33", "Session D")
	badRec := req(http.MethodPost, "/api/workbench/task/recover", "192.168.10.33", map[string]any{"recoveryCode": code}, ckD, csrfD)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for revoked recovery code, got %d: %s", badRec.Code, badRec.Body.String())
	}
	_ = tkA2
}
