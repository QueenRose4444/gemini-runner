// Package review collects what a job changed (a diff against a snapshot taken
// at the start, made without touching the working tree, index or refs), writes
// the job report, and runs the Claude review.
package review

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

// Baseline is the folder's state when the job started.
type Baseline struct {
	Git       bool              `json:"git"`
	Head      string            `json:"head,omitempty"`
	Snapshot  string            `json:"snapshot,omitempty"` // git stash create, or HEAD when clean
	Untracked map[string]string `json:"untracked,omitempty"`
	Dirty     []string          `json:"dirty,omitempty"`
	Note      string            `json:"note,omitempty"`
	// GitDir and GitFiles: hashes of the git files that make git run
	// programs (config, hooks, info/attributes), to spot tampering.
	// In a worktree GitFiles also holds the common git folder's files
	// ("common/config", ...), the hash of Top's .git file (".git (file)")
	// and, once it points elsewhere, "gitdir".
	GitDir   string            `json:"gitDir,omitempty"`
	GitFiles map[string]string `json:"gitFiles,omitempty"`
	// CommonDir: the folder shared by a repository's worktrees (config,
	// hooks); the same as GitDir outside a worktree.
	CommonDir string `json:"commonDir,omitempty"`
	// Root is the job's folder, Top the repository's top folder.
	Root    string    `json:"root"`
	Top     string    `json:"top,omitempty"`
	Started time.Time `json:"started"`
	// Nested: git repositories inside Root other than Top (submodules,
	// vendored repos), by folder relative to Root.
	Nested map[string]Nested `json:"nested,omitempty"`
	// AgentFiles: hashes of agy's own config (hooks, rules, skills,
	// GEMINI.md, AGENTS.md) in and above Root; see AgentChanged.
	AgentFiles map[string]string `json:"agentFiles,omitempty"`
}

// Nested is a repository found inside the job's folder at the start.
type Nested struct {
	GitDir string            `json:"gitDir"`
	Files  map[string]string `json:"files"`
}

