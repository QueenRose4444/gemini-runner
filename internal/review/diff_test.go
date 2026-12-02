package review_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/review"
)

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "core.autocrlf=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A dirty repo: edits made before the job must not appear in the job's patch,
// and the baseline must change no ref, index content or file.
func TestBaselineDirtyRepo(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	write(t, filepath.Join(dir, "b.txt"), "bee\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-qm", "init")
	// before the job: a.txt edited, old.txt untracked
	write(t, filepath.Join(dir, "a.txt"), "one\nbefore\n")
	write(t, filepath.Join(dir, "old.txt"), "old\n")
	refsBefore := run(t, dir, "show-ref")
	stashBefore, _ := exec.Command("git", "-C", dir, "stash", "list").Output()

	b := review.Take(dir)

	if got := run(t, dir, "show-ref"); got != refsBefore {
		t.Fatalf("refs changed:\n%s\n%s", refsBefore, got)
	}
	if s, _ := exec.Command("git", "-C", dir, "stash", "list").Output(); string(s) != string(stashBefore) {
		t.Fatalf("stash list changed: %q", s)
	}
	if a, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(a) != "one\nbefore\n" {
		t.Fatalf("a.txt changed by baseline: %q", a)
	}
	if len(b.Dirty) != 1 || b.Dirty[0] != "a.txt" {
		t.Errorf("dirty = %v", b.Dirty)
	}

	// the job: edits a.txt again, edits b.txt, adds new.txt
	write(t, filepath.Join(dir, "a.txt"), "one\nbefore\njob\n")
	write(t, filepath.Join(dir, "b.txt"), "bee\njob\n")
	write(t, filepath.Join(dir, "new.txt"), "new\n")

	c, err := review.Collect(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(c.Patch, "+before") {
		t.Errorf("patch includes the pre-job edit:\n%s", c.Patch)
	}
	for _, want := range []string{"+job", "new.txt", "+new"} {
		if !strings.Contains(c.Patch, want) {
			t.Errorf("patch lacks %q:\n%s", want, c.Patch)
		}
	}
	if strings.Contains(c.Patch, "old.txt") {
		t.Errorf("patch includes the pre-job untracked file")
	}
	if strings.Join(c.Files, ",") != "a.txt,b.txt,new.txt" {
		t.Errorf("files = %v", c.Files)
	}
}

// A job that plants git config or a hook: Collect must refuse to run git.
func TestTamperedRepo(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	write(t, filepath.Join(dir, "keep.txt"), "mine\n") // untracked, the user's
	run(t, dir, "add", "a.txt")
	run(t, dir, "commit", "-qm", "init")
	b := review.Take(dir)
	if len(b.Tampered()) != 0 {
		t.Fatalf("tampered at start: %v", b.Tampered())
	}
	// the job deletes an untracked file: reported, not silently lost
	os.Remove(filepath.Join(dir, "keep.txt"))
	c, err := review.Collect(dir, b)
	if err != nil || len(c.Deleted) != 1 || c.Deleted[0] != "keep.txt" {
		t.Fatalf("deleted = %v, err %v", c.Deleted, err)
	}
	// the job plants an fsmonitor and a hook
	cfg := filepath.Join(dir, ".git", "config")
	old, _ := os.ReadFile(cfg)
	write(t, cfg, string(old)+"[core]\n\tfsmonitor = calc\n")
	write(t, filepath.Join(dir, ".git", "hooks", "pre-commit"), "#!/bin/sh\ncalc\n")
	got := b.Tampered()
	if strings.Join(got, ",") != "config,hooks/pre-commit" {
		t.Fatalf("tampered = %v", got)
	}
	c, err = review.Collect(dir, b)
	if err == nil || len(c.Tampered) != 2 || c.Patch != "" {
		t.Fatalf("collect ran on a tampered repo: %+v %v", c, err)
	}
}

func TestBaselineNotGit(t *testing.T) {
	dir := t.TempDir()
	// the temp folder may itself sit inside a repo (GOTMPDIR here is under one)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	b := review.Take(dir)
	if b.Git || b.Note == "" {
		t.Fatalf("%s: baseline %+v", dir, b)
	}
	c, err := review.Collect(dir, b)
	if err != nil || len(c.Files) != 0 {
		t.Fatalf("collect %+v %v", c, err)
	}
}
