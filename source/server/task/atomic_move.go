// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"kamiyadown/util"
	"sync"
)

// ErrTargetExists is returned when an atomic no-overwrite promotion detects an existing target file.
var ErrTargetExists = util.ErrAtomicTargetExists

// ErrAtomicNoOverwriteUnsupported is returned when neither native no-replace rename nor atomic hard-link
// is supported by the target filesystem (e.g. exFAT). We fail closed rather than risking a TOCTOU overwrite.
var ErrAtomicNoOverwriteUnsupported = util.ErrAtomicNoOverwriteUnsupported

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

func moveNoOverwriteWithOps(
	src, dst string,
	nativeNoReplace func(src, dst string) error,
	linkFn func(src, dst string) error,
	removeFn func(path string) error,
	isNativeUnsupported func(error) bool,
	isLinkUnsupported func(error) bool,
	isExist func(error) bool,
) error {
	return util.MoveNoOverwriteWithOps(src, dst, nativeNoReplace, linkFn, removeFn, isNativeUnsupported, isLinkUnsupported, isExist)
}

func atomicMoveNoOverwrite(src, dst string) error {
	return util.MoveFileNoOverwrite(src, dst)
}
