package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/QueenRose4444/gemini-runner/internal/config"
)

// Registry value types the user PATH can have.
const (
	regSZ       = 1
	regExpandSZ = 2
)

// userPathStore reads and writes the user PATH of the current user (on
// Windows, the Path value under HKEY_CURRENT_USER\Environment). It is an
// interface so tests never touch the real registry.
type userPathStore interface {
	// Read returns the raw value (variables like %USERPROFILE% not
	// expanded) and its registry type. found is false when there is no value.
	Read() (value string, valueType uint32, found bool, err error)
	// Write stores value with the given type.
	Write(value string, valueType uint32) error
}

// uninstallEnv is everything uninstall acts on. cmdUninstall fills it from
// the real system; tests fill it with temporary folders and a fake store.
type uninstallEnv struct {
	goos           string
	home           string   // the user's home folder (the skill is under it)
	exe            string   // the running program
	configPath     string   // the user config file
	jobsDir        string   // where jobs are written now
	defaultJobsDir string   // where jobs go when the config does not say
	pathEntries    []string // the PATH entries the installer adds (Windows)
	paths          userPathStore
}

// uninstallOpts are the flags.
type uninstallOpts struct {
	project string
	purge   bool
	dryRun  bool
}

// step is one thing uninstall does.
type step struct {
	desc string
	do   func() error
}

func cmdUninstall(args []string) error {
	fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
	project := fs.String("project", "", "also remove the skill from <dir>/.claude/skills (the folder must exist)")
	purge := fs.Bool("purge", false, "also remove your config file and the jobs folder")
	dry := fs.Bool("dry-run", false, "print what would be removed and change nothing")
	fs.Parse(args)
	if err := checkProjectDir(*project); err != nil {
		return err
	}
	env, err := newUninstallEnv()
	if err != nil {
		return err
	}
	return runUninstall(os.Stdout, env, uninstallOpts{project: *project, purge: *purge, dryRun: *dry})
}

// newUninstallEnv describes the real system: the user's home, config file,
// jobs folder, running program and, on Windows, the user PATH.
func newUninstallEnv() (uninstallEnv, error) {
	env := uninstallEnv{goos: runtime.GOOS}
	var err error
	if env.home, err = os.UserHomeDir(); err != nil {
		return env, fmt.Errorf("cannot find your home folder: %w", err)
	}
	env.configPath = config.DefaultPath()
	c, _ := config.Load("")
	c.Finish()
	env.jobsDir = c.JobsDir
	if cache, err := os.UserCacheDir(); err == nil {
		env.defaultJobsDir = filepath.Join(cache, "gemini-runner", "jobs")
	}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		env.exe = exe
	}
	if env.goos == "windows" {
		// exactly what install.ps1 adds, as it writes it and unexpanded
		if local := os.Getenv("LOCALAPPDATA"); local != "" {
			env.pathEntries = append(env.pathEntries, filepath.Join(local, "Programs", "gemini-runner"))
		}
		env.pathEntries = append(env.pathEntries, `%LOCALAPPDATA%\Programs\gemini-runner`)
		env.paths = newUserPathStore()
	}
	return env, nil
}

// runUninstall plans the steps, prints each and, unless dryRun, does it. It
// returns an error when a step failed; the other steps still run, and the
// program itself goes last.
func runUninstall(w io.Writer, env uninstallEnv, o uninstallOpts) error {
	steps, notes := planUninstall(env, o)
	failed := 0
	for _, s := range steps {
		if o.dryRun {
			fmt.Fprintf(w, "would: %s\n", s.desc)
			continue
		}
		if err := s.do(); err != nil {
			failed++
			fmt.Fprintf(w, "FAILED: %s: %v\n", s.desc, err)
			continue
		}
		fmt.Fprintf(w, "done: %s\n", s.desc)
	}
	for _, n := range notes {
		fmt.Fprintf(w, "note: %s\n", n)
	}
	switch {
	case len(steps) == 0:
		fmt.Fprintln(w, "Nothing to remove.")
	case o.dryRun:
		fmt.Fprintln(w, "Dry run: nothing was changed.")
	}
	if failed > 0 {
		return fmt.Errorf("%d step(s) failed", failed)
	}
	return nil
}

// planUninstall lists what exists and can be removed (steps, in the order to
// do them) and what is left alone (notes).
func planUninstall(env uninstallEnv, o uninstallOpts) ([]step, []string) {
	var steps []step
	var notes []string

	skillDir := func(base string) string { return filepath.Join(base, ".claude", "skills", "gemini-runner") }
	if s, ok := skillStep("the Claude Code skill", skillDir(env.home)); ok {
		steps = append(steps, s)
	} else {
		notes = append(notes, "no Claude Code skill in "+skillDir(env.home))
	}
	if o.project != "" {
		abs, err := filepath.Abs(o.project)
		if err != nil {
			abs = o.project
		}
		if s, ok := skillStep("the project's Claude Code skill", skillDir(abs)); ok {
			steps = append(steps, s)
		} else {
			notes = append(notes, "no Claude Code skill in "+skillDir(abs))
		}
	}

	if env.paths != nil {
		s, note := pathStep(env.paths, env.pathEntries)
		if s != nil {
			steps = append(steps, *s)
		}
		if note != "" {
			notes = append(notes, note)
		}
	}

	if o.purge {
		steps = append(steps, purgeSteps(env, &notes)...)
	} else {
		notes = append(notes, "your config file and jobs folder are kept; add --purge to remove them")
	}

	if s, note := exeStep(env); s != nil {
		steps = append(steps, *s)
		if note != "" {
			notes = append(notes, note)
		}
	}
	notes = append(notes, "if you added a line about gemini-runner to a CLAUDE.md, remove it by hand")
	return steps, notes
}

