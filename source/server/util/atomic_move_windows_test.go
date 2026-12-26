//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestR73GAudit_GetFileAttributesFailureFailsClosed(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(target, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	orig := getFileAttributesFn
	getFileAttributesFn = func(*uint16) (uint32, error) {
		return 0, syscall.ERROR_ACCESS_DENIED
	}
	defer func() { getFileAttributesFn = orig }()

	if err := ValidateDestinationPath(target, false); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("expected ErrUnsafeDestination when GetFileAttributes fails, got %v", err)
	}
	if err := ValidateDestinationPath(filepath.Join(dir, "new.txt"), true); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("expected ErrUnsafeDestination for ancestor GetFileAttributes failure, got %v", err)
	}
}
