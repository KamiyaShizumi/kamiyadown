//go:build windows

package task

import (
	"errors"
	"syscall"
)

const (
	winErrHandleDiskFull = syscall.Errno(39)  // ERROR_HANDLE_DISK_FULL
	winErrDiskFull       = syscall.Errno(112) // ERROR_DISK_FULL
)

func isPlatformDiskFullError(err error) bool {
	return errors.Is(err, winErrDiskFull) || errors.Is(err, winErrHandleDiskFull)
}
