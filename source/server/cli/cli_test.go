package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"kamiyadown/bilibili"
	"kamiyadown/common"
	"kamiyadown/task"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/skip2/go-qrcode"
)

func TestTerminalQRRoundTripAndPolarity(t *testing.T) {
	const sample = "https://passport.bilibili.com/h5-app/passport/login/scan?navhide=1&qrcode_key=synthetic_test_only_123"
	qr, err := qrcode.New(sample, qrcode.Medium)
	if err != nil {
		t.Fatal(err)
	}
	bmp := qr.Bitmap()
	matrix := make([]string, len(bmp))
	for y, row := range bmp {
		b := make([]byte, len(row))
		for x, dark := range row {
			if dark {
				b[x] = '#'
			} else {
				b[x] = '.'
			}
		}
		matrix[y] = string(b)
	}

	for _, tc := range []struct {
		name   string
		ansi   bool
		invert bool
	}{
		{"ansi_normal", true, false},
		{"plain_normal", false, false},
		{"plain_invert", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rendered, err := RenderTerminalQR(matrix, QROptions{ANSI: tc.ansi, Invert: tc.invert, Margin: 2})
			if err != nil {
				t.Fatal(err)
			}
			if tc.ansi && !strings.Contains(rendered, "\x1b[30;47m") {
				t.Fatal("expected black-on-white ANSI wrapper")
			}
			if !tc.ansi && strings.Contains(rendered, "\x1b[") {
				t.Fatal("unexpected ANSI code in plain output")
			}
			decoded, err := DecodeTerminalQR(rendered, tc.invert)
			if err != nil {
				t.Fatal(err)
			}
			if len(decoded) < len(matrix) {
				t.Fatalf("decoded rows %d < source rows %d", len(decoded), len(matrix))
			}
			// Compare exact module matrix against decoded grid (handles odd-row bottom padding)
			for y := 0; y < len(matrix); y++ {
				if decoded[y][:len(matrix[y])] != matrix[y] {
					t.Fatalf("row %d mismatch:\ngot:  %s\nwant: %s", y, decoded[y], matrix[y])
				}
			}
		})
	}
}

func TestRedactSecretsAndCSVFormulaEscape(t *testing.T) {
	in := `Cookie: SESSDATA=abc123def; failed https://example.com/?qrcode_key=qk999&downloadToken=dt888&recoveryCode=RC-111&token=tk777 Bearer mysecretjwt`
	out := RedactSecrets(in)
	for _, secret := range []string{"abc123def", "qk999", "dt888", "RC-111", "tk777", "mysecretjwt"} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in %q", secret, out)
		}
	}
	if EscapeCSVCell("=SUM(A1:A2)") != "'=SUM(A1:A2)" {
		t.Fatal("expected leading '=' escaped")
	}
	if EscapeCSVCell("+123") != "'+123" || EscapeCSVCell("@cmd") != "'@cmd" || EscapeCSVCell("-1") != "'-1" {
		t.Fatal("expected formula chars escaped")
	}
	if EscapeCSVCell("标题\n换行") != "标题 换行" {
		t.Fatal("expected newline flattened")
	}
}

func TestInputParserAndEpisodeSelector(t *testing.T) {
	cases := []struct {
		raw  string
		kind string
		val  string
	}{
		{"BV1xx411c7mD", "bv", "BV1xx411c7mD"},
		{"【测试分享】https://www.bilibili.com/video/BV1KX4y1V7sA/?p=1", "bv", "BV1KX4y1V7sA"},
		{"ep123456", "ep", "123456"},
		{"https://www.bilibili.com/bangumi/play/ss99887", "ss", "99887"},
		{"https://www.bilibili.com/medialist/detail/ml445566", "fav", "445566"},
		{"https://space.bilibili.com/12345/favlist?fid=778899", "fav", "778899"},
	}
	for _, tc := range cases {
		p, err := ParseInputID(tc.raw)
		if err != nil || p.Type != tc.kind || p.Value != tc.val {
			t.Fatalf("ParseInputID(%q) = (%+v, %v), want %s:%s", tc.raw, p, err, tc.kind, tc.val)
		}
	}
	if mid, sid, ok := ParseCollectionURL("https://space.bilibili.com/1234/channel/collectiondetail?sid=5678"); !ok || mid != 1234 || sid != 5678 {
		t.Fatalf("ParseCollectionURL failed: %d %d %v", mid, sid, ok)
	}
	eps, err := ParseEpisodeSelector("1,3-4", 5)
	if err != nil || len(eps) != 3 || eps[0] != 1 || eps[1] != 3 || eps[2] != 4 {
		t.Fatalf("ParseEpisodeSelector unexpected: %v %v", eps, err)
	}
	if _, err := ParseEpisodeSelector("6", 5); err == nil {
		t.Fatal("expected out-of-range episode error")
	}
}

