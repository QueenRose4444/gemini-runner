//go:build windows

// Package proc has the process helpers: hide a child's console window, end
// a process tree by the PID this program started (never by name), and tell
// whether a PID is still running.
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

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
	errorAccessDenied              = syscall.Errno(5)
)

// Alive reports whether a process with this PID is running. It looks at the PID
// only (never a process name). A process this user may not open still counts
// as alive.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimitedInformation, false, uint32(pid))
	if err != nil {
		return err == errorAccessDenied
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return true
	}
	return code == stillActive
}
