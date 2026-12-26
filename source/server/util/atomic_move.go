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
// reserved device name, or other non-regular path.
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
	stem := strings.TrimSpace(base)
	if idx := strings.IndexByte(stem, '.'); idx >= 0 {
		stem = stem[:idx]
	}
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// ValidateDestinationPath checks that outPath is a safe regular-file output target.
// It rejects empty paths, NUL bytes, trailing separators, Windows device prefixes/names,
// symlink/reparse parents or targets, directories, and non-regular files even when overwrite is true.
func ValidateDestinationPath(outPath string, overwrite bool) error {
	if strings.TrimSpace(outPath) == "" {
		return errors.New("输出文件路径不能为空")
	}
	if strings.ContainsRune(outPath, 0) {
		return fmt.Errorf("%w: 路径包含空字符", ErrUnsafeDestination)
	}
	trimmed := strings.TrimSpace(outPath)
	if strings.HasSuffix(trimmed, "/") || strings.HasSuffix(trimmed, `\`) {
		return fmt.Errorf("%w: 目标路径是目录", ErrUnsafeDestination)
	}
	if strings.HasPrefix(trimmed, `\\.\`) || strings.HasPrefix(trimmed, `\\?\`) {
		return fmt.Errorf("%w: 拒绝写入系统设备路径", ErrUnsafeDestination)
	}
	base := filepath.Base(trimmed)
	if isReservedDeviceName(base) {
		return fmt.Errorf("%w: 拒绝写入系统保留设备名 %q", ErrUnsafeDestination, base)
	}

	// Walk up existing parent directories to reject symlink/reparse ancestors and non-dir parents.
	parent := filepath.Dir(trimmed)
	if parent != "" && parent != "." {
		cur := filepath.Clean(parent)
		for {
			info, err := os.Lstat(cur)
			if err == nil {
				if isSymlinkOrReparse(cur, info) {
					return fmt.Errorf("%w: 拒绝通过符号链接或重解析点目录写入", ErrUnsafeDestination)
				}
				if !info.IsDir() {
					return fmt.Errorf("%w: 输出目标的父路径不是目录", ErrUnsafeDestination)
				}
				break
			}
			if !errors.Is(err, os.ErrNotExist) {
				return err
			}
			next := filepath.Dir(cur)
			if next == cur || next == "" {
				break
			}
			cur = next
		}
	}

	info, err := os.Lstat(trimmed)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if isSymlinkOrReparse(trimmed, info) {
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