func TestStrictSelectionNoSilentDowngrade(t *testing.T) {
	pi := &bilibili.PlayInfo{
		SubtitleStatus: "empty",
		Dash: &bilibili.Dash{
			Duration: 10,
			Video: []bilibili.Media{
				{ID: common.MediaFormat(80), Codecid: 7, Codecs: "avc1.640028", BaseURL: "http://127.0.0.1/v80.mp4", Width: 1920, Height: 1080, FrameRate: "30", Bandwidth: 2000000},
				{ID: common.MediaFormat(64), Codecid: 12, Codecs: "hev1.1.6.L120.90", BaseURL: "http://127.0.0.1/v64.mp4", Width: 1280, Height: 720, FrameRate: "30", Bandwidth: 1000000},
			},
			Audio: []bilibili.Media{
				{ID: common.MediaFormat(30280), Codecs: "mp4a.40.2", BaseURL: "http://127.0.0.1/a.m4a", Bandwidth: 128000},
			},
		},
	}

	// Requesting unavailable quality 120 without --allow-fallback MUST fail.
	if _, err := ResolveSelection(pi, SelectionOptions{DownloadType: "merge", Quality: 120}); err == nil {
		t.Fatal("expected strict error for unavailable quality 120")
	}
	// Requesting unavailable audio hires without --allow-fallback MUST fail.
	if _, err := ResolveSelection(pi, SelectionOptions{DownloadType: "merge", Quality: 80, AudioPref: "hires"}); err == nil {
		t.Fatal("expected strict error for unavailable hires audio")
	}
	// With --allow-fallback, it succeeds AND emits explicit warnings.
	sel, err := ResolveSelection(pi, SelectionOptions{DownloadType: "merge", Quality: 120, AudioPref: "hires", IncludeDanmaku: true, AllowFallback: true})
	if err != nil {
		t.Fatalf("unexpected fallback error: %v", err)
	}
	if sel.OutputExt != ".mkv" || len(sel.Warnings) < 2 {
		t.Fatalf("expected .mkv and >=2 warnings, got ext=%s warnings=%v", sel.OutputExt, sel.Warnings)
	}
}

func TestAuthQRFlowsAndUnattendedNoHang(t *testing.T) {
	var loggedIn atomic.Bool
	var qrGenCount, pollCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/checkLogin":
			if loggedIn.Load() {
				_, _ = w.Write([]byte(`{"success":true,"message":"登录成功"}`))
			} else {
				_, _ = w.Write([]byte(`{"success":false,"message":"未登录"}`))
			}
		case "/api/getQRInfo":
			n := qrGenCount.Add(1)
			qr, _ := qrcode.New("https://passport.bilibili.com/scan?key=mock"+string(rune('0'+n)), qrcode.Medium)
			bmp := qr.Bitmap()
			mat := make([]string, len(bmp))
			for y, row := range bmp {
				b := make([]byte, len(row))
				for x, d := range row {
					if d {
						b[x] = '#'
					} else {
						b[x] = '.'
					}
				}
				mat[y] = string(b)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data":    map[string]any{"key": "secret-qr-key-abc", "matrix": mat},
			})
		case "/api/getQRStatus":
			p := pollCount.Add(1)
			switch p {
			case 1:
				_, _ = w.Write([]byte(`{"success":false,"message":"未扫码","data":{"code":86101,"status":"waiting"}}`))
			case 2:
				_, _ = w.Write([]byte(`{"success":false,"message":"已过期","data":{"code":86038,"status":"expired"}}`))
			case 3:
				_, _ = w.Write([]byte(`{"success":false,"message":"已扫码未确认","data":{"code":86090,"status":"scanned"}}`))
			default:
				loggedIn.Store(true)
				_, _ = w.Write([]byte(`{"success":true,"message":"登录成功","data":{"code":0,"status":"confirmed"}}`))
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	// 1. Unattended while logged out -> exit 3, AUTH_REQUIRED, zero QR noise in stdout.
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--server", srv.URL, "--non-interactive", "auth", "login"}, Env{
		Stdin: strings.NewReader(""), Stdout: &stderr, Stderr: &stderr, IsTTYIn: false, IsTTYErr: false,
	})
	_ = code
	stdout.Reset(); stderr.Reset()
	code = Run([]string{"--server", srv.URL, "--non-interactive", "auth", "login"}, Env{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, IsTTYIn: false, IsTTYErr: false,
	})
	if code != ExitAuthOrConfirm {
		t.Fatalf("expected exit 3 unattended, got %d (%s)", code, stdout.String())
	}
	if strings.Contains(stdout.String(), "█") || strings.Contains(stdout.String(), "secret-qr-key-abc") {
		t.Fatalf("QR noise or key leaked to stdout JSON: %s", stdout.String())
	}

	// 2. Interactive QR flow: waiting -> expired -> refresh -> scanned -> confirmed!
	stdout.Reset(); stderr.Reset()
	code = Run([]string{"--server", srv.URL, "--no-color", "auth", "login", "--force-qr-tty", "--poll-ms", "15", "--max-refresh", "2"}, Env{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, IsTTYIn: false, IsTTYErr: false,
	})
	if code != ExitOK {
		t.Fatalf("expected exit 0 after QR refresh+confirm, got %d stdout=%s stderr=%s", code, stdout.String(), stderr.String())
	}
	if qrGenCount.Load() != 2 {
		t.Fatalf("expected 2 QR generations (initial + refresh), got %d", qrGenCount.Load())
	}
	if !strings.Contains(stderr.String(), "已过期") || !strings.Contains(stderr.String(), "已扫码") || !strings.Contains(stderr.String(), "█") {
		t.Fatalf("expected QR transitions & half-blocks on stderr, got: %s", stderr.String())
	}
	if strings.Contains(stdout.String(), "secret-qr-key-abc") || strings.Contains(stderr.String(), "secret-qr-key-abc") {
		t.Fatal("qr key leaked to output")
	}

	// 3. Already logged in -> skip re-scan!
	stdout.Reset(); stderr.Reset()
	code = Run([]string{"--server", srv.URL, "auth", "login"}, Env{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, IsTTYIn: true, IsTTYErr: true,
	})
	if code != ExitOK || qrGenCount.Load() != 2 || !strings.Contains(stdout.String(), `"already_logged_in":true`) {
		t.Fatalf("expected skip re-scan when already logged in: code=%d qrGen=%d out=%s", code, qrGenCount.Load(), stdout.String())
	}

	// 4. Logout requires --yes!
	stdout.Reset()
	code = Run([]string{"--server", srv.URL, "auth", "logout"}, Env{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr})
	if code != ExitAuthOrConfirm {
		t.Fatalf("expected exit 3 without --yes on logout, got %d", code)
	}
}

