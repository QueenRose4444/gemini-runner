//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// Hide does nothing off Windows.
func Hide(*exec.Cmd) {}

// KillTree ends pid (children are not tracked off Windows).
func KillTree(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }
