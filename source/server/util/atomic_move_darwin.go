//go:build darwin

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

func moveFileNoOverwrite(src, dst string) error {
	return MoveNoOverwriteWithOps(
		src,
		dst,
		func(s, d string) error {
			return unix.RenamexNp(s, d, unix.RENAME_EXCL)
		},
		os.Link,
		os.Remove,
		func(err error) bool {
			return errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP)
		},
		func(err error) bool {
			return errors.Is(err, unix.EPERM) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.ENOTSUP) || errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EINVAL)
		},
		func(err error) bool {
			return errors.Is(err, os.ErrExist) || errors.Is(err, unix.EEXIST)
		},
	)
}

func isSymlinkOrReparse(_ string, info os.FileInfo) (bool, error) {
	if info == nil {
		return false, fmt.Errorf("%w: 无法验证路径属性", ErrUnsafeDestination)
	}
	return info.Mode()&os.ModeSymlink != 0, nil
}

// isAllowedSystemSymlinkAncestor permits only Apple's exact canonical top-level OS aliases.
func isAllowedSystemSymlinkAncestor(cleanPath string) bool {
	var want string
	switch cleanPath {
	case "/tmp":
		want = "/private/tmp"
	case "/var":
		want = "/private/var"
	case "/etc":
		want = "/private/etc"
	default:
		return false
	}
	resolved, err := filepath.EvalSymlinks(cleanPath)
	return err == nil && filepath.Clean(resolved) == want
}

func validatePlatformPathSyntax(_ string) error {
	return nil
}
