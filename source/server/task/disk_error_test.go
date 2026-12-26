package task

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

func TestMidWriteENOSPCReleasesOnlyOwnTempAndRetrySucceeds(t *testing.T) {
	payload := bytes.Repeat([]byte("staged-space-check-"), 20000) // ~380 KiB
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])

	var reqCount atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount.Add(1)
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(payload)-1, len(payload)))
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	otherFile := filepath.Join(dir, "other-task-existing.mp4")
	otherContent := []byte("preserve-other-task-file-verbatim")
	if err := os.WriteFile(otherFile, otherContent, 0600); err != nil {
		t.Fatal(err)
	}

	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`
		CREATE TABLE log(id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT, create_at TEXT DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE task(
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			bvid TEXT, cid INTEGER, format INTEGER, title TEXT, owner TEXT, cover TEXT,
			status TEXT, folder TEXT, duration INTEGER, download_type TEXT,
			output_ext TEXT DEFAULT '', stream_info TEXT DEFAULT '', error_message TEXT DEFAULT '',
			include_danmaku INTEGER NOT NULL DEFAULT 0, danmaku_status TEXT NOT NULL DEFAULT '',
			danmaku_count INTEGER NOT NULL DEFAULT 0, video_width INTEGER NOT NULL DEFAULT 0,
			video_height INTEGER NOT NULL DEFAULT 0, epid INTEGER NOT NULL DEFAULT 0,
			video_codec TEXT NOT NULL DEFAULT '', audio_codec TEXT NOT NULL DEFAULT '',
			retry_of INTEGER NOT NULL DEFAULT 0, delivery_mode TEXT NOT NULL DEFAULT '',
			stage_status TEXT NOT NULL DEFAULT '', stage_expires_at TEXT NOT NULL DEFAULT '',
			stage_bytes INTEGER NOT NULL DEFAULT 0, owner_session TEXT NOT NULL DEFAULT '',
			stage_space_status TEXT NOT NULL DEFAULT '', stage_size_basis TEXT NOT NULL DEFAULT '',
			stage_required_bytes INTEGER NOT NULL DEFAULT 0,
			create_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
	`); err != nil {
		t.Fatal(err)
	}

	tk := &Task{TaskInDB: TaskInDB{
		ID: 42,
		TaskInitOption: TaskInitOption{
			Bvid:             "BV1KX4y1V7sA",
			Cid:              999,
			Title:            "空间不足测试",
			Owner:            "合成UP",
			Folder:           dir,
			Status:           "running",
			Duration:         1,
			DownloadType:     "video",
			OutputExt:        ".mp4",
			Video:            srv.URL + "/video.mp4",
			DeliveryMode:     "staged",
			StageStatus:      "staging",
			StageSpaceStatus: "tight",
			StageSizeBasis:   "estimated",
		},
	}}

	if _, err := db.Exec(`INSERT INTO task(id, bvid, cid, format, title, owner, cover, status, folder, duration, download_type, output_ext, delivery_mode, stage_status, stage_space_status, stage_size_basis) VALUES(42, 'BV1KX4y1V7sA', 999, 80, '空间不足测试', '合成UP', '', 'running', ?, 1, 'video', '.mp4', 'staged', 'staging', 'tight', 'estimated')`, dir); err != nil {
		t.Fatal(err)
	}

	// Inject ENOSPC on first WriteAt call.
	var hookHits atomic.Int64
	restoreHook := SetWriteAtHookForTest(func(path string, offset int64, n int) error {
		hookHits.Add(1)
		return syscall.ENOSPC
	})
	execErr := tk.execute(db, &bilibili.BiliClient{})
	restoreHook()

	if execErr == nil {
		t.Fatal("expected ENOSPC error, got nil")
	}
	if !IsDiskFullError(execErr) {
		t.Fatalf("expected IsDiskFullError=true, got %v", execErr)
	}
	// Must fail fast without wasting retries (1 probe request only).
	if reqCount.Load() != 1 {
		t.Fatalf("expected fail-fast with 1 upstream request, got %d", reqCount.Load())
	}
	sanitized := SanitizeDiskFullError(tk.EffectiveDeliveryMode()).Error()
	if strings.Contains(sanitized, dir) || !strings.Contains(sanitized, "主机空间不足") || !strings.Contains(sanitized, "直传") {
		t.Fatalf("unexpected sanitized error: %q", sanitized)
	}

	// Only task 42's temp files may be removed; other file must remain intact.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "42.") {
			t.Fatalf("leftover temp file for failed task 42: %s", e.Name())
		}
	}
	gotOther, err := os.ReadFile(otherFile)
	if err != nil || !bytes.Equal(gotOther, otherContent) {
		t.Fatalf("other task file was altered or removed: err=%v", err)
	}

	// Manual retry after space is freed succeeds with exact content.
	if err := DownloadMediaWithMirrors(&bilibili.BiliClient{}, []string{srv.URL + "/video.mp4"}, tk, "video", 4); err != nil {
		t.Fatalf("manual retry download failed: %v", err)
	}
	gotRetry, err := os.ReadFile(filepath.Join(dir, "42.video"))
	if err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256(gotRetry)
	if hex.EncodeToString(gotSum[:]) != wantHash {
		t.Fatalf("retry SHA-256 mismatch")
	}
	if tk.EffectiveDeliveryMode() != "staged" {
		t.Fatalf("delivery mode silently changed to %q", tk.EffectiveDeliveryMode())
	}
}
