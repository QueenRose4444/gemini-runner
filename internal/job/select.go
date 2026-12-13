package job

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

// Info is one job folder with the status it holds.
type Info struct {
	Dir       string
	ID        string
	Status    Status
	HasStatus bool // false: status.json is missing or unreadable
	Alive     bool // the runner PID in status.json is running
}

// ReadStatus reads a job folder's status.json.
func ReadStatus(dir string) (Status, error) {
	var st Status
	b, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("%s: %w", filepath.Join(dir, "status.json"), err)
	}
	return st, nil
}

// Active reports whether a state is one a live runner is in.
func Active(state string) bool { return state == "starting" || state == "running" || state == "idle" }

// Load reads a job folder. The runner PID is checked by PID only, never by
// process name.
func Load(dir string) Info {
	in := Info{Dir: dir, ID: filepath.Base(dir)}
	st, err := ReadStatus(dir)
	if err != nil {
		return in
	}
	in.Status, in.HasStatus = st, true
	if st.ID != "" {
		in.ID = st.ID
	}
	in.Alive = proc.Alive(st.RunnerPID)
	return in
}

// Running reports whether the job is starting or running with a live runner.
func (i Info) Running() bool { return i.HasStatus && Active(i.Status.State) && i.Alive }

// State is the state to show: a job whose status.json still says running but
// whose runner is gone is "stale".
func (i Info) State() string {
	switch {
	case !i.HasStatus:
		return "no-status"
	case Active(i.Status.State) && !i.Alive:
		return "stale"
	}
	return i.Status.State
}

// List returns every job folder in jobsDir, newest first (folder names begin
// with the start time).
func List(jobsDir string) ([]Info, error) {
	ents, err := os.ReadDir(jobsDir)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, e := range ents {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))
	out := make([]Info, 0, len(names))
	for _, n := range names {
		out = append(out, Load(filepath.Join(jobsDir, n)))
	}
	return out, nil
}

// Refusal is returned when a job cannot take a message or a stop. It is a usage
// problem (exit 2), not a failure of the runner.
type Refusal struct {
	Reason string
	Jobs   []Info // running jobs to choose from, if any
}

func (r *Refusal) Error() string {
	var b strings.Builder
	b.WriteString(r.Reason)
	for _, j := range r.Jobs {
		fmt.Fprintf(&b, "\n  %s  %s  started %s  %s", j.ID, j.Status.Folder, j.Status.Started.Local().Format("15:04:05"), j.State())
	}
	return b.String()
}

// ResolveRunning finds the job a message or stop should go to. ref is a job
// ID, a folder, or "latest"/"" for the only running job. verb ("message", "stop")
// is used in the refusal text.
func ResolveRunning(jobsDir, ref, verb string) (string, error) {
	if ref != "" && ref != "latest" {
		dir, err := Resolve(jobsDir, ref)
		if err != nil {
			return "", err
		}
		in := Load(dir)
		if !in.Running() {
			return "", &Refusal{Reason: fmt.Sprintf("job %s is not running (%s): nothing to %s", in.ID, in.State(), verb)}
		}
		return dir, nil
	}
	all, err := List(jobsDir)
	if err != nil {
		return "", err
	}
	var running []Info
	for _, in := range all {
		if in.Running() {
			running = append(running, in)
		}
	}
	switch len(running) {
	case 1:
		return running[0].Dir, nil
	case 0:
		if len(all) == 0 {
			return "", fmt.Errorf("no jobs in %s", jobsDir)
		}
		return "", &Refusal{Reason: fmt.Sprintf("no job is running (the newest, %s, is %s), so nothing to %s", all[0].ID, all[0].State(), verb)}
	}
	return "", &Refusal{Reason: fmt.Sprintf("%d jobs are running: say which with --job", len(running)), Jobs: running}
}

// Age is how long ago the job started.
func (i Info) Age(now time.Time) time.Duration { return now.Sub(i.Status.Started) }
