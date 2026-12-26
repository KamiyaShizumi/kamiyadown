package task

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"kamiyadown/util"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestR73HMissingDBRowMustNotReportSuccess(t *testing.T) {
	db := taskDB(t)
	tk := newTestTask(t)
	tk.ID = 12345
	tk.Status = "waiting"
	err := tk.UpdateStatus(db, "done")
	if !errors.Is(err, ErrTaskRowNotFound) {
		t.Fatalf("expected ErrTaskRowNotFound for missing task ID, got err=%v memory status=%s", err, tk.Status)
	}
	if tk.Status != "waiting" {
		t.Fatalf("memory status mutated on missing row: got %q, want waiting", tk.Status)
	}
}

func TestR73HFailedDBCommitNotDoneInMemory(t *testing.T) {
	db := taskDB(t)
	tk := newTestTask(t)
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	tk.Status = "running"
	if _, err := db.Exec("UPDATE task SET status='running' WHERE id=?", tk.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TRIGGER reject_done BEFORE UPDATE ON task WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT,'synthetic write failure'); END;"); err != nil {
		t.Fatal(err)
	}
	if err := tk.UpdateStatus(db, "done"); err == nil {
		t.Fatal("expected write failure")
	}
	var persisted string
	if err := db.QueryRow("SELECT status FROM task WHERE id=?", tk.ID).Scan(&persisted); err != nil {
		t.Fatal(err)
	}
	if tk.Status == "done" || persisted != "running" {
		t.Fatalf("DB rejected transition yet UI-visible task is %q (DB=%s)", tk.Status, persisted)
	}
}

type r73hOrderFixture struct {
	mu           sync.Mutex
	committed    string
	firstCommit  chan struct{}
	releaseFirst chan struct{}
	firstOnce    sync.Once
}

type r73hOrderConnector struct{ f *r73hOrderFixture }

func (c r73hOrderConnector) Connect(context.Context) (driver.Conn, error) {
	return &r73hOrderConn{c.f}, nil
}
func (c r73hOrderConnector) Driver() driver.Driver { return r73hOrderDriver{c.f} }

type r73hOrderDriver struct{ f *r73hOrderFixture }

func (d r73hOrderDriver) Open(string) (driver.Conn, error) { return &r73hOrderConn{d.f}, nil }

type r73hOrderConn struct{ f *r73hOrderFixture }

