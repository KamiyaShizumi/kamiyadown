// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

// ErrTargetExists is returned when an atomic no-overwrite promotion detects an existing target file.
var ErrTargetExists = errors.New("目标文件已经存在，未覆盖已有文件")

// ErrAtomicNoOverwriteUnsupported is returned when neither native no-replace rename nor atomic hard-link
// is supported by the target filesystem (e.g. exFAT). We fail closed rather than risking a TOCTOU overwrite.
var ErrAtomicNoOverwriteUnsupported = errors.New("当前文件系统不支持原子不覆盖移动，已中止以防覆盖已有文件")

var (
	beforeMergePromoteMu   sync.RWMutex
	beforeMergePromoteHook func(output string)
)

// SetBeforeMergePromoteHookForTest installs a deterministic test hook invoked right after
// FFmpeg finishes and immediately before atomic promotion of the output file.
func SetBeforeMergePromoteHookForTest(fn func(output string)) func() {
	beforeMergePromoteMu.Lock()
	prev := beforeMergePromoteHook
	beforeMergePromoteHook = fn
	beforeMergePromoteMu.Unlock()
	return func() {
		beforeMergePromoteMu.Lock()
		beforeMergePromoteHook = prev
		beforeMergePromoteMu.Unlock()
	}
}

func runBeforeMergePromoteHook(output string) {
	beforeMergePromoteMu.RLock()
	fn := beforeMergePromoteHook
	beforeMergePromoteMu.RUnlock()
	if fn != nil {
		fn(output)
	}
}

// moveNoOverwriteWithOps prefers a native atomic no-replace rename primitive, falls back only
// to atomic hard-link + unlink, and fails closed with ErrAtomicNoOverwriteUnsupported when neither
// is supported. It never falls back to Lstat + os.Rename.
func moveNoOverwriteWithOps(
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

// atomicMoveNoOverwrite moves src to dst without ever replacing an existing dst.
// Returns ErrTargetExists when dst already exists, or ErrAtomicNoOverwriteUnsupported
// when the underlying filesystem cannot guarantee atomic no-overwrite semantics.
func atomicMoveNoOverwrite(src, dst string) error {
	if err := moveFileNoOverwrite(src, dst); err != nil {
		if errors.Is(err, errDestExists) {
			return ErrTargetExists
		}
		return err
	}
	return nil
}
