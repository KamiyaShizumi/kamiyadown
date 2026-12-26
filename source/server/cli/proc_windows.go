// SPDX-License-Identifier: AGPL-3.0-only
//go:build windows

package cli

import (
	"os/exec"
	"syscall"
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
