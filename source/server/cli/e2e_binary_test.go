package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skip2/go-qrcode"
)

func pickFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func runCLIExe(t *testing.T, exe string, stdin string, args ...string) (Envelope, string, string, int) {
	t.Helper()
	cmd := exec.Command(exe, args...)
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("exec %s %v failed: %v", exe, args, err)
		}
	}
	isSession := false
	for _, a := range args {
		if a == "session" {
			isSession = true
			break
		}
	}
	var env Envelope
	if outBuf.Len() > 0 && !isSession {
		if jerr := json.Unmarshal(bytes.TrimSpace(outBuf.Bytes()), &env); jerr != nil {
			t.Fatalf("stdout is not valid single JSON for %v: %v\nstdout=%s\nstderr=%s", args, jerr, outBuf.String(), errBuf.String())
		}
	}
	return env, outBuf.String(), errBuf.String(), exitCode
}

func TestRoundB_RealBinaryE2E(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R72_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R72_E2E=1 to run real binary E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	ffmpegExe := os.Getenv("KAMIYADOWN_FFMPEG_EXE")
	ffprobeExe := os.Getenv("KAMIYADOWN_FFPROBE_EXE")
	if serverExe == "" || cliExe == "" || ffmpegExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE / KAMIYADOWN_FFMPEG_EXE")
	}

	tmpDir := t.TempDir()
	// Generate synthetic copyright-free media
	vPath := filepath.Join(tmpDir, "synth_v.mp4")
	aPath := filepath.Join(tmpDir, "synth_a.m4a")
	if out, err := exec.Command(ffmpegExe, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30", "-t", "2",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-movflags", "+faststart", vPath).CombinedOutput(); err != nil {
		t.Fatalf("synth video: %v %s", err, out)
	}
	if out, err := exec.Command(ffmpegExe, "-y", "-hide_banner", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:a", "aac", "-b:a", "128k", "-movflags", "+faststart", aPath).CombinedOutput(); err != nil {
		t.Fatalf("synth audio: %v %s", err, out)
	}
	videoBytes, _ := os.ReadFile(vPath)
	audioBytes, _ := os.ReadFile(aPath)

	// Local 127.0.0.1 mock Bilibili API + media server
	const mockSess = "MOCK_SESSDATA_DO_NOT_LEAK_98765"
	const mockQRKey = "MOCK_QRKEY_DO_NOT_LEAK_54321"
	var qrPollCount atomic.Int32
	var qrGenCount atomic.Int32
	var mockSrv *httptest.Server
	mockSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/x/space/myinfo":
			w.Header().Set("Content-Type", "application/json")
			if strings.Contains(r.Header.Get("Cookie"), mockSess) {
				_, _ = w.Write([]byte(`{"code":0,"message":"0","data":{"mid":1}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":-101,"message":"账号未登录"}`))
			}
		case "/x/passport-login/web/qrcode/generate":
			qrGenCount.Add(1)
			qr, _ := qrcode.New("https://passport.bilibili.com/scan?qrcode_key="+mockQRKey, qrcode.Medium)
			_ = qr
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"message":"0","data":{"url":"https://passport.bilibili.com/scan?qrcode_key=` + mockQRKey + `","qrcode_key":"` + mockQRKey + `"}}`))
		case "/x/passport-login/web/qrcode/poll":
			n := qrPollCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			switch n {
			case 1:
				_, _ = w.Write([]byte(`{"code":0,"data":{"code":86101,"message":"未扫码"}}`))
			case 2:
				_, _ = w.Write([]byte(`{"code":0,"data":{"code":86038,"message":"二维码已失效"}}`))
			case 3:
				_, _ = w.Write([]byte(`{"code":0,"data":{"code":86090,"message":"二维码已扫码未确认"}}`))
			default:
				http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: mockSess, Path: "/"})
				_, _ = w.Write([]byte(`{"code":0,"data":{"code":0,"message":"","refresh_token":"MOCK_RT_SECRET"}}`))
			}
		case "/x/web-interface/wbi/view":
			w.Header().Set("Content-Type", "application/json")
			bvid := r.URL.Query().Get("bvid")
			if bvid == "BV1FAIL00000" {
				_, _ = w.Write([]byte(`{"code":-404,"message":"稿件不存在"}`))
				return
			}
			_, _ = w.Write([]byte(`{"code":0,"data":{"bvid":"` + bvid + `","title":"合成测试视频","pic":"https://example.com/c.jpg","owner":{"mid":1,"name":"合成UP"},"duration":2,"pages":[{"cid":101,"page":1,"part":"第1集","duration":2,"dimension":{"width":640,"height":360}}]}}`))
		case "/x/player/wbi/playurl", "/x/player/playurl":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"data":{"accept_quality":[80,64],"timelength":2000,"dash":{"duration":2,"video":[{"id":80,"baseUrl":"%s/video.mp4","backupUrl":[],"bandwidth":500000,"codecid":7,"codecs":"avc1.64001e","width":640,"height":360,"frameRate":"30"}],"audio":[{"id":30280,"baseUrl":"%s/audio.m4a","backupUrl":[],"bandwidth":128000,"codecs":"mp4a.40.2"}]}}}`, mockSrv.URL, mockSrv.URL)))
		case "/x/web-interface/nav":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/v2/dm/web/seg.so":
			// Return empty 200 so danmaku path gracefully reports empty when not needed
			w.WriteHeader(http.StatusOK)
		case "/video.mp4":
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r72-v"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(videoBytes)))
			_, _ = w.Write(videoBytes)
		case "/audio.m4a":
			w.Header().Set("Content-Type", "audio/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"r72-a"`)
			w.Header().Set("Content-Length", strconv.Itoa(len(audioBytes)))
			_, _ = w.Write(audioBytes)
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockSrv.Close()

	// Start isolated QA backend server on ephemeral port
	srvPort := pickFreePort(t)
	lanPort := pickFreePort(t)
	dataDir := filepath.Join(tmpDir, "data")
	dlDir := filepath.Join(tmpDir, "下载 目录 中文")
	_ = os.MkdirAll(dataDir, 0755)
	_ = os.MkdirAll(dlDir, 0755)
	serverWorkDir := filepath.Dir(serverExe)
	srvCmd := exec.Command(serverExe, "--headless", "--port="+strconv.Itoa(srvPort), "--data-dir="+dataDir, "--allow-loopback-media")
	srvCmd.Dir = serverWorkDir
	srvCmd.Env = append(os.Environ(), "KAMIYADOWN_QA_BILI_UPSTREAM="+mockSrv.URL)
	var srvLog bytes.Buffer
	srvCmd.Stdout = &srvLog
	srvCmd.Stderr = &srvLog
	if err := srvCmd.Start(); err != nil {
		t.Fatalf("start qa server: %v", err)
	}
	defer func() {
		_ = srvCmd.Process.Kill()
		_ = srvCmd.Wait()
	}()

	baseURL := fmt.Sprintf("http://127.0.0.1:%d", srvPort)
	lanURL := fmt.Sprintf("http://127.0.0.1:%d", lanPort)
	ready := false
	for i := 0; i < 40; i++ {
		if resp, err := http.Get(baseURL + "/api/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("qa server did not become ready:\n%s", srvLog.String())
	}

	var allOutput strings.Builder
	record := func(out, err string) { allOutput.WriteString(out); allOutput.WriteString(err) }

	// 1. Health
	env, out, errS, code := runCLIExe(t, cliExe, "", "--server", baseURL, "health")
	record(out, errS)
	if code != 0 || !env.OK {
		t.Fatalf("health failed: code=%d out=%s err=%s", code, out, errS)
	}

	// 2. Unattended parse while logged out -> exit 3 AUTH_REQUIRED
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "--non-interactive", "parse", "BV1xx411c7mD")
	record(out, errS)
	if code != ExitAuthOrConfirm || env.Error == nil || env.Error.Code != "AUTH_REQUIRED" {
		t.Fatalf("expected AUTH_REQUIRED exit 3, got code=%d out=%s", code, out)
	}

	// 3. Interactive QR login (waiting -> expired -> refresh -> scanned -> confirmed)
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "--no-color", "auth", "login", "--force-qr-tty", "--poll-ms", "20", "--max-refresh", "2")
	record(out, errS)
	if code != 0 || !env.OK || qrGenCount.Load() != 2 {
		t.Fatalf("QR login failed: code=%d qrGen=%d out=%s err=%s", code, qrGenCount.Load(), out, errS)
	}
	if !strings.Contains(errS, "█") || !strings.Contains(errS, "已过期") || !strings.Contains(errS, "已扫码") {
		t.Fatalf("missing QR terminal states on stderr: %s", errS)
	}

	// 4. Shared GUI login check & already-logged-in skip
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "auth", "status")
	record(out, errS)
	if code != 0 || !strings.Contains(out, `"logged_in":true`) {
		t.Fatalf("expected logged_in true: %s", out)
	}

	// 5. Config set with Chinese + space folder path
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "config", "set", "--folder", dlDir, "--tier", "fast")
	record(out, errS)
	if code != 0 || !env.OK {
		t.Fatalf("config set failed: %s %s", out, errS)
	}

	// 6. Inspect + strict rejection without --allow-fallback
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "inspect", "BV1xx411c7mD")
	record(out, errS)
	if code != 0 || !strings.Contains(out, `"quality":80`) {
		t.Fatalf("inspect failed: %s %s", out, errS)
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "plan", "BV1xx411c7mD", "--quality", "120")
	record(out, errS)
	if code != 1 || env.OK {
		t.Fatalf("expected strict rejection for q=120, got code=%d out=%s", code, out)
	}

	// 7. Single download (MKV) + wait + ffprobe verification
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "download", "BV1xx411c7mD", "--quality", "80", "--container", "mkv", "--wait")
	record(out, errS)
	if code != 0 || !env.OK {
		t.Fatalf("single download failed: code=%d out=%s err=%s", code, out, errS)
	}
	entries, _ := os.ReadDir(dlDir)
	var mkvFile string
	for _, e := range entries {
		if strings.HasSuffix(strings.ToLower(e.Name()), ".mkv") {
			mkvFile = filepath.Join(dlDir, e.Name())
		}
	}
	if mkvFile == "" {
		t.Fatalf("expected downloaded .mkv in %s, found %v", dlDir, entries)
	}
	if ffprobeExe != "" {
		probeOut, perr := exec.Command(ffprobeExe, "-v", "error", "-show_entries", "stream=codec_type,codec_name", "-of", "json", mkvFile).Output()
		if perr != nil || !strings.Contains(string(probeOut), `"video"`) || !strings.Contains(string(probeOut), `"audio"`) {
			t.Fatalf("ffprobe check failed: err=%v out=%s", perr, probeOut)
		}
	}

	// 8. Partial failure batch (--batch with 1 good + 1 bad bvid) -> exit 1
	batchPath := filepath.Join(tmpDir, "batch.txt")
	_ = os.WriteFile(batchPath, []byte("BV1xx411c7mD\nBV1FAIL00000\n"), 0644)
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "download", "--batch", batchPath, "--quality", "80", "--wait")
	record(out, errS)
	if code != 1 || env.Error == nil || env.Error.Code != "PARTIAL_FAILURE" {
		t.Fatalf("expected PARTIAL_FAILURE exit 1, got code=%d out=%s", code, out)
	}

	// 9. Queue CSV export & delete confirmation guard
	csvPath := filepath.Join(tmpDir, "导出 记录.csv")
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "export-csv", "--out", csvPath)
	record(out, errS)
	if code != 0 {
		t.Fatalf("export-csv failed: %s %s", out, errS)
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "delete", "1")
	record(out, errS)
	if code != ExitAuthOrConfirm {
		t.Fatalf("expected exit 3 without --yes on queue delete, got %d", code)
	}

	// 10. Read-only startup status (never mutates OS startup)
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "startup", "status")
	record(out, errS)
	if code != 0 || !env.OK {
		t.Fatalf("startup status failed: %s %s", out, errS)
	}

	// 11. Loopback LAN: config -> staged task -> claim create -> info -> download -> SHA verify -> revoke
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "lan", "config", "--enable", "--bind-ip", "127.0.0.1", "--port", strconv.Itoa(lanPort), "--stage-ttl-hours", "24", "--stage-max-mb", "1024", "--claim-ttl-minutes", "30")
	record(out, errS)
	if code != 0 || !env.OK {
		t.Fatalf("lan config failed: %s %s", out, errS)
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "download", "BV1xx411c7mD", "--quality", "80", "--delivery", "staged", "--wait")
	record(out, errS)
	if code != 0 || !env.OK {
		t.Fatalf("staged download failed: %s %s", out, errS)
	}
	var listResp struct {
		Tasks []struct {
			ID           int64  `json:"id"`
			DeliveryMode string `json:"deliveryMode"`
			Status       string `json:"status"`
		} `json:"tasks"`
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "list")
	record(out, errS)
	_ = json.Unmarshal([]byte(mustJSONData(t, env.Data)), &listResp)
	var stagedID int64
	for _, row := range listResp.Tasks {
		if row.DeliveryMode == "staged" && row.Status == "done" {
			stagedID = row.ID
			break
		}
	}
	if stagedID == 0 {
		t.Fatalf("no completed staged task found: %s", out)
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "lan", "claim", "create", strconv.FormatInt(stagedID, 10))
	record(out, errS)
	if code != 0 {
		t.Fatalf("lan claim create failed: %s %s", out, errS)
	}
	var claimData struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal([]byte(mustJSONData(t, env.Data)), &claimData)
	claimOut := filepath.Join(tmpDir, "claim_saved.mp4")
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "--lan-server", lanURL, "lan", "claim", "download", claimData.Code, "--out", claimOut)
	record(out, errS)
	if code != 0 {
		t.Fatalf("lan claim download failed: %s %s", out, errS)
	}
	savedBytes, err := os.ReadFile(claimOut)
	if err != nil || len(savedBytes) < 1000 {
		t.Fatalf("claim saved file invalid: err=%v len=%d", err, len(savedBytes))
	}
	// Verify saved file via queue save produces identical SHA-256
	qSaveOut := filepath.Join(tmpDir, "queue_saved.mp4")
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "save", strconv.FormatInt(stagedID, 10), "--out", qSaveOut)
	record(out, errS)
	if code != 0 {
		t.Fatalf("queue save failed: %s %s", out, errS)
	}
	qBytes, _ := os.ReadFile(qSaveOut)
	if sha256Hex(savedBytes) != sha256Hex(qBytes) {
		t.Fatalf("SHA-256 mismatch between lan claim download and queue save")
	}

	// 12. JSONL session with correlated IDs + malformed JSON recovery
	sessIn := "{\"id\":\"s1\",\"command\":\"health\",\"args\":[]}\n{bad\n{\"id\":\"s2\",\"command\":\"lan workbench consent\",\"args\":[\"--label\",\"audit-cli\"]}\n{\"id\":\"s3\",\"command\":\"exit\",\"args\":[]}\n"
	_, out, errS, code = runCLIExe(t, cliExe, sessIn, "--server", baseURL, "--lan-server", lanURL, "session")
	record(out, errS)
	if code != 0 || !strings.Contains(out, `"id":"s1"`) || !strings.Contains(out, `"exit_code":2`) || !strings.Contains(out, `"id":"s2"`) || !strings.Contains(out, `"authorized":true`) {
		t.Fatalf("session failed: code=%d out=%s err=%s", code, out, errS)
	}

	// 13. Zero secret leakage across ALL stdout/stderr/server logs
	all := allOutput.String() + srvLog.String()
	for _, secret := range []string{mockSess, mockQRKey, "MOCK_RT_SECRET"} {
		if strings.Contains(all, secret) {
			t.Fatalf("SECRET LEAK DETECTED (%s) in CLI or server output!", secret)
		}
	}
	t.Logf("PASS Round B real binary E2E: mkv=%d B claim=%d B sha=%s qrGen=%d", len(videoBytes), len(savedBytes), sha256Hex(savedBytes)[:12], qrGenCount.Load())
}

func mustJSONData(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