// skillStep removes SKILL.md and SKILL.md.new from dir, then dir if empty.
func skillStep(what, dir string) (step, bool) {
	files := []string{filepath.Join(dir, "SKILL.md"), filepath.Join(dir, "SKILL.md.new")}
	found := false
	for _, f := range files {
		if fileExists(f) {
			found = true
		}
	}
	if !found {
		return step{}, false
	}
	return step{
		desc: fmt.Sprintf("remove %s (%s)", what, dir),
		do: func() error {
			for _, f := range files {
				if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
			_ = os.Remove(dir) // only succeeds if empty
			return nil
		},
	}, true
}

// pathStep removes the entries the installer added from the user PATH,
// and nothing else. It keeps the registry type the value has.
func pathStep(store userPathStore, entries []string) (*step, string) {
	value, typ, found, err := store.Read()
	if err != nil {
		return nil, "cannot read your user PATH, so it was left alone: " + err.Error()
	}
	if !found {
		return nil, "your user PATH has no value; nothing to remove"
	}
	newValue, removed := removePathEntries(value, entries)
	if len(removed) == 0 {
		return nil, "your user PATH has no gemini-runner entry"
	}
	return &step{
		desc: fmt.Sprintf("remove %s from your user PATH (every other entry stays; the value stays %s)", strings.Join(removed, " and "), regTypeName(typ)),
		do:   func() error { return store.Write(newValue, typ) },
	}, "open a new terminal to see the PATH change"
}

func regTypeName(t uint32) string {
	switch t {
	case regSZ:
		return "REG_SZ"
	case regExpandSZ:
		return "REG_EXPAND_SZ"
	}
	return fmt.Sprintf("type %d", t)
}

// removePathEntries drops each PATH entry equal to one of entries (ignoring
// letter case and a trailing slash) and keeps every other entry exactly as it
// was. It returns the new value and the entries it dropped.
func removePathEntries(value string, entries []string) (string, []string) {
	norm := func(s string) string { return strings.ToLower(strings.TrimRight(s, `\/`)) }
	drop := map[string]bool{}
	for _, e := range entries {
		drop[norm(e)] = true
	}
	var keep, removed []string
	for _, seg := range strings.Split(value, ";") {
		if seg != "" && drop[norm(seg)] {
			removed = append(removed, seg)
			continue
		}
		keep = append(keep, seg)
	}
	if len(removed) == 0 {
		return value, nil
	}
	return strings.Join(keep, ";"), removed
}

// purgeSteps removes the config file and the jobs folder. A jobs folder the
// user moved with "jobsDir" is left alone: it may hold other files.
func purgeSteps(env uninstallEnv, notes *[]string) []step {
	var steps []step
	if env.configPath != "" && fileExists(env.configPath) {
		steps = append(steps, step{
			desc: "remove your config file (" + env.configPath + ")",
			do: func() error {
				if err := os.Remove(env.configPath); err != nil {
					return err
				}
				_ = os.Remove(filepath.Dir(env.configPath)) // only if empty
				return nil
			},
		})
	} else {
		*notes = append(*notes, "no config file at "+env.configPath)
	}
	switch {
	case env.jobsDir == "" || !fileExists(env.jobsDir):
		*notes = append(*notes, "no jobs folder at "+env.jobsDir)
	case !samePath(env.goos, env.jobsDir, env.defaultJobsDir):
		*notes = append(*notes, "your jobs folder was moved with \"jobsDir\" ("+env.jobsDir+"), so it was left alone; delete it yourself if you want")
	default:
		steps = append(steps, step{
			desc: "remove the jobs folder and every job in it (" + env.jobsDir + ")",
			do: func() error {
				if err := os.RemoveAll(env.jobsDir); err != nil {
					return err
				}
				_ = os.Remove(filepath.Dir(env.jobsDir)) // only if empty
				return nil
			},
		})
	}
	return steps
}

func samePath(goos, a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if goos == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// exeStep deletes the running program. Windows will not delete a running
// exe but lets it be renamed, so it becomes <exe>.old, left in place.
func exeStep(env uninstallEnv) (*step, string) {
	if env.exe == "" {
		return nil, "cannot find the running program, so it was not removed"
	}
	if env.goos == "windows" {
		old := env.exe + ".old"
		return &step{
			desc: fmt.Sprintf("rename the program %s to %s", env.exe, filepath.Base(old)),
			do: func() error {
				_ = os.Remove(old) // a leftover from an earlier update
				return os.Rename(env.exe, old)
			},
		}, "Windows does not delete a running program: delete " + old + " yourself when this window is closed"
	}
	return &step{
		desc: "delete the program (" + env.exe + ")",
		do:   func() error { return os.Remove(env.exe) },
	}, ""
}
