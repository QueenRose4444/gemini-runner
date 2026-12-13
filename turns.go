package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/review"
)

// turns writes the files of each turn of a --keep-open job: turns/NN-kind/
// with that turn's diff and Gemini's last reply, and keeps diff.patch and
// report.md in the job folder up to date for reviews during the job.
type turns struct {
	c    config.Config
	j    *job.Job
	dir  string
	task string
	base review.Baseline // the job's start

	mu       sync.Mutex
	last     review.Baseline // the start of the current turn
	tampered bool            // git files changed: no more git runs
}

func newTurns(c config.Config, j *job.Job, dir, task string, base review.Baseline) *turns {
	return &turns{c: c, j: j, dir: dir, task: task, base: base, last: base}
}

// start is called as turn n (2 and on) starts: its baseline is taken now,
// so edits made while the job was idle are not counted as Gemini's.
func (t *turns) start(n int, kind, asked string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if kind == "task" {
		t.task += fmt.Sprintf("\n\nTask %d (same session):\n%s", n, asked)
	}
	if !t.tampered {
		t.last = review.Take(t.dir)
	}
}

// idle is called as turn n ends.
func (t *turns) idle(n int, kind, asked, final string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	name := fmt.Sprintf("%02d-%s", n, kind)
	sub := filepath.Join("turns", name)
	_ = os.MkdirAll(filepath.Join(t.j.Dir, sub), 0o755)
	ch, err := review.Collect(t.dir, t.last)
	if err != nil {
		t.j.Say("turn diff failed: %v", err)
	}
	_ = t.j.WriteFile(filepath.Join(sub, "diff.patch"), ch.Patch)
	_ = t.j.WriteFile(filepath.Join(sub, "asked.md"), asked)
	_ = t.j.WriteFile(filepath.Join(sub, "final.md"), final)
	t.j.Event("turn", map[string]any{"turn": n, "kind": kind, "files": ch.Files, "folder": sub})
	t.j.Say("TURN %s: %d files changed · %s", name, len(ch.Files), filepath.Join(t.j.Dir, sub))
	if kind == "review" && len(ch.Files) > 0 {
		t.j.Say("WARNING files changed during the review turn: %s", strings.Join(ch.Files, ", "))
	}
	if len(ch.Tampered) > 0 {
		t.tampered = true
	}
	t.writeTotal(final)
}

// writeTotal refreshes diff.patch and report.md for the whole job so far.
func (t *turns) writeTotal(final string) review.Changes {
	ch, err := review.Collect(t.dir, t.base)
	if err != nil {
		t.j.Say("diff failed: %v", err)
	}
	_ = t.j.WriteFile("diff.patch", ch.Patch)
	_ = t.j.WriteFile("report.md", review.Report(t.j.Dir, t.task, t.j.Snapshot(), t.base, ch, final))
	return ch
}

// diff is the job's diff so far, for a Gemini review turn.
func (t *turns) diff() string {
	ch, err := review.Collect(t.dir, t.base)
	if err != nil {
		return ""
	}
	return ch.Patch
}

// claudeReview runs the Claude review of the job so far, while it is idle.
func (t *turns) claudeReview(ctx context.Context) {
	t.mu.Lock()
	defer t.mu.Unlock()
	final, _ := os.ReadFile(filepath.Join(t.j.Dir, "final.md"))
	ch := t.writeTotal(string(final))
	if len(ch.Files) == 0 {
		t.j.Say("claude review skipped: nothing has changed yet")
		return
	}
	if len(ch.Tampered) > 0 {
		t.j.Say("claude review skipped: git files changed during the job")
		return
	}
	n := 1
	for {
		if _, err := os.Stat(filepath.Join(t.j.Dir, fmt.Sprintf("review-%02d.md", n))); err != nil {
			break
		}
		n++
	}
	claudeReview(ctx, t.c, t.j, t.dir, t.task, fmt.Sprintf("review-%02d.md", n))
}

// allTasks is every task given in the job, for the final report and review.
func (t *turns) allTasks() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.task
}
