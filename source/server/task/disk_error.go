package task

import (
	"errors"
	"strings"
	"syscall"
)

// IsDiskFullError detects OS-level out-of-space errors without leaking paths or raw messages.
func IsDiskFullError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ENOSPC) {
		return true
	}
	if isPlatformDiskFullError(err) {
		return true
	}
	lower := strings.ToLower(err.Error())
	return strings.Contains(lower, "no space left on device") ||
		strings.Contains(lower, "not enough space") ||
		strings.Contains(lower, "disk full") ||
		strings.Contains(lower, "磁盘空间不足")
}

// SanitizeDiskFullError returns a user-facing error message with zero host paths or raw OS details.
func SanitizeDiskFullError(deliveryMode string) error {
	if strings.EqualFold(strings.TrimSpace(deliveryMode), "staged") {
		return errors.New("主机空间不足，暂存写入已中止并释放本任务临时占用（未删除已有文件）。请清理主机空间后重试，或主动改选「直传」。")
	}
	return errors.New("目标磁盘空间不足，下载已中止并释放本任务临时占用（未删除已有文件）。请清理磁盘空间后重试。")
}
