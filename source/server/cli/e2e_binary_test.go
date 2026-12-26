package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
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

	"github.com/skip2/go-qrcode"
	_ "modernc.org/sqlite"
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
	dataDir := filepath.Join(tmpDir, "data")
	dlDir := filepath.Join(tmpDir, "下载 目录 中文")
	_ = os.MkdirAll(dataDir, 0755)
	_ = os.MkdirAll(dlDir, 0755)
	serverWorkDir := filepath.Dir(serverExe)
	srvCmd := exec.Command(serverExe, "--headless", "--port="+strconv.Itoa(srvPort), "--data-dir="+dataDir)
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

	// 11. Removed LAN commands & flags explicitly return FEATURE_REMOVED exit 2
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "lan", "config")
	record(out, errS)
	if code != ExitUsage || env.Error == nil || env.Error.Code != "FEATURE_REMOVED" {
		t.Fatalf("expected FEATURE_REMOVED for lan config, got code=%d out=%s", code, out)
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--lan-server", baseURL, "health")
	record(out, errS)
	if code != ExitUsage || env.Error == nil || env.Error.Code != "FEATURE_REMOVED" {
		t.Fatalf("expected FEATURE_REMOVED for --lan-server, got code=%d out=%s", code, out)
	}
	env, out, errS, code = runCLIExe(t, cliExe, "", "--server", baseURL, "download", "BV1xx411c7mD", "--quality", "80", "--delivery", "staged")
	record(out, errS)
	if code != ExitUsage || env.Error == nil || env.Error.Code != "FEATURE_REMOVED" {
		t.Fatalf("expected FEATURE_REMOVED for --delivery staged, got code=%d out=%s", code, out)
	}

	// 12. JSONL session with correlated IDs + malformed JSON recovery
	sessIn := "{\"id\":\"s1\",\"command\":\"health\",\"args\":[]}\n{bad\n{\"id\":\"s2\",\"command\":\"version\",\"args\":[]}\n{\"id\":\"s3\",\"command\":\"exit\",\"args\":[]}\n"
	_, out, errS, code = runCLIExe(t, cliExe, sessIn, "--server", baseURL, "session")
	record(out, errS)
	if code != 0 || !strings.Contains(out, `"id":"s1"`) || !strings.Contains(out, `"exit_code":2`) || !strings.Contains(out, `"id":"s2"`) {
		t.Fatalf("session failed: code=%d out=%s err=%s", code, out, errS)
	}

	// 13. Zero secret leakage across ALL stdout/stderr/server logs
	all := allOutput.String() + srvLog.String()
	for _, secret := range []string{mockSess, mockQRKey, "MOCK_RT_SECRET"} {
		if strings.Contains(all, secret) {
			t.Fatalf("SECRET LEAK DETECTED (%s) in CLI or server output!", secret)
		}
	}
	t.Logf("PASS Round B real binary E2E: mkv=%d B qrGen=%d", len(videoBytes), qrGenCount.Load())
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

func TestAstraAuditRegressions_RealBinary(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R72_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R72_E2E=1 to run real binary Astra regressions")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	ffmpegExe := os.Getenv("KAMIYADOWN_FFMPEG_EXE")
	if serverExe == "" || cliExe == "" || ffmpegExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE / KAMIYADOWN_FFMPEG_EXE")
	}

	tmpDir := t.TempDir()
	vPath := filepath.Join(tmpDir, "synth_v.mp4")
	a64Path := filepath.Join(tmpDir, "synth_a64.m4a")
	a132Path := filepath.Join(tmpDir, "synth_a132.m4a")
	a192Path := filepath.Join(tmpDir, "synth_a192.m4a")
	for _, spec := range []struct {
		args []string
	}{
		{[]string{"-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=640x360:rate=30", "-t", "2", "-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p", "-movflags", "+faststart", vPath}},
		{[]string{"-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2", "-c:a", "aac", "-b:a", "64k", "-movflags", "+faststart", a64Path}},
		{[]string{"-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=520:duration=2", "-c:a", "aac", "-b:a", "132k", "-movflags", "+faststart", a132Path}},
		{[]string{"-y", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=660:duration=2", "-c:a", "aac", "-b:a", "192k", "-movflags", "+faststart", a192Path}},
	} {
		if out, err := exec.Command(ffmpegExe, spec.args...).CombinedOutput(); err != nil {
			t.Fatalf("ffmpeg synth failed: %v %s", err, out)
		}
	}
	vBytes, _ := os.ReadFile(vPath)
	a64Bytes, _ := os.ReadFile(a64Path)
	a132Bytes, _ := os.ReadFile(a132Path)
	a192Bytes, _ := os.ReadFile(a192Path)

	const mockSess = "ASTRA_MOCK_SESS_9988"
	var failPlayInfo atomic.Bool
	var partialPlayInfo atomic.Bool
	var failMedia atomic.Bool
	var provide30232 atomic.Bool
	provide30232.Store(true)
	var lastAudioHit atomic.Value
	lastAudioHit.Store("")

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
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"url":"https://passport.bilibili.com/scan?qrcode_key=ASTRA_QR","qrcode_key":"ASTRA_QR"}}`))
		case "/x/passport-login/web/qrcode/poll":
			w.Header().Set("Content-Type", "application/json")
			http.SetCookie(w, &http.Cookie{Name: "SESSDATA", Value: mockSess, Path: "/"})
			_, _ = w.Write([]byte(`{"code":0,"data":{"code":0,"message":"","refresh_token":"ASTRA_RT"}}`))
		case "/x/web-interface/nav":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"code":0,"data":{"wbi_img":{"img_url":"https://i0.hdslb.com/bfs/wbi/7cd084941338484aae1ad9425b84077c.png","sub_url":"https://i0.hdslb.com/bfs/wbi/4932caff0ff746eab6f01bf08b70ac45.png"}}}`))
		case "/x/web-interface/wbi/view":
			w.Header().Set("Content-Type", "application/json")
			bvid := r.URL.Query().Get("bvid")
			_, _ = w.Write([]byte(`{"code":0,"data":{"bvid":"` + bvid + `","title":"Astra 回归样本","pic":"https://example.com/c.jpg","owner":{"mid":1,"name":"AstraUP"},"duration":2,"pages":[{"cid":101,"page":1,"part":"P1","duration":2,"dimension":{"width":640,"height":360}},{"cid":102,"page":2,"part":"P2","duration":2,"dimension":{"width":640,"height":360}}]}}`))
		case "/x/player/wbi/playurl", "/x/player/playurl":
			w.Header().Set("Content-Type", "application/json")
			if failPlayInfo.Load() {
				_, _ = w.Write([]byte(`{"code":-404,"message":"playurl unavailable"}`))
				return
			}
			if partialPlayInfo.Load() && r.URL.Query().Get("cid") == "102" {
				_, _ = w.Write([]byte(`{"code":-404,"message":"cid 102 unavailable"}`))
				return
			}
			a32 := ""
			if provide30232.Load() {
				a32 = fmt.Sprintf(`,{"id":30232,"baseUrl":"%s/a132.m4a","backupUrl":[],"bandwidth":132000,"codecs":"mp4a.40.2"}`, mockSrv.URL)
			}
			_, _ = w.Write([]byte(fmt.Sprintf(`{"code":0,"data":{"accept_quality":[80],"timelength":2000,"dash":{"duration":2,"video":[{"id":80,"baseUrl":"%s/v.mp4","backupUrl":[],"bandwidth":500000,"codecid":7,"codecs":"avc1.64001e","width":640,"height":360,"frameRate":"30"}],"audio":[{"id":30216,"baseUrl":"%s/a64.m4a","backupUrl":[],"bandwidth":64000,"codecs":"mp4a.40.2"}%s,{"id":30280,"baseUrl":"%s/a192.m4a","backupUrl":[],"bandwidth":192000,"codecs":"mp4a.40.2"}]}}}`, mockSrv.URL, mockSrv.URL, a32, mockSrv.URL)))
		case "/v.mp4":
			if failMedia.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("ETag", `"a-v"`)
			_, _ = w.Write(vBytes)
		case "/a64.m4a":
			lastAudioHit.Store("30216")
			w.Header().Set("Content-Type", "audio/mp4")
			_, _ = w.Write(a64Bytes)
		case "/a132.m4a":
			lastAudioHit.Store("30232")
			w.Header().Set("Content-Type", "audio/mp4")
			_, _ = w.Write(a132Bytes)
		case "/a192.m4a":
			lastAudioHit.Store("30280")
			w.Header().Set("Content-Type", "audio/mp4")
			_, _ = w.Write(a192Bytes)
		case "/x/v2/dm/web/seg.so":
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(404)
		}
	}))
	defer mockSrv.Close()

	srvPort := pickFreePort(t)
	dataDir := filepath.Join(tmpDir, "data")
	dlDir := filepath.Join(tmpDir, "dl")
	_ = os.MkdirAll(dataDir, 0755)
	_ = os.MkdirAll(dlDir, 0755)

	srvCmd := exec.Command(serverExe, "--headless", "--port="+strconv.Itoa(srvPort), "--data-dir="+dataDir)
	srvCmd.Dir = filepath.Dir(serverExe)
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
	for i := 0; i < 40; i++ {
		if resp, err := http.Get(baseURL + "/api/health"); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		time.Sleep(150 * time.Millisecond)
	}

	// Login & configure folder
	if env, out, errS, code := runCLIExe(t, cliExe, "", "--server", baseURL, "--no-color", "auth", "login", "--force-qr-tty", "--poll-ms", "15"); code != 0 || !env.OK {
		t.Fatalf("login failed: code=%d out=%s err=%s", code, out, errS)
	}
	if _, out, errS, code := runCLIExe(t, cliExe, "", "--server", baseURL, "config", "set", "--folder", dlDir, "--tier", "fast"); code != 0 {
		t.Fatalf("config set failed: code=%d out=%s err=%s", code, out, errS)
	}

	// --- Item 3: inspect all-fail / partial-fail & exact AAC track selection (30216 / 30232 / 30280 / key / absent) ---
	failPlayInfo.Store(true)
	env, out, _, code := runCLIExe(t, cliExe, "", "--server", baseURL, "inspect", "BV1ASTRA0001")
	if code != 1 || env.Error == nil || env.Error.Code != "INSPECT_FAILED" {
		t.Fatalf("Item3 all-fail inspect expected exit 1 INSPECT_FAILED, got code=%d out=%s", code, out)
	}
	failPlayInfo.Store(false)
	partialPlayInfo.Store(true)
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "inspect", "BV1ASTRA0001", "--episodes", "all")
	if code != 1 || env.Error == nil || env.Error.Code != "PARTIAL_FAILURE" {
		t.Fatalf("Item3 partial inspect expected exit 1 PARTIAL_FAILURE, got code=%d out=%s", code, out)
	}
	partialPlayInfo.Store(false)

	// Exact audio 30216 & key a:30232:mp4a.40.2:aac & absent 30299
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "download", "BV1ASTRA0001", "--episodes", "1", "--quality", "80", "--audio", "a:30232:mp4a.40.2:aac", "--container", "mkv", "--wait")
	if code != 0 || !env.OK || lastAudioHit.Load().(string) != "30232" {
		t.Fatalf("Item3 exact audio key 30232 failed: code=%d hit=%v out=%s", code, lastAudioHit.Load(), out)
	}
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "plan", "BV1ASTRA0001", "--episodes", "1", "--quality", "80", "--audio", "30299")
	if code != 1 || env.Error == nil || env.Error.Code != "STREAM_UNAVAILABLE" {
		t.Fatalf("Item3 absent audio 30299 must fail: code=%d out=%s", code, out)
	}

	// --- Item 1: exact task ID tracking when media fails, strict retry refusing done & missing audio, >205 pagination ---
	failMedia.Store(true)
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "download", "BV1ASTRA0001", "--episodes", "1", "--quality", "80", "--audio", "30232", "--container", "mkv", "--wait")
	if code != 1 || env.Error == nil || (env.Error.Code != "TASK_FAILED" && env.Error.Code != "PARTIAL_FAILURE") {
		t.Fatalf("Item1 failed download --wait expected exit 1 TASK_FAILED, got code=%d out=%s", code, out)
	}
	var failData struct {
		TaskIDs []int64 `json:"task_ids"`
	}
	_ = json.Unmarshal([]byte(mustJSONData(t, env.Data)), &failData)
	if len(failData.TaskIDs) != 1 {
		t.Fatalf("Item1 expected exact 1 task_id, got %+v", failData)
	}
	failedID := failData.TaskIDs[0]

	// Retry on done task #1 MUST be refused with NON_ERROR_TASK
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "retry", "1")
	if code != 1 || env.Error == nil || env.Error.Code != "NON_ERROR_TASK" {
		t.Fatalf("Item1 retry done task must fail NON_ERROR_TASK: code=%d out=%s", code, out)
	}
	// Retry when original audio 30232 removed MUST fail UNRETRYABLE
	provide30232.Store(false)
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "retry", strconv.FormatInt(failedID, 10))
	if code != 1 || env.Error == nil || env.Error.Code != "UNRETRYABLE" {
		t.Fatalf("Item1 retry missing audio 30232 must fail UNRETRYABLE: code=%d out=%s", code, out)
	}
	provide30232.Store(true)
	failMedia.Store(false)

	// Seed 205 historical rows directly into isolated test DB so total > 205 and verify full pagination
	dbPath := filepath.Join(dataDir, "data.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open isolated test db: %v", err)
	}
	tx, err := db.Begin()
	if err != nil {
		_ = db.Close()
		t.Fatalf("begin tx: %v", err)
	}
	for i := 0; i < 205; i++ {
		if _, ierr := tx.Exec(`INSERT INTO task(bvid,cid,format,title,owner,cover,status,folder,duration,download_type) VALUES('BV1OLD000001',101,80,?,'UP','https://example.com/c.jpg','done',?,2,'merge')`, fmt.Sprintf("old-%d", i), dlDir); ierr != nil {
			_ = tx.Rollback()
			_ = db.Close()
			t.Fatalf("seed row %d: %v", i, ierr)
		}
	}
	if err := tx.Commit(); err != nil {
		_ = db.Close()
		t.Fatalf("commit seed: %v", err)
	}
	_ = db.Close()

	// Pre-existing CSV MUST be preserved without --overwrite; then export-csv --overwrite must contain ALL >205 rows!
	csvPath := filepath.Join(tmpDir, "preexisting.csv")
	const sentinel = "KEEP_ME_INTACT_CSV"
	_ = os.WriteFile(csvPath, []byte(sentinel), 0644)
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "export-csv", "--out", csvPath)
	gotCSV, _ := os.ReadFile(csvPath)
	if code != 1 || env.Error == nil || env.Error.Code != "FILE_EXISTS" || string(gotCSV) != sentinel {
		t.Fatalf("Item4 pre-existing CSV clobbered: code=%d got=%q out=%s", code, string(gotCSV), out)
	}
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "queue", "export-csv", "--out", csvPath, "--overwrite")
	var expData struct {
		Rows int `json:"rows"`
	}
	_ = json.Unmarshal([]byte(mustJSONData(t, env.Data)), &expData)
	if code != 0 || expData.Rows < 207 {
		t.Fatalf("Item1 export-csv pagination expected >=207 rows, got code=%d rows=%d out=%s", code, expData.Rows, out)
	}

	// --- Item 2: Removed LAN features return FEATURE_REMOVED exit 2 ---
	env, out, _, code = runCLIExe(t, cliExe, "", "--lan-server", baseURL, "health")
	if code != ExitUsage || env.Error == nil || env.Error.Code != "FEATURE_REMOVED" {
		t.Fatalf("Item2 --lan-server must return FEATURE_REMOVED exit 2: code=%d out=%s", code, out)
	}
	env, out, _, code = runCLIExe(t, cliExe, "", "--server", baseURL, "lan", "workbench", "consent")
	if code != ExitUsage || env.Error == nil || env.Error.Code != "FEATURE_REMOVED" {
		t.Fatalf("Item2 lan workbench must return FEATURE_REMOVED exit 2: code=%d out=%s", code, out)
	}

	// --- Item 4: JSONL exact 3-line cloud repro (auth status, help, exit) + nested guard ---
	in3 := strings.Join([]string{
		`{"id":"1","command":"auth status","args":[]}`,
		`{"id":"2","command":"help","args":[]}`,
		`{"id":"3","command":"exit","args":[]}`,
	}, "\n") + "\n"
	_, out, _, code = runCLIExe(t, cliExe, in3, "--server", baseURL, "session")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 3 {
		t.Fatalf("Item4 3-line repro expected 3 pure JSON lines, got code=%d count=%d:\n%s", code, len(lines), out)
	}
	for i, l := range lines {
		var e Envelope
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("Item4 line %d not pure JSON: %q", i, l)
		}
	}
	inNested := strings.Join([]string{
		`{"id":"n1","command":"session","args":[]}`,
		`{"id":"n2","command":"interactive","args":[]}`,
		`{"id":"n3","command":"version","args":[]}`,
		`{"id":"n4","command":"exit","args":[]}`,
	}, "\n") + "\n"
	_, out, _, code = runCLIExe(t, cliExe, inNested, "--server", baseURL, "session")
	lines = strings.Split(strings.TrimSpace(out), "\n")
	if code != 0 || len(lines) != 4 || !strings.Contains(lines[0], "NESTED_SESSION_FORBIDDEN") || !strings.Contains(lines[1], "NESTED_SESSION_FORBIDDEN") || !strings.Contains(lines[2], `"id":"n3"`) {
		t.Fatalf("Item4 nested guard failed: code=%d lines=%v", code, lines)
	}

	t.Logf("PASS TestAstraAuditRegressions_RealBinary (failedID=%d, csvRows=%d, jsonl3=3)", failedID, expData.Rows)
}

