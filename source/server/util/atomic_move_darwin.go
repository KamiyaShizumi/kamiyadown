//go:build darwin

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"os"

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

func isSymlinkOrReparse(_ string, info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink != 0
}