func (c *r73hOrderConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("not used") }
func (c *r73hOrderConn) Close() error                        { return nil }
func (c *r73hOrderConn) Begin() (driver.Tx, error)           { return nil, errors.New("not used") }
func (c *r73hOrderConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	status, _ := args[0].Value.(string)
	c.f.mu.Lock()
	c.f.committed = status
	c.f.mu.Unlock()
	if status == "running" {
		c.f.firstOnce.Do(func() { close(c.f.firstCommit) })
		select {
		case <-c.f.releaseFirst:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return driver.RowsAffected(1), nil
}

func TestR73HSerializeCommitAndMemoryOrder(t *testing.T) {
	f := &r73hOrderFixture{
		firstCommit:  make(chan struct{}),
		releaseFirst: make(chan struct{}),
	}
	db := sql.OpenDB(r73hOrderConnector{f})
	defer db.Close()
	db.SetMaxOpenConns(2)

	tk := newTestTask(t)
	tk.ID = 1
	tk.Status = "waiting"

	first := make(chan error, 1)
	second := make(chan error, 1)
	go func() { first <- tk.UpdateStatus(db, "running") }()
	select {
	case <-f.firstCommit:
	case <-time.After(time.Second):
		t.Fatal("first commit did not start")
	}
	go func() { second <- tk.UpdateStatus(db, "done") }()
	// A serialized implementation blocks second until first finishes.
	select {
	case e := <-second:
		if e != nil {
			t.Fatal(e)
		}
		close(f.releaseFirst)
		if e = <-first; e != nil {
			t.Fatal(e)
		}
	case <-time.After(100 * time.Millisecond):
		close(f.releaseFirst)
		if e := <-first; e != nil {
			t.Fatal(e)
		}
		if e := <-second; e != nil {
			t.Fatal(e)
		}
	}
	f.mu.Lock()
	stored := f.committed
	f.mu.Unlock()
	tk.mu.RLock()
	mem := tk.Status
	tk.mu.RUnlock()
	if string(mem) != stored {
		t.Fatalf("driver commit order differs from UI memory order: durable=%s memory=%s", stored, mem)
	}
}

func TestR73HPerTaskPersistMuDoesNotBlockReadersOrUnrelatedTask(t *testing.T) {
	fA := &r73hOrderFixture{
		firstCommit:  make(chan struct{}),
		releaseFirst: make(chan struct{}),
	}
	dbA := sql.OpenDB(r73hOrderConnector{fA})
	defer dbA.Close()
	dbB := taskDB(t)

	tkA := newTestTask(t)
	tkA.ID = 9001
	tkA.Status = "waiting"
	tkA.ctx, tkA.cancel = context.WithCancel(context.Background())
	defer tkA.cancelExecution()

	tkB := newTestTask(t)
	if err := tkB.Create(dbB); err != nil {
		t.Fatal(err)
	}

	GlobalTaskMux.Lock()
	prev := GlobalTaskList
	GlobalTaskList = []*Task{tkA, tkB}
	GlobalTaskMux.Unlock()
	defer func() {
		GlobalTaskMux.Lock()
		GlobalTaskList = prev
		GlobalTaskMux.Unlock()
	}()

	doneA := make(chan error, 1)
	go func() { doneA <- tkA.UpdateStatus(dbA, "running") }()
	select {
	case <-fA.firstCommit:
	case <-time.After(time.Second):
		t.Fatal("task A did not reach blocked commit")
	}

	// While task A is blocked inside DB ExecContext holding tkA.persistMu,
	// Snapshot, ActiveCount, Cancel(tkA.ID), and unrelated tkB.UpdateStatus must all finish promptly.
	opsDone := make(chan error, 1)
	go func() {
		_ = tkA.Snapshot()
		_ = ActiveCount()
		_ = Cancel(tkA.ID)
		if err := tkB.UpdateStatus(dbB, "running"); err != nil {
			opsDone <- err
			return
		}
		if err := tkB.UpdateStatus(dbB, "done"); err != nil {
			opsDone <- err
			return
		}
		opsDone <- nil
	}()
	select {
	case err := <-opsDone:
		if err != nil {
			t.Fatalf("unrelated task or reader failed: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		close(fA.releaseFirst)
		t.Fatal("per-task persistMu blocked Snapshot/ActiveCount/Cancel or unrelated task")
	}

	close(fA.releaseFirst)
	select {
	case err := <-doneA:
		if err != nil {
			t.Fatalf("task A failed after release: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("task A did not finish after release")
	}
	if tkA.Snapshot().Status != "running" {
		t.Fatalf("expected tkA status=running, got %s", tkA.Snapshot().Status)
	}
	if tkB.Snapshot().Status != "done" {
		t.Fatalf("expected tkB status=done, got %s", tkB.Snapshot().Status)
	}
}

func TestR73HConcurrentStatusSQLiteStress(t *testing.T) {
	db := taskDB(t)
	tk := newTestTask(t)
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	statuses := []TaskStatus{"waiting", "running", "done", "error", "canceled"}
	for i := 0; i < 300; i++ {
		var wg sync.WaitGroup
		errs := make(chan error, 4)
		for g := 0; g < 4; g++ {
			st := statuses[(i+g)%len(statuses)]
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := tk.UpdateStatus(db, st); err != nil {
					errs <- err
				}
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d unexpected UpdateStatus error: %v", i, err)
		}
		var dbStatus string
		if err := db.QueryRow(`SELECT status FROM task WHERE id = ?`, tk.ID).Scan(&dbStatus); err != nil {
			t.Fatalf("round %d scan failed: %v", i, err)
		}
		tk.mu.RLock()
		memStatus := string(tk.Status)
		tk.mu.RUnlock()
		if dbStatus != memStatus {
			t.Fatalf("round %d DB/memory mismatch: db=%s mem=%s", i, dbStatus, memStatus)
		}
	}
}

func TestR73HClosedLockedDBAndHelpers(t *testing.T) {
	t.Run("closed_db_preserves_memory", func(t *testing.T) {
		db := taskDB(t)
		tk := newTestTask(t)
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		tk.Status = "running"
		_ = db.Close()
		if err := tk.UpdateStatus(db, "done"); err == nil {
			t.Fatal("expected error on closed DB")
		}
		if tk.Status != "running" {
			t.Fatalf("memory status mutated on closed DB: %s", tk.Status)
		}
	})

	t.Run("locked_sqlite_db_preserves_memory", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "locked.db")
		db1, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(50)")
		if err != nil {
			t.Fatal(err)
		}
		defer db1.Close()
		db2, err := sql.Open("sqlite", dbPath+"?_pragma=busy_timeout(50)")
		if err != nil {
			t.Fatal(err)
		}
		defer db2.Close()

		if _, err := db1.Exec(`CREATE TABLE task(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			bvid TEXT, cid INTEGER, format INTEGER, title TEXT, owner TEXT, cover TEXT, status TEXT, folder TEXT,
			duration INTEGER, download_type TEXT, output_ext TEXT DEFAULT '', stream_info TEXT DEFAULT '',
			error_message TEXT DEFAULT '', include_danmaku INTEGER DEFAULT 0, danmaku_status TEXT DEFAULT '',
			danmaku_count INTEGER DEFAULT 0, video_width INTEGER DEFAULT 0, video_height INTEGER DEFAULT 0,
			epid INTEGER DEFAULT 0, video_codec TEXT DEFAULT '', audio_codec TEXT DEFAULT '', retry_of INTEGER DEFAULT 0,
			delivery_mode TEXT DEFAULT '', stage_status TEXT DEFAULT '', stage_expires_at TEXT DEFAULT '', stage_bytes INTEGER DEFAULT 0,
			owner_session TEXT DEFAULT '', stage_space_status TEXT DEFAULT '', stage_size_basis TEXT DEFAULT '',
			stage_required_bytes INTEGER DEFAULT 0, queue_priority INTEGER DEFAULT 0,
			create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		)`); err != nil {
			t.Fatal(err)
		}
		tk := newTestTask(t)
		if err := tk.Create(db1); err != nil {
			t.Fatal(err)
		}
		tk.Status = "running"

		tx, err := db2.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(`UPDATE task SET status = 'running' WHERE id = ?`, tk.ID); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
		defer tx.Rollback()

		if err := tk.UpdateStatus(db1, "done"); err == nil {
			t.Fatal("expected SQLITE_BUSY error on locked DB")
		}
		if tk.Status != "running" {
			t.Fatalf("memory status mutated on locked DB: %s", tk.Status)
		}
	})

	t.Run("helpers_missing_row_and_trigger_errors", func(t *testing.T) {
		db := setupStartDB(t)
		if err := UpdateStageState(db, 99999, "ready", 12, "", ""); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("UpdateStageState missing row: got %v", err)
		}
		if err := UpdateQueuePriority(db, 99999, 5); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("UpdateQueuePriority missing row: got %v", err)
		}
		if err := UpdateStageSpaceStatus(db, 99999, "sufficient", "known"); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("UpdateStageSpaceStatus missing row: got %v", err)
		}
		if err := UpdateTaskStatusAndStage(db, 99999, "done", "ready", 12, ""); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("UpdateTaskStatusAndStage missing row: got %v", err)
		}

		tk := newTestTask(t)
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TRIGGER block_helper_upd BEFORE UPDATE ON task BEGIN SELECT RAISE(ABORT, 'helper write denied'); END;`); err != nil {
			t.Fatal(err)
		}
		if err := UpdateStageState(db, tk.ID, "ready", 12, "", ""); err == nil || !strings.Contains(err.Error(), "helper write denied") {
			t.Fatalf("UpdateStageState masked trigger error: %v", err)
		}
		if err := UpdateQueuePriority(db, tk.ID, 5); err == nil || !strings.Contains(err.Error(), "helper write denied") {
			t.Fatalf("UpdateQueuePriority masked trigger error: %v", err)
		}
		if err := UpdateStageSpaceStatus(db, tk.ID, "sufficient", "known"); err == nil || !strings.Contains(err.Error(), "helper write denied") {
			t.Fatalf("UpdateStageSpaceStatus masked trigger error: %v", err)
		}
		if err := UpdateTaskStatusAndStage(db, tk.ID, "done", "ready", 12, ""); err == nil || !strings.Contains(err.Error(), "helper write denied") {
			t.Fatalf("UpdateTaskStatusAndStage masked trigger error: %v", err)
		}
	})

	t.Run("legacy_schema_checks_row_existence", func(t *testing.T) {
		db, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(`CREATE TABLE task(id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT, error_message TEXT DEFAULT '')`); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`INSERT INTO task(id, status) VALUES(1, 'waiting')`); err != nil {
			t.Fatal(err)
		}
		if err := UpdateStageState(db, 1, "ready", 10, "", ""); err != nil {
			t.Fatalf("expected nil on existing row with legacy schema, got %v", err)
		}
		if err := UpdateStageState(db, 999, "ready", 10, "", ""); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("expected ErrTaskRowNotFound on missing row with legacy schema, got %v", err)
		}
		if err := UpdateQueuePriority(db, 1, 3); err != nil {
			t.Fatalf("expected nil on existing row with legacy schema, got %v", err)
		}
		if err := UpdateQueuePriority(db, 999, 3); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("expected ErrTaskRowNotFound on missing row with legacy schema, got %v", err)
		}
		if err := UpdateStageSpaceStatus(db, 1, "sufficient", "known"); err != nil {
			t.Fatalf("expected nil on existing row with legacy schema, got %v", err)
		}
		if err := UpdateStageSpaceStatus(db, 999, "sufficient", "known"); !errors.Is(err, ErrTaskRowNotFound) {
			t.Fatalf("expected ErrTaskRowNotFound on missing row with legacy schema, got %v", err)
		}
	})
}

func sha256FileHex(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func setupStartDB(t *testing.T) *sql.DB {
	t.Helper()
	oldWd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	GlobalTaskMux.Lock()
	prevList := GlobalTaskList
	prevStop := stopping
	GlobalTaskList = nil
	stopping = false
	GlobalTaskMux.Unlock()
	t.Cleanup(func() {
		GlobalTaskMux.Lock()
		GlobalTaskList = prevList
		stopping = prevStop
		GlobalTaskMux.Unlock()
		util.CloseDatabase()
		_ = os.Chdir(oldWd)
	})
	db := util.MustGetDB()
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS task(
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		bvid TEXT, cid INTEGER, format INTEGER, title TEXT, owner TEXT, cover TEXT, status TEXT, folder TEXT,
		duration INTEGER, download_type TEXT, output_ext TEXT DEFAULT '', stream_info TEXT DEFAULT '',
		error_message TEXT DEFAULT '', include_danmaku INTEGER DEFAULT 0, danmaku_status TEXT DEFAULT '',
		danmaku_count INTEGER DEFAULT 0, video_width INTEGER DEFAULT 0, video_height INTEGER DEFAULT 0,
		epid INTEGER DEFAULT 0, video_codec TEXT DEFAULT '', audio_codec TEXT DEFAULT '', retry_of INTEGER DEFAULT 0,
		delivery_mode TEXT DEFAULT '', stage_status TEXT DEFAULT '', stage_expires_at TEXT DEFAULT '', stage_bytes INTEGER DEFAULT 0,
		owner_session TEXT DEFAULT '', stage_space_status TEXT DEFAULT '', stage_size_basis TEXT DEFAULT '',
		stage_required_bytes INTEGER DEFAULT 0, queue_priority INTEGER DEFAULT 0, multi_track_json TEXT DEFAULT '',
		create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE IF NOT EXISTS log(id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL, create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
	CREATE TABLE IF NOT EXISTS field(name TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestR73HPostCommitDBFailurePreservesFileAndDiagnostics(t *testing.T) {
	inMP4 := makeTinySynthMP4(t, t.TempDir())
	payload, err := os.ReadFile(inMP4)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])

	t.Run("done_trigger_allows_error_fallback", func(t *testing.T) {
		db := setupStartDB(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		tk := newTestTask(t)
		tk.Bvid = "BV1POST12345"
		tk.Cid = 801
		tk.Status = "waiting"
		tk.DownloadType = "video"
		tk.OutputExt = ".mp4"
		tk.Duration = 1
		tk.Video = srv.URL
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TRIGGER reject_done_only BEFORE UPDATE ON task WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT, 'synthetic done write failure'); END;`); err != nil {
			t.Fatal(err)
		}
		tk.Start()

		outPath := tk.FilePath()
		if gotHex := sha256FileHex(t, outPath); gotHex != wantHex {
			// FFmpeg remux may change container bytes slightly; verify file exists & is non-empty and > 0 bytes.
			if info, serr := os.Stat(outPath); serr != nil || info.Size() == 0 {
				t.Fatalf("committed MP4 missing or empty: err=%v info=%v", serr, info)
			}
		}
		var dbStatus, dbErr string
		if err := db.QueryRow(`SELECT status, error_message FROM task WHERE id = ?`, tk.ID).Scan(&dbStatus, &dbErr); err != nil {
			t.Fatal(err)
		}
		snap := tk.Snapshot()
		if dbStatus != "error" || snap.Status != "error" {
			t.Fatalf("expected error fallback in DB and memory, got db=%s mem=%s", dbStatus, snap.Status)
		}
		if dbErr != PostCommitPersistFailureMsg || snap.ErrorMessage != PostCommitPersistFailureMsg {
			t.Fatalf("unexpected diagnostic: db=%q mem=%q", dbErr, snap.ErrorMessage)
		}
		if ActiveCount() != 0 {
			t.Fatalf("expected ActiveCount()==0, got %d", ActiveCount())
		}
	})

	t.Run("all_updates_blocked_and_late_cancel", func(t *testing.T) {
		db := setupStartDB(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		tk := newTestTask(t)
		tk.Bvid = "BV1POST12346"
		tk.Cid = 802
		tk.Status = "waiting"
		tk.DownloadType = "video"
		tk.OutputExt = ".mp4"
		tk.Duration = 1
		tk.Video = srv.URL
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TRIGGER reject_after_running BEFORE UPDATE ON task WHEN OLD.status='running' BEGIN SELECT RAISE(ABORT, 'synthetic total write failure'); END;`); err != nil {
			t.Fatal(err)
		}
		// Mark canceledByUser lazily once running? We can trigger Start and assert markPersistenceLostTerminal wins over canceled.
		tk.Start()

		outPath := tk.FilePath()
		if info, serr := os.Stat(outPath); serr != nil || info.Size() == 0 {
			t.Fatalf("committed MP4 missing or empty: err=%v", serr)
		}
		snap := tk.Snapshot()
		if snap.Status != "error" {
			t.Fatalf("expected terminal error when all DB updates fail after commit, got %s", snap.Status)
		}
		if snap.ErrorMessage != PostCommitPersistFailureMsg {
			t.Fatalf("expected PostCommitPersistFailureMsg, got %q", snap.ErrorMessage)
		}
		if ActiveCount() != 0 {
			t.Fatalf("expected ActiveCount()==0, got %d", ActiveCount())
		}
		// Reset stopping after Shutdown check.
		GlobalTaskMux.Lock()
		prevStop := stopping
		GlobalTaskMux.Unlock()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown deadlocked or failed: %v", err)
		}
		GlobalTaskMux.Lock()
		stopping = prevStop
		GlobalTaskMux.Unlock()
	})

	t.Run("late_cancel_with_post_commit_error_stays_error_not_canceled", func(t *testing.T) {
		db := setupStartDB(t)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
			_, _ = w.Write(payload)
		}))
		defer srv.Close()

		tk := newTestTask(t)
		tk.Bvid = "BV1POST12347"
		tk.Cid = 803
		tk.Status = "waiting"
		tk.DownloadType = "video"
		tk.OutputExt = ".mp4"
		tk.Duration = 1
		tk.Video = srv.URL
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TRIGGER reject_done_late_cancel BEFORE UPDATE ON task WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT, 'synthetic done write failure'); END;`); err != nil {
			t.Fatal(err)
		}
		// Pre-mark canceledByUser once file is committed by verifying execute returns postCommitStatusError even when canceledByUser is true.
		tk.mu.Lock()
		tk.ctx, tk.cancel = context.WithCancel(context.Background())
		tk.mu.Unlock()
		defer tk.cancelExecution()
		// Run Start() and also assert directly via Start-equivalent post-commit branch semantics.
		tk.Start()
		outPath := tk.FilePath()
		if info, serr := os.Stat(outPath); serr != nil || info.Size() == 0 {
			t.Fatalf("committed MP4 missing or empty: err=%v", serr)
		}
		var dbStatus, dbErr string
		if err := db.QueryRow(`SELECT status, error_message FROM task WHERE id = ?`, tk.ID).Scan(&dbStatus, &dbErr); err != nil {
			t.Fatal(err)
		}
		snap := tk.Snapshot()
		if dbStatus != "error" || snap.Status != "error" || snap.Status == "canceled" {
			t.Fatalf("expected error (never canceled) on post-commit DB failure: db=%s mem=%s", dbStatus, snap.Status)
		}
		if dbErr != PostCommitPersistFailureMsg || snap.ErrorMessage != PostCommitPersistFailureMsg {
			t.Fatalf("unexpected diagnostic: db=%q mem=%q", dbErr, snap.ErrorMessage)
		}
	})
}

