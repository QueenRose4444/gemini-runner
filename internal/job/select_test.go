package job_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

func fakeJob(t *testing.T, jobsDir, id, state string, pid int) string {
	t.Helper()
	dir := filepath.Join(jobsDir, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(job.Status{ID: id, State: state, Folder: "C:/proj/" + id, Started: time.Now(), RunnerPID: pid})
	if err := os.WriteFile(filepath.Join(dir, "status.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// deadPID is the PID of a process that has already ended.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	proc.Hide(cmd)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func TestListNewestFirstAndRunning(t *testing.T) {
	d := t.TempDir()
	fakeJob(t, d, "20261213-100000-old", "finished", 1)
	fakeJob(t, d, "20261213-110000-live", "running", os.Getpid())
	fakeJob(t, d, "20261213-120000-dead", "running", deadPID(t))
	os.MkdirAll(filepath.Join(d, "20261213-130000-nostatus"), 0o755)
	got, err := job.List(d)
	if err != nil {
		t.Fatal(err)
	}
	var ids, states []string
	for _, in := range got {
		ids = append(ids, in.ID)
		states = append(states, in.State())
	}
	if want := "20261213-130000-nostatus,20261213-120000-dead,20261213-110000-live,20261213-100000-old"; strings.Join(ids, ",") != want {
		t.Fatalf("order %v", ids)
	}
	if want := "no-status,stale,running,finished"; strings.Join(states, ",") != want {
		t.Fatalf("states %v", states)
	}
	for _, in := range got {
		if in.Running() != (in.ID == "20261213-110000-live") {
			t.Fatalf("%s Running() = %v", in.ID, in.Running())
		}
	}
}

func TestResolveRunning(t *testing.T) {
	t.Run("finished job is refused, by default and by name", func(t *testing.T) {
		d := t.TempDir()
		fakeJob(t, d, "20261213-100000-a", "finished", os.Getpid())
		for _, ref := range []string{"", "latest", "20261213-100000-a"} {
			_, err := job.ResolveRunning(d, ref, "stop")
			var r *job.Refusal
			if !errors.As(err, &r) || !strings.Contains(err.Error(), "not running") && !strings.Contains(err.Error(), "no job is running") {
				t.Fatalf("ref %q: err = %v", ref, err)
			}
		}
	})
	t.Run("running state with a dead runner is refused", func(t *testing.T) {
		d := t.TempDir()
		fakeJob(t, d, "20261213-100000-a", "running", deadPID(t))
		_, err := job.ResolveRunning(d, "20261213-100000-a", "stop")
		var r *job.Refusal
		if !errors.As(err, &r) || !strings.Contains(err.Error(), "stale") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("one running job is found even when a newer one finished", func(t *testing.T) {
		d := t.TempDir()
		want := fakeJob(t, d, "20261213-100000-live", "running", os.Getpid())
		fakeJob(t, d, "20261213-110000-done", "finished", 1)
		got, err := job.ResolveRunning(d, "latest", "stop")
		if err != nil || got != want {
			t.Fatalf("got %q, %v; want %q", got, err, want)
		}
		got, err = job.ResolveRunning(d, "20261213-100000-live", "stop")
		if err != nil || got != want {
			t.Fatalf("by id: got %q, %v", got, err)
		}
	})
	t.Run("two running jobs need --job and are listed", func(t *testing.T) {
		d := t.TempDir()
		fakeJob(t, d, "20261213-100000-one", "running", os.Getpid())
		fakeJob(t, d, "20261213-110000-two", "starting", os.Getpid())
		_, err := job.ResolveRunning(d, "", "send a message")
		var r *job.Refusal
		if !errors.As(err, &r) || len(r.Jobs) != 2 {
			t.Fatalf("err = %v", err)
		}
		for _, s := range []string{"2 jobs are running", "20261213-100000-one", "20261213-110000-two", "C:/proj/20261213-110000-two", "starting"} {
			if !strings.Contains(err.Error(), s) {
				t.Fatalf("message lacks %q:\n%v", s, err)
			}
		}
		// naming one works
		if _, err := job.ResolveRunning(d, "20261213-100000-one", "stop"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("empty jobs folder is a plain error", func(t *testing.T) {
		_, err := job.ResolveRunning(t.TempDir(), "", "stop")
		var r *job.Refusal
		if err == nil || errors.As(err, &r) {
			t.Fatalf("err = %v", err)
		}
	})
}
