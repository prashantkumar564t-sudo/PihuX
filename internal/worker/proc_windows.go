//go:build windows

package worker

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// SetDetachedProcAttr configures Windows background execution without a console window.
func SetDetachedProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: createNoWindow,
		HideWindow:    true,
	}
}
