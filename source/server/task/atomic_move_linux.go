//go:build linux

// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

var errDestExists = os.ErrExist

func moveFileNoOverwrite(src, dst string) error {
	return moveNoOverwriteWithOps(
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
