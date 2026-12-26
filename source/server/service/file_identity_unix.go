//go:build !windows

// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"errors"
	"os"
	"syscall"
)

// FileIdentity uniquely identifies a filesystem object (device + inode + kind).
type FileIdentity struct {
	Volume uint64 `json:"volume"`
	High   uint64 `json:"high"`
	Low    uint64 `json:"low"`
	IsDir  bool   `json:"isDir"`
}

// ErrSymlinkNotAllowed is returned when a symlink is encountered in a managed temp path.
var ErrSymlinkNotAllowed = errors.New("refusing symlink or reparse point")

// GetFileIdentity inspects path without following symlinks and returns its stable OS identity.
func GetFileIdentity(path string) (FileIdentity, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return FileIdentity{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return FileIdentity{}, ErrSymlinkNotAllowed
	}
	var st syscall.Stat_t
	if err := syscall.Lstat(path, &st); err != nil {
		return FileIdentity{}, err
	}
	if st.Mode&syscall.S_IFMT == syscall.S_IFLNK {
		return FileIdentity{}, ErrSymlinkNotAllowed
	}
	return FileIdentity{
		Volume: uint64(st.Dev),
		High:   0,
		Low:    uint64(st.Ino),
		IsDir:  info.IsDir(),
	}, nil
}
