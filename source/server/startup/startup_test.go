package startup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memoryStore struct {
	value   string
	failure error
	removed bool
}

func (s *memoryStore) Read() (string, error) { return s.value, nil }
func (s *memoryStore) Write(v string) error {
	if s.failure != nil {
		return s.failure
	}
	s.value = v
	return nil
}
func (s *memoryStore) Remove() error {
	if s.failure != nil {
		return s.failure
	}
	s.value = ""
	s.removed = true
	return nil
}

func TestCommandHandlesSpacesAndUnicode(t *testing.T) {
	command, err := commandFor(`C:\用户目录\kamiya down\kamiyadown.exe`)
	if err != nil {
		t.Fatal(err)
	}
	if command != `"C:\用户目录\kamiya down\kamiyadown.exe" --background` {
		t.Fatalf("unsafe command: %s", command)
	}
	for _, path := range []string{"", "bad\"path", "bad\npath", strings.Repeat("x", 250), strings.Repeat("😀", 130)} {
		if _, err := commandFor(path); err == nil {
			t.Errorf("accepted unsupported path: %q", path)
		}
	}
}
func TestEnableDisableRoundTrip(t *testing.T) {
	store := &memoryStore{}
	status, err := updateRegistration(store, `"C:\kamiyadown\kamiyadown.exe" --background`, true)
	if err != nil || !status.Enabled || !status.Supported {
		t.Fatalf("enable failed: %+v %v", status, err)
	}
	status, err = updateRegistration(store, store.value, false)
	if err != nil || status.Enabled || !store.removed {
		t.Fatalf("disable failed: %+v %v", status, err)
	}
}
func TestDisablePreservesAnotherInstallation(t *testing.T) {
	store := &memoryStore{value: `"D:\Other\kamiyadown.exe" --background`}
	status, err := updateRegistration(store, `"C:\kamiyadown\kamiyadown.exe" --background`, false)
	if err != nil || status.Enabled || !status.OtherCopy || store.removed || store.value == "" {
		t.Fatalf("changed another installation: %+v %v", status, err)
	}
}
func TestRegistrationFailureDoesNotClaimSuccess(t *testing.T) {
	denied := errors.New("access denied")
	store := &memoryStore{failure: denied}
	if _, err := updateRegistration(store, "command", true); !errors.Is(err, denied) {
		t.Fatalf("write failure lost: %v", err)
	}
	store.value = "command"
	if _, err := updateRegistration(store, "command", false); !errors.Is(err, denied) {
		t.Fatalf("delete failure lost: %v", err)
	}
	if store.value != "command" {
		t.Fatal("registration unexpectedly changed")
	}
}

type mockLaunchctl struct {
	loads   int
	unloads int
	loadErr error
	unlErr  error
}

func (m *mockLaunchctl) Load(string) error {
	m.loads++
	return m.loadErr
}
func (m *mockLaunchctl) Unload(string) error {
	m.unloads++
	return m.unlErr
}

func TestLaunchAgentAdapterLifecycleAndRollback(t *testing.T) {
	dir := t.TempDir()
	plistPath := filepath.Join(dir, "Library", "LaunchAgents", DefaultMacLaunchAgentLabel+".plist")
	runner := &mockLaunchctl{}
	adapter := LaunchAgentAdapter{
		PlistPath: plistPath,
		Label:     DefaultMacLaunchAgentLabel,
		DataDir:   filepath.Join(dir, "data"),
		Runner:    runner,
	}
	exe := "/Applications/kamiyadown.app/Contents/MacOS/kamiyadown"

	// Default OFF.
	st, err := adapter.Status(exe)
	if err != nil || !st.Supported || st.Enabled || st.Scope != "user-login" || st.ScopeNote == "" {
		t.Fatalf("unexpected default status: %+v err=%v", st, err)
	}

	// Enable -> plist created with --background and KeepAlive.
	st, err = adapter.Set(exe, true)
	if err != nil || !st.Enabled || runner.loads != 1 {
		t.Fatalf("enable failed: %+v err=%v loads=%d", st, err, runner.loads)
	}
	data, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "--background") || !strings.Contains(string(data), "KeepAlive") {
		t.Fatalf("plist missing expected keys: %s", data)
	}

	// Repeated enable is idempotent.
	st, err = adapter.Set(exe, true)
	if err != nil || !st.Enabled || runner.loads != 1 {
		t.Fatalf("repeat enable should be idempotent: loads=%d err=%v", runner.loads, err)
	}

	// Disable -> unloaded and removed.
	st, err = adapter.Set(exe, false)
	if err != nil || st.Enabled || runner.unloads != 1 {
		t.Fatalf("disable failed: %+v err=%v unloads=%d", st, err, runner.unloads)
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("expected plist removed on disable")
	}

	// Repeated disable is idempotent.
	st, err = adapter.Set(exe, false)
	if err != nil || st.Enabled || runner.unloads != 1 {
		t.Fatalf("repeat disable should be idempotent: unloads=%d err=%v", runner.unloads, err)
	}

	// Load failure rolls back plist file cleanly.
	runner.loadErr = errors.New("launchctl failed")
	if _, err := adapter.Set(exe, true); err == nil {
		t.Fatalf("expected error on launchctl load failure")
	}
	if _, err := os.Stat(plistPath); !os.IsNotExist(err) {
		t.Fatalf("expected plist rolled back after load failure")
	}

	// Other copy preserved on disable.
	runner.loadErr = nil
	otherExe := "/Users/other/Applications/kamiyadown.app/Contents/MacOS/kamiyadown"
	if _, err := adapter.Set(otherExe, true); err != nil {
		t.Fatal(err)
	}
	st, err = adapter.Set(exe, false)
	if err != nil || st.Enabled || !st.OtherCopy {
		t.Fatalf("expected other copy preserved: %+v err=%v", st, err)
	}
	if _, err := os.Stat(plistPath); err != nil {
		t.Fatalf("other copy plist must remain intact: %v", err)
	}
}

