//go:build !windows

package task

func isPlatformDiskFullError(_ error) bool {
	return false
}