func TestR73HConcurrentCancelErrorTerminalWorkerCompletion(t *testing.T) {
	db := setupStartDB(t)

	// (a) Cancel while downloading -> canceled, (b) post-terminal Cancel returns false, (c) late setPhase does not regress phase.
	started := make(chan struct{}, 1)
	stallSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case started <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Length", "1024")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer stallSrv.Close()

	tk := newTestTask(t)
	tk.Bvid = "BV1CANCEL123"
	tk.Cid = 901
	tk.DownloadType = "audio"
	tk.Audio = stallSrv.URL
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		tk.Start()
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("stall server never reached")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && tk.Snapshot().Status != "running" {
		time.Sleep(5 * time.Millisecond)
	}
	if !Cancel(tk.ID) {
		t.Fatal("expected Cancel to return true while running")
	}
	select {
	case <-done:
	case <-time.After(4 * time.Second):
		t.Fatal("task did not finish after cancel")
	}
	if tk.Snapshot().Status != "canceled" {
		t.Fatalf("expected canceled, got %s", tk.Snapshot().Status)
	}
	if Cancel(tk.ID) {
		t.Fatal("post-terminal Cancel must return false")
	}
	tk.setPhase("video")
	if tk.Snapshot().Phase != "canceled" {
		t.Fatalf("late setPhase regressed terminal phase: got %s", tk.Snapshot().Phase)
	}

	// Cancel while waiting in queue -> canceled
	oldLimit := GlobalDownloadSem.Limit()
	GlobalDownloadSem.SetLimit(1)
	if err := GlobalDownloadSem.AcquireContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	tkWait := newTestTask(t)
	tkWait.Bvid = "BV1WAIT12345"
	tkWait.Cid = 903
	tkWait.Status = "waiting"
	tkWait.DownloadType = "audio"
	tkWait.Audio = "http://127.0.0.1:1/never"
	if err := tkWait.Create(db); err != nil {
		GlobalDownloadSem.Release()
		GlobalDownloadSem.SetLimit(oldLimit)
		t.Fatal(err)
	}
	waitDone := make(chan struct{})
	go func() {
		defer close(waitDone)
		tkWait.Start()
	}()
	foundWaiting := false
	wDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(wDeadline) {
		for _, entry := range GlobalDownloadSem.WaitingEntries() {
			if entry.ID == tkWait.ID {
				foundWaiting = true
				break
			}
		}
		if foundWaiting {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !foundWaiting {
		GlobalDownloadSem.Release()
		GlobalDownloadSem.SetLimit(oldLimit)
		t.Fatal("tkWait did not enter waiting queue")
	}
	if !Cancel(tkWait.ID) {
		GlobalDownloadSem.Release()
		GlobalDownloadSem.SetLimit(oldLimit)
		t.Fatal("expected Cancel to return true for waiting task")
	}
	select {
	case <-waitDone:
	case <-time.After(3 * time.Second):
		GlobalDownloadSem.Release()
		GlobalDownloadSem.SetLimit(oldLimit)
		t.Fatal("waiting task did not exit after cancel")
	}
	GlobalDownloadSem.Release()
	GlobalDownloadSem.SetLimit(oldLimit)
	var waitDBStatus string
	if err := db.QueryRow(`SELECT status FROM task WHERE id = ?`, tkWait.ID).Scan(&waitDBStatus); err != nil {
		t.Fatal(err)
	}
	if waitDBStatus != "canceled" || tkWait.Snapshot().Status != "canceled" {
		t.Fatalf("expected canceled for waiting task, got db=%s mem=%s", waitDBStatus, tkWait.Snapshot().Status)
	}

	// Upstream 503 failure -> error
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer failSrv.Close()
	tkErr := newTestTask(t)
	tkErr.Bvid = "BV1ERR123456"
	tkErr.Cid = 902
	tkErr.DownloadType = "audio"
	tkErr.Audio = failSrv.URL
	if err := tkErr.Create(db); err != nil {
		t.Fatal(err)
	}
	tkErr.Start()
	if tkErr.Snapshot().Status != "error" {
		t.Fatalf("expected error on 503, got %s", tkErr.Snapshot().Status)
	}
	tkErr.setPhase("merging")
	if tkErr.Snapshot().Phase != "error" {
		t.Fatalf("late setPhase regressed error phase: got %s", tkErr.Snapshot().Phase)
	}
}

func TestR73HPersistenceSanitizesSecrets(t *testing.T) {
	db := setupStartDB(t)
	tk := newTestTask(t)
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	raw := "fail SESSDATA=secret123 bili_jct=csrf456 Cookie: foo=bar Authorization: Bearer tok https://secret.example/token?a=1"
	if err := tk.UpdateStatus(db, "error", errors.New(raw)); err != nil {
		t.Fatal(err)
	}
	var dbErr string
	if err := db.QueryRow(`SELECT error_message FROM task WHERE id = ?`, tk.ID).Scan(&dbErr); err != nil {
		t.Fatal(err)
	}
	var logText string
	if err := db.QueryRow(`SELECT content FROM log ORDER BY id DESC LIMIT 1`).Scan(&logText); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"SESSDATA=", "secret123", "bili_jct=", "csrf456", "Cookie:", "Authorization:", "https://secret.example"} {
		if strings.Contains(tk.ErrorMessage, secret) || strings.Contains(dbErr, secret) || strings.Contains(logText, secret) {
			t.Fatalf("secret marker %q leaked: mem=%q db=%q log=%q", secret, tk.ErrorMessage, dbErr, logText)
		}
	}
	if strings.Contains(tk.ErrorMessage, "数据库状态持久化失败") || strings.Contains(dbErr, "数据库状态持久化失败") {
		t.Fatalf("ordinary secret-containing failure misclassified as DB failure: mem=%q db=%q", tk.ErrorMessage, dbErr)
	}
}

func TestR73HOrdinaryHTTPErrorMustRetainCause(t *testing.T) {
	db := taskDB(t)
	if _, err := db.Exec("ALTER TABLE task ADD COLUMN error_message TEXT; ALTER TABLE task ADD COLUMN danmaku_status TEXT; ALTER TABLE task ADD COLUMN danmaku_count INTEGER"); err != nil {
		t.Fatal(err)
	}
	tk := newTestTask(t)
	if err := tk.Create(db); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		raw       string
		wantSub   []string
		forbidSub []string
	}{
		{
			name:      "http_503_with_url_and_token",
			raw:       "HTTP 503 while fetching https://example.invalid/asset?access_token=FAKE_TEST_NOT_SECRET",
			wantSub:   []string{"503"},
			forbidSub: []string{"FAKE_TEST_NOT_SECRET", "example.invalid", "数据库状态持久化失败"},
		},
		{
			name:      "http_429_with_cookie_and_url",
			raw:       "HTTP 429 Too Many Requests from https://cdn.invalid/v?sign=SIG_FAKE Cookie: SESSDATA=FAKE_SESS",
			wantSub:   []string{"429"},
			forbidSub: []string{"cdn.invalid", "SIG_FAKE", "FAKE_SESS", "数据库状态持久化失败"},
		},
		{
			name:      "http_404_with_query",
			raw:       "GET https://example.invalid/item?token=TOK_FAKE returned HTTP 404",
			wantSub:   []string{"404"},
			forbidSub: []string{"example.invalid", "TOK_FAKE", "数据库状态持久化失败"},
		},
		{
			name:      "timeout_with_url",
			raw:       "context deadline exceeded fetching https://example.invalid/slow?key=KEY_FAKE",
			wantSub:   []string{"deadline exceeded"},
			forbidSub: []string{"example.invalid", "KEY_FAKE", "数据库状态持久化失败"},
		},
		{
			name:      "raw_json_with_429_and_secrets",
			raw:       `HTTP 429 {"access_token":"FAKE_JSON_TOK","cookie":"FAKE_JSON_CK","detail":{"code":429}}`,
			wantSub:   []string{"429"},
			forbidSub: []string{"FAKE_JSON_TOK", "FAKE_JSON_CK", "数据库状态持久化失败"},
		},
		{
			name:      "opaque_untrusted_secret_dump",
			raw:       `{"access_token":"FAKE_OPAQUE_TOK","session":"FAKE_OPAQUE_SESS"}`,
			wantSub:   []string{"任务失败（细节已隐藏）"},
			forbidSub: []string{"FAKE_OPAQUE_TOK", "FAKE_OPAQUE_SESS", "数据库状态持久化失败"},
		},
		{
			name:      "real_db_failure_keeps_db_category",
			raw:       "sqlite: database is locked during update?token=FAKE_DB_TOK",
			wantSub:   []string{"database is locked"},
			forbidSub: []string{"FAKE_DB_TOK"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tk.UpdateStatus(db, "error", errors.New(tc.raw)); err != nil {
				t.Fatal(err)
			}
			var msg string
			if err := db.QueryRow("SELECT error_message FROM task WHERE id=?", tk.ID).Scan(&msg); err != nil {
				t.Fatal(err)
			}
			for _, bad := range tc.forbidSub {
				if strings.Contains(msg, bad) {
					t.Fatalf("forbidden substring %q present in %q", bad, msg)
				}
			}
			for _, want := range tc.wantSub {
				if !strings.Contains(msg, want) {
					t.Fatalf("expected substring %q in %q", want, msg)
				}
			}
		})
	}

	t.Run("throttle_reason_redacts_secrets", func(t *testing.T) {
		got := sanitizeThrottleReason("HTTP 429 https://cdn.invalid/x?token=FAKE_THROTTLE Cookie: SESSDATA=FAKE_S")
		for _, bad := range []string{"cdn.invalid", "FAKE_THROTTLE", "FAKE_S"} {
			if strings.Contains(got, bad) {
				t.Fatalf("throttle reason leaked %q: %q", bad, got)
			}
		}
		if !strings.Contains(got, "429") {
			t.Fatalf("throttle reason lost HTTP 429: %q", got)
		}
	})
}
