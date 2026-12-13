//go:build !windows

package proc

import (
	"os/exec"
	"syscall"
)

// Hide makes the child its own process group leader, so KillTree can reach
// everything it starts.
func Hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// KillTree kills pid's whole process group, or just pid if that fails.
func KillTree(pid int) error {
	if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGKILL)
}

// Alive reports whether a process with this PID is running. It looks at the PID
// only (never a process name). A process this user may not signal still counts
// as alive.
func Alive(pid int) bool {
	if pid <= 0 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}
