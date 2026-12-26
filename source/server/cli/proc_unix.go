// SPDX-License-Identifier: AGPL-3.0-only
//go:build !windows

package cli

import (
	"os/exec"
	"syscall"
	"time"
)

func configureDetachedProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}

func waitProcessExit(pid int, maxWait time.Duration) bool {
	if pid <= 0 {
		return true
	}
	deadline := time.Now().Add(maxWait)
	for {
		err := syscall.Kill(pid, 0)
		if err == syscall.ESRCH {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(25 * time.Millisecond)
	}
}
