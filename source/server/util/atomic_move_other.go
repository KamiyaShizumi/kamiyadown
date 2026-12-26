//go:build !windows && !linux && !darwin

// SPDX-License-Identifier: AGPL-3.0-only
package util

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func isSymlinkOrReparse(_ string, info os.FileInfo) (bool, error) {
	if info == nil {
		return false, fmt.Errorf("%w: 无法验证路径属性", ErrUnsafeDestination)
	}
	return info.Mode()&os.ModeSymlink != 0, nil
}

func isAllowedSystemSymlinkAncestor(cleanPath string) bool {
	tmp := filepath.Clean(os.TempDir())
	if tmp == "" || tmp == "/" || tmp == "." {
		return false
	}
	return cleanPath == tmp || strings.HasPrefix(tmp, cleanPath+string(os.PathSeparator))
}

func validatePlatformPathSyntax(_ string) error {
	return nil
}