func TestSessionJSONLCorrelatedAndErrorRecovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/health" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"status":"ok"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":false,"message":"not mocked"}`))
	}))
	defer srv.Close()

	input := strings.Join([]string{
		`{"id":"req-1","command":"health","args":[]}`,
		`{bad json`,
		`{"id":2,"command":"version","args":[]}`,
		`{"id":3,"command":"exit","args":[]}`,
	}, "\n") + "\n"
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--server", srv.URL, "session"}, Env{
		Stdin: strings.NewReader(input), Stdout: &stdout, Stderr: &stderr,
	})
	if code != ExitOK {
		t.Fatalf("expected session exit 0, got %d (%s)", code, stdout.String())
	}
	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	if len(lines) < 4 {
		t.Fatalf("expected >=4 JSONL responses, got %d: %s", len(lines), stdout.String())
	}
	var e1, e2, e3 Envelope
	_ = json.Unmarshal([]byte(lines[0]), &e1)
	_ = json.Unmarshal([]byte(lines[1]), &e2)
	_ = json.Unmarshal([]byte(lines[2]), &e3)
	if e1.ID != "req-1" || !e1.OK || e2.ExitCode != ExitUsage || e3.ID != float64(2) || !e3.OK {
		t.Fatalf("unexpected JSONL sequence: %s | %s | %s", lines[0], lines[1], lines[2])
	}
}

func TestTimeoutCancellationExitCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()
	var stdout, stderr bytes.Buffer
	code := Run([]string{"--server", srv.URL, "--timeout", "40ms", "health"}, Env{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
	})
	if code != ExitCanceledOrTimeout {
		t.Fatalf("expected exit 5 on timeout, got %d (%s)", code, stdout.String())
	}
}

func TestExactAudioTrackSelectionAndStrictRejection(t *testing.T) {
	pi := &bilibili.PlayInfo{
		Dash: &bilibili.Dash{
			Duration: 30,
			Video: []bilibili.Media{
				{ID: common.MediaFormat(80), Codecid: 7, Codecs: "avc1.640028", BaseURL: "http://127.0.0.1/v80.mp4", Width: 1920, Height: 1080, FrameRate: "30", Bandwidth: 2000000},
			},
			Audio: []bilibili.Media{
				{ID: common.MediaFormat(30216), Codecs: "mp4a.40.2", BaseURL: "http://127.0.0.1/a64.m4a", Bandwidth: 64000},
				{ID: common.MediaFormat(30232), Codecs: "mp4a.40.2", BaseURL: "http://127.0.0.1/a132.m4a", Bandwidth: 132000},
				{ID: common.MediaFormat(30280), Codecs: "mp4a.40.2", BaseURL: "http://127.0.0.1/a192.m4a", Bandwidth: 192000},
			},
		},
	}

	for _, tc := range []struct {
		pref    string
		wantID  int
		wantURL string
	}{
		{"30216", 30216, "http://127.0.0.1/a64.m4a"},
		{"30232", 30232, "http://127.0.0.1/a132.m4a"},
		{"30280", 30280, "http://127.0.0.1/a192.m4a"},
		{"a:30216:mp4a.40.2:aac", 30216, "http://127.0.0.1/a64.m4a"},
		{"a:30232:mp4a.40.2:aac", 30232, "http://127.0.0.1/a132.m4a"},
		{"aac", 30280, "http://127.0.0.1/a192.m4a"},
	} {
		sel, err := ResolveSelection(pi, SelectionOptions{DownloadType: "merge", Quality: 80, AudioPref: tc.pref})
		if err != nil {
			t.Fatalf("pref=%s unexpected error: %v", tc.pref, err)
		}
		if sel.Audio == nil || int(sel.Audio.ID) != tc.wantID || sel.Audio.BaseURL != tc.wantURL {
			t.Fatalf("pref=%s got audio=%+v, want id=%d url=%s", tc.pref, sel.Audio, tc.wantID, tc.wantURL)
		}
	}

	// Absent ID or key MUST strictly error without --allow-fallback.
	if _, err := ResolveSelection(pi, SelectionOptions{DownloadType: "merge", Quality: 80, AudioPref: "30299"}); err == nil {
		t.Fatal("expected strict error for absent audio ID 30299")
	}
	if _, err := ResolveSelection(pi, SelectionOptions{DownloadType: "merge", Quality: 80, AudioPref: "a:30251:flac:flac"}); err == nil {
		t.Fatal("expected strict error for absent audio key")
	}
}

func TestInspectHonestErrorCodes(t *testing.T) {
	var mode atomic.Value
	mode.Store("all_fail")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/checkLogin":
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/api/getVideoInfo":
			_, _ = w.Write([]byte(`{"success":true,"data":{"bvid":"BV1TEST00001","title":"双集测试","owner":{"name":"UP"},"pages":[{"cid":1,"part":"P1","duration":5},{"cid":2,"part":"P2","duration":5}]}}`))
		case "/api/getPlayInfo":
			cid := r.URL.Query().Get("cid")
			switch mode.Load().(string) {
			case "all_fail":
				_, _ = w.Write([]byte(`{"success":false,"message":"playurl failed"}`))
			case "empty":
				_, _ = w.Write([]byte(`{"success":true,"data":{"dash":{"duration":5,"video":[],"audio":[]}}}`))
			case "partial":
				if cid == "2" {
					_, _ = w.Write([]byte(`{"success":false,"message":"cid 2 failed"}`))
					return
				}
				_, _ = w.Write([]byte(`{"success":true,"data":{"dash":{"duration":5,"video":[{"id":80,"codecid":7,"codecs":"avc1.640028","baseUrl":"http://127.0.0.1/v.mp4","width":1920,"height":1080,"frameRate":"30","bandwidth":1000000}],"audio":[]}}}`))
			}
		}
	}))
	defer srv.Close()

	var out, errB bytes.Buffer
	code := Run([]string{"--server", srv.URL, "inspect", "BV1TEST00001", "--episodes", "all"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitError || !strings.Contains(out.String(), `"INSPECT_FAILED"`) {
		t.Fatalf("all_fail expected INSPECT_FAILED exit 1, got code=%d out=%s", code, out.String())
	}

	mode.Store("empty")
	out.Reset()
	code = Run([]string{"--server", srv.URL, "inspect", "BV1TEST00001", "--episodes", "all"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitError || !strings.Contains(out.String(), `"NO_STREAMS_AVAILABLE"`) {
		t.Fatalf("empty expected NO_STREAMS_AVAILABLE exit 1, got code=%d out=%s", code, out.String())
	}

	mode.Store("partial")
	out.Reset()
	code = Run([]string{"--server", srv.URL, "inspect", "BV1TEST00001", "--episodes", "all"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitError || !strings.Contains(out.String(), `"PARTIAL_FAILURE"`) {
		t.Fatalf("partial expected PARTIAL_FAILURE exit 1, got code=%d out=%s", code, out.String())
	}
}

func TestDownloadWaitTracksExactIDAgainstNewerConcurrentDone(t *testing.T) {
	// Reproduces Astra/Cloud finding: newer concurrent same-BV/CID task (ID 10033, done)
	// must NEVER mask our failed task (ID 10032, error) or canceled task (ID 10034, canceled).
	var targetStatus atomic.Value
	targetStatus.Store("error")
	var nextID atomic.Int64
	nextID.Store(10031)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/checkLogin":
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/api/getFields":
			_, _ = w.Write([]byte(`{"success":true,"data":{"download_folder":"C:/tmp"}}`))
		case "/api/getVideoInfo":
			_, _ = w.Write([]byte(`{"success":true,"data":{"bvid":"BV1SAME00001","title":"同源视频","owner":{"name":"UP"},"pages":[{"cid":101,"part":"P1","duration":2}]}}`))
		case "/api/getPlayInfo":
			_, _ = w.Write([]byte(`{"success":true,"data":{"dash":{"duration":2,"video":[{"id":80,"codecid":7,"codecs":"avc1.640028","baseUrl":"http://127.0.0.1/v.mp4","width":640,"height":360,"frameRate":"30","bandwidth":500000}],"audio":[{"id":30280,"codecs":"mp4a.40.2","baseUrl":"http://127.0.0.1/a.m4a","bandwidth":128000}]}}}`))
		case "/api/createTask":
			id := nextID.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"taskIds": []int64{id},
					"tasks":   []map[string]any{{"id": id, "bvid": "BV1SAME00001", "cid": 101, "status": "waiting"}},
				},
			})
		case "/api/getTaskList":
			st := targetStatus.Load().(string)
			myID := nextID.Load()
			// Put a NEWER concurrent done task with identical BV/CID first!
			tasks := []task.TaskInDB{
				{ID: 10033, TaskInitOption: task.TaskInitOption{Bvid: "BV1SAME00001", Cid: 101, Title: "concurrent-done", Status: "done"}},
				{ID: myID, TaskInitOption: task.TaskInitOption{Bvid: "BV1SAME00001", Cid: 101, Title: "our-task", Status: task.TaskStatus(st)}},
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": tasks})
		}
	}))
	defer srv.Close()

	var out, errB bytes.Buffer
	code := Run([]string{"--server", srv.URL, "download", "BV1SAME00001", "--quality", "80", "--wait"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitError || !strings.Contains(out.String(), `"TASK_FAILED"`) || !strings.Contains(out.String(), `"id":10032`) {
		t.Fatalf("expected TASK_FAILED exit 1 for exact id 10032, got code=%d out=%s", code, out.String())
	}

	targetStatus.Store("canceled")
	nextID.Store(10033)
	out.Reset()
	code = Run([]string{"--server", srv.URL, "download", "BV1SAME00001", "--quality", "80", "--wait"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitCanceledOrTimeout || !strings.Contains(out.String(), `"TASK_CANCELED"`) || !strings.Contains(out.String(), `"id":10034`) {
		t.Fatalf("expected TASK_CANCELED exit 5 for exact id 10034, got code=%d out=%s", code, out.String())
	}
}

func TestQueueRetryStrictPreservationAndPagination(t *testing.T) {
	var allTasks []task.TaskInDB
	for i := 1; i <= 205; i++ {
		st := task.TaskStatus("done")
		if i == 205 {
			st = "error"
		}
		allTasks = append(allTasks, task.TaskInDB{
			ID: int64(i),
			TaskInitOption: task.TaskInitOption{
				Bvid: "BV1PAGE00001", Cid: 101, Format: common.MediaFormat(80),
				Title: fmt.Sprintf("task-%d", i), Status: st,
				DownloadType: "merge", VideoCodec: "avc1.640028", AudioID: 30232, AudioCodec: "mp4a.40.2",
				OutputExt: ".mkv", IncludeDanmaku: true, DeliveryMode: "direct", DirectBufferTier: "large",
			},
		})
	}
	var createCalls atomic.Int32
	var lastRetry []task.TaskInDB
	var provide30232 atomic.Bool
	provide30232.Store(true)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/getTaskList":
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			ps, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
			if ps <= 0 {
				ps = 200
			}
			start := page * ps
			if start >= len(allTasks) {
				_, _ = w.Write([]byte(`{"success":true,"data":[]}`))
				return
			}
			end := start + ps
			if end > len(allTasks) {
				end = len(allTasks)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": allTasks[start:end]})
		case "/api/getPlayInfo":
			audios := []bilibili.Media{
				{ID: common.MediaFormat(30280), Codecs: "mp4a.40.2", BaseURL: "http://127.0.0.1/a192.m4a", Bandwidth: 192000},
			}
			if provide30232.Load() {
				audios = append(audios, bilibili.Media{ID: common.MediaFormat(30232), Codecs: "mp4a.40.2", BaseURL: "http://127.0.0.1/a132.m4a", Bandwidth: 132000})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"data": map[string]any{
					"dash": map[string]any{
						"duration": 10,
						"video":    []bilibili.Media{{ID: common.MediaFormat(80), Codecid: 7, Codecs: "avc1.640028", BaseURL: "http://127.0.0.1/v80.mp4", Width: 1920, Height: 1080, FrameRate: "30", Bandwidth: 1500000}},
						"audio":    audios,
					},
				},
			})
		case "/api/createTask":
			createCalls.Add(1)
			_ = json.NewDecoder(r.Body).Decode(&lastRetry)
			_, _ = w.Write([]byte(`{"success":true,"data":{"created":1,"taskIds":[999]}}`))
		}
	}))
	defer srv.Close()

	// 1. Refuse retrying done task (0 createTask calls).
	var out, errB bytes.Buffer
	code := Run([]string{"--server", srv.URL, "queue", "retry", "1"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitError || !strings.Contains(out.String(), `"NON_ERROR_TASK"`) || createCalls.Load() != 0 {
		t.Fatalf("done retry must be refused with 0 writes: code=%d calls=%d out=%s", code, createCalls.Load(), out.String())
	}

	// 2. retry --failed paginates past 200 and preserves exact audio/codec/container/danmaku/buffer tier.
	out.Reset()
	code = Run([]string{"--server", srv.URL, "queue", "retry", "--failed"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitOK || createCalls.Load() != 1 || len(lastRetry) != 1 {
		t.Fatalf("retry --failed failed: code=%d calls=%d out=%s", code, createCalls.Load(), out.String())
	}
	rt := lastRetry[0]
	if rt.RetryOf != 205 || rt.AudioID != 30232 || rt.VideoCodec != "avc1.640028" || rt.OutputExt != ".mkv" || !rt.IncludeDanmaku || rt.DeliveryMode != "direct" || rt.DirectBufferTier != "large" {
		t.Fatalf("retry lost options: %+v", rt)
	}

	// 3. When original audio 30232 disappears, retry MUST fail strictly (no silent upgrade/downgrade).
	provide30232.Store(false)
	out.Reset()
	code = Run([]string{"--server", srv.URL, "queue", "retry", "205"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitError || !strings.Contains(out.String(), `"UNRETRYABLE"`) || createCalls.Load() != 1 {
		t.Fatalf("missing audio must reject retry strictly: code=%d calls=%d out=%s", code, createCalls.Load(), out.String())
	}

	// 4. export-csv paginates all 205 tasks.
	csvPath := filepath.Join(t.TempDir(), "all.csv")
	out.Reset()
	code = Run([]string{"--server", srv.URL, "queue", "export-csv", "--out", csvPath}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitOK || !strings.Contains(out.String(), `"rows":205`) {
		t.Fatalf("export-csv pagination expected 205 rows: code=%d out=%s", code, out.String())
	}
}

func TestLANCSRFAndZeroHostAdminFallback(t *testing.T) {
	var hostCalls atomic.Int32
	hostSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hostCalls.Add(1)
		w.WriteHeader(500)
	}))
	defer hostSrv.Close()

	const wantCSRF = "kamiya-csrf-token-xyz"
	var sawLogoutCSRF atomic.Bool
	lanSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/workbench/session/consent":
			_, _ = w.Write([]byte(`{"success":true,"data":{"authorized":true,"csrfToken":"` + wantCSRF + `"}}`))
		case "/api/workbench/session/logout":
			if r.Header.Get("X-Kamiya-CSRF") != wantCSRF {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"success":false,"message":"CSRF mismatch"}`))
				return
			}
			sawLogoutCSRF.Store(true)
			_, _ = w.Write([]byte(`{"success":true,"message":"已退出"}`))
		case "/api/health":
			_, _ = w.Write([]byte(`{"success":true,"data":{"mode":"lan"}}`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer lanSrv.Close()

	// Host-admin-only command MUST be rejected when only --lan-server is set.
	var out, errB bytes.Buffer
	code := Run([]string{"--lan-server", lanSrv.URL, "config", "get"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitAuthOrConfirm || !strings.Contains(out.String(), `"HOST_ADMIN_REQUIRED"`) || hostCalls.Load() != 0 {
		t.Fatalf("expected HOST_ADMIN_REQUIRED with 0 host calls: code=%d hostCalls=%d out=%s", code, hostCalls.Load(), out.String())
	}

	// Single JSONL session: consent -> health -> logout (verifies X-Kamiya-CSRF).
	sessIn := strings.Join([]string{
		`{"id":"c1","command":"lan workbench consent","args":["--label","unit"]}`,
		`{"id":"c2","command":"health","args":[]}`,
		`{"id":"c3","command":"lan workbench logout","args":[]}`,
		`{"id":"c4","command":"exit","args":[]}`,
	}, "\n") + "\n"
	out.Reset()
	code = Run([]string{"--lan-server", lanSrv.URL, "session"}, Env{Stdin: strings.NewReader(sessIn), Stdout: &out, Stderr: &errB})
	if code != ExitOK || !sawLogoutCSRF.Load() || hostCalls.Load() != 0 {
		t.Fatalf("LAN session failed: code=%d csrf=%v hostCalls=%d out=%s", code, sawLogoutCSRF.Load(), hostCalls.Load(), out.String())
	}
}

func TestSessionJSONLPurityNestedGuardIdleAndCancel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"success":true}`))
	}))
	defer srv.Close()

	// 1. Exact 3-line cloud repro: auth status, help, exit -> EXACTLY 3 pure JSON lines!
	in3 := strings.Join([]string{
		`{"id":"1","command":"auth status","args":[]}`,
		`{"id":"2","command":"help","args":[]}`,
		`{"id":"3","command":"exit","args":[]}`,
	}, "\n") + "\n"
	var out, errB bytes.Buffer
	code := Run([]string{"--server", srv.URL, "session"}, Env{Stdin: strings.NewReader(in3), Stdout: &out, Stderr: &errB})
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != ExitOK || len(lines) != 3 {
		t.Fatalf("expected exactly 3 JSON lines, got code=%d count=%d out=%s", code, len(lines), out.String())
	}
	for i, l := range lines {
		var e Envelope
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("line %d is not pure JSON: %q err=%v", i, l, err)
		}
	}

	// 2. Nested session & interactive MUST fail with exit_code 2 without stealing next line.
	inNested := strings.Join([]string{
		`{"id":"n1","command":"session","args":[]}`,
		`{"id":"n2","command":"interactive","args":[]}`,
		`{"id":"n3","command":"version","args":[]}`,
		`{"id":"n4","command":"exit","args":[]}`,
	}, "\n") + "\n"
	out.Reset()
	code = Run([]string{"--server", srv.URL, "session"}, Env{Stdin: strings.NewReader(inNested), Stdout: &out, Stderr: &errB})
	lines = strings.Split(strings.TrimSpace(out.String()), "\n")
	if code != ExitOK || len(lines) != 4 || !strings.Contains(lines[0], "NESTED_SESSION_FORBIDDEN") || !strings.Contains(lines[1], "NESTED_SESSION_FORBIDDEN") || !strings.Contains(lines[2], `"id":"n3"`) {
		t.Fatalf("nested guard failed: code=%d lines=%v", code, lines)
	}

	// 3. Idle past --timeout survives AND context cancel exits promptly with ExitCanceledOrTimeout (5).
	pr, pw := io.Pipe()
	client, _ := NewClient(srv.URL, "", 80*time.Millisecond)
	r := &Runner{env: Env{Stdin: pr, Stdout: &out, Stderr: &errB, Now: time.Now}, global: GlobalFlags{Timeout: 80 * time.Millisecond}, client: client}
	out.Reset()
	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan Envelope, 1)
	go func() {
		doneCh <- r.cmdSession(ctx)
	}()
	time.Sleep(180 * time.Millisecond) // > 2x per-request timeout while idle
	_, _ = io.WriteString(pw, "{\"id\":\"after-idle\",\"command\":\"auth status\",\"args\":[]}\n")
	time.Sleep(50 * time.Millisecond)
	cancel()
	envRes := <-doneCh
	_ = pw.Close()
	if envRes.ExitCode != ExitCanceledOrTimeout || !strings.Contains(out.String(), `"id":"after-idle"`) {
		t.Fatalf("expected idle survival + cancel exit 5, got exit=%d out=%s", envRes.ExitCode, out.String())
	}
}

func TestSafeAtomicFileWritesPreserveExisting(t *testing.T) {
	var bodyMode atomic.Value
	bodyMode.Store("media")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch bodyMode.Load().(string) {
		case "media":
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write([]byte("FAKE_MP4_DATA_123456"))
		case "html":
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>error page</html>"))
		case "json_err":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":false,"message":"boom"}`))
		case "empty":
			w.Header().Set("Content-Type", "video/mp4")
		case "tasks":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":1,"title":"ok","status":"done"}]}`))
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	existing := filepath.Join(dir, "keep.csv")
	const orig = "original-content-must-survive"
	_ = os.WriteFile(existing, []byte(orig), 0644)

	// 1. Pre-existing CSV MUST NOT be truncated without --overwrite.
	bodyMode.Store("tasks")
	var out, errB bytes.Buffer
	code := Run([]string{"--server", srv.URL, "queue", "export-csv", "--out", existing}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	got, _ := os.ReadFile(existing)
	if code != ExitError || !strings.Contains(out.String(), `"FILE_EXISTS"`) || string(got) != orig {
		t.Fatalf("CSV was not preserved: code=%d got=%q out=%s", code, string(got), out.String())
	}

	// 2. --overwrite replaces atomically.
	out.Reset()
	code = Run([]string{"--server", srv.URL, "queue", "export-csv", "--out", existing, "--overwrite"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	got, _ = os.ReadFile(existing)
	if code != ExitOK || !strings.Contains(string(got), "id,title,owner") {
		t.Fatalf("CSV --overwrite failed: code=%d got=%q out=%s", code, string(got), out.String())
	}

	// 3. DownloadToFile preserves existing file on HTML/JSON/empty responses and leaves no .tmp files.
	mediaFile := filepath.Join(dir, "video.mp4")
	_ = os.WriteFile(mediaFile, []byte(orig), 0644)
	client, _ := NewClient(srv.URL, "", 5*time.Second)
	for _, bad := range []string{"html", "json_err", "empty"} {
		bodyMode.Store(bad)
		if _, err := client.DownloadToFile(context.Background(), false, "/dl", nil, mediaFile, DownloadFileOptions{Overwrite: true, ExpectedKind: ContentMedia}); err == nil {
			t.Fatalf("expected error for bad payload %s", bad)
		}
		got, _ = os.ReadFile(mediaFile)
		if string(got) != orig {
			t.Fatalf("existing file clobbered on %s: %q", bad, string(got))
		}
	}

	// 4. Concurrent writes to distinct files succeed without temp filename collision.
	bodyMode.Store("media")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			p := filepath.Join(dir, fmt.Sprintf("c%d.mp4", idx))
			if _, err := client.DownloadToFile(context.Background(), false, "/dl", nil, p, DownloadFileOptions{ExpectedKind: ContentMedia}); err != nil {
				t.Errorf("concurrent write %d failed: %v", idx, err)
			}
		}(i)
	}
	wg.Wait()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") || strings.Contains(e.Name(), ".kdown.part") {
			t.Fatalf("leftover temp file: %s", e.Name())
		}
	}
}

