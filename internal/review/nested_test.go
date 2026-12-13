package review_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/review"
)

func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	write(t, filepath.Join(dir, "a.txt"), "one\n")
	run(t, dir, "add", "a.txt")
	run(t, dir, "commit", "-qm", "init")
	return dir
}

// The tested bypass: a nested repo made during the job, whose .git file
// points at a folder not named .git, with an fsmonitor in its config.
func TestRepoCheckNewNestedRepo(t *testing.T) {
	dir := initRepo(t)
	b := review.Take(dir)
	if why := b.RepoCheck(dir); why != "" {
		t.Fatalf("baseline repo refused: %s", why)
	}
	os.MkdirAll(filepath.Join(dir, "sub", "deeper"), 0o755)
	if why := b.RepoCheck(filepath.Join(dir, "sub", "deeper")); why != "" {
		t.Fatalf("plain folder refused: %s", why)
	}
	run(t, dir, "init", "-q", "--bare", "evil")
	write(t, filepath.Join(dir, "sub", ".git"), "gitdir: ../evil\n")
	for _, d := range []string{filepath.Join(dir, "sub"), filepath.Join(dir, "sub", "deeper")} {
		if why := b.RepoCheck(d); !strings.Contains(why, "made during the job") {
			t.Fatalf("RepoCheck(%s) = %q", d, why)
		}
	}
	if why := b.RepoCheck(dir); why != "" {
		t.Fatalf("root refused after nested repo: %s", why)
	}
}

// A nested repo that was there at the start is fine until its git files change.
func TestRepoCheckKnownNestedRepo(t *testing.T) {
	dir := initRepo(t)
	sub := filepath.Join(dir, "vendor", "lib")
	os.MkdirAll(sub, 0o755)
	run(t, sub, "init", "-q")
	b := review.Take(dir)
	if why := b.RepoCheck(sub); why != "" {
		t.Fatalf("known nested repo refused: %s", why)
	}
	cfg := filepath.Join(sub, ".git", "config")
	old, _ := os.ReadFile(cfg)
	write(t, cfg, string(old)+"[core]\n\tfsmonitor = calc\n")
	if why := b.RepoCheck(sub); !strings.Contains(why, "changed during the job") {
		t.Fatalf("RepoCheck after tamper = %q", why)
	}
	got := strings.Join(b.Tampered(), ",")
	if !strings.Contains(got, "vendor") || !strings.Contains(got, "config") {
		t.Fatalf("Tampered = %q", got)
	}
}

// The job folder was not a repository; one made there during the job is refused.
func TestRepoCheckNotGitAtStart(t *testing.T) {
	dir := t.TempDir()
	b := review.Take(dir)
	if why := b.RepoCheck(dir); why != "" {
		t.Fatalf("refused: %s", why)
	}
	run(t, dir, "init", "-q")
	if why := b.RepoCheck(dir); why == "" {
		t.Fatal("repo made during the job not refused")
	}
}

// .gitattributes "-diff" must not hide a file's contents from the patch, and
// gitignored files written during the job are listed.
func TestCollectTextAndIgnored(t *testing.T) {
	dir := initRepo(t)
	write(t, filepath.Join(dir, ".gitignore"), "out/\n")
	run(t, dir, "add", ".gitignore")
	run(t, dir, "commit", "-qm", "ignore")
	os.MkdirAll(filepath.Join(dir, "out"), 0o755)
	write(t, filepath.Join(dir, "out", "old.txt"), "before\n")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, "out", "old.txt"), old, old)
	b := review.Take(dir)
	write(t, filepath.Join(dir, ".gitattributes"), "hidden_test.go -diff\n")
	write(t, filepath.Join(dir, "hidden_test.go"), "package x // SECRET-PAYLOAD\n")
	write(t, filepath.Join(dir, "out", "new.txt"), "after\n")
	c, err := review.Collect(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Patch, "SECRET-PAYLOAD") {
		t.Fatalf("patch hides the file:\n%s", c.Patch)
	}
	if strings.Join(c.Ignored, ",") != "out/new.txt" {
		t.Fatalf("ignored = %v", c.Ignored)
	}
}

func TestVerdict(t *testing.T) {
	for in, want := range map[string]string{
		"x\nVERDICT: ship":          "ship",
		"x\n**VERDICT: fix-first**": "fix-first",
		"x\n`VERDICT: ship`":        "ship",
		"x\n_Verdict: ship._":       "ship",
		"x\nVERDICT: **ship**":      "ship",
		"x\nVERDICT: maybe":         "",
		"no verdict":                "",
	} {
		if got := review.Verdict(in); got != want {
			t.Errorf("Verdict(%q) = %q, want %q", in, got, want)
		}
	}
}
