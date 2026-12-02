//go:build windows

// Package proc has the process helpers: hide a child's console window, and end
// a process tree by the PID this program started (never by name).
package proc

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

// Hide stops a console window appearing for the child.
func Hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
}

// KillTree ends pid and its children. Only call it with a PID this program
// started.
func KillTree(pid int) error {
	c := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	Hide(c)
	return c.Run()
}
