package cli

import (
	"bytes"
	"encoding/json"
	"kamiyadown/bilibili"
	"kamiyadown/common"
	"net/http"
	"net/http/httptest"
	"strings"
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
