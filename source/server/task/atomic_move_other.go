//go:build !windows && !linux && !darwin

// SPDX-License-Identifier: AGPL-3.0-only
package task

import (
	"errors"
	"os"
	"syscall"
)

var errDestExists = os.ErrExist

func moveFileNoOverwrite(src, dst string) error {
	return moveNoOverwriteWithOps(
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
