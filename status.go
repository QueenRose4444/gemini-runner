package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/job"
)

// jobsWindow is how far back "jobs" looks unless --all is given. Running jobs
// are always listed.
const jobsWindow = 24 * time.Hour

func cmdJobs(args []string) error {
	fs := flag.NewFlagSet("jobs", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file")
	all := fs.Bool("all", false, "list every job, not only running ones and the last 24 hours")
	fs.Parse(args)
	jobsDir, err := jobsDirFor(*cfgPath)
	if err != nil {
		return err
	}
	list, err := job.List(jobsDir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	writeJobs(os.Stdout, list, time.Now(), *all)
	return nil
}

// writeJobs prints the job table, newest first; * marks a running job.
func writeJobs(w io.Writer, list []job.Info, now time.Time, all bool) {
	var shown []job.Info
	hidden := 0
	for _, in := range list {
		if all || in.Running() || !in.HasStatus || in.Age(now) <= jobsWindow {
			shown = append(shown, in)
		} else {
			hidden++
		}
	}
	if len(shown) == 0 {
		fmt.Fprintln(w, "no jobs in the last 24 hours (--all lists every job)")
		return
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, " \tJOB\tSTATE\tSTARTED\tELAPSED\tFOLDER")
	for _, in := range shown {
		mark := " "
		if in.Running() {
			mark = "*"
		}
		started, elapsed := "-", "-"
		if in.HasStatus {
			started = in.Status.Started.Local().Format("2006-01-02 15:04:05")
			elapsed = fmtElapsed(in, now)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", mark, in.ID, in.State(), started, elapsed, in.Status.Folder)
	}
	tw.Flush()
	if hidden > 0 {
		fmt.Fprintf(w, "%d older job(s) not shown (--all lists every job)\n", hidden)
	}
}

// fmtElapsed is the time a running job has been going, or how long a job ran.
func fmtElapsed(in job.Info, now time.Time) string {
	if in.Running() {
		return fmtDur(now.Sub(in.Status.Started))
	}
	return fmtDur(time.Duration(in.Status.Seconds * float64(time.Second)))
}

func fmtDur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < 0 {
		d = 0
	}
	h, m, s := int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh%02dm%02ds", h, m, s)
	case m > 0:
		return fmt.Sprintf("%dm%02ds", m, s)
	}
	return fmt.Sprintf("%ds", s)
}

// thousands writes n with commas: 1234567 -> 1,234,567.
func thousands(n int) string {
	s := fmt.Sprint(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	if neg {
		s = "-" + s
	}
	return s
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	asJSON := fs.Bool("json", false, "print the raw status.json instead of a summary")
	fs.Parse(args)
	dir, err := resolveJob(*ref, *cfgPath)
	if err != nil {
		return err
	}
	if *asJSON {
		b, err := os.ReadFile(filepath.Join(dir, "status.json"))
		if err != nil {
			return err
		}
		fmt.Printf("%s\n%s\n", dir, b)
		return nil
	}
	if _, err := job.ReadStatus(dir); err != nil {
		return err
	}
	writeStatus(os.Stdout, job.Load(dir), time.Now())
	return nil
}

// writeStatus prints the one-screen summary of a job.
func writeStatus(w io.Writer, in job.Info, now time.Time) {
	st := in.Status
	row := func(label, format string, a ...any) {
		fmt.Fprintf(w, "%-12s%s\n", label, fmt.Sprintf(format, a...))
	}
	row("Job", "%s", in.ID)
	switch {
	case in.Running():
		row("State", "%s (runner pid %d is alive)", st.State, st.RunnerPID)
	case in.State() == "stale":
		row("State", "stale: status.json says %s but runner pid %d is not alive (the runner was killed or crashed)", st.State, st.RunnerPID)
	default:
		row("State", "%s (ended)", st.State)
	}
	if st.Detail != "" {
		row("Detail", "%s", st.Detail)
	}
	row("Folder", "%s", st.Folder)
	row("Model", "%s, effort %s, mode %s, ask via %s", orDash(st.Model), orDash(st.Effort), orDash(st.Mode), orDash(st.Ask))
	row("Started", "%s", st.Started.Local().Format("2006-01-02 15:04:05"))
	row("Elapsed", "%s", fmtElapsed(in, now))
	row("Prompts", "%d", st.Prompts)
	u := st.Usage
	row("Tokens", "%s total (input %s, output %s, cached read %s, thought %s)",
		thousands(u.Total), thousands(u.Input), thousands(u.Output), thousands(u.CachedRead), thousands(u.Thought))
	p := st.Permissions
	asked := fmt.Sprintf("asked %d", p.Asked)
	if p.AskedCost != "" {
		asked += " (" + p.AskedCost + ")"
	}
	row("Permissions", "allowed %d, denied %d, %s", p.Allowed, p.Denied, asked)
	if r := st.Review; r != nil {
		row("Review", "verdict %s, %s, %s, %.0fs", orDash(r.Verdict), orDash(r.Model), orDash(r.Cost), r.Seconds)
	} else {
		row("Review", "none")
	}
	row("Job folder", "%s", in.Dir)
	for _, f := range []struct{ label, name string }{{"Report", "report.md"}, {"Diff", "diff.patch"}, {"Review file", "review.md"}} {
		p := filepath.Join(in.Dir, f.name)
		if _, err := os.Stat(p); err == nil {
			row(f.label, "%s", p)
		}
	}
}
