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
	"sort"
	"strings"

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
	GitDir   string            `json:"gitDir,omitempty"`
	GitFiles map[string]string `json:"gitFiles,omitempty"`
}

// git runs git with the settings that make it start other programs turned
// off (fsmonitor, hooks), in case the job changed the repository's config.
func git(dir string, args ...string) (string, error) {
	pre := []string{"-C", dir, "-c", "core.fsmonitor=false", "-c", "core.hooksPath=" + os.DevNull}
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
	b := Baseline{}
	top, err := git(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		b.Note = "not a git repository: no diff"
		return b
	}
	_ = top
	b.Git = true
	head, err := git(dir, "rev-parse", "HEAD")
	if err != nil {
		b.Note = "repository has no commits: diff limited to untracked files"
	}
	b.Head = strings.TrimSpace(head)
	if gd, err := git(dir, "rev-parse", "--absolute-git-dir"); err == nil {
		b.GitDir = strings.TrimSpace(gd)
		b.GitFiles = gitFiles(b.GitDir)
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
	// info/exclude can hide new files from the review diff
	for _, f := range []string{"config", filepath.Join("info", "attributes"), filepath.Join("info", "exclude")} {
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

// Tampered lists the git files (config, hooks, attributes) that changed
// since the baseline. It only reads files; it never runs git.
func (b Baseline) Tampered() []string {
	if b.GitDir == "" {
		return nil
	}
	now := gitFiles(b.GitDir)
	var out []string
	for f, h := range now {
		if b.GitFiles[f] != h {
			out = append(out, f)
		}
	}
	for f := range b.GitFiles {
		if _, ok := now[f]; !ok {
			out = append(out, f+" (removed)")
		}
	}
	sort.Strings(out)
	return out
}

// untracked maps each untracked, not-ignored file under dir to its hash.
func untracked(dir string) map[string]string {
	out, err := git(dir, "ls-files", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil
	}
	m := map[string]string{}
	for _, f := range strings.Split(strings.TrimSpace(out), "\n") {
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
}

// Collect diffs the folder against the baseline. When the job changed the
// repository's config, hooks or attributes it runs no git at all and only
// reports that.
func Collect(dir string, b Baseline) (Changes, error) {
	var c Changes
	if !b.Git {
		return c, nil
	}
	if c.Tampered = b.Tampered(); len(c.Tampered) > 0 {
		return c, fmt.Errorf("git files changed during the job (%s): not running git", strings.Join(c.Tampered, ", "))
	}
	noRun := []string{"--no-ext-diff", "--no-textconv"}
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
		names, _ := git(dir, append(append([]string{"diff", "--name-only"}, noRun...), b.Snapshot, "--", ".")...)
		for _, f := range strings.Split(strings.TrimSpace(names), "\n") {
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
		args := []string{"-C", dir, "-c", "core.fsmonitor=false", "diff", "--no-index", "--no-ext-diff", "--no-textconv", "--", os.DevNull, f}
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
	return c, nil
}
