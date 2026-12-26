//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"fmt"
	"os"
	"strings"
	"syscall"
	"unsafe"
)

const fileAttributeReparsePoint = 0x0400

var (
	atomicMoveKernel32  = syscall.NewLazyDLL("kernel32.dll")
	procMoveFileExW     = atomicMoveKernel32.NewProc("MoveFileExW")
	errAlreadyExistsWin = syscall.Errno(183)
	errFileExistsWin    = syscall.Errno(80)
	getFileAttributesFn = syscall.GetFileAttributes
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

func isSymlinkOrReparse(path string, info os.FileInfo) (bool, error) {
	if info != nil && info.Mode()&os.ModeSymlink != 0 {
		return true, nil
	}
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false, fmt.Errorf("%w: 无法校验路径编码: %v", ErrUnsafeDestination, err)
	}
	attrs, err := getFileAttributesFn(ptr)
	if err != nil {
		return false, fmt.Errorf("%w: 无法验证路径属性: %v", ErrUnsafeDestination, err)
	}
	return attrs&fileAttributeReparsePoint != 0, nil
}

func isAllowedSystemSymlinkAncestor(_ string) bool {
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func validatePlatformPathSyntax(outPath string) error {
	if strings.HasPrefix(outPath, `\\.\`) || strings.HasPrefix(outPath, `\\?\`) ||
		strings.HasPrefix(outPath, `//./`) || strings.HasPrefix(outPath, `//?/`) {
		return fmt.Errorf("%w: 拒绝写入系统设备路径", ErrUnsafeDestination)
	}
	rest := outPath
	if len(outPath) >= 2 && isASCIIAlpha(outPath[0]) && outPath[1] == ':' {
		rest = outPath[2:]
	}
	if strings.ContainsRune(rest, ':') {
		return fmt.Errorf("%w: 拒绝写入 Windows 备用数据流 (ADS) 或非法冒号路径", ErrUnsafeDestination)
	}
	for _, seg := range splitPathComponents(rest) {
		if seg == "." || seg == ".." {
			continue
		}
		if strings.HasSuffix(seg, " ") || strings.HasSuffix(seg, ".") {
			return fmt.Errorf("%w: 拒绝包含尾部空格或点号的路径段 %q", ErrUnsafeDestination, seg)
		}
		if isReservedDeviceName(seg) {
			return fmt.Errorf("%w: 拒绝写入系统保留设备名 %q", ErrUnsafeDestination, seg)
		}
	}
	return nil
}