// git runs git with the settings that make it start other programs turned
// off (fsmonitor, hooks), in case the job changed the repository's config.
func git(dir string, args ...string) (string, error) {
	// --no-optional-locks: status must not refresh the index (and take
	// index.lock) under an editor's own git integration
	// core.quotepath=false: names with non-ASCII letters come out as they
	// are, not C-quoted (callers also use -z where git offers it)
	pre := []string{"--no-optional-locks", "-C", dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.quotepath=false"}
	cmd := exec.Command("git", append(pre, args...)...)
	proc.Hide(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

// Take records the baseline. `git stash create` only writes a commit object
// for the current working tree; it changes no ref, index or file.
func Take(dir string) Baseline {
	b := Baseline{Root: filepath.Clean(dir), Started: time.Now()}
	b.Nested = findNested(b.Root, "")
	b.AgentFiles = agentFiles(b.Root, "")
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		b.Note = "not a git repository: no diff"
		return b
	}
	b.Top = filepath.Clean(strings.TrimSpace(top))
	// git prints the top with links resolved (macOS: /var is /private/var,
	// Windows: junctions and short names); spell it the way Root is spelt so
	// folders compare as text
	for t := b.Root; ; t = filepath.Dir(t) {
		if samePlace(t, b.Top) {
			b.Top = t
			break
		}
		if filepath.Dir(t) == t {
			break
		}
	}
	delete(b.Nested, relTo(b.Root, b.Top))
	b.AgentFiles = agentFiles(b.Root, b.Top)
	b.Git = true
	head, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		b.Note = "repository has no commits: diff limited to untracked files"
	}
	b.Head = strings.TrimSpace(head)
	if gd, err := git(dir, "rev-parse", "--absolute-git-dir"); err == nil {
		b.GitDir = filepath.Clean(strings.TrimSpace(gd))
		if cd, err := git(dir, "rev-parse", "--path-format=absolute", "--git-common-dir"); err == nil {
			b.CommonDir = filepath.Clean(strings.TrimSpace(cd))
		}
		b.GitFiles = b.repoFiles()
	}
	snap, snapErr := git(dir, "stash", "create")
	b.Snapshot = strings.TrimSpace(snap)
	if st, err := git(dir, "status", "--porcelain", "--untracked-files=no", "--", "."); err == nil {
		// porcelain lines start with a two-letter status that may begin with
		// a space, so only trailing newlines are trimmed
		for _, l := range strings.Split(strings.TrimRight(st, "\r\n"), "\n") {
			if len(l) > 3 {
				b.Dirty = append(b.Dirty, l[3:])
			}
		}
	}
	if b.Snapshot == "" {
		// stash create prints nothing for a clean tree; with edits present
		// an empty result means it failed (e.g. index.lock held elsewhere)
		b.Snapshot = b.Head
		if len(b.Dirty) > 0 {
			b.Note = "snapshot of the uncommitted edits failed"
			if snapErr != nil {
				b.Note += " (" + snapErr.Error() + ")"
			}
			b.Note += ": the patch is against HEAD and may include edits made before the job"
		}
	}
	b.Untracked = untracked(dir)
	return b
}

// gitFiles hashes config, info/attributes and every hook in gitDir.
func gitFiles(gitDir string) map[string]string {
	m := map[string]string{}
	// info/exclude can hide new files from the review diff; config.worktree
	// is read when extensions.worktreeConfig is on
	for _, f := range []string{"config", "config.worktree", filepath.Join("info", "attributes"), filepath.Join("info", "exclude")} {
		m[filepath.ToSlash(f)] = hashFile(filepath.Join(gitDir, f))
	}
	if ents, err := os.ReadDir(filepath.Join(gitDir, "hooks")); err == nil {
		for _, e := range ents {
			if !e.IsDir() && !strings.HasSuffix(e.Name(), ".sample") {
				m["hooks/"+e.Name()] = hashFile(filepath.Join(gitDir, "hooks", e.Name()))
			}
		}
	}
	return m
}

// repoFiles hashes the baseline repository's git files: those in GitDir,
// those in CommonDir when it is another folder (a worktree), and Top's .git
// when it is a file ("gitdir: path"), with a note once it points elsewhere.
func (b Baseline) repoFiles() map[string]string {
	m := gitFiles(b.GitDir)
	if b.CommonDir != "" && !samePlace(b.CommonDir, b.GitDir) {
		for k, v := range gitFiles(b.CommonDir) {
			m["common/"+k] = v
		}
	}
	if b.Top == "" {
		return m
	}
	p := filepath.Join(b.Top, ".git")
	fi, err := os.Lstat(p)
	if err != nil {
		m["gitdir"] = "missing"
		return m
	}
	if !fi.IsDir() {
		m[".git (file)"] = hashFile(p)
	}
	if now := resolveGitDir(b.Top); !samePlace(now, b.GitDir) {
		m["gitdir"] = "points to " + now
	}
	return m
}

// Tampered lists the git files (config, hooks, attributes) that changed
// since the baseline, in the repository and in the nested ones. It only
// reads files; it never runs git.
func (b Baseline) Tampered() []string {
	var out []string
	if b.GitDir != "" {
		out = diffFiles("", b.GitFiles, b.repoFiles())
	}
	for rel, n := range b.Nested {
		out = append(out, diffFiles(filepath.ToSlash(rel)+": ", n.Files, nestedFiles(filepath.Join(b.Root, rel), n.GitDir))...)
	}
	sort.Strings(out)
	return out
}

func diffFiles(prefix string, was, now map[string]string) []string {
	var out []string
	for f, h := range now {
		if was[f] != h {
			out = append(out, prefix+f)
		}
	}
	for f := range was {
		if _, ok := now[f]; !ok {
			out = append(out, prefix+f+" (removed)")
		}
	}
	return out
}

// RepoCheck says why running git (or a build tool that calls git) in dir
// could run a program the job planted, or "". It looks for a .git in every
// folder from dir up to the job's folder: one that is not the baseline
// repository and was not there at the start is refused, as is one whose git
// files changed. It only reads files.
func (b Baseline) RepoCheck(dir string) string {
	dir = filepath.Clean(dir)
	rel := relTo(b.Root, dir)
	if rel == "" {
		return "" // outside the job's folder (another root): not checked
	}
	for {
		here := filepath.Join(b.Root, rel)
		if _, err := os.Lstat(filepath.Join(here, ".git")); err == nil {
			switch n, known := b.Nested[rel]; {
			case b.Top != "" && sameDir(here, b.Top):
				// the baseline repository: refused once its git files, its
				// .git file or where that points changed
				if b.GitDir != "" {
					if ch := diffFiles("", b.GitFiles, b.repoFiles()); len(ch) > 0 {
						sort.Strings(ch)
						return fmt.Sprintf("the git files of the job's repository changed during the job (%s)", strings.Join(ch, ", "))
					}
				}
			case !known:
				return fmt.Sprintf("%s holds a git repository made during the job: git there (also run by go build and others) could start programs named in its config", filepath.ToSlash(rel))
			default:
				if ch := diffFiles("", n.Files, nestedFiles(here, n.GitDir)); len(ch) > 0 {
					sort.Strings(ch)
					return fmt.Sprintf("the git files of the repository in %s changed during the job (%s)", filepath.ToSlash(rel), strings.Join(ch, ", "))
				}
			}
		}
		if rel == "." {
			return ""
		}
		rel = filepath.Dir(rel)
	}
}

func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

// relTo returns path relative to root ("." for root itself), or "" when it
// is outside root.
func relTo(root, path string) string {
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return rel
}

// samePlace reports whether a and b name the same folder however each is
// spelt: links, junctions (which Windows EvalSymlinks does not follow),
// short names and case.
func samePlace(a, b string) bool {
	if sameDir(a, b) {
		return true
	}
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA == nil && errB == nil {
		return os.SameFile(fa, fb)
	}
	return sameDir(realPath(a), realPath(b))
}

func sameDir(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// findNested lists the folders under root (rel is the folder being read)
// that hold a .git, with the hashes of their git files.
func findNested(root, rel string) map[string]Nested {
	m := map[string]Nested{}
	var walk func(rel string, depth int)
	walk = func(rel string, depth int) {
		dir := filepath.Join(root, rel)
		ents, err := os.ReadDir(dir)
		if err != nil || depth > 12 {
			return
		}
		for _, e := range ents {
			if e.Name() == ".git" {
				gd := resolveGitDir(dir)
				m[relOrDot(rel)] = Nested{GitDir: gd, Files: nestedFiles(dir, gd)}
			}
		}
		for _, e := range ents {
			if e.IsDir() && e.Name() != ".git" && !policy.UnwatchedDirs[strings.ToLower(e.Name())] && e.Type()&os.ModeSymlink == 0 {
				walk(filepath.Join(rel, e.Name()), depth+1)
			}
		}
	}
	walk(rel, 0)
	return m
}

func relOrDot(rel string) string {
	if rel == "" {
		return "."
	}
	return rel
}

// resolveGitDir returns the git folder for dir/.git: the folder itself, or
// where a "gitdir: path" file points.
func resolveGitDir(dir string) string {
	p := filepath.Join(dir, ".git")
	fi, err := os.Stat(p)
	if err != nil || fi.IsDir() {
		return p
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return p
	}
	line := strings.TrimSpace(strings.SplitN(string(raw), "\n", 2)[0])
	gd := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if gd == "" {
		return p
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	return filepath.Clean(gd)
}

// nestedFiles hashes a nested repository's git files, plus its .git file
// (which says where the git folder is) and where it points now.
func nestedFiles(dir, gitDir string) map[string]string {
	m := gitFiles(gitDir)
	m[".git"] = hashFile(filepath.Join(dir, ".git"))
	if now := resolveGitDir(dir); !sameDir(now, gitDir) {
		m["gitdir"] = "moved to " + now
	}
	return m
}

// untracked maps each untracked, not-ignored file under dir to its hash.
func untracked(dir string) map[string]string {
	out, err := git(dir, "ls-files", "-z", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, f := range strings.Split(out, "\x00") {
		if f == "" {
			continue
		}
		m[f] = hashFile(filepath.Join(dir, f))
	}
	return m
}

func hashFile(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// Changes is what the job changed.
type Changes struct {
	Stat     string   // git diff --stat for tracked files
	Patch    string   // full patch, tracked and new/changed untracked files
	Files    []string // every changed path
	NewFiles []string // untracked files that are new or changed
	Deleted  []string // untracked files that existed at the start and are gone
	Tampered []string // git config/hooks/attributes changed: no git was run
	// Ignored: gitignored files written during the job, by name only
	// (node_modules and build output are too big to diff). IgnoredMore
	// counts the ones left off the list.
	Ignored     []string
	IgnoredMore int
}

// Collect diffs the folder against the baseline. When the job changed the
// repository's config, hooks or attributes it runs no git at all and only
// reports that.
func Collect(dir string, b Baseline) (Changes, error) {
	var c Changes
	// checked first: a folder that is not a repository can still hold
	// nested ones whose git files the job changed
	if c.Tampered = b.Tampered(); len(c.Tampered) > 0 {
		return c, fmt.Errorf("git files changed during the job (%s): not running git", strings.Join(c.Tampered, ", "))
	}
	if !b.Git {
		return c, nil
	}
	// --text: a .gitattributes "-diff" line must not hide a file's contents
	noRun := []string{"--no-ext-diff", "--no-textconv", "--text"}
	if b.Snapshot != "" {
		stat, err := git(dir, append(append([]string{"diff", "--stat"}, noRun...), b.Snapshot, "--", ".")...)
		if err != nil {
			return c, err
		}
		c.Stat = strings.TrimRight(stat, "\n")
		patch, err := git(dir, append(append([]string{"diff"}, noRun...), b.Snapshot, "--", ".")...)
		if err != nil {
			return c, err
		}
		c.Patch = patch
		names, _ := git(dir, append(append([]string{"diff", "--name-only", "-z"}, noRun...), b.Snapshot, "--", ".")...)
		for _, f := range strings.Split(names, "\x00") {
			if f != "" {
				c.Files = append(c.Files, f)
			}
		}
	}
	now := untracked(dir)
	var fresh []string
	for f, h := range now {
		if old, ok := b.Untracked[f]; !ok || old != h {
			fresh = append(fresh, f)
		}
	}
	for f := range b.Untracked {
		if _, ok := now[f]; !ok {
			if _, err := os.Stat(filepath.Join(dir, f)); err != nil {
				c.Deleted = append(c.Deleted, f)
			}
		}
	}
	sort.Strings(fresh)
	sort.Strings(c.Deleted)
	var extra strings.Builder
	for _, f := range fresh {
		// --no-index exits 1 when files differ; that is the normal case here
		args := []string{"--no-optional-locks", "-C", dir, "-c", "core.fsmonitor=false", "-c", "core.quotepath=false", "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--text", "--", os.DevNull, f}
		cmd := exec.Command("git", args...)
		proc.Hide(cmd)
		out, _ := cmd.Output()
		extra.Write(out)
	}
	c.NewFiles = fresh
	c.Files = append(c.Files, fresh...)
	for _, f := range c.Deleted {
		c.Files = append(c.Files, f+" (deleted untracked file)")
	}
	c.Patch += extra.String()
	if len(fresh) > 0 {
		if c.Stat != "" {
			c.Stat += "\n"
		}
		c.Stat += fmt.Sprintf(" new or changed untracked files: %s", strings.Join(fresh, ", "))
	}
	if len(c.Deleted) > 0 {
		if c.Stat != "" {
			c.Stat += "\n"
		}
		c.Stat += fmt.Sprintf(" DELETED untracked files (not recoverable from git): %s", strings.Join(c.Deleted, ", "))
	}
	c.Ignored, c.IgnoredMore = ignoredSince(dir, b.Started)
	return c, nil
}

// maxIgnored caps the list of changed gitignored files in the report.
const maxIgnored = 50

// ignoredSince lists gitignored files under dir changed after t.
func ignoredSince(dir string, t time.Time) ([]string, int) {
	if t.IsZero() {
		return nil, 0
	}
	out, err := git(dir, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory", "--", ".")
	if err != nil {
		return nil, 0
	}
	var list []string
	more := 0
	add := func(rel string) {
		if len(list) < maxIgnored {
			list = append(list, filepath.ToSlash(rel))
		} else {
			more++
		}
	}
	for _, e := range strings.Split(out, "\x00") {
		if e == "" {
			continue
		}
		root := filepath.Join(dir, filepath.FromSlash(strings.TrimSuffix(e, "/")))
		_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if fi, err := d.Info(); err == nil && fi.ModTime().After(t) {
				if rel, err := filepath.Rel(dir, p); err == nil {
					add(rel)
				}
			}
			return nil
		})
	}
	sort.Strings(list)
	return list, more
}
