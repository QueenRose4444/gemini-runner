package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
)

// doctorTimeout limits each program doctor runs.
const doctorTimeout = 20 * time.Second

// checkLevel is the result of one doctor check.
type checkLevel int

const (
	checkPass checkLevel = iota
	checkWarn            // worth knowing, does not make doctor exit 1
	checkFail
)

// doctorDeps is what the checks touch outside the config file, so a test can
// replace it and run no real program.
type doctorDeps struct {
	// lookPath finds a program by name or path (exec.LookPath).
	lookPath func(file string) (string, error)
	// run runs a program with a time limit and no window, and returns its
	// combined output.
	run func(exe string, args ...string) (string, error)
	// homeDir is the user's home folder.
	homeDir func() (string, error)
	// skill is the SKILL.md this build ships.
	skill []byte
}

func realDoctorDeps() doctorDeps {
	return doctorDeps{
		lookPath: exec.LookPath,
		run:      runWithTimeout,
		homeDir:  os.UserHomeDir,
		skill:    claudeSkill,
	}
}

// runWithTimeout runs a program for doctor: no window, 20 seconds at most.
func runWithTimeout(exe string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), doctorTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, args...)
	proc.Hide(cmd)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("no answer within %s", doctorTimeout)
	}
	return string(out), err
}

// doctorReport prints the checks and counts the failures.
type doctorReport struct {
	w     io.Writer
	fails int
	warns int
}

func (r *doctorReport) add(level checkLevel, name, detail, fix string) {
	tag := "ok  "
	switch level {
	case checkWarn:
		tag = "warn"
		r.warns++
	case checkFail:
		tag = "FAIL"
		r.fails++
	}
	fmt.Fprintf(r.w, "%s  %s: %s\n", tag, name, detail)
	if fix != "" && level != checkPass {
		fmt.Fprintf(r.w, "      fix: %s\n", fix)
	}
}

func cmdDoctor(args []string) (int, error) {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file (default: your user config folder)")
	fs.Parse(args)
	return runDoctor(os.Stdout, *cfgPath, realDoctorDeps()), nil
}

// runDoctor runs every check, prints one line for each (and a fix line for a
// failure) and returns 0 when none failed, 1 otherwise. It changes nothing:
// the only write is a temporary file in the jobs folder, removed at once.
func runDoctor(w io.Writer, cfgPath string, d doctorDeps) int {
	r := &doctorReport{w: w}

	c := doctorConfig(r, cfgPath)
	c.Finish()

	// Claude answers questions unless ask.via is gemini, deny or file, and
	// writes the review when review.via is claude
	claudeNeeded := (c.Ask.Via != "gemini" && c.Ask.Via != "deny" && c.Ask.Via != "file") || c.Review.Via == "claude"

	doctorProgram(r, d, "agy", c.AgyExe, true,
		"install the Antigravity CLI (docs/install.md, section 1), or set \"agyExe\" in your config file to the full path of agy")
	doctorProgram(r, d, "claude", c.Ask.ClaudeExe, claudeNeeded,
		"install Claude Code and sign in (docs/install.md, section 2), or set \"ask.claudeExe\" in your config file to the full path of claude")
	if p, err := d.lookPath("git"); err != nil {
		r.add(checkFail, "git", "not found on PATH",
			"install git and open a new terminal; jobs need it for the diff and the safety checks")
	} else {
		r.add(checkPass, "git", p, "")
	}
	doctorSkill(r, d, claudeNeeded)
	doctorJobsDir(r, c.JobsDir)

	switch {
	case r.fails > 0:
		fmt.Fprintf(w, "\n%d check(s) failed.\n", r.fails)
		return 1
	case r.warns > 0:
		fmt.Fprintf(w, "\nAll required checks passed (%d warning(s)).\n", r.warns)
	default:
		fmt.Fprintln(w, "\nAll checks passed.")
	}
	return 0
}

