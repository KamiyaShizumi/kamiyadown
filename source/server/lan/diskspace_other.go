//go:build !windows && !darwin && !linux && !freebsd

package lan

import "errors"

func osDiskFreeSpace(_ string) (int64, error) {
	return 0, errors.New("unsupported platform")
}