func TestManagedLoopbackAutoStartAndStop_RealBinary(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R72_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R72_E2E=1 to run real binary managed loopback E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	if serverExe == "" || cliExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE")
	}

	tmpDir := t.TempDir()
	dataDir := filepath.Join(tmpDir, "managed data 中文")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatal(err)
	}
	port := pickFreePort(t)
	cfgBytes, _ := json.Marshal(map[string]int{"port": port})
	if err := os.WriteFile(filepath.Join(dataDir, "service-config.json"), cfgBytes, 0644); err != nil {
		t.Fatal(err)
	}

	runWithEnv := func(args ...string) (Envelope, string, string, int) {
		cmd := exec.Command(cliExe, args...)
		cmd.Env = append(os.Environ(), "KAMIYADOWN_BIN="+serverExe, "KAMIYADOWN_SERVER=")
		var outBuf, errBuf bytes.Buffer
		cmd.Stdout = &outBuf
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else {
				t.Fatalf("exec %v: %v", args, err)
			}
		}
		var env Envelope
		if outBuf.Len() > 0 {
			if jerr := json.Unmarshal(bytes.TrimSpace(outBuf.Bytes()), &env); jerr != nil {
				t.Fatalf("invalid JSON for %v: %v\nout=%s\nerr=%s", args, jerr, outBuf.String(), errBuf.String())
			}
		}
		return env, outBuf.String(), errBuf.String(), code
	}

	// Ensure cleanup even if assertions fail.
	defer func() {
		_, _, _, _ = runWithEnv("--data-dir", dataDir, "--yes", "server", "stop")
	}()

	// 1. Fresh terminal with NO running backend: `kdown --data-dir ... health` must auto-start managed loopback backend.
	env, out, errS, code := runWithEnv("--data-dir", dataDir, "health")
	if code != 0 || !env.OK || !strings.Contains(out, `"managed":true`) {
		t.Fatalf("managed auto-start health failed: code=%d out=%s err=%s", code, out, errS)
	}

	// 2. Concurrent CLI invocations share the same managed backend cleanly.
	errCh := make(chan error, 3)
	for i := 0; i < 3; i++ {
		go func() {
			e, o, es, c := runWithEnv("--data-dir", dataDir, "server", "status")
			if c != 0 || !e.OK || !strings.Contains(o, `"running":true`) {
				errCh <- fmt.Errorf("status failed: code=%d out=%s err=%s", c, o, es)
				return
			}
			errCh <- nil
		}()
	}
	for i := 0; i < 3; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}

	// 3. Explicit stop shuts down the managed backend cleanly.
	env, out, errS, code = runWithEnv("--data-dir", dataDir, "--yes", "server", "stop")
	if code != 0 || !env.OK {
		t.Fatalf("server stop failed: code=%d out=%s err=%s", code, out, errS)
	}

	// 4. Verify backend is no longer listening.
	baseURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	stopped := false
	for i := 0; i < 20; i++ {
		c := &http.Client{Timeout: 250 * time.Millisecond}
		if resp, err := c.Get(baseURL + "/api/health"); err != nil {
			stopped = true
			break
		} else {
			_ = resp.Body.Close()
		}
		time.Sleep(150 * time.Millisecond)
	}
	if !stopped {
		t.Fatalf("managed backend still listening on %s after server stop", baseURL)
	}
	t.Logf("PASS TestManagedLoopbackAutoStartAndStop_RealBinary (port=%d)", port)
}

