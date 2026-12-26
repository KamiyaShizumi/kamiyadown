// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrAtomicTargetExists is returned when an atomic no-overwrite commit detects an existing destination file.
var ErrAtomicTargetExists = errors.New("目标文件已经存在，未覆盖已有文件")

// ErrAtomicNoOverwriteUnsupported is returned when neither native no-replace rename nor atomic hard-link
// is supported by the target filesystem (e.g. exFAT). We fail closed rather than risking a TOCTOU overwrite.
var ErrAtomicNoOverwriteUnsupported = errors.New("当前文件系统不支持原子不覆盖移动，已中止以防覆盖已有文件")

// ErrUnsafeDestination is returned when an output destination points to a directory, symlink/reparse point,
// reserved device name, Windows ADS, or other non-regular/unverifiable path.
var ErrUnsafeDestination = errors.New("输出目标路径不安全，已拒绝写入")

// MoveNoOverwriteWithOps prefers a native atomic no-replace rename primitive, falls back only
// to atomic hard-link + unlink when the native primitive is unsupported, and fails closed with
// ErrAtomicNoOverwriteUnsupported when neither is supported. It never falls back to Lstat + os.Rename
// or copy-to-existing. Real errors (EXDEV, EACCES, ENOSPC, etc.) are propagated directly.
func MoveNoOverwriteWithOps(
	src, dst string,
	nativeNoReplace func(src, dst string) error,
	linkFn func(src, dst string) error,
	removeFn func(path string) error,
	isNativeUnsupported func(error) bool,
	isLinkUnsupported func(error) bool,
	isExist func(error) bool,
) error {
	if nativeNoReplace != nil {
		err := nativeNoReplace(src, dst)
		if err == nil {
			return nil
		}
		if isExist != nil && isExist(err) {
			return os.ErrExist
		}
		if isNativeUnsupported == nil || !isNativeUnsupported(err) {
			return err
		}
	}
	if linkFn != nil {
		lerr := linkFn(src, dst)
		if lerr == nil {
			if removeFn != nil {
				_ = removeFn(src)
			}
			return nil
		}
		if isExist != nil && isExist(lerr) {
			return os.ErrExist
		}
		if isLinkUnsupported != nil && isLinkUnsupported(lerr) {
			return fmt.Errorf("%w: %v", ErrAtomicNoOverwriteUnsupported, lerr)
		}
		return lerr
	}
	return ErrAtomicNoOverwriteUnsupported
}

// MoveFileNoOverwrite atomically moves src to dst without ever replacing an existing dst.
// Returns ErrAtomicTargetExists when dst already exists, ErrAtomicNoOverwriteUnsupported when the
// underlying filesystem cannot guarantee atomic no-overwrite semantics, or the real OS error otherwise.
func MoveFileNoOverwrite(src, dst string) error {
	if err := moveFileNoOverwrite(src, dst); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrAtomicTargetExists
		}
		return err
	}
	return nil
}

func isReservedDeviceName(base string) bool {
	stem := strings.TrimRight(base, " .")
	if idx := strings.IndexByte(stem, '.'); idx >= 0 {
		stem = stem[:idx]
	}
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func splitPathComponents(raw string) []string {
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == '/' || r == '\\'
	})
}

