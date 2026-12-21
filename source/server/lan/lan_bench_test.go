package lan

import (
	"bytes"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"kamiyadown/task"
	"kamiyadown/util"
)

func benchLANDB(b *testing.B) (*sql.DB, string) {
	b.Helper()
	util.CloseDatabase()
	root := b.TempDir()
	db, err := util.OpenDatabase(filepath.Join(root, "data.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() {
		GlobalManager.CancelAllStreams()
		GlobalManager.mu.Lock()
		GlobalManager.db = nil
		GlobalManager.claimBaseURL = ""
		GlobalManager.directSources = make(map[int64]DirectSource)
		GlobalManager.mu.Unlock()
		_ = db.Close()
		util.CloseDatabase()
	})
	_, err = db.Exec(`
		CREATE TABLE field(name TEXT PRIMARY KEY NOT NULL, value TEXT);
		CREATE TABLE log(id INTEGER PRIMARY KEY AUTOINCREMENT, content TEXT NOT NULL, create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP);
		CREATE TABLE task(
			id INTEGER PRIMARY KEY AUTOINCREMENT, bvid TEXT NOT NULL, cid INTEGER NOT NULL, format INTEGER NOT NULL,
			title TEXT NOT NULL, owner TEXT NOT NULL, cover TEXT NOT NULL, status TEXT NOT NULL, folder TEXT NOT NULL,
			duration INTEGER NOT NULL, download_type TEXT NOT NULL DEFAULT 'merge', output_ext TEXT NOT NULL DEFAULT '',
			stream_info TEXT NOT NULL DEFAULT '', error_message TEXT NOT NULL DEFAULT '', include_danmaku INTEGER NOT NULL DEFAULT 0,
			danmaku_status TEXT NOT NULL DEFAULT '', danmaku_count INTEGER NOT NULL DEFAULT 0, video_width INTEGER NOT NULL DEFAULT 0,
			video_height INTEGER NOT NULL DEFAULT 0, epid INTEGER NOT NULL DEFAULT 0, video_codec TEXT NOT NULL DEFAULT '',
			audio_codec TEXT NOT NULL DEFAULT '', retry_of INTEGER NOT NULL DEFAULT 0,
			delivery_mode TEXT NOT NULL DEFAULT '', stage_status TEXT NOT NULL DEFAULT '', stage_expires_at TEXT NOT NULL DEFAULT '', stage_bytes INTEGER NOT NULL DEFAULT 0,
			create_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE lan_claim(
			code TEXT PRIMARY KEY NOT NULL, task_id INTEGER NOT NULL, mode TEXT NOT NULL, status TEXT NOT NULL DEFAULT 'active',
			expires_at TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, confirmed_at TEXT NOT NULL DEFAULT '',
			last_error TEXT NOT NULL DEFAULT '', transferred_bytes INTEGER NOT NULL DEFAULT 0, total_bytes INTEGER NOT NULL DEFAULT 0,
			resumable INTEGER NOT NULL DEFAULT 0, download_token TEXT NOT NULL DEFAULT ''
		);
	`)
	if err != nil {
		b.Fatal(err)
	}
	dlDir := filepath.Join(root, "downloads")
	if err := os.MkdirAll(dlDir, 0755); err != nil {
		b.Fatal(err)
	}
	if err := util.SaveDownloadFolder(db, dlDir); err != nil {
		b.Fatal(err)
	}
	GlobalManager.mu.Lock()
	GlobalManager.db = db
	GlobalManager.claimBaseURL = "http://127.0.0.1:8099"
	GlobalManager.mu.Unlock()
	return db, dlDir
}

func BenchmarkLANDirectStream4MiB(b *testing.B) {
	db, dlDir := benchLANDB(b)
	const size = 4 << 20
	payload := bytes.Repeat([]byte("0123456789ABCDEF"), size/16)

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Type", "audio/mp4")
		http.ServeContent(w, r, "audio.m4a", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	b.Cleanup(upSrv.Close)

	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 1, Format: 80, Title: "bench-direct", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 60,
		DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		b.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
		PrimaryURL:   upSrv.URL + "/a.m4a",
		DownloadType: "audio",
		OutputExt:    ".m4a",
		Filename:     "bench-direct.m4a",
		ContentType:  "audio/mp4",
	})
	claim, err := CreateClaim(db, &tk.TaskInDB, 60, "http://127.0.0.1:8099")
	if err != nil {
		b.Fatal(err)
	}
	confirmed, err := ConfirmClaim(db, claim.Code, "http://127.0.0.1:8099")
	if err != nil {
		b.Fatal(err)
	}
	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	b.Cleanup(lanSrv.Close)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 8}}
	dlURL := lanSrv.URL + "/claim/api/download?code=" + confirmed.Code + "&token=" + confirmed.DownloadToken

	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodGet, dlURL, nil)
		req.Host = "127.0.0.1:8099"
		resp, derr := client.Do(req)
		if derr != nil {
			b.Fatal(derr)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			b.Fatalf("status=%d", resp.StatusCode)
		}
		n, cerr := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if cerr != nil || n != size {
			b.Fatalf("n=%d err=%v", n, cerr)
		}
	}
}