func TestWindowsCommandInheritsPortAndUnicodeDataDir(t *testing.T) {
	prev := GetLaunchOptions()
	defer SetLaunchOptions(prev)

	opts := LaunchOptions{
		Port:     18626,
		DataDir:  `C:\用户目录\测试 数据 目录`,
		Headless: true,
	}
	SetLaunchOptions(opts)
	exe := `C:\Program Files\kamiyadown\kamiyadown.exe`
	cmd, err := commandForWithOptions(exe, opts)
	if err != nil {
		t.Fatal(err)
	}
	want := `"C:\Program Files\kamiyadown\kamiyadown.exe" --background --headless --port 18626 --data-dir "C:\用户目录\测试 数据 目录"`
	if cmd != want {
		t.Fatalf("got %q, want %q", cmd, want)
	}

	store := &memoryStore{}
	st, err := updateRegistration(store, cmd, true)
	if err != nil || !st.Enabled || st.Port != 18626 || st.DataDir != opts.DataDir {
		t.Fatalf("unexpected enabled status: %+v err=%v", st, err)
	}

	// Changing port must be detected as drift (OtherCopy), not silently reported Enabled.
	driftOpts := LaunchOptions{Port: 18630, DataDir: opts.DataDir, Headless: true}
	SetLaunchOptions(driftOpts)
	driftCmd, _ := commandForWithOptions(exe, driftOpts)
	st, err = registrationStatus(store, driftCmd)
	if err != nil || st.Enabled || !st.OtherCopy {
		t.Fatalf("expected port drift to set OtherCopy=true: %+v err=%v", st, err)
	}

	// Re-enabling updates stored command to new port.
	st, err = updateRegistration(store, driftCmd, true)
	if err != nil || !st.Enabled || !strings.Contains(store.value, "--port 18630") {
		t.Fatalf("re-enable did not update port: %+v val=%q err=%v", st, store.value, err)
	}
}

func TestLaunchAgentInheritsPortAndUnicodeDataDir(t *testing.T) {
	dir := t.TempDir()
	plistPath := filepath.Join(dir, "Library", "LaunchAgents", DefaultMacLaunchAgentLabel+".plist")
	runner := &mockLaunchctl{}
	exe := "/Applications/kamiyadown.app/Contents/MacOS/kamiyadown"
	dataDir := filepath.Join(dir, "Application Support", "测试 & 数据 目录")

	adapter := LaunchAgentAdapter{
		PlistPath: plistPath,
		Label:     DefaultMacLaunchAgentLabel,
		DataDir:   dataDir,
		Port:      18626,
		Headless:  true,
		Runner:    runner,
	}

	st, err := adapter.Set(exe, true)
	if err != nil || !st.Enabled || st.Port != 18626 || st.DataDir != dataDir {
		t.Fatalf("enable failed: %+v err=%v", st, err)
	}
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		t.Fatal(err)
	}
	plist := string(raw)
	for _, want := range []string{"<string>--background</string>", "<string>--headless</string>", "<string>--port</string>", "<string>18626</string>", "<string>--data-dir</string>", xmlEscape(dataDir)} {
		if !strings.Contains(plist, want) {
			t.Fatalf("plist missing %q:\n%s", want, plist)
		}
	}

	// Drift in port or dataDir must show OtherCopy=true instead of Enabled=true.
	drifted := adapter
	drifted.Port = 18699
	st, err = drifted.Status(exe)
	if err != nil || st.Enabled || !st.OtherCopy {
		t.Fatalf("expected LaunchAgent drift detected: %+v err=%v", st, err)
	}

	// Updating rewrites plist cleanly.
	st, err = drifted.Set(exe, true)
	if err != nil || !st.Enabled || st.Port != 18699 {
		t.Fatalf("expected LaunchAgent updated cleanly: %+v err=%v", st, err)
	}
	st, err = drifted.Set(exe, false)
	if err != nil || st.Enabled {
		t.Fatalf("expected LaunchAgent disabled cleanly: %+v err=%v", st, err)
	}
}
