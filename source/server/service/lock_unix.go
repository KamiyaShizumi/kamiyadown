// SPDX-License-Identifier: AGPL-3.0-only
//go:build !windows

package service

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

// FileLock holds an OS-level exclusive advisory lock on a lock file.
type FileLock struct {
	file *os.File
}

// TryAcquireFileLock attempts to acquire an exclusive lock without blocking.
// Returns (lock, true, nil) on success, (nil, false, nil) if already held.
func TryAcquireFileLock(path string) (*FileLock, bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &FileLock{file: f}, true, nil
}

// AcquireFileLock blocks until the exclusive lock is acquired.
func AcquireFileLock(path string) (*FileLock, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &FileLock{file: f}, nil
}

// Release unlocks and closes the underlying lock file.
func (l *FileLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	_ = syscall.Flock(int(l.file.Fd()), syscall.LOCK_UN)
	err := l.file.Close()
	l.file = nil
	return err
}