func BenchmarkLANDirectStreamConcurrent4x2MiB(b *testing.B) {
	db, dlDir := benchLANDB(b)
	const peers = 4
	const perPeer = 2 << 20
	payload := bytes.Repeat([]byte("ABCDEF0123456789"), perPeer/16)

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Type", "audio/mp4")
		http.ServeContent(w, r, "audio.m4a", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	b.Cleanup(upSrv.Close)

	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	b.Cleanup(lanSrv.Close)

	dlURLs := make([]string, peers)
	for p := 0; p < peers; p++ {
		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: 10 + p, Format: 80, Title: fmt.Sprintf("bench-c-%d", p), Owner: "up",
			Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 60,
			DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
			StageExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
		}}}
		if err := tk.Create(db); err != nil {
			b.Fatal(err)
		}
		GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
			PrimaryURL:   upSrv.URL + "/a.m4a",
			DownloadType: "audio",
			OutputExt:    ".m4a",
			Filename:     fmt.Sprintf("bench-c-%d.m4a", p),
			ContentType:  "audio/mp4",
		})
		claim, err := CreateClaim(db, &tk.TaskInDB, 60, "http://127.0.0.1:8099")
		if err != nil {
			b.Fatal(err)
		}
		confirmed, err := ConfirmClaim(db, claim.Code, "http://127.0.0.1:8099")
		if err != nil {
			b.Fatal(err)
		}
		dlURLs[p] = lanSrv.URL + "/claim/api/download?code=" + confirmed.Code + "&token=" + confirmed.DownloadToken
	}

	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 16}}
	b.SetBytes(peers * perPeer)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var wg sync.WaitGroup
		errCh := make(chan error, peers)
		for p := 0; p < peers; p++ {
			wg.Add(1)
			go func(u string) {
				defer wg.Done()
				req, _ := http.NewRequest(http.MethodGet, u, nil)
				req.Host = "127.0.0.1:8099"
				resp, derr := client.Do(req)
				if derr != nil {
					errCh <- derr
					return
				}
				if resp.StatusCode != http.StatusOK {
					resp.Body.Close()
					errCh <- fmt.Errorf("status=%d", resp.StatusCode)
					return
				}
				n, cerr := io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				if cerr != nil || n != perPeer {
					errCh <- fmt.Errorf("n=%d err=%v", n, cerr)
				}
			}(dlURLs[p])
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			b.Fatal(err)
		}
		for {
			GlobalManager.mu.RLock()
			active := len(GlobalManager.activeTransfers)
			GlobalManager.mu.RUnlock()
			if active == 0 {
				break
			}
			time.Sleep(50 * time.Microsecond)
		}
	}
}

func setupBenchStaged(b *testing.B, size int) (string, *http.Client) {
	b.Helper()
	db, dlDir := benchLANDB(b)
	stageDir := StageDir(dlDir)
	if err := os.MkdirAll(stageDir, 0755); err != nil {
		b.Fatal(err)
	}
	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 99, Format: 80, Title: "bench-staged", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: stageDir, Duration: 60,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: int64(size),
		StageExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		b.Fatal(err)
	}
	if err := os.WriteFile(tk.FilePath(), bytes.Repeat([]byte("S"), size), 0600); err != nil {
		b.Fatal(err)
	}
	claim, err := CreateClaim(db, &tk.TaskInDB, 60, "http://127.0.0.1:8099")
	if err != nil {
		b.Fatal(err)
	}
	confirmed, err := ConfirmClaim(db, claim.Code, "http://127.0.0.1:8099")
	if err != nil {
		b.Fatal(err)
	}
	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	b.Cleanup(lanSrv.Close)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 8}}
	return lanSrv.URL + "/claim/api/download?code=" + confirmed.Code + "&token=" + confirmed.DownloadToken, client
}

func BenchmarkLANStagedServe4MiB(b *testing.B) {
	const size = 4 << 20
	dlURL, client := setupBenchStaged(b, size)
	b.SetBytes(size)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodGet, dlURL, nil)
		req.Host = "127.0.0.1:8099"
		resp, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		n, cerr := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if cerr != nil || n != size || resp.StatusCode != http.StatusOK {
			b.Fatalf("code=%d n=%d err=%v", resp.StatusCode, n, cerr)
		}
	}
}