func TestInteractiveDownloadWizardCancelAndConfirm(t *testing.T) {
	var createCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/checkLogin":
			_, _ = w.Write([]byte(`{"success":true}`))
		case "/api/getFields":
			_, _ = w.Write([]byte(`{"success":true,"data":{"download_folder":"C:/tmp"}}`))
		case "/api/getVideoInfo":
			_, _ = w.Write([]byte(`{"success":true,"data":{"bvid":"BV1WIZ000001","title":"向导测试","owner":{"name":"UP"},"pages":[{"cid":101,"part":"第1集","duration":10}]}}`))
		case "/api/getPlayInfo":
			_, _ = w.Write([]byte(`{"success":true,"data":{"dash":{"duration":10,"video":[{"id":80,"codecid":7,"codecs":"avc1.640028","baseUrl":"http://127.0.0.1/v80.mp4","width":1920,"height":1080,"frameRate":"30","bandwidth":1500000}],"audio":[{"id":30216,"codecs":"mp4a.40.2","baseUrl":"http://127.0.0.1/a64.m4a","bandwidth":64000},{"id":30280,"codecs":"mp4a.40.2","baseUrl":"http://127.0.0.1/a192.m4a","bandwidth":192000}]}}}`))
		case "/api/createTask":
			createCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"data":{"taskIds":[777],"tasks":[{"id":777,"bvid":"BV1WIZ000001","cid":101,"status":"waiting"}]}}`))
		case "/api/getTaskList":
			_, _ = w.Write([]byte(`{"success":true,"data":[{"id":777,"bvid":"BV1WIZ000001","cid":101,"title":"第1集","status":"done"}]}`))
		}
	}))
	defer srv.Close()

	// 1. Cancel at preview confirmation -> ZERO tasks created.
	cancelIn := strings.Join([]string{
		"1", "BV1WIZ000001", "merge", "1", "2", "mkv", "y", "local", "n", "0",
	}, "\n") + "\n"
	var out, errB bytes.Buffer
	code := Run([]string{"--server", srv.URL, "interactive"}, Env{Stdin: strings.NewReader(cancelIn), Stdout: &out, Stderr: &errB, IsTTYIn: true, IsTTYErr: true})
	if code != ExitOK || createCalls.Load() != 0 || !strings.Contains(errB.String(), "64kbps") || !strings.Contains(errB.String(), "192kbps") {
		t.Fatalf("interactive cancel failed: code=%d calls=%d stderr=%s", code, createCalls.Load(), errB.String())
	}

	// 2. Confirm with y -> creates task #777 and tracks exact ID to done.
	confirmIn := strings.Join([]string{
		"1", "BV1WIZ000001", "merge", "1", "2", "mkv", "n", "local", "y", "0",
	}, "\n") + "\n"
	out.Reset(); errB.Reset()
	code = Run([]string{"--server", srv.URL, "interactive"}, Env{Stdin: strings.NewReader(confirmIn), Stdout: &out, Stderr: &errB, IsTTYIn: true, IsTTYErr: true})
	if code != ExitOK || createCalls.Load() != 1 || !strings.Contains(errB.String(), "[#777]") || !strings.Contains(errB.String(), "done") {
		t.Fatalf("interactive confirm failed: code=%d calls=%d stderr=%s", code, createCalls.Load(), errB.String())
	}
}