// checkRawDotDotTraversal inspects every directory prefix right before a raw ".." component
// is popped so a path like "alias/../child.csv" cannot slip past filepath.Abs cleaning.
func checkRawDotDotTraversal(outPath string) error {
	parts := splitPathComponents(outPath)
	hasDotDot := false
	for _, p := range parts {
		if p == ".." {
			hasDotDot = true
			break
		}
	}
	if !hasDotDot {
		return nil
	}
	var cur string
	if filepath.IsAbs(outPath) {
		vol := filepath.VolumeName(outPath)
		cur = vol + string(os.PathSeparator)
		rest := outPath[len(vol):]
		parts = splitPathComponents(rest)
	} else {
		wd, err := os.Getwd()
		if err != nil {
			return err
		}
		cur = filepath.Clean(wd)
	}
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			info, err := os.Lstat(cur)
			if err == nil {
				bad, aerr := isSymlinkOrReparse(cur, info)
				if aerr != nil {
					return aerr
				}
				if bad && !isAllowedSystemSymlinkAncestor(filepath.Clean(cur)) {
					return fmt.Errorf("%w: 拒绝通过符号链接或重解析点目录执行 .. 跳转", ErrUnsafeDestination)
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			next := filepath.Dir(cur)
			if next != cur {
				cur = next
			}
			continue
		}
		cur = filepath.Join(cur, seg)
	}
	return nil
}

// ValidateDestinationPath performs a static safety check against the exact outPath that callers
// will write/commit to (never mutating or trimming outPath before checking).
// It rejects empty paths, NUL bytes, trailing separators, platform-unsafe syntax (such as Windows
// ADS, device prefixes, reserved device names, and trailing spaces/dots), symlink/reparse targets,
// directories, non-regular files, and any symlink/reparse ancestor all the way up to filesystem root
// (allowing only explicit OS canonical aliases such as macOS /tmp -> /private/tmp).
//
// Note: static path validation does not claim defense against a malicious concurrent process
// renaming an ancestor directory between validation and commit; default overwrite=false commits
// remain kernel-atomic no-replace via MoveFileNoOverwrite.
func ValidateDestinationPath(outPath string, overwrite bool) error {
	if strings.TrimSpace(outPath) == "" {
		return errors.New("输出文件路径不能为空")
	}
	if strings.ContainsRune(outPath, 0) {
		return fmt.Errorf("%w: 路径包含空字符", ErrUnsafeDestination)
	}
	if strings.HasSuffix(outPath, "/") || strings.HasSuffix(outPath, `\`) {
		return fmt.Errorf("%w: 目标路径是目录", ErrUnsafeDestination)
	}
	if err := validatePlatformPathSyntax(outPath); err != nil {
		return err
	}
	if err := checkRawDotDotTraversal(outPath); err != nil {
		return err
	}

	absPath, err := filepath.Abs(outPath)
	if err != nil {
		return fmt.Errorf("%w: 无法解析目标绝对路径: %v", ErrUnsafeDestination, err)
	}
	// Walk EVERY ancestor directory all the way to filesystem/volume root (never break early!).
	cur := filepath.Dir(absPath)
	for {
		info, lerr := os.Lstat(cur)
		if lerr == nil {
			bad, aerr := isSymlinkOrReparse(cur, info)
			if aerr != nil {
				return aerr
			}
			if bad && !isAllowedSystemSymlinkAncestor(filepath.Clean(cur)) {
				return fmt.Errorf("%w: 拒绝通过符号链接或重解析点祖先目录写入", ErrUnsafeDestination)
			}
			if !bad && !info.IsDir() {
				return fmt.Errorf("%w: 输出目标的父路径不是目录", ErrUnsafeDestination)
			}
		} else if !errors.Is(lerr, os.ErrNotExist) {
			return lerr
		}
		next := filepath.Dir(cur)
		if next == cur || next == "" {
			break
		}
		cur = next
	}

	info, err := os.Lstat(outPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	bad, aerr := isSymlinkOrReparse(outPath, info)
	if aerr != nil {
		return aerr
	}
	if bad {
		return fmt.Errorf("%w: 拒绝写入或替换符号链接或重解析点", ErrUnsafeDestination)
	}
	if info.IsDir() {
		return fmt.Errorf("%w: 目标路径是目录，不能写入文件", ErrUnsafeDestination)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%w: 目标路径是非常规文件，已拒绝写入", ErrUnsafeDestination)
	}
	if !overwrite {
		return ErrAtomicTargetExists
	}
	return nil
}
