//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"os"
	"syscall"
	"unsafe"
)

const fileAttributeReparsePoint = 0x0400

var (
	atomicMoveKernel32  = syscall.NewLazyDLL("kernel32.dll")
	procMoveFileExW     = atomicMoveKernel32.NewProc("MoveFileExW")
	errAlreadyExistsWin = syscall.Errno(183)
	errFileExistsWin    = syscall.Errno(80)
)

func moveFileNoOverwrite(src, dst string) error {
	srcPtr, err := syscall.UTF16PtrFromString(src)
	if err != nil {
		return err
	}
	dstPtr, err := syscall.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	// Flags = 0 omits both MOVEFILE_REPLACE_EXISTING and MOVEFILE_COPY_ALLOWED,
	// guaranteeing atomic no-overwrite semantics on Windows without cross-volume copy fallback.
	r1, _, callErr := procMoveFileExW.Call(
		uintptr(unsafe.Pointer(srcPtr)),
		uintptr(unsafe.Pointer(dstPtr)),
		0,
	)
	if r1 != 0 {
		return nil
	}
	if callErr == errAlreadyExistsWin || callErr == errFileExistsWin {
		return os.ErrExist
	}
	if callErr != nil && callErr != syscall.Errno(0) {
		return callErr
	}
	return ErrAtomicNoOverwriteUnsupported
}

func isSymlinkOrReparse(path string, info os.FileInfo) bool {
	if info != nil && info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := syscall.GetFileAttributes(ptr)
	if err != nil {
		return false
	}
	return attrs&fileAttributeReparsePoint != 0
}