func BenchmarkLANStagedRange256KiB(b *testing.B) {
	const fileSize = 4 << 20
	const rangeSize = 256 << 10
	dlURL, client := setupBenchStaged(b, fileSize)
	b.SetBytes(rangeSize)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodGet, dlURL, nil)
		req.Host = "127.0.0.1:8099"
		req.Header.Set("Range", "bytes=1048576-1310719")
		resp, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		n, cerr := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if cerr != nil || n != rangeSize || resp.StatusCode != http.StatusPartialContent {
			b.Fatalf("code=%d n=%d err=%v", resp.StatusCode, n, cerr)
		}
	}
}

func BenchmarkLANListClaims200(b *testing.B) {
	db, dlDir := benchLANDB(b)
	for i := 0; i < 200; i++ {
		tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
			Bvid: "BV1KX4y1V7sA", Cid: 1000 + i, Format: 80, Title: fmt.Sprintf("claim-task-%d", i), Owner: "up",
			Cover: "https://example.com/c.jpg", Status: "done", Folder: StageDir(dlDir), Duration: 10,
			DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: 1024,
			StageExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
		}}}
		if err := tk.Create(db); err != nil {
			b.Fatal(err)
		}
		if _, err := CreateClaim(db, &tk.TaskInDB, 60, "http://127.0.0.1:8099"); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		list, err := ListClaims(db, 0, "http://127.0.0.1:8099")
		if err != nil || len(list) != 200 {
			b.Fatalf("len=%d err=%v", len(list), err)
		}
	}
}

func BenchmarkLANConfirmClaim(b *testing.B) {
	db, dlDir := benchLANDB(b)
	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 500, Format: 80, Title: "confirm-bench", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "done", Folder: StageDir(dlDir), Duration: 10,
		DownloadType: "merge", OutputExt: ".mp4", DeliveryMode: "staged", StageStatus: "ready", StageBytes: 1024,
		StageExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		b.Fatal(err)
	}
	claim, err := CreateClaim(db, &tk.TaskInDB, 60, "http://127.0.0.1:8099")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := ConfirmClaim(db, claim.Code, "http://127.0.0.1:8099"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLANStatus(b *testing.B) {
	db, dlDir := benchLANDB(b)
	stageDir := StageDir(dlDir)
	if err := os.MkdirAll(stageDir, 0755); err != nil {
		b.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		_ = os.WriteFile(filepath.Join(stageDir, fmt.Sprintf("f%d.mp4", i)), make([]byte, 1024), 0600)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		st := GlobalManager.Status(db)
		if st.StagingFiles != 10 {
			b.Fatalf("expected 10 files, got %d", st.StagingFiles)
		}
	}
}

func BenchmarkLANDirectRangeResume1MiB(b *testing.B) {
	db, dlDir := benchLANDB(b)
	const fileSize = 4 << 20
	const chunkSize = 1 << 20
	payload := bytes.Repeat([]byte("RANGED_SYNTHETIC"), fileSize/16)

	upSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("ETag", `"bench-etag-v1"`)
		http.ServeContent(w, r, "a.m4a", time.Unix(1700000000, 0), bytes.NewReader(payload))
	}))
	b.Cleanup(upSrv.Close)

	tk := &task.Task{TaskInDB: task.TaskInDB{TaskInitOption: task.TaskInitOption{
		Bvid: "BV1KX4y1V7sA", Cid: 777, Format: 80, Title: "bench-range", Owner: "up",
		Cover: "https://example.com/c.jpg", Status: "waiting", Folder: dlDir, Duration: 60,
		DownloadType: "audio", OutputExt: ".m4a", DeliveryMode: "direct", StageStatus: "awaiting_claim",
		StageExpiresAt: time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
	}}}
	if err := tk.Create(db); err != nil {
		b.Fatal(err)
	}
	GlobalManager.RegisterDirectSource(tk.ID, DirectSource{
		PrimaryURL:   upSrv.URL + "/a.m4a",
		DownloadType: "audio",
		OutputExt:    ".m4a",
		Filename:     "bench-range.m4a",
		ContentType:  "audio/mp4",
	})
	c, _ := CreateClaim(db, &tk.TaskInDB, 60, "http://127.0.0.1:8099")
	conf, _ := ConfirmClaim(db, c.Code, "http://127.0.0.1:8099")
	lanSrv := httptest.NewServer(GlobalManager.RoutesForTest("127.0.0.1:8099"))
	b.Cleanup(lanSrv.Close)
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: 8}}
	dlURL := lanSrv.URL + "/claim/api/download?code=" + conf.Code + "&token=" + conf.DownloadToken

	b.SetBytes(chunkSize)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		req, _ := http.NewRequest(http.MethodGet, dlURL, nil)
		req.Host = "127.0.0.1:8099"
		req.Header.Set("Range", "bytes=1048576-2097151")
		resp, err := client.Do(req)
		if err != nil {
			b.Fatal(err)
		}
		n, cerr := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if cerr != nil || n != chunkSize || resp.StatusCode != http.StatusPartialContent {
			b.Fatalf("code=%d n=%d err=%v", resp.StatusCode, n, cerr)
		}
	}
}
