package proc_test

import (
	"os"
	"os/exec"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

func TestAlive(t *testing.T) {
	if !proc.Alive(os.Getpid()) {
		t.Fatal("own PID reported dead")
	}
	for _, pid := range []int{0, -1} {
		if proc.Alive(pid) {
			t.Fatalf("pid %d reported alive", pid)
		}
	}
	// a child that has been started and waited for is gone
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	proc.Hide(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if proc.Alive(cmd.Process.Pid) {
		t.Fatalf("finished child %d reported alive", cmd.Process.Pid)
	}
}
