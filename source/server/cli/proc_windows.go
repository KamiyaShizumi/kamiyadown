// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package cli

import (
	"os/exec"
	"syscall"
	"time"
)

func configureDetachedProc(cmd *exec.Cmd) {
	const (
		createNoWindow  = 0x08000000
		detachedProcess = 0x00000008
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | detachedProcess,
	}
}

func waitProcessExit(pid int, maxWait time.Duration) bool {
	if pid <= 0 {
		return true
	}
	const synchronize = 0x00100000
	h, err := syscall.OpenProcess(synchronize, false, uint32(pid))
	if err != nil {
		// Process already exited or cannot be opened for synchronization.
		return true
	}
	defer syscall.CloseHandle(h)
	ms := uint32(maxWait.Milliseconds())
	if maxWait > 0 && ms == 0 {
		ms = 1
	}
	ev, err := syscall.WaitForSingleObject(h, ms)
	if err != nil {
		return false
	}
	return ev == syscall.WAIT_OBJECT_0
}
