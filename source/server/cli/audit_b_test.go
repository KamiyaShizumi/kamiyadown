// SPDX-License-Identifier: AGPL-3.0-only
package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"kamiyadown/common"
	"kamiyadown/service"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func newMockHealthyServer(t *testing.T, dataDirID string) (*httptest.Server, *atomic.Int32, *atomic.Int32, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	var quitCalls, logoutCalls, deleteCalls, startupCalls atomic.Int32
	if dataDirID == "" {
		dataDirID = "00000000000000000000000000000000"
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","protocolVersion":%d,"dataDirId":"%s"}}`, common.VersionTag, service.ProtocolVersion, dataDirID)))
		case "/api/quit":
			quitCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"message":"退出成功"}`))
		case "/api/logout":
			logoutCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"message":"已退出登录"}`))
		case "/api/deleteTask":
			deleteCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"message":"已删除"}`))
		case "/api/setStartup":
			startupCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true,"data":{"enabled":true}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"success":false,"message":"not mocked"}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &quitCalls, &logoutCalls, &deleteCalls, &startupCalls
}

func TestAuditB_ConfirmationFlagPositionsAndDoubleDash(t *testing.T) {
	srv, quitCalls, logoutCalls, deleteCalls, startupCalls := newMockHealthyServer(t, "")
	var out, errB bytes.Buffer

	// 1. Missing --yes MUST return exit 3 CONFIRMATION_REQUIRED with 0 writes.
	code := Run([]string{"--server", srv.URL, "server", "stop"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitAuthOrConfirm || !strings.Contains(out.String(), `"CONFIRMATION_REQUIRED"`) || quitCalls.Load() != 0 {
		t.Fatalf("missing --yes server stop: code=%d quits=%d out=%s", code, quitCalls.Load(), out.String())
	}

	// 2. Literal -- followed by --yes MUST NOT confirm.
	out.Reset()
	code = Run([]string{"--server", srv.URL, "server", "stop", "--", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code == ExitOK || quitCalls.Load() != 0 {
		t.Fatalf("server stop -- --yes MUST NOT confirm: code=%d quits=%d out=%s", code, quitCalls.Load(), out.String())
	}

	// 3. Trailing --yes, trailing -y, and global --yes all succeed.
	for _, args := range [][]string{
		{"--server", srv.URL, "server", "stop", "--yes"},
		{"--server", srv.URL, "server", "stop", "-y"},
		{"--server", srv.URL, "--yes", "server", "stop"},
	} {
		out.Reset()
		code = Run(args, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
		if code != ExitOK {
			t.Fatalf("%v expected exit 0, got %d out=%s", args, code, out.String())
		}
	}
	if quitCalls.Load() != 3 {
		t.Fatalf("expected 3 quit calls, got %d", quitCalls.Load())
	}

	// 4. auth logout trailing --yes/-y, missing --yes, and -- --yes.
	out.Reset()
	if code := Run([]string{"--server", srv.URL, "auth", "logout", "--", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB}); code == ExitOK || logoutCalls.Load() != 0 {
		t.Fatalf("auth logout -- --yes must fail: code=%d calls=%d out=%s", code, logoutCalls.Load(), out.String())
	}
	out.Reset()
	if code := Run([]string{"--server", srv.URL, "auth", "logout", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB}); code != ExitOK || logoutCalls.Load() != 1 {
		t.Fatalf("auth logout --yes expected exit 0: code=%d calls=%d out=%s", code, logoutCalls.Load(), out.String())
	}

	// 5. queue delete <id> trailing --yes, missing --yes, and -- --yes.
	out.Reset()
	if code := Run([]string{"--server", srv.URL, "queue", "delete", "42", "--", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB}); code == ExitOK || deleteCalls.Load() != 0 {
		t.Fatalf("queue delete -- --yes must fail: code=%d calls=%d out=%s", code, deleteCalls.Load(), out.String())
	}
	out.Reset()
	if code := Run([]string{"--server", srv.URL, "queue", "delete", "42", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB}); code != ExitOK || deleteCalls.Load() != 1 {
		t.Fatalf("queue delete 42 --yes expected exit 0: code=%d calls=%d out=%s", code, deleteCalls.Load(), out.String())
	}

	// 6. startup enable/disable trailing --yes/-y.
	out.Reset()
	if code := Run([]string{"--server", srv.URL, "startup", "enable", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB}); code != ExitOK || startupCalls.Load() != 1 {
		t.Fatalf("startup enable --yes expected exit 0: code=%d calls=%d out=%s", code, startupCalls.Load(), out.String())
	}
	out.Reset()
	if code := Run([]string{"--server", srv.URL, "startup", "disable", "-y"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB}); code != ExitOK || startupCalls.Load() != 2 {
		t.Fatalf("startup disable -y expected exit 0: code=%d calls=%d out=%s", code, startupCalls.Load(), out.String())
	}

	// 7. JSONL session must also respect literal --.
	prevQuits := quitCalls.Load()
	out.Reset()
	sessIn := "{\"id\":1,\"command\":\"server stop\",\"args\":[\"--\",\"--yes\"]}\n{\"id\":2,\"command\":\"exit\"}\n"
	if code := Run([]string{"--server", srv.URL, "session"}, Env{Stdin: strings.NewReader(sessIn), Stdout: &out, Stderr: &errB}); code != ExitOK {
		t.Fatalf("session exit=%d out=%s", code, out.String())
	}
	if quitCalls.Load() != prevQuits {
		t.Fatalf("session server stop -- --yes MUST NOT call /api/quit! before=%d after=%d out=%s", prevQuits, quitCalls.Load(), out.String())
	}
}

func TestAuditB_ZeroBypassIdentityGuardAgainstUnrelatedServer(t *testing.T) {
	var mu sync.Mutex
	var recorded []string
	resetRecorded := func() {
		mu.Lock()
		recorded = nil
		mu.Unlock()
	}
	getRecorded := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), recorded...)
	}

	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		recorded = append(recorded, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/health" {
			_, _ = w.Write([]byte(`{"success":true,"data":{"ok":true,"app":"unrelated-service","version":"0"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"success":true,"message":"fake mutated!"}`))
	}))
	defer fake.Close()

	u, _ := url.Parse(fake.URL)
	fakePort, _ := strconv.Atoi(u.Port())
	fakeDataDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(fakeDataDir, "service-config.json"), []byte(fmt.Sprintf(`{"port":%d}`, fakePort)), 0600)

	assertOnlyHealthOrNone := func(label string) {
		t.Helper()
		for _, req := range getRecorded() {
			if req != "GET /api/health" {
				t.Fatalf("%s leaked unexpected request to unrelated service: %v", label, getRecorded())
			}
		}
	}

	var out, errB bytes.Buffer

	// 1. version / --version / --help MUST make ZERO network requests.
	for _, args := range [][]string{
		{"--server", fake.URL, "version"},
		{"--server", fake.URL, "--version"},
		{"--server", fake.URL, "--help"},
	} {
		resetRecorded()
		out.Reset()
		code := Run(args, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
		if code != ExitOK || len(getRecorded()) != 0 {
			t.Fatalf("%v expected exit 0 with 0 requests, got code=%d reqs=%v out=%s", args, code, getRecorded(), out.String())
		}
	}

	// 2. --server <fake> health -> exit 4 INCOMPATIBLE_BACKEND, GET /api/health only.
	resetRecorded()
	out.Reset()
	code := Run([]string{"--server", fake.URL, "health"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitBackendOrEnv || !strings.Contains(out.String(), `"INCOMPATIBLE_BACKEND"`) {
		t.Fatalf("health against fake: code=%d out=%s", code, out.String())
	}
	assertOnlyHealthOrNone("health")

	// 3. --server <fake> session JSONL -> lines 1 & 2 MUST fail with INCOMPATIBLE_BACKEND, 0 POST /api/quit!
	resetRecorded()
	out.Reset()
	sessIn := "{\"id\":1,\"command\":\"health\"}\n{\"id\":2,\"command\":\"server stop\",\"args\":[\"--yes\"]}\n{\"id\":3,\"command\":\"exit\"}\n"
	code = Run([]string{"--server", fake.URL, "session"}, Env{Stdin: strings.NewReader(sessIn), Stdout: &out, Stderr: &errB})
	if code != ExitOK {
		t.Fatalf("session exit=%d out=%s", code, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 JSONL lines, got %d: %s", len(lines), out.String())
	}
	for i := 0; i < 2; i++ {
		var env Envelope
		if err := json.Unmarshal([]byte(lines[i]), &env); err != nil {
			t.Fatalf("line %d invalid JSON: %v", i+1, err)
		}
		if env.OK || env.ExitCode != ExitBackendOrEnv || env.Error == nil || env.Error.Code != "INCOMPATIBLE_BACKEND" {
			t.Fatalf("session line %d bypassed identity guard: %s", i+1, lines[i])
		}
	}
	assertOnlyHealthOrNone("session")

	// 4. --data-dir <fakeCfg> --yes server stop -> exit 4, 0 POST /api/quit!
	for _, args := range [][]string{
		{"--data-dir", fakeDataDir, "--yes", "server", "stop"},
		{"--data-dir", fakeDataDir, "server", "stop", "--yes"},
		{"--data-dir", fakeDataDir, "--no-autostart", "health"},
		{"--data-dir", fakeDataDir, "server", "status"},
	} {
		resetRecorded()
		out.Reset()
		code = Run(args, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
		if code != ExitBackendOrEnv || !strings.Contains(out.String(), `"INCOMPATIBLE_BACKEND"`) {
			t.Fatalf("%v bypassed identity guard: code=%d reqs=%v out=%s", args, code, getRecorded(), out.String())
		}
		assertOnlyHealthOrNone(strings.Join(args, " "))
	}

	// 5. Missing/wrong protocolVersion or missing dataDirId MUST fail closed.
	for name, body := range map[string]string{
		"missing_protocol_version": fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","dataDirId":"00000000000000000000000000000000"}}`, common.VersionTag),
		"wrong_protocol_version":   fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","protocolVersion":1,"dataDirId":"00000000000000000000000000000000"}}`, common.VersionTag),
		"missing_datadir_id":       fmt.Sprintf(`{"success":true,"data":{"ok":true,"app":"kamiyadown","mode":"local","version":"%s","protocolVersion":%d}}`, common.VersionTag, service.ProtocolVersion),
	} {
		t.Run(name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(body))
			}))
			defer s.Close()
			var o, e bytes.Buffer
			c := Run([]string{"--server", s.URL, "health"}, Env{Stdin: strings.NewReader(""), Stdout: &o, Stderr: &e})
			if c != ExitBackendOrEnv || !strings.Contains(o.String(), `"INCOMPATIBLE_BACKEND"`) {
				t.Fatalf("%s expected INCOMPATIBLE_BACKEND exit 4, got code=%d out=%s", name, c, o.String())
			}
		})
	}

	// 6. Wrong dataDirId on explicit --data-dir MUST fail closed.
	wrongDir := t.TempDir()
	srvWrongID, qCalls, _, _, _ := newMockHealthyServer(t, "ffffffffffffffffffffffffffffffff")
	uw, _ := url.Parse(srvWrongID.URL)
	pw, _ := strconv.Atoi(uw.Port())
	_ = os.WriteFile(filepath.Join(wrongDir, "service-config.json"), []byte(fmt.Sprintf(`{"port":%d}`, pw)), 0600)
	out.Reset()
	code = Run([]string{"--data-dir", wrongDir, "server", "stop", "--yes"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitBackendOrEnv || !strings.Contains(out.String(), `"INCOMPATIBLE_BACKEND"`) || qCalls.Load() != 0 {
		t.Fatalf("wrong dataDirId bypassed guard: code=%d quits=%d out=%s", code, qCalls.Load(), out.String())
	}

	// 7. Closed port server status MUST honestly return running:false (exit 0).
	closedDir := t.TempDir()
	closedURL := allocateEphemeralLoopbackURL()
	uc, _ := url.Parse(closedURL)
	pc, _ := strconv.Atoi(uc.Port())
	_ = os.WriteFile(filepath.Join(closedDir, "service-config.json"), []byte(fmt.Sprintf(`{"port":%d}`, pc)), 0600)
	out.Reset()
	code = Run([]string{"--data-dir", closedDir, "server", "status"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitOK || !strings.Contains(out.String(), `"running":false`) {
		t.Fatalf("closed port server status expected running:false exit 0: code=%d out=%s", code, out.String())
	}
}

func TestAuditB_InteractiveAgainstFakeServerFailsClosed(t *testing.T) {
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
		_, _ = w.Write([]byte(`{"success":true,"data":{"logged_in":true}}`))
	}))
	defer fake.Close()

	var out, errB bytes.Buffer
	// Menu choice "2" queries auth status, then "0" exits.
	code := Run([]string{"--server", fake.URL, "interactive"}, Env{
		Stdin:    strings.NewReader("2\n0\n"),
		Stdout:   &out,
		Stderr:   &errB,
		IsTTYIn:  true,
		IsTTYErr: true,
	})
	_ = code
	mu.Lock()
	defer mu.Unlock()
	for _, req := range recorded {
		if req != "GET /api/health" {
			t.Fatalf("interactive leaked request %q to unrelated service: %v", req, recorded)
		}
	}
	if !strings.Contains(errB.String(), "不兼容") && !strings.Contains(out.String(), "INCOMPATIBLE_BACKEND") {
		t.Fatalf("expected incompatible backend feedback in interactive mode: stdout=%s stderr=%s", out.String(), errB.String())
	}
}