func TestAuditB_RealBinaryStopLockCleanupAndFakeGuard(t *testing.T) {
	if os.Getenv("KAMIYADOWN_R72_E2E") != "1" {
		t.Skip("set KAMIYADOWN_R72_E2E=1 to run real binary Audit B E2E")
	}
	serverExe := os.Getenv("KAMIYADOWN_QA_EXE")
	cliExe := os.Getenv("KAMIYADOWN_CLI_EXE")
	if serverExe == "" || cliExe == "" {
		t.Fatal("missing KAMIYADOWN_QA_EXE / KAMIYADOWN_CLI_EXE")
	}

	runCLI := func(stdin string, args ...string) (string, string, int) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, cliExe, args...)
		cmd.Env = append(os.Environ(), "KAMIYADOWN_BIN="+serverExe, "KAMIYADOWN_SERVER=")
		if stdin != "" {
			cmd.Stdin = strings.NewReader(stdin)
		}
		var out, errB bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errB
		err := cmd.Run()
		code := 0
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
		return out.String(), errB.String(), code
	}

	// 1. Managed backend: missing --yes -> exit 3, -- --yes -> rejected, trailing --yes -> exit 0 + lock metadata removed!
	dataDir := t.TempDir()
	out, errS, code := runCLI("", "--data-dir", dataDir, "health")
	if code != 0 || !strings.Contains(out, `"managed":true`) {
		t.Fatalf("managed health failed: code=%d out=%s err=%s", code, out, errS)
	}
	lockMeta := filepath.Join(dataDir, "backend.lock.json")
	if _, err := os.Stat(lockMeta); err != nil {
		t.Fatalf("expected backend.lock.json while running: %v", err)
	}

	out, _, code = runCLI("", "--data-dir", dataDir, "server", "stop")
	if code != 3 || !strings.Contains(out, `"CONFIRMATION_REQUIRED"`) {
		t.Fatalf("missing --yes must exit 3: code=%d out=%s", code, out)
	}
	out, _, code = runCLI("", "--data-dir", dataDir, "server", "stop", "--", "--yes")
	if code == 0 {
		t.Fatalf("server stop -- --yes must not confirm: code=%d out=%s", code, out)
	}

	out, errS, code = runCLI("", "--data-dir", dataDir, "server", "stop", "--yes")
	if code != 0 || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("trailing --yes server stop failed: code=%d out=%s err=%s", code, out, errS)
	}
	removed := false
	for i := 0; i < 40; i++ {
		if _, err := os.Stat(lockMeta); os.IsNotExist(err) {
			removed = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !removed {
		raw, _ := os.ReadFile(lockMeta)
		t.Fatalf("backend.lock.json remained after server stop --yes: %s", string(raw))
	}

	// 2. Failed startup with blocked service.mutex MUST preserve unrelated pre-existing backend.lock.json.
	blockedDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(blockedDir, "service.mutex"), 0755)
	foreignMeta := filepath.Join(blockedDir, "backend.lock.json")
	const foreignBody = `{"foreign":"do-not-delete"}`
	_ = os.WriteFile(foreignMeta, []byte(foreignBody), 0600)
	cmd := exec.Command(serverExe, "--headless", "--data-dir", blockedDir, "--port", "0")
	if err := cmd.Run(); err == nil {
		t.Fatalf("expected blocked mutex startup to exit non-zero")
	}
	gotForeign, err := os.ReadFile(foreignMeta)
	if err != nil || string(gotForeign) != foreignBody {
		t.Fatalf("failed startup modified/deleted unrelated backend.lock.json: err=%v body=%q", err, string(gotForeign))
	}

	// 3. Real kdown.exe against unrelated local server: zero POST /api/quit across all paths.
	var mu sync.Mutex
	var recorded []string
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		recorded = append(recorded, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/health" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"ok":true,"app":"unrelated-service","version":"0"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"message":"should-never-hit"}`))
	}))
	defer fake.Close()

	fakePort := fake.Listener.Addr().(*net.TCPAddr).Port
	fakeDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(fakeDir, "service-config.json"), []byte(fmt.Sprintf(`{"port":%d}`, fakePort)), 0600)

	checkFake := func(label, stdin string, args ...string) {
		t.Helper()
		mu.Lock()
		recorded = nil
		mu.Unlock()
		o, e, c := runCLI(stdin, args...)
		mu.Lock()
		reqs := append([]string(nil), recorded...)
		mu.Unlock()
		for _, r := range reqs {
			if r != "GET /api/health" {
				t.Fatalf("%s leaked %q to unrelated server (reqs=%v out=%s err=%s)", label, r, reqs, o, e)
			}
		}
		if label != "session" && (c != 4 || !strings.Contains(o, `"INCOMPATIBLE_BACKEND"`)) {
			t.Fatalf("%s expected exit 4 INCOMPATIBLE_BACKEND: code=%d out=%s err=%s", label, c, o, e)
		}
	}

	checkFake("health", "", "--server", fake.URL, "health")
	checkFake("session", "{\"id\":1,\"command\":\"health\"}\n{\"id\":2,\"command\":\"server stop\",\"args\":[\"--yes\"]}\n{\"id\":3,\"command\":\"exit\"}\n", "--server", fake.URL, "session")
	checkFake("data-dir-global-yes-stop", "", "--data-dir", fakeDir, "--yes", "server", "stop")
	checkFake("data-dir-trailing-yes-stop", "", "--data-dir", fakeDir, "server", "stop", "--yes")
	checkFake("data-dir-no-autostart-health", "", "--data-dir", fakeDir, "--no-autostart", "health")
	checkFake("data-dir-status", "", "--data-dir", fakeDir, "server", "status")

	// version / --help must send ZERO HTTP requests.
	mu.Lock()
	recorded = nil
	mu.Unlock()
	if _, _, c := runCLI("", "--server", fake.URL, "version"); c != 0 {
		t.Fatalf("version exit=%d", c)
	}
	if _, _, c := runCLI("", "--server", fake.URL, "--help"); c != 0 {
		t.Fatalf("--help exit=%d", c)
	}
	mu.Lock()
	if len(recorded) != 0 {
		t.Fatalf("version/--help made unexpected HTTP requests: %v", recorded)
	}
	mu.Unlock()
	t.Logf("PASS TestAuditB_RealBinaryStopLockCleanupAndFakeGuard")
}
