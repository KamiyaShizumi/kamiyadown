//go:build darwin || linux || freebsd

package lan

import (
	"os"
	"path/filepath"
	"syscall"
)

func nearestExistingDir(dir string) string {
	cur := filepath.Clean(dir)
	for {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return cur
		}
		cur = parent
	}
}

func osDiskFreeSpace(dir string) (int64, error) {
	target := nearestExistingDir(dir)
	var st syscall.Statfs_t
	if err := syscall.Statfs(target, &st); err != nil {
		return 0, err
	}
	bavail := uint64(st.Bavail)
	bsize := uint64(st.Bsize)
	if bavail == 0 || bsize == 0 {
		return 0, nil
	}
	const maxInt64 = uint64(^uint64(0) >> 1)
	if bavail > maxInt64/bsize {
		return int64(maxInt64), nil
	}
	return int64(bavail * bsize), nil
}
