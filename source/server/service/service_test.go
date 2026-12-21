package service

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamiyadown/task"
	_ "modernc.org/sqlite"
)

func TestRollingLoggerBoundsDiskUsage(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "service.log")
	rl, err := NewRollingLogger(logPath, 128, 2)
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

func TestRecoverPersistedTasks(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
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

	// 1. Completed staged task WITH existing file -> stays ready.
	tReady := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 1, Format: 80, Title: "ready", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "done", Folder: dir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
		DeliveryMode: "staged", StageStatus: "ready", StageBytes: 5,
	}}}
	if err := tReady.Create(db); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tReady.FilePath(), []byte("HELLO"), 0600); err != nil {
		t.Fatal(err)
	}

	// 2. Completed staged task MISSING file -> becomes expired.
	tMissing := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 2, Format: 80, Title: "missing", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "done", Folder: dir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
		DeliveryMode: "staged", StageStatus: "ready", StageBytes: 5,
	}}}
	if err := tMissing.Create(db); err != nil {
		t.Fatal(err)
	}

	// 3. Running staged task -> interrupted retryable error.
	tStagedRun := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 3, Format: 80, Title: "staged-run", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "running", Folder: dir, Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
		DeliveryMode: "staged", StageStatus: "staging",
	}}}
	if err := tStagedRun.Create(db); err != nil {
		t.Fatal(err)
	}

	// 4. Waiting direct task + active claim -> interrupted non-resumable + claim revoked.
	tDirect := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 4, Format: 80, Title: "direct-wait", Owner: "up", Cover: "https://example.com/c.jpg",
		Status: "waiting", Folder: dir, Duration: 10, DownloadType: "audio", OutputExt: ".m4a",
		DeliveryMode: "direct", StageStatus: "awaiting_claim",
	}}}
	if err := tDirect.Create(db); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO lan_claim(code,task_id,mode,status,expires_at,download_token) VALUES('ABCD-1234-EFGH-5678',?,'direct','active','2099-01-01T00:00:00Z','tok')`, tDirect.ID)
	if err != nil {
		t.Fatal(err)
	}

	rep, err := RecoverPersistedTasks(db, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if rep.ReadyStagedCount != 1 || rep.ExpiredStagedCount != 1 || rep.InterruptedStagedCount != 1 || rep.InterruptedDirectCount != 1 {
		t.Fatalf("unexpected recovery report: %+v", rep)
	}

	var claimStatus, claimTok string
	if err := db.QueryRow(`SELECT status, download_token FROM lan_claim WHERE code='ABCD-1234-EFGH-5678'`).Scan(&claimStatus, &claimTok); err != nil {
		t.Fatal(err)
	}
	if claimStatus != "revoked" || claimTok != "" {
		t.Fatalf("expected direct claim revoked and token cleared, got status=%q tok=%q", claimStatus, claimTok)
	}
}
