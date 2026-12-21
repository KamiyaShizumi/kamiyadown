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
