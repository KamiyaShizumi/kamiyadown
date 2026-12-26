// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
)

func createUtilDirLink(t *testing.T, linkPath, targetDir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", linkPath, targetDir).CombinedOutput()
		if err != nil {
			t.Fatalf("mklink /J failed: %v %s", err, out)
		}
		t.Cleanup(func() { _ = os.Remove(linkPath) })
		return
	}
	if err := os.Symlink(targetDir, linkPath); err != nil {
		t.Fatalf("os.Symlink failed: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(linkPath) })
}

func TestR73GUtilMoveNoOverwriteWithOpsMatrix(t *testing.T) {
	t.Run("native_success", func(t *testing.T) {
		err := MoveNoOverwriteWithOps("s", "d",
			func(s, d string) error { return nil },
			func(s, d string) error { t.Fatal("link must not be called"); return nil },
			func(p string) error { return nil },
			func(error) bool { return false },
			func(error) bool { return false },
			func(e error) bool { return errors.Is(e, os.ErrExist) },
		)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("native_exists_maps_err_exist_without_link", func(t *testing.T) {
		err := MoveNoOverwriteWithOps("s", "d",
			func(s, d string) error { return os.ErrExist },
			func(s, d string) error { t.Fatal("link must not be called"); return nil },
			func(p string) error { return nil },
			func(error) bool { return false },
			func(error) bool { return false },
			func(e error) bool { return errors.Is(e, os.ErrExist) },
		)
		if !errors.Is(err, os.ErrExist) {
			t.Fatalf("expected os.ErrExist, got %v", err)
		}
	})

	t.Run("native_unsupported_and_link_unsupported_fails_closed", func(t *testing.T) {
		dir := t.TempDir()
		src := filepath.Join(dir, "src")
		dst := filepath.Join(dir, "dst")
		_ = os.WriteFile(src, []byte("new"), 0600)
		_ = os.WriteFile(dst, []byte("keep-sentinel"), 0600)
		errUnsup := errors.New("eopnotsupp")
		errPerm := errors.New("eperm")
		err := MoveNoOverwriteWithOps(src, dst,
			func(s, d string) error { return errUnsup },
			func(s, d string) error { return errPerm },
			func(p string) error { t.Fatal("must not remove src"); return nil },
			func(e error) bool { return errors.Is(e, errUnsup) },
			func(e error) bool { return errors.Is(e, errPerm) },
			func(e error) bool { return errors.Is(e, os.ErrExist) },
		)
		if !errors.Is(err, ErrAtomicNoOverwriteUnsupported) {
			t.Fatalf("expected ErrAtomicNoOverwriteUnsupported, got %v", err)
		}
		if got, _ := os.ReadFile(dst); string(got) != "keep-sentinel" {
			t.Fatalf("dst sentinel damaged: %q", got)
		}
		if got, _ := os.ReadFile(src); string(got) != "new" {
			t.Fatalf("src damaged: %q", got)
		}
	})

	t.Run("real_errors_propagated_without_fallback", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			err  error
		}{
			{"exdev", syscall.EXDEV},
			{"eacces", syscall.EACCES},
			{"enospc", syscall.ENOSPC},
		} {
			err := MoveNoOverwriteWithOps("s", "d",
				func(s, d string) error { return tc.err },
				func(s, d string) error { t.Fatalf("%s must not fall back to link", tc.name); return nil },
				func(p string) error { return nil },
				func(error) bool { return false },
				func(error) bool { return false },
				func(e error) bool { return errors.Is(e, os.ErrExist) },
			)
			if !errors.Is(err, tc.err) {
				t.Fatalf("%s: expected %v, got %v", tc.name, tc.err, err)
			}
		}
	})
}

func TestR73GUtilValidateDestinationPath(t *testing.T) {
	base := t.TempDir()
	for _, bad := range []string{"", "   ", "a\x00b.mp4", base + string(os.PathSeparator)} {
		if err := ValidateDestinationPath(bad, true); err == nil {
			t.Fatalf("expected rejection for %q", bad)
		}
	}
	if runtime.GOOS == "windows" {
		for _, dev := range []string{
			filepath.Join(base, "NUL"),
			filepath.Join(base, "NUL.mp4"),
			filepath.Join(base, "CON"),
			filepath.Join(base, "COM1.csv"),
			`\\.\NUL`,
		} {
			if err := ValidateDestinationPath(dev, true); !errors.Is(err, ErrUnsafeDestination) {
				t.Fatalf("expected ErrUnsafeDestination for %q, got %v", dev, err)
			}
		}
	}
	dirTarget := filepath.Join(base, "dir")
	if err := os.Mkdir(dirTarget, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ValidateDestinationPath(dirTarget, true); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("expected ErrUnsafeDestination for directory, got %v", err)
	}
	nonDirParent := filepath.Join(base, "file-as-parent")
	_ = os.WriteFile(nonDirParent, []byte("x"), 0600)
	if err := ValidateDestinationPath(filepath.Join(nonDirParent, "out.mp4"), true); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("expected ErrUnsafeDestination for non-dir parent, got %v", err)
	}
	secret := filepath.Join(base, "secret")
	_ = os.Mkdir(secret, 0755)
	linkDir := filepath.Join(base, "link-dir")
	createUtilDirLink(t, linkDir, secret)
	if err := ValidateDestinationPath(filepath.Join(linkDir, "out.mp4"), true); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("expected ErrUnsafeDestination for symlink/junction parent, got %v", err)
	}
	existing := filepath.Join(base, "exists.mp4")
	_ = os.WriteFile(existing, []byte("old"), 0600)
	if err := ValidateDestinationPath(existing, false); !errors.Is(err, ErrAtomicTargetExists) {
		t.Fatalf("expected ErrAtomicTargetExists with overwrite=false, got %v", err)
	}
	if err := ValidateDestinationPath(existing, true); err != nil {
		t.Fatalf("expected nil with overwrite=true for regular file, got %v", err)
	}
}

