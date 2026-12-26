//go:build windows

// SPDX-License-Identifier: AGPL-3.0-only
package service

import (
	"errors"
	"os"
	"syscall"

	"golang.org/x/sys/windows"
)

// FileIdentity uniquely identifies a filesystem object (volume serial + file index + kind).
type FileIdentity struct {
	Volume uint64 `json:"volume"`
	High   uint64 `json:"high"`
	Low    uint64 `json:"low"`
	IsDir  bool   `json:"isDir"`
}

// ErrSymlinkNotAllowed is returned when a symlink or reparse point is encountered in a managed temp path.
var ErrSymlinkNotAllowed = errors.New("refusing symlink or reparse point")

// GetFileIdentity inspects path without following symlinks/reparse points and returns its stable OS identity.
func GetFileIdentity(path string) (FileIdentity, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return FileIdentity{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return FileIdentity{}, ErrSymlinkNotAllowed
	}
	ptr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return FileIdentity{}, err
	}
	h, err := windows.CreateFile(
		ptr,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT,
		0,
	)
	if err != nil {
		return FileIdentity{}, err
	}
	defer windows.CloseHandle(h)

	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return FileIdentity{}, err
	}
	if fi.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return FileIdentity{}, ErrSymlinkNotAllowed
	}
	return FileIdentity{
		Volume: uint64(fi.VolumeSerialNumber),
		High:   uint64(fi.FileIndexHigh),
		Low:    uint64(fi.FileIndexLow),
		IsDir:  fi.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0,
	}, nil
}
