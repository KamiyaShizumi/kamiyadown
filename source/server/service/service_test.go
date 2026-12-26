package service_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamiyadown/service"
	"kamiyadown/task"
	_ "modernc.org/sqlite"
)

func TestRollingLoggerBoundsDiskUsage(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "service.log")
	rl, err := service.NewRollingLogger(logPath, 128, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer rl.Close()

	line := strings.Repeat("A", 60) + "\n"
	for i := 0; i < 20; i++ {
		if _, err := rl.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 3 { // service.log + .1 + .2
		t.Fatalf("expected at most 3 log files, got %d", len(entries))
	}
	if _, err := os.Stat(logPath + ".3"); !os.IsNotExist(err) {
		t.Fatalf("expected backup .3 not to exist")
	}
}

func TestRecoverPersistedTasksLegacyLANDoubleMigrationIdempotent(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "legacy.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	_, err = db.Exec(`
		CREATE TABLE task(
			id INTEGER PRIMARY KEY AUTOINCREMENT, bvid TEXT NOT NULL, cid INTEGER NOT NULL, format INTEGER NOT NULL,
			title TEXT NOT NULL, owner TEXT NOT NULL, cover TEXT NOT NULL, status TEXT NOT NULL, folder TEXT NOT NULL,
			duration INTEGER NOT NULL, download_type TEXT NOT NULL DEFAULT 'merge', output_ext TEXT NOT NULL DEFAULT '.mp4',
			stream_info TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', include_danmaku INTEGER NOT NULL DEFAULT 0,
			danmaku_status TEXT NOT NULL DEFAULT '', danmaku_count INTEGER NOT NULL DEFAULT 0, video_width INTEGER NOT NULL DEFAULT 0,
			video_height INTEGER NOT NULL DEFAULT 0, epid INTEGER NOT NULL DEFAULT 0, video_codec TEXT NOT NULL DEFAULT '',
			audio_codec TEXT NOT NULL DEFAULT '', retry_of INTEGER NOT NULL DEFAULT 0,
			delivery_mode TEXT NOT NULL DEFAULT '', stage_status TEXT NOT NULL DEFAULT '', stage_expires_at TEXT NOT NULL DEFAULT '',
			stage_bytes INTEGER NOT NULL DEFAULT 0, owner_session TEXT NOT NULL DEFAULT '', create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE lan_session(id TEXT PRIMARY KEY NOT NULL, token_hash TEXT NOT NULL);
		CREATE TABLE lan_claim(code TEXT PRIMARY KEY NOT NULL, task_id INTEGER NOT NULL);
	`)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Completed local task with file on disk -> MUST remain done and file intact.
	tDoneLocal := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 1, Format: 80, Title: "done-local", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "done", Folder: dir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
		DeliveryMode: "local",
	}}}
	if err := tDoneLocal.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tDoneLocal.FilePath(), []byte("LOCAL_MEDIA"), 0600); err != nil {
		t.Fatal(err)
	}

	// 2. Waiting local task -> interrupted error (retryable).
	tWaitLocal := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 2, Format: 80, Title: "wait-local", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: dir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
		DeliveryMode: "local",
	}}}
	if err := tWaitLocal.Create(db); err != nil {
		t.Fatal(err)
	}

	// 3. Running legacy staged task -> frozen as error/legacy_removed, never deleted or re-triggered.
	tStaged := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 3, Format: 80, Title: "staged-run", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "running", Folder: dir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
		DeliveryMode: "staged", StageStatus: "staging",
	}}}
	if err := tStaged.Create(db); err != nil {
		t.Fatal(err)
	}

	// 4. Waiting legacy direct task -> frozen as error/legacy_removed.
	tDirect := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 4, Format: 80, Title: "direct-wait", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: dir, Duration: 10, DownloadType: "audio", OutputExt: ".m4a",
		DeliveryMode: "direct", StageStatus: "awaiting_claim",
	}}}
	if err := tDirect.Create(db); err != nil {
		t.Fatal(err)
	}

	// First recovery pass.
	rep1, err := service.RecoverPersistedTasks(db, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if rep1.LegacyLANCount != 2 || rep1.InterruptedLocalCount != 1 {
		t.Fatalf("unexpected first recovery report: %+v", rep1)
	}

	// Second recovery pass must be idempotent (0 changes, all 4 rows preserved).
	rep2, err := service.RecoverPersistedTasks(db, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if rep2.LegacyLANCount != 0 || rep2.InterruptedLocalCount != 0 {
		t.Fatalf("second recovery was not idempotent: %+v", rep2)
	}

	var totalRows int
	if err := db.QueryRow(`SELECT COUNT(*) FROM task`).Scan(&totalRows); err != nil || totalRows != 4 {
		t.Fatalf("expected all 4 historical tasks preserved, got %d (err=%v)", totalRows, err)
	}
	var doneStatus string
	_ = db.QueryRow(`SELECT status FROM task WHERE id = ?`, tDoneLocal.ID).Scan(&doneStatus)
	if doneStatus != "done" {
		t.Fatalf("done local task altered: %s", doneStatus)
	}
	if data, rerr := os.ReadFile(tDoneLocal.FilePath()); rerr != nil || string(data) != "LOCAL_MEDIA" {
		t.Fatalf("done local file altered: %v %q", rerr, string(data))
	}
	var stageStatus string
	_ = db.QueryRow(`SELECT stage_status FROM task WHERE id = ?`, tStaged.ID).Scan(&stageStatus)
	if stageStatus != "legacy_removed" {
		t.Fatalf("expected staged row frozen as legacy_removed, got %s", stageStatus)
	}
}

func TestFileLockMutualExclusion(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "service.mutex")
	l1, ok, err := service.TryAcquireFileLock(lockPath)
	if err != nil || !ok || l1 == nil {
		t.Fatalf("first lock acquire failed: ok=%v err=%v", ok, err)
	}
	l2, ok2, err2 := service.TryAcquireFileLock(lockPath)
	if err2 != nil || ok2 || l2 != nil {
		t.Fatalf("second lock must fail while held: ok=%v err=%v", ok2, err2)
	}
	if err := l1.Release(); err != nil {
		t.Fatal(err)
	}
	l3, ok3, err3 := service.TryAcquireFileLock(lockPath)
	if err3 != nil || !ok3 || l3 == nil {
		t.Fatalf("lock after release failed: ok=%v err=%v", ok3, err3)
	}
	_ = l3.Release()
}