func TestR73GUtilMoveFileNoOverwrite16WayAndCrossDir(t *testing.T) {
	dirA := t.TempDir()
	dirB := filepath.Join(dirA, "subdir")
	if err := os.Mkdir(dirB, 0755); err != nil {
		t.Fatal(err)
	}
	// Cross-directory same-FS move succeeds, then refuses collision.
	src1 := filepath.Join(dirA, "move.tmp")
	dst1 := filepath.Join(dirB, "moved.mp4")
	_ = os.WriteFile(src1, []byte("cross-dir-data"), 0600)
	if err := MoveFileNoOverwrite(src1, dst1); err != nil {
		t.Fatalf("cross-dir same-FS MoveFileNoOverwrite failed: %v", err)
	}
	src2 := filepath.Join(dirA, "move2.tmp")
	_ = os.WriteFile(src2, []byte("should-not-replace"), 0600)
	if err := MoveFileNoOverwrite(src2, dst1); !errors.Is(err, ErrAtomicTargetExists) {
		t.Fatalf("expected ErrAtomicTargetExists on cross-dir collision, got %v", err)
	}
	if got, _ := os.ReadFile(dst1); string(got) != "cross-dir-data" {
		t.Fatalf("cross-dir target altered: %q", got)
	}

	// 16-way concurrent collision: exactly 1 winner, 15 ErrAtomicTargetExists.
	const n = 16
	dst := filepath.Join(dirA, "race16.mp4")
	srcs := make([]string, n)
	payloads := make([][]byte, n)
	for i := 0; i < n; i++ {
		p := []byte(fmt.Sprintf("winner-%02d", i))
		payloads[i] = p
		sp := filepath.Join(dirA, fmt.Sprintf("src-%02d.tmp", i))
		if err := os.WriteFile(sp, p, 0600); err != nil {
			t.Fatal(err)
		}
		srcs[i] = sp
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	var wins, exists atomic.Int32
	var winIdx atomic.Int32
	winIdx.Store(-1)
	for i := 0; i < n; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			err := MoveFileNoOverwrite(srcs[idx], dst)
			if err == nil {
				wins.Add(1)
				winIdx.Store(int32(idx))
			} else if errors.Is(err, ErrAtomicTargetExists) {
				exists.Add(1)
			} else {
				t.Errorf("worker %d unexpected err: %v", idx, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || exists.Load() != n-1 {
		t.Fatalf("expected 1 winner and %d ErrAtomicTargetExists, got wins=%d exists=%d", n-1, wins.Load(), exists.Load())
	}
	if got, _ := os.ReadFile(dst); !bytes.Equal(got, payloads[winIdx.Load()]) {
		t.Fatalf("winner payload mismatch")
	}
}

func TestR73GAudit_RejectNestedJunctionAncestor(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(filepath.Join(target, "existing"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	createUtilDirLink(t, alias, target)
	dest := filepath.Join(alias, "existing", "child.csv")
	if err := ValidateDestinationPath(dest, false); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("nested existing-dir hid junction ancestor (overwrite=false): %v", err)
	}
	if err := ValidateDestinationPath(dest, true); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("nested existing-dir hid junction ancestor (overwrite=true): %v", err)
	}
}

func TestR73GAudit_RejectWindowsADS(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows NTFS ADS test")
	}
	dir := t.TempDir()
	base := filepath.Join(dir, "existing.txt")
	if err := os.WriteFile(base, []byte("sentinel"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, ads := range []string{
		base + ":hidden",
		base + ":hidden:$DATA",
		filepath.Join(dir, "dir:ads", "a.csv"),
		"existing.txt:hidden",
	} {
		if err := ValidateDestinationPath(ads, false); !errors.Is(err, ErrUnsafeDestination) {
			t.Fatalf("ADS path %q accepted or misclassified: %v", ads, err)
		}
	}
}

func TestR73GAudit_RelativeDotInsideJunctionRejected(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	nested := filepath.Join(target, "existing")
	if err := os.MkdirAll(nested, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	createUtilDirLink(t, alias, target)
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(filepath.Join(alias, "existing")); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()

	for _, rel := range []string{"child.csv", "./child.csv"} {
		if err := ValidateDestinationPath(rel, false); !errors.Is(err, ErrUnsafeDestination) {
			t.Fatalf("relative path %q inside junction ancestor accepted: %v", rel, err)
		}
	}
}

func TestR73GAudit_DotDotThroughJunctionRejected(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(target, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "alias")
	createUtilDirLink(t, alias, target)
	escaped := alias + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "escaped.csv"
	if err := ValidateDestinationPath(escaped, false); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("raw .. traversal through junction accepted: %v", err)
	}
}

func TestR73GAudit_TrailingSpaceDotAndDeviceSegmentsWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows-specific filename rule test")
	}
	dir := t.TempDir()
	for _, bad := range []string{
		filepath.Join(dir, "existing.txt "),
		filepath.Join(dir, "existing.txt."),
		filepath.Join(dir, "NUL", "child.csv"),
		filepath.Join(dir, "CONIN$.mp4"),
		filepath.Join(dir, "CLOCK$.csv"),
	} {
		if err := ValidateDestinationPath(bad, true); !errors.Is(err, ErrUnsafeDestination) {
			t.Fatalf("expected ErrUnsafeDestination for %q, got %v", bad, err)
		}
	}
}

func TestR73GAudit_NormalAbsoluteAndRelativePathsAllowed(t *testing.T) {
	dir := t.TempDir()
	absNew := filepath.Join(dir, "normal.mp4")
	if err := ValidateDestinationPath(absNew, false); err != nil {
		t.Fatalf("normal absolute path rejected: %v", err)
	}
	if runtime.GOOS != "windows" {
		colonFile := filepath.Join(dir, "clip:2026.mp4")
		if err := ValidateDestinationPath(colonFile, false); err != nil {
			t.Fatalf("legal POSIX colon path rejected: %v", err)
		}
	}
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chdir(origWD) }()
	for _, rel := range []string{"normal-out.mp4", filepath.Join("sub", "normal.csv")} {
		if err := ValidateDestinationPath(rel, false); err != nil {
			t.Fatalf("normal relative path %q rejected: %v", rel, err)
		}
	}
	existing := filepath.Join(dir, "exists.txt")
	_ = os.WriteFile(existing, []byte("keep"), 0600)
	if err := ValidateDestinationPath("exists.txt", false); !errors.Is(err, ErrAtomicTargetExists) {
		t.Fatalf("expected ErrAtomicTargetExists for relative existing file, got %v", err)
	}
	if err := ValidateDestinationPath("exists.txt", true); err != nil {
		t.Fatalf("expected nil for relative existing file with overwrite=true, got %v", err)
	}
}

func TestR73GAudit_UserTMPDIRMustNotWhitelistSymlink(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.MkdirAll(filepath.Join(target, "existing"), 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(root, "user-alias")
	createUtilDirLink(t, alias, target)
	t.Setenv("TMPDIR", alias)
	t.Setenv("TEMP", alias)
	t.Setenv("TMP", alias)
	dst := filepath.Join(alias, "existing", "data.csv")
	if err := ValidateDestinationPath(dst, false); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("user-controlled TMPDIR bypassed symlink ancestor check (overwrite=false): %v", err)
	}
	if err := ValidateDestinationPath(dst, true); !errors.Is(err, ErrUnsafeDestination) {
		t.Fatalf("user-controlled TMPDIR bypassed symlink ancestor check (overwrite=true): %v", err)
	}

	// Normal non-symlink TMPDIR and relative outputs inside it remain allowed.
	realTmp := filepath.Join(root, "real-tmp")
	if err := os.Mkdir(realTmp, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", realTmp)
	t.Setenv("TEMP", realTmp)
	t.Setenv("TMP", realTmp)
	if err := ValidateDestinationPath(filepath.Join(realTmp, "ok.csv"), false); err != nil {
		t.Fatalf("normal non-symlink TMPDIR path rejected: %v", err)
	}
}

func TestR73GAudit_LinuxOtherDoNotUseEnvTempDirWhitelist(t *testing.T) {
	for _, file := range []string{"atomic_move_linux.go", "atomic_move_other.go"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if strings.Contains(text, "os.TempDir(") {
			t.Fatalf("%s must not use os.TempDir() to whitelist symlink ancestors", file)
		}
	}
}