// doctorConfig loads the config file for doctor. A file that does not parse
// is a failure, and the built-in defaults are used for the other checks.
func doctorConfig(r *doctorReport, path string) config.Config {
	shown := path
	if shown == "" {
		shown = config.DefaultPath()
	}
	c, warnings, err := config.LoadChecked(path)
	if err != nil {
		r.add(checkFail, "config", fmt.Sprintf("%s: %v", shown, err),
			"fix the JSON in the file, or move it away and run: gemini-runner config init (the built-in defaults are used for the checks below)")
		return config.Default()
	}
	switch {
	case path == "" && !fileExists(shown):
		r.add(checkPass, "config", "no config file, using the built-in defaults ("+shown+")", "")
	default:
		r.add(checkPass, "config", shown+" parses", "")
	}
	for _, msg := range warnings {
		r.add(checkWarn, "config", msg, "")
	}
	return c
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// doctorProgram checks that a program is found and answers --version. When
// required is false a failure is only a warning.
func doctorProgram(r *doctorReport, d doctorDeps, name, exe string, required bool, fix string) {
	level := checkFail
	if !required {
		level = checkWarn
	}
	path, err := d.lookPath(exe)
	if err != nil {
		r.add(level, name, fmt.Sprintf("not found (%s)", exe), fix)
		return
	}
	out, err := d.run(path, "--version")
	if err != nil {
		detail := fmt.Sprintf("%s --version failed: %v", path, err)
		if s := firstLine(out); s != "" {
			detail += " (" + s + ")"
		}
		r.add(level, name, detail, fmt.Sprintf("run \"%s --version\" in a terminal to see the error; reinstall it if it does not run", path))
		return
	}
	detail := path
	if v := firstLine(out); v != "" {
		detail += " (" + v + ")"
	}
	r.add(checkPass, name, detail, "")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

// doctorSkill compares the user-level Claude Code skill with the bundled one.
// Without Claude in use a missing or old skill is only a warning.
func doctorSkill(r *doctorReport, d doctorDeps, claudeNeeded bool) {
	level := checkFail
	if !claudeNeeded {
		level = checkWarn
	}
	home, err := d.homeDir()
	if err != nil {
		r.add(level, "skill", "cannot find your home folder: "+err.Error(), "set HOME (or USERPROFILE on Windows)")
		return
	}
	p := filepath.Join(home, ".claude", "skills", "gemini-runner", "SKILL.md")
	b, err := os.ReadFile(p)
	switch {
	case errors.Is(err, os.ErrNotExist):
		r.add(level, "skill", "not installed ("+p+")", "run: gemini-runner setup-claude")
	case err != nil:
		r.add(level, "skill", fmt.Sprintf("cannot read %s: %v", p, err), "check the file's permissions, then run: gemini-runner setup-claude")
	default:
		switch classifySkill(b, d.skill) {
		case skillCurrent:
			r.add(checkPass, "skill", p+" matches this version", "")
		case skillOld:
			r.add(level, "skill", p+" is from an older release", "run: gemini-runner setup-claude")
		default:
			// the user changed it: not an error
			r.add(checkWarn, "skill", p+" has your edits and differs from this version",
				"to compare, run: gemini-runner setup-claude (it writes SKILL.md.new beside yours); to replace yours, add --force")
		}
	}
}

// doctorJobsDir creates and deletes a temporary file where jobs are written.
// A folder that does not exist yet is created by the first job; then the
// nearest existing parent is tried.
func doctorJobsDir(r *doctorReport, dir string) {
	if dir == "" {
		r.add(checkFail, "jobs folder", "cannot work out where jobs go (no user cache folder)", `set "jobsDir" in your config file`)
		return
	}
	probe := dir
	note := ""
	for !fileExists(probe) {
		parent := filepath.Dir(probe)
		if parent == probe {
			break
		}
		probe = parent
	}
	if probe != dir {
		note = " (does not exist yet; the first job creates it. Checked " + probe + ")"
	}
	f, err := os.CreateTemp(probe, ".gemini-runner-doctor-*")
	if err != nil {
		r.add(checkFail, "jobs folder", fmt.Sprintf("cannot write in %s: %v", probe, err),
			`free the folder's permissions, or set "jobsDir" in your config file to a folder you can write to`)
		return
	}
	name := f.Name()
	f.Close()
	if err := os.Remove(name); err != nil {
		r.add(checkFail, "jobs folder", fmt.Sprintf("wrote %s but could not delete it: %v", name, err), "delete that file by hand and check the folder's permissions")
		return
	}
	r.add(checkPass, "jobs folder", dir+" is writable"+note, "")
}
