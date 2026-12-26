//go:build linux

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

func moveFileNoOverwrite(src, dst string) error {
	return MoveNoOverwriteWithOps(
		src,
		dst,
		func(s, d string) error {
			return unix.Renameat2(unix.AT_FDCWD, s, unix.AT_FDCWD, d, unix.RENAME_NOREPLACE)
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

// isAllowedSystemSymlinkAncestor rejects all symlink ancestors on Linux by default.
// User-controllable environment variables like TMPDIR must never whitelist a symlink.
func isAllowedSystemSymlinkAncestor(_ string) bool {
	return false
}

func validatePlatformPathSyntax(_ string) error {
	return nil
}
