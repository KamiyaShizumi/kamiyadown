//go:build !windows && !linux && !darwin

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"os"
	"syscall"
)

func moveFileNoOverwrite(src, dst string) error {
	return MoveNoOverwriteWithOps(
		src,
		dst,
		nil,
		os.Link,
		os.Remove,
		nil,
		func(err error) bool {
			return errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EOPNOTSUPP) || errors.Is(err, syscall.ENOSYS) || errors.Is(err, syscall.EINVAL)
		},
		func(err error) bool {
			return errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EEXIST)
		},
	)
}

func isSymlinkOrReparse(_ string, info os.FileInfo) bool {
	return info != nil && info.Mode()&os.ModeSymlink != 0
}
