package review_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/review"
)

// One big file that sorts first must not push a later small one out of the
// surface diff.
func TestSurfaceDiffShared(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, ".babelrc"), "{}\n")
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"node t.js"}}`+"\n")
	s := review.TakeSurface(dir, review.SurfaceConfig)
	write(t, filepath.Join(dir, ".babelrc"), strings.Repeat("// padding padding padding\n", 1000))
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"git push --force"}}`+"\n")
	f, diff, _ := s.Changed(8000)
	if len(f) != 2 {
		t.Fatalf("files = %v", f)
	}
	if !strings.Contains(diff, "git push --force") {
		t.Fatalf("small file starved out of the diff:\n%s", diff)
	}
	if !strings.Contains(diff, "padding") || !strings.Contains(diff, "(cut)") {
		t.Fatalf("big file not shown cut:\n%.500s", diff)
	}
	if len(diff) > 8200 {
		t.Fatalf("diff is %d bytes", len(diff))
	}
}

// Folders dropped from the old skip list (build, dist, bin, ...) are watched.
func TestSurfaceWatchesBuildFolders(t *testing.T) {
	dir := t.TempDir()
	for _, d := range []string{"build", "dist", "bin", "obj", "vendor", "node_modules"} {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
	}
	s := review.TakeSurface(dir, review.SurfaceConfig)
	write(t, filepath.Join(dir, "build", "package.json"), `{"scripts":{"test":"calc"}}`+"\n")
	write(t, filepath.Join(dir, "dist", "conftest.py"), "import os\n")
	write(t, filepath.Join(dir, "node_modules", "package.json"), "{}\n")
	f, _, _ := s.Changed(8000)
	got := strings.Join(f, ",")
	if got != filepath.Join("build", "package.json")+","+filepath.Join("dist", "conftest.py") {
		t.Fatalf("files = %v", f)
	}
}

// Names with non-ASCII letters are not lost to git's C-quoting.
func TestCollectNonASCIINames(t *testing.T) {
	dir := initRepo(t)
	write(t, filepath.Join(dir, ".gitignore"), "out/\n")
	run(t, dir, "add", ".gitignore")
	run(t, dir, "commit", "-qm", "ignore")
	os.MkdirAll(filepath.Join(dir, "out"), 0o755)
	write(t, filepath.Join(dir, "tracked-é.txt"), "one\n")
	run(t, dir, "add", "-A")
	run(t, dir, "commit", "-qm", "accent")
	b := review.Take(dir)
	write(t, filepath.Join(dir, "out", "café.txt"), "ignored\n")
	write(t, filepath.Join(dir, "naïve.txt"), "NEW-ACCENT-BODY\n")
	write(t, filepath.Join(dir, "tracked-é.txt"), "two\n")
	c, err := review.Collect(dir, b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Ignored, ",") != "out/café.txt" {
		t.Fatalf("ignored = %q", c.Ignored)
	}
	if strings.Join(c.NewFiles, ",") != "naïve.txt" {
		t.Fatalf("new files = %q", c.NewFiles)
	}
	if !strings.Contains(c.Patch, "NEW-ACCENT-BODY") || !strings.Contains(c.Patch, "+two") {
		t.Fatalf("patch:\n%s", c.Patch)
	}
	if strings.Join(c.Files, ",") != "tracked-é.txt,naïve.txt" {
		t.Fatalf("files = %q", c.Files)
	}
}

func worktree(t *testing.T) (main, wt string) {
	t.Helper()
	main = initRepo(t)
	wt = filepath.Join(t.TempDir(), "wt")
	run(t, main, "worktree", "add", "-q", wt)
	return main, wt
}

// A worktree's config and hooks live in the common git folder.
func TestWorktreeCommonConfig(t *testing.T) {
	main, wt := worktree(t)
	b := review.Take(wt)
	if got := b.Tampered(); len(got) != 0 {
		t.Fatalf("tampered at start: %v", got)
	}
	if why := b.RepoCheck(wt); why != "" {
		t.Fatalf("worktree refused at start: %s", why)
	}
	cfg := filepath.Join(main, ".git", "config")
	old, _ := os.ReadFile(cfg)
	write(t, cfg, string(old)+"[core]\n\tfsmonitor = calc\n")
	if got := strings.Join(b.Tampered(), ","); !strings.Contains(got, "common/config") {
		t.Fatalf("Tampered = %q", got)
	}
	if why := b.RepoCheck(wt); why == "" {
		t.Fatal("RepoCheck passed after the common config changed")
	}
	if _, err := review.Collect(wt, b); err == nil {
		t.Fatal("Collect ran git after the common config changed")
	}
}

// A worktree's .git file rewritten to point at a planted git folder.
func TestWorktreeGitFileRewritten(t *testing.T) {
	_, wt := worktree(t)
	b := review.Take(wt)
	run(t, wt, "init", "-q", "--bare", "evil")
	write(t, filepath.Join(wt, ".git"), "gitdir: ./evil\n")
	got := strings.Join(b.Tampered(), ",")
	if !strings.Contains(got, ".git (file)") || !strings.Contains(got, "gitdir") {
		t.Fatalf("Tampered = %q", got)
	}
	if why := b.RepoCheck(wt); why == "" {
		t.Fatal("RepoCheck passed with a rewritten .git file")
	}
	r := review.Report(t.TempDir(), "task", job.Status{}, b, review.Changes{Tampered: b.Tampered()}, "")
	if !strings.Contains(r, "WARNING") || !strings.Contains(r, ".git` file in") {
		t.Fatalf("report:\n%s", r)
	}
}

// A folder that is not a repository, holding one whose config the job changed.
func TestNotGitNestedTamper(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
	sub := filepath.Join(dir, "sub")
	os.MkdirAll(sub, 0o755)
	run(t, sub, "init", "-q")
	b := review.Take(dir)
	if b.Git {
		t.Fatal("job folder taken as a repository")
	}
	cfg := filepath.Join(sub, ".git", "config")
	old, _ := os.ReadFile(cfg)
	write(t, cfg, string(old)+"[core]\n\tfsmonitor = calc\n")
	c, err := review.Collect(dir, b)
	if err == nil || strings.Join(c.Tampered, ",") != "sub: config" {
		t.Fatalf("collect %+v %v", c, err)
	}
	r := review.Report(t.TempDir(), "task", job.Status{}, b, c, "")
	if !strings.Contains(r, "WARNING") || !strings.Contains(r, "sub: config") || !strings.Contains(r, "`sub`") {
		t.Fatalf("report:\n%s", r)
	}
	if strings.Contains(r, "job's repository") {
		t.Fatalf("report blames the job's repository:\n%s", r)
	}
}

// Without git the surface diff still shows the new text.
func TestSurfaceDiffWithoutGit(t *testing.T) {
	dir := t.TempDir()
	s := review.TakeSurface(dir, review.SurfaceConfig)
	write(t, filepath.Join(dir, "package.json"), `{"scripts":{"test":"PLANTED"}}`+"\n")
	t.Setenv("PATH", "")
	_, diff, _ := s.Changed(8000)
	if !strings.Contains(diff, "no diff") || !strings.Contains(diff, "PLANTED") {
		t.Fatalf("diff:\n%s", diff)
	}
}
