// SPDX-License-Identifier: AGPL-3.0-only
package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"kamiyadown/service"
)

func TestR73FStaleBackendLockSelfHeals(t *testing.T) {
	t.Run("stale_lock_without_live_mutex_is_cleared", func(t *testing.T) {
		dataDir := t.TempDir()
		foreignSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"success":true,"data":{"ok":true,"app":"foreign-service"}}`))
		}))
		defer foreignSrv.Close()
		host, portStr, ok := isLoopbackURL(foreignSrv.URL)
		if !ok {
			t.Fatal("foreign server must be loopback")
		}
		port, _ := strconv.Atoi(portStr)
		lockPath := filepath.Join(dataDir, "backend.lock.json")
		meta := fmt.Sprintf(`{"pid":999999,"host":%q,"port":%d,"app":"kamiyadown"}`, host, port)
		if err := os.WriteFile(lockPath, []byte(meta), 0600); err != nil {
			t.Fatal(err)
		}
		resolved := ResolveDefaultServerURL(dataDir)
		if resolved == foreignSrv.URL {
			t.Fatalf("ResolveDefaultServerURL trusted stale backend.lock.json pointing at foreign server %s", foreignSrv.URL)
		}
		if _, err := os.Stat(lockPath); !os.IsNotExist(err) {
			t.Fatalf("stale backend.lock.json was not cleaned up: %v", err)
		}
	})

	t.Run("active_lock_with_live_mutex_is_preserved", func(t *testing.T) {
		dataDir := t.TempDir()
		fl, acquired, err := service.TryAcquireFileLock(filepath.Join(dataDir, "service.mutex"))
		if err != nil || !acquired {
			t.Fatalf("failed to hold service.mutex: acquired=%v err=%v", acquired, err)
		}
		defer fl.Release()
		lockPath := filepath.Join(dataDir, "backend.lock.json")
		if err := os.WriteFile(lockPath, []byte(`{"pid":1234,"host":"127.0.0.1","port":19876,"app":"kamiyadown"}`), 0600); err != nil {
			t.Fatal(err)
		}
		resolved := ResolveDefaultServerURL(dataDir)
		if resolved != "http://127.0.0.1:19876" {
			t.Fatalf("expected active lock URL http://127.0.0.1:19876, got %s", resolved)
		}
		if _, err := os.Stat(lockPath); err != nil {
			t.Fatalf("active backend.lock.json was erroneously removed: %v", err)
		}
	})

	t.Run("contended_lock_validates_current_meta_identity", func(t *testing.T) {
		dataDir := t.TempDir()
		fl, acquired, err := service.TryAcquireFileLock(filepath.Join(dataDir, "service.mutex"))
		if err != nil || !acquired {
			t.Fatalf("failed to hold service.mutex: acquired=%v err=%v", acquired, err)
		}
		defer fl.Release()
		lockPath := filepath.Join(dataDir, "backend.lock.json")

		// Wrong app name must be rejected.
		if err := os.WriteFile(lockPath, []byte(`{"pid":1234,"host":"127.0.0.1","port":19877,"app":"unrelated"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if got := ResolveDefaultServerURL(dataDir); got == "http://127.0.0.1:19877" || strings.HasSuffix(got, ":8098") {
			t.Fatalf("contended lock trusted unrelated app meta: %s", got)
		}

		// Mismatched dataDirId must be rejected.
		if err := os.WriteFile(lockPath, []byte(`{"pid":1234,"host":"127.0.0.1","port":19878,"app":"kamiyadown","mode":"local","dataDirId":"wrongid"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if got := ResolveDefaultServerURL(dataDir); got == "http://127.0.0.1:19878" || strings.HasSuffix(got, ":8098") {
			t.Fatalf("contended lock trusted mismatched dataDirId meta: %s", got)
		}

		// Matching app/mode/dataDirId must be returned.
		wantID := service.ComputeDataDirID(dataDir)
		meta := fmt.Sprintf(`{"pid":1234,"host":"127.0.0.1","port":19879,"app":"kamiyadown","mode":"local","dataDirId":%q}`, wantID)
		if err := os.WriteFile(lockPath, []byte(meta), 0600); err != nil {
			t.Fatal(err)
		}
		if got := ResolveDefaultServerURL(dataDir); got != "http://127.0.0.1:19879" {
			t.Fatalf("expected matching contended meta URL http://127.0.0.1:19879, got %s", got)
		}
	})
}

func TestIndependentMutexDiagnosticMustFailClosed(t *testing.T) {
	t.Setenv("KAMIYADOWN_SERVER", "")
	dataDir := t.TempDir()
	// Create service.mutex as a directory to simulate OS lock open/diagnostic failure.
	if err := os.Mkdir(filepath.Join(dataDir, "service.mutex"), 0755); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(dataDir, "backend.lock.json")
	staleMeta := []byte(`{"pid":999999,"host":"127.0.0.1","port":56987,"app":"kamiyadown"}`)
	if err := os.WriteFile(lockPath, staleMeta, 0600); err != nil {
		t.Fatal(err)
	}
	got := ResolveDefaultServerURL(dataDir)
	if got == "http://127.0.0.1:56987" {
		t.Fatalf("trusted persisted endpoint after mutex open error: %s", got)
	}
	if strings.HasSuffix(got, ":8098") {
		t.Fatalf("explicit data-dir fell back to live port 8098: %s", got)
	}
	if _, _, ok := isLoopbackURL(got); !ok {
		t.Fatalf("expected loopback URL, got %s", got)
	}
	after, err := os.ReadFile(lockPath)
	if err != nil || !bytes.Equal(after, staleMeta) {
		t.Fatalf("mutex open error modified/deleted backend.lock.json: err=%v after=%q", err, after)
	}
}

func fileSHA256Hex(path string) (string, int64, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), int64(len(data)), nil
}

func mustHTTPPostJSON(t *testing.T, url string, payload any) APIResponse {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Kamiya-CSRF", "1")
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("POST %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out APIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("POST %s invalid JSON (%d): %s", url, resp.StatusCode, body)
	}
	return out
}

func mustHTTPGetJSON(t *testing.T, url string) APIResponse {
	t.Helper()
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("GET %s failed: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var out APIResponse
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("GET %s invalid JSON (%d): %s", url, resp.StatusCode, body)
	}
	return out
}

func TestR73FRealChildProcessCrashAndRecovery_E2E(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R73F_CRASH_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R73F_CRASH_E2E=1 to run real child-process crash recovery E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	ffmpegExe := os.Getenv("KAMIYADOWN_FFMPEG_EXE")
	if serverExe == "" || cliExe == "" || ffmpegExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE / KAMIYADOWN_FFMPEG_EXE")
	}
	absServerExe, err := filepath.Abs(serverExe)
	if err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	dlDir := filepath.Join(tmpDir, "downloads")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dlDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Build synthetic copyright-free video + silent audio MP4 (no protected music).
	vPath := filepath.Join(tmpDir, "synth.mp4")
	if out, err := exec.Command(ffmpegExe, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=navy:s=320x240:d=2:r=15",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo",
		"-t", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-movflags", "+faststart", vPath).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synth failed: %v %s", err, out)
	}
	videoBytes, err := os.ReadFile(vPath)
	if err != nil {
		t.Fatal(err)
	}

	// Pre-populate unrelated user sentinels in download dir (including lookalike prefixes!).
	sentinels := map[string][]byte{
		"user-keep.mp4":                                      []byte("user-keep-mp4-sentinel"),
		"1.video":                                            []byte("user-1-video-sentinel"),
		filepath.Join(".kamiyadown-work-user-sentinel", "keep.txt"): []byte("user-work-lookalike-sentinel"),
		".kamiyadown-merge-user-sentinel.mp4":                []byte("user-merge-lookalike-sentinel"),
	}
	for rel, data := range sentinels {
		full := filepath.Join(dlDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkSentinels := func(phase string) {
		for rel, want := range sentinels {
			got, rerr := os.ReadFile(filepath.Join(dlDir, rel))
			if rerr != nil || !bytes.Equal(got, want) {
				t.Fatalf("[%s] user sentinel %s damaged: err=%v got=%q", phase, rel, rerr, got)
			}
		}
	}

	// Controlled media mock server:
	// - /fast.mp4: serves full synthetic MP4 immediately
	// - /slow.mp4: flushes 160 KiB then blocks until client disconnects or releaseSlow closed
	// - /slow-merge.mp4: serves valid synthetic MP4 slowly enough to catch merge start OR full stream for retry
	var slowSent atomic.Bool
	var releaseSlowMu sync.Mutex
	releaseSlow := make(chan struct{})
	resetSlow := func() {
		slowSent.Store(false)
		releaseSlowMu.Lock()
		releaseSlow = make(chan struct{})
		releaseSlowMu.Unlock()
	}
	getSlowCh := func() chan struct{} {
		releaseSlowMu.Lock()
		defer releaseSlowMu.Unlock()
		return releaseSlow
	}
	var pauseSlow atomic.Bool
	pauseSlow.Store(true)

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fast.mp4":
			w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
			_, _ = w.Write(videoBytes)
		case "/slow.mp4":
			if !pauseSlow.Load() {
				w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
				_, _ = w.Write(videoBytes)
				return
			}
			padded := make([]byte, 512*1024)
			copy(padded, videoBytes)
			w.Header().Set("Content-Length", strconv.Itoa(len(padded)))
			w.WriteHeader(http.StatusOK)
			fl, _ := w.(http.Flusher)
			_, _ = w.Write(padded[:192*1024])
			if fl != nil {
				fl.Flush()
			}
			slowSent.Store(true)
			ch := getSlowCh()
			select {
			case <-ch:
				_, _ = w.Write(padded[192*1024:])
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockSrv.Close()

	var childCmd *exec.Cmd
	var childPort int
	var childBase string
	startServer := func() {
		childPort = pickFreePort(t)
		cmd := exec.Command(absServerExe, "--headless", "--host=127.0.0.1", "--port="+strconv.Itoa(childPort), "--data-dir="+dataDir)
		cmd.Dir = filepath.Dir(absServerExe)
		cmd.Env = append(os.Environ(),
			"KAMIYADOWN_QA_BILI_UPSTREAM="+mockSrv.URL,
			"KAMIYADOWN_FFMPEG="+ffmpegExe,
		)
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		if err := cmd.Start(); err != nil {
			t.Fatalf("start qa server: %v", err)
		}
		childCmd = cmd
		childBase = fmt.Sprintf("http://127.0.0.1:%d", childPort)
		ready := false
		for i := 0; i < 60; i++ {
			if resp, err := http.Get(childBase + "/api/health"); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == 200 {
					ready = true
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ready {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("qa server did not become ready on %s:\n%s", childBase, buf.String())
		}
	}
	hardKillChild := func(label string) {
		if childCmd == nil || childCmd.Process == nil {
			t.Fatalf("[%s] no child process to kill", label)
		}
		if childCmd.Path != absServerExe {
			t.Fatalf("[%s] refusing to kill mismatched executable %q != %q", label, childCmd.Path, absServerExe)
		}
		t.Logf("[%s] hard-killing verified child PID=%d exe=%s", label, childCmd.Process.Pid, childCmd.Path)
		if err := childCmd.Process.Kill(); err != nil {
			t.Fatalf("[%s] kill failed: %v", label, err)
		}
		_ = childCmd.Wait()
		childCmd = nil
	}
	defer func() {
		if childCmd != nil && childCmd.Process != nil && childCmd.Path == absServerExe {
			_ = childCmd.Process.Kill()
			_ = childCmd.Wait()
		}
	}()

	type taskRow struct {
		ID           int64  `json:"id"`
		Bvid         string `json:"bvid"`
		Title        string `json:"title"`
		Status       string `json:"status"`
		ErrorMessage string `json:"errorMessage"`
		RetryOf      int64  `json:"retryOf"`
	}
	getTasks := func() []taskRow {
		res := mustHTTPGetJSON(t, childBase+"/api/getTaskList?page=0&pageSize=100")
		if !res.Success {
			t.Fatalf("getTaskList failed: %s", res.Message)
		}
		var rows []taskRow
		if err := json.Unmarshal(res.Data, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	findTask := func(id int64) (taskRow, bool) {
		for _, r := range getTasks() {
			if r.ID == id {
				return r, true
			}
		}
		return taskRow{}, false
	}
	makeTask := func(title, videoURL string, cid int) int64 {
		res := mustHTTPPostJSON(t, childBase+"/api/createTask", []map[string]any{{
			"bvid":         "BV1TEST12345",
			"cid":          cid,
			"format":       64,
			"title":        title,
			"owner":        "tester",
			"cover":        "https://example.com/c.jpg",
			"duration":     2,
			"downloadType": "video",
			"outputExt":    ".mp4",
			"video":        videoURL,
		}})
		if !res.Success {
			t.Fatalf("createTask %s failed: %s", title, res.Message)
		}
		var d struct {
			TaskIDs []int64 `json:"taskIds"`
		}
		_ = json.Unmarshal(res.Data, &d)
		if len(d.TaskIDs) != 1 || d.TaskIDs[0] <= 0 {
			t.Fatalf("unexpected taskIds for %s: %s", title, res.Data)
		}
		return d.TaskIDs[0]
	}

	// Boot 1: configure isolated download folder & max_concurrent_downloads=1, complete Task #1.
	startServer()
	if res := mustHTTPPostJSON(t, childBase+"/api/saveFields", [][2]string{
		{"download_folder", dlDir},
		{"max_concurrent_downloads", "1"},
		{"download_threads", "1"},
	}); !res.Success {
		t.Fatalf("saveFields failed: %s", res.Message)
	}
	task1ID := makeTask("r73f_completed_1", mockSrv.URL+"/fast.mp4", 1)
	var task1Row taskRow
	for i := 0; i < 80; i++ {
		if row, ok := findTask(task1ID); ok && row.Status == "done" {
			task1Row = row
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if task1Row.Status != "done" {
		t.Fatalf("Task #1 did not complete: %+v", task1Row)
	}
	// Find Task #1's actual output file & hash.
	var task1File, task1SHA string
	entries, _ := os.ReadDir(dlDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "r73f_completed_1 ") && strings.HasSuffix(e.Name(), ".mp4") {
			task1File = filepath.Join(dlDir, e.Name())
			task1SHA, _, _ = fileSHA256Hex(task1File)
			break
		}
	}
	if task1File == "" || task1SHA == "" {
		t.Fatalf("could not locate Task #1 output file in %s", dlDir)
	}
	t.Logf("Task #1 completed: id=%d file=%s sha256=%s", task1ID, filepath.Base(task1File), task1SHA[:12])

	// Crash Scenario 1: Task #2 running mid-download (partial bytes on disk) + Task #3 queued waiting.
	resetSlow()
	task2ID := makeTask("r73f_mid_dl_2", mockSrv.URL+"/slow.mp4", 2)
	task3ID := makeTask("r73f_waiting_3", mockSrv.URL+"/fast.mp4", 3)
	for i := 0; i < 60 && !slowSent.Load(); i++ {
		time.Sleep(50 * time.Millisecond)
	}
	if !slowSent.Load() {
		t.Fatal("Task #2 never received partial slow stream")
	}
	time.Sleep(200 * time.Millisecond) // allow write flush into workDir
	hardKillChild("crash1-mid-download-and-waiting")

	// Count orphan .kamiyadown-work-* dirs left by hard crash.
	var orphanWorks []string
	postCrashEntries, _ := os.ReadDir(dlDir)
	for _, e := range postCrashEntries {
		if strings.HasPrefix(e.Name(), ".kamiyadown-work-") && !strings.Contains(e.Name(), "user-sentinel") {
			orphanWorks = append(orphanWorks, e.Name())
		}
	}
	t.Logf("After crash1 orphan work dirs (excluding user sentinel): %v", orphanWorks)
	checkSentinels("after-crash1")

	// Place an unregistered nested user file inside each crashed orphan work dir before restart.
	nestedUserFiles := map[string][]byte{}
	for _, ow := range orphanWorks {
		np := filepath.Join(dlDir, ow, "unrelated-user-notes.txt")
		data := []byte("nested-user-notes-must-survive-" + ow)
		if err := os.WriteFile(np, data, 0600); err != nil {
			t.Fatal(err)
		}
		nestedUserFiles[np] = data
	}

	// Restart same isolated data-dir!
	pauseSlow.Store(false)
	startServer()
	r1, _ := findTask(task1ID)
	r2, _ := findTask(task2ID)
	r3, _ := findTask(task3ID)
	if r1.Status != "done" || r2.Status != "error" || r3.Status != "error" {
		t.Fatalf("unexpected recovery statuses after crash1: t1=%s t2=%s t3=%s", r1.Status, r2.Status, r3.Status)
	}
	shaAfter, _, _ := fileSHA256Hex(task1File)
	if shaAfter != task1SHA {
		t.Fatalf("Task #1 output hash changed after crash recovery: %s != %s", shaAfter, task1SHA)
	}
	checkSentinels("after-restart1")

	// Verify read-only orphan summary & that NO cleanup/deletion endpoint is exposed in production.
	hRes := mustHTTPGetJSON(t, childBase+"/api/health")
	var hData struct {
		Recovery struct {
			InterruptedLocalCount int    `json:"interruptedLocalCount"`
			OrphanTempCount       int    `json:"orphanTempCount"`
			OrphanTempBytes       int64  `json:"orphanTempBytes"`
			LedgerWarning         string `json:"ledgerWarning"`
		} `json:"recovery"`
	}
	_ = json.Unmarshal(hRes.Data, &hData)
	t.Logf("Restart1 recovery report: interruptedLocal=%d orphanCount=%d orphanBytes=%d warning=%q",
		hData.Recovery.InterruptedLocalCount, hData.Recovery.OrphanTempCount, hData.Recovery.OrphanTempBytes, hData.Recovery.LedgerWarning)
	if os.Getenv("KAMIYADOWN_R73F_EXPECT_LEDGER") == "1" {
		if hData.Recovery.OrphanTempCount == 0 || hData.Recovery.OrphanTempBytes == 0 {
			t.Fatalf("expected non-zero verified orphan temp count/bytes in health report: %+v", hData.Recovery)
		}
		if len(orphanWorks) == 0 {
			t.Fatal("expected crashed work dir to exist on restart")
		}
		// Production MUST NOT expose /api/cleanupOrphanTemps.
		req, _ := http.NewRequest(http.MethodPost, childBase+"/api/cleanupOrphanTemps", bytes.NewReader([]byte(`{}`)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Kamiya-CSRF", "1")
		cResp, cerr := (&http.Client{Timeout: 5 * time.Second}).Do(req)
		if cerr != nil {
			t.Fatalf("request to /api/cleanupOrphanTemps failed unexpectedly: %v", cerr)
		}
		_ = cResp.Body.Close()
		if cResp.StatusCode != http.StatusNotFound {
			t.Fatalf("expected /api/cleanupOrphanTemps to be removed (HTTP 404), got HTTP %d", cResp.StatusCode)
		}
		// Default-preserve: orphan work dirs AND nested unrelated user files MUST survive untouched.
		for _, ow := range orphanWorks {
			if _, serr := os.Stat(filepath.Join(dlDir, ow)); serr != nil {
				t.Fatalf("orphan %s was auto-deleted instead of preserved: %v", ow, serr)
			}
		}
		for np, want := range nestedUserFiles {
			got, rerr := os.ReadFile(np)
			if rerr != nil || !bytes.Equal(got, want) {
				t.Fatalf("nested unrelated user file %s damaged: err=%v got=%q", np, rerr, got)
			}
		}
		checkSentinels("after-readonly-inspect")
		shaStill, _, _ := fileSHA256Hex(task1File)
		if shaStill != task1SHA {
			t.Fatalf("Task #1 output altered after restart")
		}
	}

	// Retry Task #2 and confirm it finishes cleanly with zero duplicate outputs.
	retryRes := mustHTTPPostJSON(t, childBase+"/api/createTask", []map[string]any{{
		"retryOf":      task2ID,
		"bvid":         "BV1TEST12345",
		"cid":          2,
		"format":       64,
		"title":        "r73f_mid_dl_2",
		"owner":        "tester",
		"cover":        "https://example.com/c.jpg",
		"duration":     2,
		"downloadType": "video",
		"outputExt":    ".mp4",
		"video":        mockSrv.URL + "/fast.mp4",
	}})
	if !retryRes.Success {
		t.Fatalf("retry Task #2 failed: %s", retryRes.Message)
	}
	var retryData struct {
		TaskIDs []int64 `json:"taskIds"`
	}
	_ = json.Unmarshal(retryDataBytes(retryRes.Data), &retryData)
	retry2ID := retryData.TaskIDs[0]
	var retry2Done bool
	for i := 0; i < 80; i++ {
		if row, ok := findTask(retry2ID); ok && row.Status == "done" {
			retry2Done = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !retry2Done {
		t.Fatalf("retried Task #2 (id=%d) did not reach done", retry2ID)
	}

	// Clean shutdown via kdown server stop --yes and confirm backend.lock.json removed.
	_, out, errS, code := runCLIExe(t, cliExe, "", "--data-dir", dataDir, "server", "stop", "--yes")
	if code != 0 {
		t.Fatalf("kdown server stop --yes failed: code=%d out=%s err=%s", code, out, errS)
	}
	_ = childCmd.Wait()
	childCmd = nil
	if _, serr := os.Stat(filepath.Join(dataDir, "backend.lock.json")); !os.IsNotExist(serr) {
		t.Fatalf("backend.lock.json remained after graceful stop: %v", serr)
	}
	checkSentinels("final")

	// Phase 2: Isolated corrupt temp-artifacts.json must stay untouched while downloads continue safely.
	if os.Getenv("KAMIYADOWN_R73F_EXPECT_LEDGER") == "1" {
		corruptDir := filepath.Join(tmpDir, "data-corrupt")
		corruptDL := filepath.Join(tmpDir, "downloads-corrupt")
		if err := os.MkdirAll(corruptDir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(corruptDL, 0755); err != nil {
			t.Fatal(err)
		}
		ledgerPath := filepath.Join(corruptDir, "temp-artifacts.json")
		sentinel := []byte("corrupt-ledger-e2e-sentinel\x00\xff")
		if err := os.WriteFile(ledgerPath, sentinel, 0600); err != nil {
			t.Fatal(err)
		}
		dataDir = corruptDir
		startServer()
		chRes := mustHTTPGetJSON(t, childBase+"/api/health")
		var chData struct {
			Recovery struct {
				LedgerWarning string `json:"ledgerWarning"`
			} `json:"recovery"`
		}
		_ = json.Unmarshal(chRes.Data, &chData)
		if chData.Recovery.LedgerWarning == "" {
			t.Fatalf("expected non-empty recovery.ledgerWarning for corrupt temp-artifacts.json")
		}
		if res := mustHTTPPostJSON(t, childBase+"/api/saveFields", [][2]string{
			{"download_folder", corruptDL},
			{"max_concurrent_downloads", "1"},
			{"download_threads", "1"},
		}); !res.Success {
			t.Fatalf("corrupt-ledger saveFields failed: %s", res.Message)
		}
		cTaskID := makeTask("r73f_corrupt_ok", mockSrv.URL+"/fast.mp4", 9)
		var cDone bool
		for i := 0; i < 80; i++ {
			if row, ok := findTask(cTaskID); ok && row.Status == "done" {
				cDone = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !cDone {
			t.Fatalf("download with corrupt ledger did not finish cleanly (id=%d)", cTaskID)
		}
		_, out, errS, code = runCLIExe(t, cliExe, "", "--data-dir", corruptDir, "server", "stop", "--yes")
		if code != 0 {
			t.Fatalf("corrupt-ledger kdown server stop --yes failed: code=%d out=%s err=%s", code, out, errS)
		}
		_ = childCmd.Wait()
		childCmd = nil
		gotSentinel, rerr := os.ReadFile(ledgerPath)
		if rerr != nil || !bytes.Equal(gotSentinel, sentinel) {
			t.Fatalf("corrupt temp-artifacts.json was modified during server run: err=%v got=%q", rerr, gotSentinel)
		}
	}
}

func retryDataBytes(raw json.RawMessage) []byte { return raw }

func killVerifiedChildFFmpeg(t *testing.T, ffmpegPID, parentPID int, expectedFFmpegExe string) {
	t.Helper()
	if ffmpegPID <= 0 || parentPID <= 0 {
		return
	}
	absFFmpeg, err := filepath.Abs(expectedFFmpegExe)
	if err != nil {
		t.Fatalf("resolve abs ffmpeg path: %v", err)
	}
	script := fmt.Sprintf(`$p = Get-CimInstance Win32_Process -Filter "ProcessId=%d" -ErrorAction SilentlyContinue
if ($null -eq $p) { Write-Output "GONE"; exit 0 }
if ($p.ParentProcessId -ne %d) { Write-Output "PARENT_MISMATCH:$($p.ParentProcessId)"; exit 0 }
if (-not [string]::Equals($p.ExecutablePath, '%s', [System.StringComparison]::OrdinalIgnoreCase)) { Write-Output "PATH_MISMATCH:$($p.ExecutablePath)"; exit 0 }
Stop-Process -Id $p.ProcessId -Force -ErrorAction SilentlyContinue
for ($i=0; $i -lt 20; $i++) {
  if (-not (Get-Process -Id $p.ProcessId -ErrorAction SilentlyContinue)) { break }
  Start-Sleep -Milliseconds 50
}
Write-Output "KILLED:$($p.ProcessId)"`, ffmpegPID, parentPID, strings.ReplaceAll(absFFmpeg, "'", "''"))
	out, _ := exec.Command("powershell", "-NoProfile", "-Command", script).CombinedOutput()
	msg := strings.TrimSpace(string(out))
	t.Logf("verified child ffmpeg PID=%d parent=%d result=%s", ffmpegPID, parentPID, msg)
}

func TestR73FRealChildProcessMergeCrashAndRecovery_E2E(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R73F_CRASH_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R73F_CRASH_E2E=1 to run real child-process merge crash E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	ffmpegExe := os.Getenv("KAMIYADOWN_FFMPEG_EXE")
	if serverExe == "" || cliExe == "" || ffmpegExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE / KAMIYADOWN_FFMPEG_EXE")
	}
	absServerExe, err := filepath.Abs(serverExe)
	if err != nil {
		t.Fatal(err)
	}
	absFFmpegExe, err := filepath.Abs(ffmpegExe)
	if err != nil {
		t.Fatal(err)
	}

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "data")
	dlDir := filepath.Join(tmpDir, "downloads")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dlDir, 0755); err != nil {
		t.Fatal(err)
	}

	// Build synthetic copyright-free video + silent audio MP4 (no protected music).
	vPath := filepath.Join(tmpDir, "synth.mp4")
	if out, err := exec.Command(absFFmpegExe, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "color=c=teal:s=320x240:d=2:r=15",
		"-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo",
		"-t", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-shortest", "-movflags", "+faststart", vPath).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg synth failed: %v %s", err, out)
	}
	videoBytes, err := os.ReadFile(vPath)
	if err != nil {
		t.Fatal(err)
	}

	sentinels := map[string][]byte{
		"user-keep.mp4": []byte("user-keep-mp4-sentinel"),
		"1.video":       []byte("user-1-video-sentinel"),
		filepath.Join(".kamiyadown-work-user-sentinel", "keep.txt"): []byte("user-work-lookalike-sentinel"),
		".kamiyadown-merge-user-sentinel.mp4":                       []byte("user-merge-lookalike-sentinel"),
	}
	for rel, data := range sentinels {
		full := filepath.Join(dlDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	checkSentinels := func(phase string) {
		t.Helper()
		for rel, want := range sentinels {
			got, rerr := os.ReadFile(filepath.Join(dlDir, rel))
			if rerr != nil || !bytes.Equal(got, want) {
				t.Fatalf("[%s] user sentinel %s damaged: err=%v got=%q", phase, rel, rerr, got)
			}
		}
	}

	mockSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fast.mp4" {
			w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
			_, _ = w.Write(videoBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer mockSrv.Close()

	var childCmd *exec.Cmd
	var childPort int
	var childBase string
	startServer := func(extraEnv ...string) {
		childPort = pickFreePort(t)
		cmd := exec.Command(absServerExe, "--headless", "--host=127.0.0.1", "--port="+strconv.Itoa(childPort), "--data-dir="+dataDir)
		cmd.Dir = filepath.Dir(absServerExe)
		cmd.Env = append(append(os.Environ(),
			"KAMIYADOWN_QA_BILI_UPSTREAM="+mockSrv.URL,
			"KAMIYADOWN_FFMPEG="+absFFmpegExe,
		), extraEnv...)
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		if err := cmd.Start(); err != nil {
			t.Fatalf("start qa server: %v", err)
		}
		childCmd = cmd
		childBase = fmt.Sprintf("http://127.0.0.1:%d", childPort)
		ready := false
		for i := 0; i < 60; i++ {
			if resp, err := http.Get(childBase + "/api/health"); err == nil {
				_ = resp.Body.Close()
				if resp.StatusCode == 200 {
					ready = true
					break
				}
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !ready {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			t.Fatalf("qa server did not become ready on %s:\n%s", childBase, buf.String())
		}
	}
	stopGracefully := func(label string) {
		if childCmd == nil {
			return
		}
		_, out, errS, code := runCLIExe(t, cliExe, "", "--data-dir", dataDir, "server", "stop", "--yes")
		if code != 0 {
			t.Fatalf("[%s] kdown server stop --yes failed: code=%d out=%s err=%s", label, code, out, errS)
		}
		_ = childCmd.Wait()
		childCmd = nil
		if _, serr := os.Stat(filepath.Join(dataDir, "backend.lock.json")); !os.IsNotExist(serr) {
			t.Fatalf("[%s] backend.lock.json remained after graceful stop: %v", label, serr)
		}
	}
	hardKillChild := func(label string) int {
		if childCmd == nil || childCmd.Process == nil {
			t.Fatalf("[%s] no child process to kill", label)
		}
		if childCmd.Path != absServerExe {
			t.Fatalf("[%s] refusing to kill mismatched exe %q != %q", label, childCmd.Path, absServerExe)
		}
		pid := childCmd.Process.Pid
		t.Logf("[%s] hard-killing verified child PID=%d exe=%s", label, pid, childCmd.Path)
		if err := childCmd.Process.Kill(); err != nil {
			t.Fatalf("[%s] kill failed: %v", label, err)
		}
		_ = childCmd.Wait()
		childCmd = nil
		return pid
	}
	defer func() {
		if childCmd != nil && childCmd.Process != nil && childCmd.Path == absServerExe {
			_ = childCmd.Process.Kill()
			_ = childCmd.Wait()
		}
	}()

	type taskRow struct {
		ID           int64  `json:"id"`
		Status       string `json:"status"`
		ErrorMessage string `json:"errorMessage"`
		RetryOf      int64  `json:"retryOf"`
	}
	type mergeEvent struct {
		PID        int    `json:"pid"`
		FFmpegPID  int    `json:"ffmpegPid"`
		TaskID     int64  `json:"taskId"`
		TempPath   string `json:"tempPath"`
		OutputPath string `json:"outputPath"`
	}
	waitEvent := func(path string) mergeEvent {
		t.Helper()
		var ev mergeEvent
		for i := 0; i < 120; i++ {
			if raw, err := os.ReadFile(path); err == nil && json.Unmarshal(raw, &ev) == nil && ev.PID > 0 {
				return ev
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for QA merge hook event at %s", path)
		return ev
	}
	getTasks := func() []taskRow {
		res := mustHTTPGetJSON(t, childBase+"/api/getTaskList?page=0&pageSize=100")
		if !res.Success {
			t.Fatalf("getTaskList failed: %s", res.Message)
		}
		var rows []taskRow
		if err := json.Unmarshal(res.Data, &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	findTask := func(id int64) (taskRow, bool) {
		for _, r := range getTasks() {
			if r.ID == id {
				return r, true
			}
		}
		return taskRow{}, false
	}
	makeTask := func(title string, cid int, retryOf int64) int64 {
		item := map[string]any{
			"bvid":         "BV1MERGE1234",
			"cid":          cid,
			"format":       64,
			"title":        title,
			"owner":        "tester",
			"cover":        "https://example.com/c.jpg",
			"duration":     2,
			"downloadType": "video",
			"outputExt":    ".mp4",
			"video":        mockSrv.URL + "/fast.mp4",
		}
		if retryOf > 0 {
			item["retryOf"] = retryOf
		}
		res := mustHTTPPostJSON(t, childBase+"/api/createTask", []map[string]any{item})
		if !res.Success {
			t.Fatalf("createTask %s failed: %s", title, res.Message)
		}
		var d struct {
			TaskIDs []int64 `json:"taskIds"`
		}
		_ = json.Unmarshal(res.Data, &d)
		if len(d.TaskIDs) != 1 || d.TaskIDs[0] <= 0 {
			t.Fatalf("unexpected taskIds for %s: %s", title, res.Data)
		}
		return d.TaskIDs[0]
	}

	// Boot 1: complete Task #1 cleanly as baseline output.
	startServer()
	if res := mustHTTPPostJSON(t, childBase+"/api/saveFields", [][2]string{
		{"download_folder", dlDir},
		{"max_concurrent_downloads", "1"},
		{"download_threads", "1"},
	}); !res.Success {
		t.Fatalf("saveFields failed: %s", res.Message)
	}
	task1ID := makeTask("r73f_merge_done_1", 1, 0)
	var task1Done bool
	for i := 0; i < 80; i++ {
		if row, ok := findTask(task1ID); ok && row.Status == "done" {
			task1Done = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !task1Done {
		t.Fatalf("baseline Task #1 did not complete")
	}
	var task1File, task1SHA string
	entries, _ := os.ReadDir(dlDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "r73f_merge_done_1 ") && strings.HasSuffix(e.Name(), ".mp4") {
			task1File = filepath.Join(dlDir, e.Name())
			task1SHA, _, _ = fileSHA256Hex(task1File)
			break
		}
	}
	if task1File == "" || task1SHA == "" {
		t.Fatalf("could not locate Task #1 output file")
	}
	stopGracefully("boot1")

	// Phase A: hard crash right after FFmpeg starts touching .kamiyadown-merge-*.mp4.
	startedFileA := filepath.Join(tmpDir, "merge-started-a.json")
	startServer(
		"KAMIYADOWN_QA_MERGE_STARTED_FILE="+startedFileA,
		"KAMIYADOWN_QA_MERGE_HOLD_PHASE=ffmpeg_started",
	)
	task2ID := makeTask("r73f_merge_started_crash_2", 2, 0)
	evA := waitEvent(startedFileA)
	if evA.FFmpegPID <= 0 || !strings.Contains(filepath.Base(evA.TempPath), ".kamiyadown-merge-") {
		t.Fatalf("unexpected Phase A event: %+v", evA)
	}
	if _, serr := os.Stat(evA.OutputPath); !os.IsNotExist(serr) {
		t.Fatalf("Phase A outputPath must not exist before promote: %s err=%v", evA.OutputPath, serr)
	}
	parentPIDA := hardKillChild("phaseA-ffmpeg-started")
	killVerifiedChildFFmpeg(t, evA.FFmpegPID, parentPIDA, absFFmpegExe)
	if _, serr := os.Stat(evA.OutputPath); !os.IsNotExist(serr) {
		t.Fatalf("Phase A outputPath unexpectedly appeared after hard kill: %s", evA.OutputPath)
	}
	checkSentinels("after-phaseA-kill")

	// Restart same dataDir without hold env.
	startServer()
	r1, _ := findTask(task1ID)
	r2, _ := findTask(task2ID)
	if r1.Status != "done" || r2.Status != "error" {
		t.Fatalf("Phase A restart statuses invalid: t1=%s t2=%s", r1.Status, r2.Status)
	}
	if sha, _, _ := fileSHA256Hex(task1File); sha != task1SHA {
		t.Fatalf("Phase A altered Task #1 output hash")
	}
	hResA := mustHTTPGetJSON(t, childBase+"/api/health")
	var hDataA struct {
		Recovery struct {
			InterruptedLocalCount int   `json:"interruptedLocalCount"`
			OrphanTempCount       int   `json:"orphanTempCount"`
			OrphanTempBytes       int64 `json:"orphanTempBytes"`
		} `json:"recovery"`
	}
	_ = json.Unmarshal(hResA.Data, &hDataA)
	t.Logf("Phase A restart recovery: %+v", hDataA.Recovery)
	if hDataA.Recovery.InterruptedLocalCount < 1 || hDataA.Recovery.OrphanTempCount < 2 {
		t.Fatalf("Phase A expected interruptedLocal>=1 and orphanTempCount>=2 (work_dir+merge_temp): %+v", hDataA.Recovery)
	}
	if _, serr := os.Stat(evA.TempPath); serr != nil {
		t.Fatalf("Phase A crashed merge_temp was not preserved by default: %v", serr)
	}
	// Retry Task #2 cleanly and validate output plays through ffmpeg.
	retry2ID := makeTask("r73f_merge_started_crash_2", 2, task2ID)
	var retry2Done bool
	for i := 0; i < 80; i++ {
		if row, ok := findTask(retry2ID); ok && row.Status == "done" {
			retry2Done = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !retry2Done {
		t.Fatalf("Phase A retry Task #2 (id=%d) did not reach done", retry2ID)
	}
	var retry2File string
	if ents, rerr := os.ReadDir(dlDir); rerr == nil {
		for _, e := range ents {
			if strings.HasPrefix(e.Name(), "r73f_merge_started_crash_2 ") && strings.HasSuffix(e.Name(), ".mp4") {
				retry2File = filepath.Join(dlDir, e.Name())
				break
			}
		}
	}
	if retry2File == "" {
		t.Fatalf("Phase A retry output file not found in %s", dlDir)
	}
	if out, ferr := exec.Command(absFFmpegExe, "-v", "error", "-i", retry2File, "-f", "null", "-").CombinedOutput(); ferr != nil {
		t.Fatalf("Phase A retried output failed ffmpeg decode: %v %s", ferr, out)
	}
	checkSentinels("after-phaseA-retry")
	stopGracefully("phaseA-restart")

	// Phase B: hard crash right after FFmpeg wrote .kamiyadown-merge-*.mp4, right before atomic promote.
	startedFileB := filepath.Join(tmpDir, "merge-started-b.json")
	readyFileB := filepath.Join(tmpDir, "merge-ready-b.json")
	startServer(
		"KAMIYADOWN_QA_MERGE_STARTED_FILE="+startedFileB,
		"KAMIYADOWN_QA_MERGE_HOLD_READY_FILE="+readyFileB,
		"KAMIYADOWN_QA_MERGE_HOLD_PHASE=before_promote",
	)
	task3ID := makeTask("r73f_merge_prepromote_crash_3", 3, 0)
	evB := waitEvent(readyFileB)
	infoB, berr := os.Stat(evB.TempPath)
	if berr != nil || infoB.Size() <= 0 {
		t.Fatalf("Phase B expected non-empty merge temp file before promote: err=%v info=%v", berr, infoB)
	}
	if _, serr := os.Stat(evB.OutputPath); !os.IsNotExist(serr) {
		t.Fatalf("Phase B outputPath must not exist before promote: %s err=%v", evB.OutputPath, serr)
	}
	parentPIDB := hardKillChild("phaseB-before-promote")
	if evBS, err := os.ReadFile(startedFileB); err == nil {
		var sEv mergeEvent
		if json.Unmarshal(evBS, &sEv) == nil && sEv.FFmpegPID > 0 {
			killVerifiedChildFFmpeg(t, sEv.FFmpegPID, parentPIDB, absFFmpegExe)
		}
	}
	// Simulate user file collision at the exact output path of Task #3 AND verify crashed merge_temp preserved.
	collisionSentinel := []byte("user-collision-sentinel-must-never-be-overwritten")
	if err := os.WriteFile(evB.OutputPath, collisionSentinel, 0600); err != nil {
		t.Fatal(err)
	}

	// Restart same dataDir without hold env.
	startServer()
	r3, _ := findTask(task3ID)
	if r3.Status != "error" {
		t.Fatalf("Phase B task #3 must recover to error (never done), got %s", r3.Status)
	}
	if _, serr := os.Stat(evB.TempPath); serr != nil {
		t.Fatalf("Phase B crashed merge_temp was not preserved by default: %v", serr)
	}
	// Also test retry collision on a task whose exact FilePath is pre-occupied by a user sentinel.
	retry3ID := makeTask("r73f_merge_prepromote_crash_3", 3, task3ID)
	var retry3Row taskRow
	for i := 0; i < 80; i++ {
		if row, ok := findTask(retry3ID); ok && (row.Status == "error" || row.Status == "done") {
			retry3Row = row
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if retry3Row.Status != "done" && (retry3Row.Status != "error" || !strings.Contains(retry3Row.ErrorMessage, "目标文件已经存在")) {
		t.Fatalf("Phase B unexpected retry result: %+v", retry3Row)
	}
	gotCollision, cerr := os.ReadFile(evB.OutputPath)
	if cerr != nil || !bytes.Equal(gotCollision, collisionSentinel) {
		t.Fatalf("Phase B user collision sentinel damaged: err=%v got=%q", cerr, gotCollision)
	}
	if sha, _, _ := fileSHA256Hex(task1File); sha != task1SHA {
		t.Fatalf("Phase B altered Task #1 output hash")
	}
	checkSentinels("after-phaseB-collision")
	stopGracefully("phaseB-final")
}
