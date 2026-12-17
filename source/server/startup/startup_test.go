package startup

import (
	"errors"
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
