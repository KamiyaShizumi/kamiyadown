package lan

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kamiyadown/task"
	_ "modernc.org/sqlite"
)

func setupRecoveryTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "rec.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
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
		CREATE TABLE lan_task_recovery(
			task_id INTEGER PRIMARY KEY NOT NULL, token_hash TEXT NOT NULL DEFAULT '', hint TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, last_used_at TEXT NOT NULL DEFAULT '', revoked_at TEXT NOT NULL DEFAULT ''
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestSingleTaskRecoveryIssueRotateRevokeAndIsolation(t *testing.T) {
	db := setupRecoveryTestDB(t)
	now := time.Now().UTC()

	mkTask := func(cid int, title, owner string) *task.Task {
		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: cid, Format: 80, Title: title, Owner: "up", Cover: "https://example.com/c.jpg",
			Status: "done", Folder: t.TempDir(), Duration: 10, DownloadType: "merge", OutputExt: ".mp4",
			DeliveryMode: "staged", StageStatus: "ready", OwnerSession: owner,
		}}}
		if err := tk.Create(db); err != nil {
			t.Fatal(err)
		}
		return tk
	}

	t1 := mkTask(1, "task-one", "sess-a")
	t2 := mkTask(2, "task-two", "sess-a")
	tHost := mkTask(3, "host-task", "")

	// Issue recovery code for t1.
	issue1, err := IssueTaskRecovery(db, t1.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(issue1.Code, "KMR-") || !strings.HasPrefix(issue1.Hint, "…") {
		t.Fatalf("unexpected issue format: %+v", issue1)
	}

	// Verify DB stores ONLY SHA-256 hash, never plaintext code.
	var storedHash string
	if err := db.QueryRow(`SELECT token_hash FROM lan_task_recovery WHERE task_id = ?`, t1.ID).Scan(&storedHash); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(storedHash, "KMR") || storedHash == issue1.Code || len(storedHash) != 64 {
		t.Fatalf("expected 64-char sha256 hash in DB, got %q", storedHash)
	}

	// Recover into sess-b using lowercase, unhyphenated paste.
	pasted := strings.ToLower(strings.ReplaceAll(issue1.Code, "-", ""))
	recovered, err := RecoverTaskByCode(db, pasted, "sess-b", now.Add(time.Minute))
	if err != nil {
		t.Fatalf("expected recover success, got %v", err)
	}
	if recovered.ID != t1.ID || recovered.OwnerSession != "sess-b" {
		t.Fatalf("unexpected recovered task: %+v", recovered)
	}

	// Sibling task t2 MUST remain bound to sess-a.
	checkT2, err := task.GetTask(db, int(t2.ID))
	if err != nil || checkT2.OwnerSession != "sess-a" {
		t.Fatalf("sibling task owner changed unexpectedly: %+v err=%v", checkT2, err)
	}

	// Rotate invalidates issue1 immediately; issue2 works.
	issue2, err := IssueTaskRecovery(db, t1.ID, now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverTaskByCode(db, issue1.Code, "sess-c", now.Add(3*time.Minute)); err != ErrInvalidRecoveryCode {
		t.Fatalf("expected old rotated code rejected, got %v", err)
	}
	if _, err := RecoverTaskByCode(db, issue2.Code, "sess-c", now.Add(3*time.Minute)); err != nil {
		t.Fatalf("expected new rotated code accepted, got %v", err)
	}

	// Revoke clears hash and rejects future recovery attempts.
	if err := RevokeTaskRecovery(db, t1.ID, now.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverTaskByCode(db, issue2.Code, "sess-d", now.Add(5*time.Minute)); err != ErrInvalidRecoveryCode {
		t.Fatalf("expected revoked code rejected, got %v", err)
	}

	// Host-local task cannot be recovered even if a recovery row exists.
	hostIssue, err := IssueTaskRecovery(db, tHost.ID, now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverTaskByCode(db, hostIssue.Code, "sess-x", now.Add(6*time.Minute)); err != ErrInvalidRecoveryCode {
		t.Fatalf("expected host-local task rejected from LAN recovery, got %v", err)
	}
}
