package service

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

const (
	DefaultLogMaxBytes   = 2 << 20 // 2 MiB per file
	DefaultLogMaxBackups = 3       // 4 files max = 8 MiB bounded disk usage
)

// RollingLogger writes log output to a size-bounded rotating file.
type RollingLogger struct {
	mu         sync.Mutex
	path       string
	maxBytes   int64
	maxBackups int
	file       *os.File
	size       int64
}

func NewRollingLogger(logPath string, maxBytes int64, maxBackups int) (*RollingLogger, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultLogMaxBytes
	}
	if maxBackups < 1 {
		maxBackups = DefaultLogMaxBackups
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0755); err != nil {
		return nil, err
	}
	rl := &RollingLogger{
		path:       logPath,
		maxBytes:   maxBytes,
		maxBackups: maxBackups,
	}
	if err := rl.openLocked(); err != nil {
		return nil, err
	}
	return rl, nil
}

func (rl *RollingLogger) openLocked() error {
	f, err := os.OpenFile(rl.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return err
	}
	rl.file = f
	rl.size = info.Size()
	return nil
}

func (rl *RollingLogger) rotateLocked() error {
	if rl.file != nil {
		_ = rl.file.Close()
		rl.file = nil
	}
	for i := rl.maxBackups; i >= 1; i-- {
		dst := fmt.Sprintf("%s.%d", rl.path, i)
		if i == 1 {
			if _, err := os.Stat(rl.path); err == nil {
				_ = os.Remove(dst)
				_ = os.Rename(rl.path, dst)
			}
			continue
		}
		src := fmt.Sprintf("%s.%d", rl.path, i-1)
		if _, err := os.Stat(src); err == nil {
			_ = os.Remove(dst)
			_ = os.Rename(src, dst)
		}
	}
	return rl.openLocked()
}

func (rl *RollingLogger) Write(p []byte) (int, error) {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.file == nil {
		if err := rl.openLocked(); err != nil {
			return 0, err
		}
	}
	if rl.size+int64(len(p)) > rl.maxBytes && rl.size > 0 {
		if err := rl.rotateLocked(); err != nil {
			return 0, err
		}
	}
	n, err := rl.file.Write(p)
	rl.size += int64(n)
	return n, err
}

func (rl *RollingLogger) Close() error {
	rl.mu.Lock()
	defer rl.mu.Unlock()
	if rl.file == nil {
		return nil
	}
	err := rl.file.Close()
	rl.file = nil
	return err
}