func TestAuditB_DefaultNoFlagsUsesResolvedPathsNonDefaultPortAndDataDirID(t *testing.T) {
	exeDir := t.TempDir()
	fakeBin := filepath.Join(exeDir, "kamiyadown.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0755)
	wantID := service.ComputeDataDirID(exeDir)

	// Matching server on non-default port inside exeDir/service-config.json
	okSrv, _, _, _, _ := newMockHealthyServer(t, wantID)
	uOk, _ := url.Parse(okSrv.URL)
	pOk, _ := strconv.Atoi(uOk.Port())
	_ = os.WriteFile(filepath.Join(exeDir, "service-config.json"), []byte(fmt.Sprintf(`{"port":%d}`, pOk)), 0600)

	t.Setenv("KAMIYADOWN_BIN", fakeBin)
	t.Setenv("KAMIYADOWN_SERVER", "")
	var out, errB bytes.Buffer
	code := Run([]string{"health"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitOK || !strings.Contains(out.String(), wantID) {
		t.Fatalf("default no-flags against matching non-default port failed: code=%d out=%s", code, out.String())
	}

	// Wrong dataDirId server on same non-default port MUST fail closed.
	badSrv, _, _, _, _ := newMockHealthyServer(t, "11111111111111111111111111111111")
	uBad, _ := url.Parse(badSrv.URL)
	pBad, _ := strconv.Atoi(uBad.Port())
	_ = os.WriteFile(filepath.Join(exeDir, "service-config.json"), []byte(fmt.Sprintf(`{"port":%d}`, pBad)), 0600)
	out.Reset()
	code = Run([]string{"health"}, Env{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errB})
	if code != ExitBackendOrEnv || !strings.Contains(out.String(), `"INCOMPATIBLE_BACKEND"`) {
		t.Fatalf("default no-flags against wrong dataDirId must fail closed: code=%d out=%s", code, out.String())
	}
}
