//go:build !windows

package worker

import "os/exec"

// SetDetachedProcAttr is a no-op on non-Windows platforms.
func SetDetachedProcAttr(cmd *exec.Cmd) {}
