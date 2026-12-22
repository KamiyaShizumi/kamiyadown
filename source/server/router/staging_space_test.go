package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/lan"
	"kamiyadown/task"
	"kamiyadown/util"
)

func setupStagingSpaceRouterFixture(t *testing.T) string {
	t.Helper()
	lanRouterFixture(t)
	db := util.MustGetDB()
	for _, ddl := range []string{
		`ALTER TABLE task ADD COLUMN owner_session TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE task ADD COLUMN stage_space_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE task ADD COLUMN stage_size_basis TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE task ADD COLUMN stage_required_bytes INTEGER NOT NULL DEFAULT 0`,
		`CREATE TABLE IF NOT EXISTS lan_session(
			id TEXT PRIMARY KEY NOT NULL, token_hash TEXT NOT NULL, csrf_token TEXT NOT NULL,
			remote_ip TEXT NOT NULL, label TEXT NOT NULL DEFAULT '', expires_at TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_seen TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`,
	} {
		if _, err := db.Exec(ddl); err != nil && !strings.Contains(err.Error(), "duplicate column") {
			t.Fatal(err)
		}
	}
	folder, err := util.GetCurrentFolder(db)
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestLANStagingSpaceCheckAuthAndNoHostLeak(t *testing.T) {
	dir := setupStagingSpaceRouterFixture(t)
	db := util.MustGetDB()

	restore := lan.SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
		return 10 * 1024 * 1024, nil
	})
	defer restore()
	lan.GlobalStagingReservations.ResetForTest()

	handler := LANWorkbenchAPI()
	body := `{"items":[{"knownBytes":3145728,"downloadType":"merge","outputExt":".mp4"}]}`

	// 1. Unauthenticated request must return 401.
	req := httptest.NewRequest(http.MethodPost, "/workbench/staging/check", strings.NewReader(body))
	req.RemoteAddr = "192.168.10.20:12345"
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauthenticated, got %d: %s", rr.Code, rr.Body.String())
	}

	// 2. Authenticated session without CSRF must return 403.
	sess, rawTok, err := lan.GlobalManager.CreateLANSession(db, "192.168.10.20:12345", "iPad", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/workbench/staging/check", strings.NewReader(body))
	req.RemoteAddr = "192.168.10.20:12345"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: rawTok})
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 missing CSRF, got %d: %s", rr.Code, rr.Body.String())
	}

	// 3. Authenticated session + valid CSRF returns 200 with zero host path leakage.
	req = httptest.NewRequest(http.MethodPost, "/workbench/staging/check", strings.NewReader(body))
	req.RemoteAddr = "192.168.10.20:12345"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: rawTok})
	req.Header.Set(lanCSRFHeader, sess.CSRFToken)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	respText := rr.Body.String()
	if strings.Contains(respText, dir) || strings.Contains(respText, ":\\") || strings.Contains(respText, ".kamiyadown-staging") {
		t.Fatalf("LAN staging check leaked host path: %s", respText)
	}
	var parsed struct {
		Success bool                       `json:"success"`
		Data    lan.StagingSpaceAssessment `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if !parsed.Success || parsed.Data.Status != lan.SpaceStatusSufficient {
		t.Fatalf("unexpected response: %+v", parsed)
	}

	// 4. Loopback-only admin endpoint remains forbidden on LAN facade.
	req = httptest.NewRequest(http.MethodPost, "/lan/stage/clean", strings.NewReader(`{"expired":true}`))
	req.RemoteAddr = "192.168.10.20:12345"
	req.AddCookie(&http.Cookie{Name: lan.LANSessionCookieName, Value: rawTok})
	req.Header.Set(lanCSRFHeader, sess.CSRFToken)
	rr = httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected admin endpoint 403 on LAN facade, got %d", rr.Code)
	}
}

func TestConcurrentStagedReservationPreventsDoubleCount(t *testing.T) {
	dir := setupStagingSpaceRouterFixture(t)

	restore := lan.SetDiskFreeSpaceProviderForTest(func(string) (int64, error) {
		return 10 * 1024 * 1024, nil
	})
	defer restore()
	lan.GlobalStagingReservations.ResetForTest()

	var okCount atomic.Int32
	var rejectCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			tok, _, _, a, ok := lan.GlobalStagingReservations.TryReserveBatch(dir, 2048, []lan.StagingSpaceItem{{
				KnownBytes:   3 * 1024 * 1024, // peak ~6.15 MiB > half of 10 MiB
				DownloadType: "merge",
				OutputExt:    ".mp4",
			}})
			if ok {
				okCount.Add(1)
				lan.GlobalStagingReservations.CommitBatch(tok, []int64{id})
			} else if a.Status == lan.SpaceStatusInsufficient {
				rejectCount.Add(1)
			}
		}(int64(200 + i))
	}
	wg.Wait()
	if okCount.Load() != 1 || rejectCount.Load() != 1 {
		t.Fatalf("expected exactly 1 allowed and 1 rejected concurrently, got ok=%d reject=%d", okCount.Load(), rejectCount.Load())
	}

	// Verify TaskInDB JSON round-trip preserves space status fields.
	tk := task.TaskInDB{
		TaskInitOption: task.TaskInitOption{
			Bvid:               "BV1KX4y1V7sA",
			DeliveryMode:       "staged",
			StageSpaceStatus:   lan.SpaceStatusTight,
			StageSizeBasis:     lan.SizeBasisEstimated,
			StageRequiredBytes: 123456,
		},
	}
	b, _ := json.Marshal(tk)
	if !bytes.Contains(b, []byte(`"stageSpaceStatus":"tight"`)) || !bytes.Contains(b, []byte(`"stageSizeBasis":"estimated"`)) {
		t.Fatalf("missing space status JSON fields: %s", string(b))
	}
}
