//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"os"
	"syscall"
	"unsafe"
)

var (
	errDestExists       = os.ErrExist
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
	// Flags = 0 omits MOVEFILE_REPLACE_EXISTING, guaranteeing atomic no-overwrite on Windows.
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
	return os.ErrExist
}
