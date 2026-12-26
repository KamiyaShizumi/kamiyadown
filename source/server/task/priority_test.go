package task

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"kamiyadown/bilibili"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestPrioritizeReordersWaitingTaskWithoutPreemptingRunning(t *testing.T) {
	origLimit := GlobalDownloadSem.Limit()
	SetMaxConcurrentDownloads(1)
	defer SetMaxConcurrentDownloads(origLimit)

	GlobalTaskMux.Lock()
	origList := GlobalTaskList
	GlobalTaskList = nil
	GlobalTaskMux.Unlock()
	defer func() {
		GlobalTaskMux.Lock()
		GlobalTaskList = origList
		GlobalTaskMux.Unlock()
	}()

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
			stage_required_bytes INTEGER NOT NULL DEFAULT 0, queue_priority INTEGER NOT NULL DEFAULT 0,
			create_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
	`); err != nil {
		t.Fatal(err)
	}

	payload := bytes.Repeat([]byte("prio-"), 4000)
	task1Started := make(chan struct{})
	releaseTask1 := make(chan struct{})
	var mu sync.Mutex
	var downloadOrder []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		downloadOrder = append(downloadOrder, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/t1" {
			close(task1Started)
			<-releaseTask1
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	makeTask := func(id int64, path, ownerSess string) *Task {
		ctx, cancel := context.WithCancel(context.Background())
		return &Task{
			TaskInDB: TaskInDB{
				ID: id,
				TaskInitOption: TaskInitOption{
					Bvid:         "BV1KX4y1V7sA",
					Cid:          int(id),
					Title:        fmt.Sprintf("T%d", id),
					Owner:        "合成UP",
					Folder:       dir,
					Status:       "waiting",
					Duration:     1,
					DownloadType: "video",
					OutputExt:    ".mp4",
					Video:        srv.URL + path,
					DeliveryMode: "staged",
					OwnerSession: ownerSess,
				},
			},
			ctx:    ctx,
			cancel: cancel,
		}
	}

	t1 := makeTask(101, "/t1", "sess-a")
	t2 := makeTask(102, "/t2", "sess-a")
	t3 := makeTask(103, "/t3", "sess-b")
	t4 := makeTask(104, "/t4", "sess-a")
	for _, tk := range []*Task{t1, t2, t3, t4} {
		if _, err := db.Exec(`INSERT INTO task(id, bvid, cid, format, title, owner, cover, status, folder, duration, download_type, output_ext, delivery_mode, owner_session) VALUES(?, ?, ?, 80, ?, ?, '', 'waiting', ?, 1, 'video', '.mp4', 'staged', ?)`,
			tk.ID, tk.Bvid, tk.Cid, tk.Title, tk.Owner, tk.Folder, tk.OwnerSession); err != nil {
			t.Fatal(err)
		}
	}

	GlobalTaskMux.Lock()
	GlobalTaskList = []*Task{t1, t2, t3, t4}
	GlobalTaskMux.Unlock()

	var wg sync.WaitGroup
	run := func(tk *Task) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer tk.cancel()
			_ = tk.execute(db, &bilibili.BiliClient{})
		}()
	}

	run(t1)
	<-task1Started
	run(t2)
	run(t3)
	run(t4)

	deadline := time.Now().Add(2 * time.Second)
	for len(GlobalDownloadSem.WaitingEntries()) < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if len(GlobalDownloadSem.WaitingEntries()) != 3 {
		t.Fatalf("expected 3 waiting tasks, got %d", len(GlobalDownloadSem.WaitingEntries()))
	}

	// Cross-session prioritize must be forbidden.
	if _, err := Prioritize(db, 103, "sess-a", true); !errors.Is(err, ErrTaskForbidden) {
		t.Fatalf("expected ErrTaskForbidden for other session task, got %v", err)
	}
	// Promoting running task 101 must fail cleanly.
	if _, err := Prioritize(db, 101, "sess-a", true); err == nil {
		t.Fatal("expected error promoting running task 101")
	}

	// Promote task 104 for sess-a -> relative position must be 1 (ignoring sess-b's task).
	res, err := Prioritize(db, 104, "sess-a", true)
	if err != nil {
		t.Fatalf("Prioritize(104) failed: %v", err)
	}
	if res.QueuePosition != 1 || res.AlreadyFirst || res.QueuePriority <= 0 {
		t.Fatalf("unexpected Prioritize(104) result: %+v", res)
	}
	// Repeat click is idempotent.
	res2, err := Prioritize(db, 104, "sess-a", true)
	if err != nil || !res2.AlreadyFirst || res2.QueuePosition != 1 {
		t.Fatalf("expected idempotent AlreadyFirst, got res=%+v err=%v", res2, err)
	}

	// Verify relative queue positions for sess-a never count sess-b (103).
	sessAList := []TaskInDB{t1.TaskInDB, t2.TaskInDB, t4.TaskInDB}
	ApplyQueuePositions(sessAList)
	if sessAList[2].QueuePosition != 1 || sessAList[1].QueuePosition != 2 || sessAList[0].QueuePosition != 0 {
		t.Fatalf("unexpected relative positions for sess-a: t1=%d t2=%d t4=%d",
			sessAList[0].QueuePosition, sessAList[1].QueuePosition, sessAList[2].QueuePosition)
	}

	// Release task 101; execution must follow [t1, t4, t2, t3] (t1 finished, then promoted t4, then FIFO t2, t3).
	close(releaseTask1)
	wg.Wait()

	// Note: t1..t4 download hits are recorded before merge; check download order slice.
	mu.Lock()
	got := append([]string(nil), downloadOrder...)
	mu.Unlock()
	want := []string{"/t1", "/t4", "/t2", "/t3"}
	if len(got) != len(want) {
		t.Fatalf("unexpected download order len: got=%v want=%v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("unexpected download order: got=%v want=%v", got, want)
		}
	}
}

func TestHoldAndResumeWaitingTask(t *testing.T) {
	origLimit := GlobalDownloadSem.Limit()
	SetMaxConcurrentDownloads(1)
	defer SetMaxConcurrentDownloads(origLimit)

	GlobalTaskMux.Lock()
	origList := GlobalTaskList
	GlobalTaskList = nil
	GlobalTaskMux.Unlock()
	defer func() {
		GlobalTaskMux.Lock()
		GlobalTaskList = origList
		GlobalTaskMux.Unlock()
	}()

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
			stage_required_bytes INTEGER NOT NULL DEFAULT 0, queue_priority INTEGER NOT NULL DEFAULT 0,
			create_at TEXT DEFAULT CURRENT_TIMESTAMP
		);
	`); err != nil {
		t.Fatal(err)
	}

	payload := bytes.Repeat([]byte("hold-"), 4000)
	t1Started := make(chan struct{})
	releaseT1 := make(chan struct{})
	var mu sync.Mutex
	var order []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		order = append(order, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/h1" {
			close(t1Started)
			<-releaseT1
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(payload)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	makeTask := func(id int64, path string) *Task {
		ctx, cancel := context.WithCancel(context.Background())
		return &Task{
			TaskInDB: TaskInDB{
				ID: id,
				TaskInitOption: TaskInitOption{
					Bvid: "BV1KX4y1V7sA", Cid: int(id), Title: fmt.Sprintf("H%d", id),
					Owner: "UP", Folder: dir, Status: "waiting", Duration: 1,
					DownloadType: "video", OutputExt: ".mp4", Video: srv.URL + path,
					DeliveryMode: "staged", OwnerSession: "sess-h",
				},
			},
			ctx: ctx, cancel: cancel,
		}
	}
	t1 := makeTask(201, "/h1")
	t2 := makeTask(202, "/h2")
	t3 := makeTask(203, "/h3")
	for _, tk := range []*Task{t1, t2, t3} {
		if _, err := db.Exec(`INSERT INTO task(id, bvid, cid, format, title, owner, cover, status, folder, duration, download_type, output_ext, delivery_mode, owner_session) VALUES(?, ?, ?, 80, ?, ?, '', 'waiting', ?, 1, 'video', '.mp4', 'staged', ?)`,
			tk.ID, tk.Bvid, tk.Cid, tk.Title, tk.Owner, tk.Folder, tk.OwnerSession); err != nil {
			t.Fatal(err)
		}
	}
	GlobalTaskMux.Lock()
	GlobalTaskList = []*Task{t1, t2, t3}
	GlobalTaskMux.Unlock()

	var wg sync.WaitGroup
	run := func(tk *Task) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer tk.cancel()
			_ = tk.execute(db, &bilibili.BiliClient{})
		}()
	}
	run(t1)
	<-t1Started
	run(t2)
	run(t3)

	deadline := time.Now().Add(2 * time.Second)
	for len(GlobalDownloadSem.WaitingEntries()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	// Cannot hold running task 201.
	if _, err := Hold(201, "sess-h", true); err == nil {
		t.Fatal("must not hold running task 201")
	}
	// Hold waiting task 202 (and repeat idempotently).
	h1, err := Hold(202, "sess-h", true)
	if err != nil || !h1.QueueHeld || h1.AlreadyInState {
		t.Fatalf("unexpected Hold(202): res=%+v err=%v", h1, err)
	}
	h2, err := Hold(202, "sess-h", true)
	if err != nil || !h2.QueueHeld || !h2.AlreadyInState {
		t.Fatalf("expected idempotent Hold(202): res=%+v err=%v", h2, err)
	}

	// Release task 201 -> task 203 runs & finishes while task 202 stays held (0 hits for /h2).
	close(releaseT1)
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(order)
		mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	if len(order) != 2 || order[0] != "/h1" || order[1] != "/h3" {
		t.Fatalf("expected [/h1 /h3] while /h2 held, got %v", order)
	}
	mu.Unlock()

	// Resume task 202 under same task ID -> finishes last.
	if _, err := Resume(202, "sess-h", true); err != nil {
		t.Fatalf("Resume(202) failed: %v", err)
	}
	wg.Wait()
	mu.Lock()
	got := append([]string(nil), order...)
	mu.Unlock()
	if len(got) != 3 || got[0] != "/h1" || got[1] != "/h3" || got[2] != "/h2" {
		t.Fatalf("expected final order [/h1 /h3 /h2], got %v", got)
	}
}
