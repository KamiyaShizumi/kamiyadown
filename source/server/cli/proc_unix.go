// SPDX-License-Identifier: AGPL-3.0-only
//go:build !windows

package cli

import (
	"os/exec"
	"syscall"
)

func configureDetachedProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
}
