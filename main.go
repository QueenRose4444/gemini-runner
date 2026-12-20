// gemini-runner drives Gemini (agy acp) on a coding job: it approves safe
// commands itself, asks Claude about the rest, takes mid-job messages, and
// reports tokens, time and every decision.
//
//	gemini-runner run          --task-file task.md [--folder DIR] [--model M] [--effort E] ...
//	gemini-runner say          [--job ID|DIR|latest] [--] "message for Gemini"
//	gemini-runner stop         [--job ...]
//	gemini-runner resume       [--job ID] [run flags] [--] "next task"   (continue an ended job's session)
//	gemini-runner task         [--job ...] [--task-file F] [--] "next task"   (jobs run with --keep-open)
//	gemini-runner review       [--job ...] [--by gemini|claude] [--] ["focus"]
//	gemini-runner done         [--job ...]
//	gemini-runner jobs         [--all]
//	gemini-runner answer       [--job ...] --id q001 --decision allow|deny|instead [--reason R] [--instead TEXT]
//	gemini-runner status       [--job ...] [--json]
//	gemini-runner check        [--folder DIR] [--] "command line"
//	gemini-runner config       path|init|show|schema
//	gemini-runner setup-claude [--project DIR] [--remove] [--force]
//	gemini-runner doctor       [--config FILE]
//	gemini-runner uninstall    [--project DIR] [--purge] [--dry-run]
//	gemini-runner update       [--check] [--force] [--version TAG]
//	gemini-runner version
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strings"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/ask"
	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/mcp"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/proc"
	"github.com/QueenRose4444/gemini-runner/internal/review"
	"github.com/QueenRose4444/gemini-runner/internal/runner"
	"github.com/QueenRose4444/gemini-runner/internal/update"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

func main() {
	update.CleanupOldExe()
	os.Exit(dispatch(os.Args[1:]))
}

// dispatch runs one command line and returns the exit code.
func dispatch(args []string) int {
	if len(args) == 0 {
		usage(os.Stderr)
		return exitUsage
	}
	switch classifyTop(args[0]) {
	case topVersion:
		fmt.Println("gemini-runner", versionString())
		return 0
	case topHelp:
		usage(os.Stdout)
		return 0
	}
	var err error
	code := 0
	rest := args[1:]
	switch args[0] {
	case "run":
		code, err = cmdRun(rest)
	case "say":
		err = cmdSay(rest)
	case "stop":
		err = cmdStop(rest)
	case "resume":
		code, err = cmdResume(rest)
	case "task":
		err = cmdTask(rest)
	case "review":
		err = cmdReview(rest)
	case "done":
		err = cmdDone(rest)
	case "jobs":
		err = cmdJobs(rest)
	case "answer":
		err = cmdAnswer(rest)
	case "status":
		err = cmdStatus(rest)
	case "check":
		code, err = cmdCheck(rest)
	case "config":
		err = cmdConfig(rest)
	case "setup-claude":
		err = cmdSetupClaude(rest)
	case "doctor":
		code, err = cmdDoctor(rest)
	case "uninstall":
		err = cmdUninstall(rest)
	case "update", "self-update":
		code, err = cmdUpdate(rest)
	default:
		fmt.Fprintf(os.Stderr, "gemini-runner: unknown command %q\n\n", args[0])
		usage(os.Stderr)
		return exitUsage
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gemini-runner:", err)
		if c := codeOf(err); code == 0 || c != exitError {
			code = c
		}
	}
	return code
}

// version is set at release build time with -ldflags "-X main.version=v1.2.3".
var version = ""

func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version // set by go install module@version
	}
	return "dev"
}

// loadConfig reads the config file. A key no setting reads is a warning on
// stderr, never an error: the job goes on with the settings that are known.
func loadConfig(path string) (config.Config, error) {
	c, warnings, err := config.LoadChecked(path)
	if err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	for _, w := range warnings {
		fmt.Fprintf(os.Stderr, "config: %s\n", w)
	}
	return c, nil
}

func cmdRun(args []string) (int, error) { return runJob("run", args) }

// cmdResume continues the agy session of a job that has ended, as a new
// job in the same folder: Gemini keeps its context.
func cmdResume(args []string) (int, error) { return runJob("resume", args) }

func runJob(verb string, args []string) (int, error) {
	fs := flag.NewFlagSet(verb, flag.ExitOnError)
	var jobRef *string
	if verb == "resume" {
		jobRef = fs.String("job", "latest", "the ended job whose Gemini session continues (ID, folder or latest)")
	}
	cfgPath := fs.String("config", "", "config file (default: gemini-runner/config.json in your user config folder; 'gemini-runner config path' prints it)")
	folder := fs.String("folder", "", "project folder Gemini works in (default: current folder)")
	task := fs.String("task", "", "the task text")
	taskFile := fs.String("task-file", "", "read the task from this file")
	instrFile := fs.String("instructions-file", "", "standing rules for Gemini's system prompt (replaces instructionsFile from the config)")
	name := fs.String("name", "", "short job name (default: from the task)")
	model := fs.String("model", "", "model: gemini-4-neon, gemini-4-carbon, gemini-helium, gemini-4-hydrogen, ...")
	effort := fs.String("effort", "", "thinking level: low, medium, high, xhigh")
	mode := fs.String("mode", "", "agy mode: default (every edit is checked by the runner), accept-edits (workspace writes are NOT checked), plan; auto is refused")
	askVia := fs.String("ask", "", "who decides commands off the safe list: gemini-then-claude (default), claude, gemini, file, deny")
	askModel := fs.String("ask-model", "", "Claude judge model (default sonnet)")
	askGemini := fs.String("ask-gemini-model", "", "Gemini judge model (default gemini-4-hydrogen)")
	askTimeout := fs.Int("ask-timeout", 0, "seconds to wait for an answer before denying (default 90 for --ask claude, 1800 for --ask file)")
	jobsDir := fs.String("jobs-dir", "", "where job folders go")
	timeoutMin := fs.Int("timeout", 0, "job time limit in minutes (with --keep-open: each task's)")
	keepOpen := fs.Bool("keep-open", false, "after the task, wait for more (gemini-runner task, review, done)")
	idleMin := fs.Int("idle-minutes", 0, "with --keep-open: end the job after this long idle (default 30)")
	reviewVia := fs.String("review", "", "after the job: claude (read-only review to review.md), chat, none")
	reviewModel := fs.String("review-model", "", "Claude model for --review claude (default opus)")
	surface := fs.String("surface", "", "after build/test config changes, ask the judge before safe commands: config (default), tests, off")
	var addDirs, safe, deny multi
	fs.Var(&addDirs, "add-dir", "extra folder Gemini may use (repeatable)")
	fs.Var(&safe, "safe", "extra safe-list regex for this job, whole command segment (repeatable)")
	fs.Var(&deny, "deny", "extra deny regex for this job (repeatable)")
	var positional string
	if verb == "resume" {
		positional = strings.Join(parseInterspersed(fs, args), " ")
	} else {
		fs.Parse(args)
		if fs.NArg() > 0 {
			return 2, usageErr("unexpected argument %q: give the task with --task or --task-file", fs.Arg(0))
		}
	}

	c, err := loadConfig(*cfgPath)
	if err != nil {
		return 1, err
	}
	set := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	set(&c.Model, *model)
	set(&c.Effort, *effort)
	set(&c.Mode, *mode)
	set(&c.Ask.Via, *askVia)
	set(&c.Ask.Model, *askModel)
	set(&c.Ask.Gemini.Model, *askGemini)
	set(&c.JobsDir, *jobsDir)
	set(&c.Review.Via, *reviewVia)
	set(&c.Review.Model, *reviewModel)
	set(&c.SurfaceCheck, *surface)
	if err := validateRun(c); err != nil {
		return 2, err
	}
	if *askTimeout < 0 {
		return 2, usageErr("--ask-timeout must be a number of seconds above 0, not %d", *askTimeout)
	}
	if *askTimeout > 0 {
		c.Ask.TimeoutSeconds, c.Ask.TimeoutSet = *askTimeout, true
	}
	if *timeoutMin > 0 {
		c.JobTimeoutMinutes = *timeoutMin
	}
	if *keepOpen {
		c.KeepOpen = true
	}
	if *idleMin > 0 {
		c.IdleMinutes = *idleMin
	}
	c.ExtraSafe = append(c.ExtraSafe, safe...)
	c.ExtraDeny = append(c.ExtraDeny, deny...)
	c.Finish()

	text := *task
	if text == "" {
		text = positional
	}
	if *taskFile != "" {
		b, err := os.ReadFile(*taskFile)
		if err != nil {
			return 1, err
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return 2, fmt.Errorf("give the task with --task or --task-file")
	}
	if *instrFile != "" {
		c.InstructionsFile = *instrFile
	}
	instr, err := c.ReadInstructions()
	if err != nil {
		return 2, err
	}
	mcpSession, err := mcp.Resolve(c.MCP, nil)
	if err != nil {
		return 2, err
	}
	var resumeSession, resumedFrom string
	if verb == "resume" {
		old, err := resolveJob(*jobRef, *cfgPath)
		if err != nil {
			return 2, err
		}
		prev, err := readResumable(old)
		if err != nil {
			return 2, err
		}
		if *folder != "" {
			if abs, _ := filepath.Abs(*folder); !strings.EqualFold(filepath.Clean(abs), filepath.Clean(prev.Folder)) {
				return 2, usageErr("--folder must be the job's own folder (%s) to resume its session", prev.Folder)
			}
		}
		*folder = prev.Folder
		addDirs = append(prev.AddDirs, addDirs...)
		resumeSession, resumedFrom = prev.SessionID, filepath.Base(old)
	}
	dir := *folder
	if dir == "" {
		dir, _ = os.Getwd()
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return 1, err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return 2, fmt.Errorf("--folder %s is not a folder", dir)
	}
	for i, d := range addDirs {
		if addDirs[i], err = filepath.Abs(d); err != nil {
			return 1, err
		}
		if st, err := os.Stat(addDirs[i]); err != nil || !st.IsDir() {
			return 2, fmt.Errorf("--add-dir %s is not a folder", addDirs[i])
		}
	}
	if *name == "" {
		*name = strings.Join(strings.Fields(text), " ")
	}
	j, err := job.Create(c.JobsDir, *name, os.Stdout)
	if err != nil {
		return 1, err
	}
	j.Redact = mcpSession.Redact
	defer j.Close()
	j.Status.Folder, j.Status.Model, j.Status.Effort, j.Status.Mode, j.Status.Ask = dir, c.Model, c.Effort, c.Mode, c.Ask.Via
	j.Status.KeepOpen = c.KeepOpen
	_ = ask.WriteJSON(filepath.Join(j.Dir, "job.json"), map[string]any{
		"task": text, "folder": dir, "addDirs": addDirs, "config": c, "created": time.Now(), "resumedFrom": resumedFrom,
	})
	j.Save()
	fmt.Printf("JOB %s\n", j.Dir)
	if w := modeWarning(c.Mode); w != "" {
		j.Say("%s", w)
	}

	asker := makeAsker(c, j.Dir, func(p string) { j.Say("QUESTION %s", p) })

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	base := review.Take(dir)
	_ = ask.WriteJSON(filepath.Join(j.Dir, "baseline.json"), base)
	w := watchFolders(dir, addDirs, base, c.SurfaceCheck)
	for i, b := range w.bases {
		if h := b.Hooks(); len(h) > 0 {
			for k := range h {
				h[k] = w.label(i, h[k])
			}
			j.Say("WARNING agy hooks in the project run their commands without asking the runner: %s", strings.Join(h, ", "))
		}
	}
	if resumedFrom != "" {
		j.Say("RESUMED the Gemini session of job %s", resumedFrom)
	}
	turns := newTurns(c, j, dir, text, base)
	st, runErr := runner.Run(ctx, runner.Options{Cfg: c, Folder: dir, AddDirs: addDirs, Task: text, Instructions: instr, MCP: mcpSession, Job: j, Asker: asker,
		Guard: w.tampered, RepoCheck: w.repoCheck, Surface: w.surface, Version: versionString(), ResumeSession: resumeSession,
		KeepOpen: c.KeepOpen, IdleTimeout: time.Duration(c.IdleMinutes) * time.Minute,
		OnIdle: turns.idle, OnTurn: turns.start, Diff: turns.diff, ClaudeReview: turns.claudeReview})
	finish(c, j, dir, turns.allTasks(), base, &st, runErr)
	if runErr != nil {
		return 1, runErr
	}
	switch st.State {
	case "finished":
		if strings.HasPrefix(st.Detail, "git files changed") {
			return 3, nil
		}
		return 0, nil
	case "needs-help", "timeout":
		return 3, nil
	default:
		return 4, nil
	}
}

// validateRun checks the settings that pick a mode before any job folder is
// made, so a typo is a usage error and not a job that quietly skips a step.
func validateRun(c config.Config) error {
	for _, chk := range []error{
		oneOf("--review", c.Review.Via, reviewValues, false),
		oneOf("--effort", c.Effort, effortValues, true),
		checkMode(c.Mode),
		oneOf("--ask", c.Ask.Via, askValues, false),
		oneOf("--surface", c.SurfaceCheck, surfaceVals, false),
	} {
		if chk != nil {
			return chk
		}
	}
	return nil
}

// watched holds the start state of the job folder and every --add-dir
// folder: Gemini may change any of them, so all are guarded.
type watched struct {
	bases    []review.Baseline
	surfaces []*review.Surface
	names    []string // folder labels for file lists ("" for the job folder)
}

func watchFolders(dir string, addDirs []string, base review.Baseline, surfaceMode string) *watched {
	w := &watched{bases: []review.Baseline{base}, surfaces: []*review.Surface{review.TakeSurface(dir, surfaceMode)}, names: []string{""}}
	for _, d := range addDirs {
		w.bases = append(w.bases, review.Take(d))
		w.surfaces = append(w.surfaces, review.TakeSurface(d, surfaceMode))
		w.names = append(w.names, d)
	}
	return w
}

func (w *watched) label(i int, f string) string {
	if w.names[i] == "" {
		return f
	}
	return filepath.Join(w.names[i], f)
}

func (w *watched) tampered() []string {
	var out []string
	for i, b := range w.bases {
		for _, f := range append(b.Tampered(), b.AgentChanged()...) {
			out = append(out, w.label(i, f))
		}
	}
	return out
}

func (w *watched) repoCheck(dir string) string {
	for _, b := range w.bases {
		if why := b.RepoCheck(dir); why != "" {
			return why
		}
	}
	return ""
}

func (w *watched) surface(maxDiff int) (files []string, diff, key string) {
	var d, k strings.Builder
	for i, s := range w.surfaces {
		f, dd, kk := s.Changed(maxDiff / len(w.surfaces))
		for _, x := range f {
			files = append(files, w.label(i, x))
		}
		d.WriteString(dd)
		k.WriteString(kk)
	}
	return files, d.String(), k.String()
}

// finish writes diff.patch and report.md, then runs the review.
func finish(c config.Config, j *job.Job, dir, task string, base review.Baseline, st *job.Status, runErr error) {
	ch, err := review.Collect(dir, base)
	if err != nil {
		j.Say("diff failed: %v", err)
	}
	if len(ch.Tampered) > 0 {
		j.Update(func(s *job.Status) {
			s.State = "needs-help"
			s.Detail = "git files changed during the job: " + strings.Join(ch.Tampered, ", ")
		})
		j.Say("TAMPERED git files changed during the job (%s): no git run, no review", strings.Join(ch.Tampered, ", "))
	}
	if ch.Patch != "" {
		_ = j.WriteFile("diff.patch", ch.Patch)
	} else {
		// a --keep-open job may have written one for an earlier turn
		_ = os.Remove(filepath.Join(j.Dir, "diff.patch"))
	}
	final, _ := os.ReadFile(filepath.Join(j.Dir, "final.md"))
	writeReport := func() {
		_ = j.WriteFile("report.md", review.Report(j.Dir, task, j.Snapshot(), base, ch, string(final)))
	}
	writeReport()
	*st = j.Snapshot()
	j.Say("REPORT %s (%d files changed)", filepath.Join(j.Dir, "report.md"), len(ch.Files))
	// the review is a Claude Code session in the folder, which runs git
	// itself, so it is skipped when the git files were changed
	if runErr != nil || len(ch.Files) == 0 || len(ch.Tampered) > 0 || c.Review.Via != "claude" {
		if c.Review.Via == "chat" && len(ch.Files) > 0 {
			j.Say("REVIEW chat: review %s with the report", filepath.Join(j.Dir, "diff.patch"))
		}
		return
	}
	if !claudeReview(context.Background(), c, j, dir, task, "review.md") {
		return
	}
	*st = j.Snapshot()
	writeReport()
}

// claudeReview runs the Claude review of the job's diff.patch and writes
// it to name in the job folder. It reports whether it worked.
func claudeReview(parent context.Context, c config.Config, j *job.Job, dir, task, name string) bool {
	j.Say("review started (claude %s, %s)", c.Review.Model, c.Review.Effort)
	ctx, cancel := context.WithTimeout(parent, time.Duration(c.Review.TimeoutMinutes)*time.Minute)
	defer cancel()
	r, err := review.Claude{Exe: c.Ask.ClaudeExe, Model: c.Review.Model, Effort: c.Review.Effort}.Review(ctx, dir, j.Dir, task)
	if err != nil {
		j.Say("REVIEW failed: %v", err)
		j.Event("review", map[string]any{"error": err.Error()})
		return false
	}
	_ = j.WriteFile(name, r.Text)
	j.Update(func(s *job.Status) {
		s.Review = &job.ReviewInfo{Verdict: r.Verdict, Cost: fmt.Sprintf("$%.4f", r.Cost), Seconds: r.Seconds, Model: c.Review.Model}
	})
	j.Event("review", map[string]any{"verdict": r.Verdict, "cost": r.Cost, "seconds": r.Seconds, "file": name})
	j.Say("REVIEW %s · verdict %s · $%.4f · %.0fs", filepath.Join(j.Dir, name), orDash(r.Verdict), r.Cost, r.Seconds)
	return true
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func jobFlag(fs *flag.FlagSet) (*string, *string) {
	ref := fs.String("job", "latest", "job ID, folder, or latest")
	cfgPath := fs.String("config", "", "config file")
	return ref, cfgPath
}

// jobsDirFor loads the config and returns the jobs folder.
func jobsDirFor(cfgPath string) (string, error) {
	c, err := loadConfig(cfgPath)
	if err != nil {
		return "", err
	}
	c.Finish()
	return c.JobsDir, nil
}

func resolveJob(ref, cfgPath string) (string, error) {
	jobs, err := jobsDirFor(cfgPath)
	if err != nil {
		return "", err
	}
	return job.Resolve(jobs, ref)
}

// resolveRunningJob is for commands that act on a live job (say, stop): the
// job must be starting or running with a live runner. verb is "message" or
// "stop".
func resolveRunningJob(ref, cfgPath, verb string) (string, error) {
	jobs, err := jobsDirFor(cfgPath)
	if err != nil {
		return "", err
	}
	return job.ResolveRunning(jobs, ref, verb)
}

func cmdSay(args []string) error {
	fs := flag.NewFlagSet("say", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: gemini-runner say [--job ID] [--config FILE] [--] \"message\"\n\n"+
			"Flags may come before or after the message. Use -- before a message that\ncontains a flag name: say -- \"--job is a word\"\n\n")
		fs.PrintDefaults()
	}
	text := strings.Join(parseInterspersed(fs, args), " ")
	if strings.TrimSpace(text) == "" {
		return usageErr(`usage: gemini-runner say [--job ID] [--] "message"`)
	}
	dir, err := resolveRunningJob(*ref, *cfgPath, "message")
	if err != nil {
		return err
	}
	p, err := job.PutInbox(dir, time.Now().Format("20060102-150405.000")+".txt", text)
	if err != nil {
		return err
	}
	fmt.Println("queued", p)
	return nil
}

func cmdStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	fs.Parse(args)
	dir, err := resolveRunningJob(*ref, *cfgPath, "stop")
	if err != nil {
		return err
	}
	p, err := job.PutInbox(dir, "STOP", "stop")
	if err != nil {
		return err
	}
	fmt.Println("stop requested", p)
	return nil
}

// cmdTask queues the next task for a --keep-open job: it starts when the
// current turn ends, in the same session.
func cmdTask(args []string) error {
	fs := flag.NewFlagSet("task", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	file := fs.String("task-file", "", "read the task from this file")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: gemini-runner task [--job ID] [--task-file FILE] [--] \"next task\"\n\n"+
			"Gives a job started with --keep-open its next task, in the same session (Gemini\nkeeps its context). It starts when the current turn ends.\n\n")
		fs.PrintDefaults()
	}
	text := strings.Join(parseInterspersed(fs, args), " ")
	if *file != "" {
		b, err := os.ReadFile(*file)
		if err != nil {
			return err
		}
		text = string(b)
	}
	if strings.TrimSpace(text) == "" {
		return usageErr(`usage: gemini-runner task [--job ID] [--task-file FILE] [--] "next task"`)
	}
	dir, err := resolveRunningJob(*ref, *cfgPath, "task")
	if err != nil {
		return err
	}
	return queue(dir, time.Now().Format("20060102-150405.000")+".task", text)
}

// cmdReview asks for a review of the job so far: a read-only Gemini turn in
// the same session, or the Claude review.
func cmdReview(args []string) error {
	fs := flag.NewFlagSet("review", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	by := fs.String("by", "gemini", "gemini (a read-only turn in the job's session) or claude (the Claude review)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: gemini-runner review [--job ID] [--by gemini|claude] [--] [\"what to focus on\"]\n\n"+
			"Reviews the work of a --keep-open job so far, when its current turn ends.\n\n")
		fs.PrintDefaults()
	}
	focus := strings.Join(parseInterspersed(fs, args), " ")
	ext := map[string]string{"gemini": ".review", "claude": ".claude-review"}[*by]
	if ext == "" {
		return usageErr("--by must be gemini or claude, not %q", *by)
	}
	dir, err := resolveRunningJob(*ref, *cfgPath, "review")
	if err != nil {
		return err
	}
	return queue(dir, time.Now().Format("20060102-150405.000")+ext, focus)
}

// cmdDone ends a --keep-open job when its current turn ends.
func cmdDone(args []string) error {
	fs := flag.NewFlagSet("done", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	fs.Parse(args)
	dir, err := resolveRunningJob(*ref, *cfgPath, "done")
	if err != nil {
		return err
	}
	return queue(dir, time.Now().Format("20060102-150405.000")+".done", "done")
}

func queue(dir, name, text string) error {
	if st, err := job.ReadStatus(dir); err == nil && !st.KeepOpen {
		fmt.Fprintln(os.Stderr, "note: this job was not started with --keep-open: a task is sent as a message, and reviews are ignored")
	}
	p, err := job.PutInbox(dir, name, text)
	if err != nil {
		return err
	}
	fmt.Println("queued", p)
	return nil
}

func cmdAnswer(args []string) error {
	fs := flag.NewFlagSet("answer", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	id := fs.String("id", "", "question ID, e.g. q001")
	decision := fs.String("decision", "", "allow, deny or instead")
	reason := fs.String("reason", "", "one-sentence reason")
	instead := fs.String("instead", "", "instruction for Gemini (with --decision instead)")
	fs.Parse(args)
	switch *decision {
	case "allow", "deny", "instead":
	default:
		return fmt.Errorf("--decision must be allow, deny or instead")
	}
	if *id == "" {
		return fmt.Errorf("--id is required")
	}
	dir, err := resolveJob(*ref, *cfgPath)
	if err != nil {
		return err
	}
	adir := filepath.Join(dir, "answers")
	if err := os.MkdirAll(adir, 0o755); err != nil {
		return err
	}
	p := filepath.Join(adir, *id+".json")
	if err := ask.WriteJSON(p, ask.Answer{Decision: *decision, Reason: *reason, Instead: *instead, By: "answer command"}); err != nil {
		return err
	}
	fmt.Println("answered", p)
	return nil
}

// cmdCheck prints the policy's verdict and exits 0 allow, 10 ask, 11 deny.
func cmdCheck(args []string) (int, error) {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file")
	folder := fs.String("folder", ".", "project folder")
	askToo := fs.Bool("ask", false, "when the policy says ask, ask Claude too (costs a claude -p call)")
	task := fs.String("task", "general development work in this project", "task text for --ask")
	var safe multi
	fs.Var(&safe, "safe", "extra safe-list regex (repeatable)")
	fs.Usage = func() {
		fmt.Fprintf(fs.Output(), "usage: gemini-runner check [--folder DIR] [--config FILE] [--safe REGEX] [--ask] [--] \"command line\"\n\n"+
			"Flags may come before or after the command line; -- ends them.\n"+
			"Exit code: 0 allow, 10 ask, 11 deny, 2 empty command or bad folder.\n\n")
		fs.PrintDefaults()
	}
	line := strings.Join(parseInterspersed(fs, args), " ")
	if strings.TrimSpace(line) == "" {
		return exitUsage, usageErr(`usage: gemini-runner check [--folder DIR] [--] "command line"`)
	}
	dir, err := filepath.Abs(*folder)
	if err != nil {
		return exitError, err
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return exitUsage, usageErr("--folder %s is not a folder", dir)
	}
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return exitError, err
	}
	c.ExtraSafe = append(c.ExtraSafe, safe...)
	c.Finish()
	p, err := policy.New(c.Rules, []string{dir})
	if err != nil {
		return exitError, err
	}
	d := p.Command(line)
	fmt.Printf("%s: %s\n", d.Verdict, d.Reason)
	if *askToo && d.Verdict == policy.Ask {
		cc := c
		if cc.Ask.Via == "file" || cc.Ask.Via == "deny" {
			cc.Ask.Via = "claude" // check asks a judge, never a person
			if !cc.Ask.TimeoutSet {
				cc.Ask.TimeoutSeconds = config.DefaultClaudeAskSeconds
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cc.Ask.TimeoutSeconds)*time.Second)
		defer cancel()
		t0 := time.Now()
		a, err := makeAsker(cc, os.TempDir(), nil).Ask(ctx,
			ask.Question{ID: "check", Task: *task, Folder: dir, Kind: "execute", Action: line, Why: d.Reason})
		if err != nil {
			return exitError, err
		}
		fmt.Printf("%s (%.1fs, %s): %s: %s %s\n", cc.Ask.Via, time.Since(t0).Seconds(), a.By, a.Decision, a.Reason, a.Instead)
	}
	return checkExit(d.Verdict), nil
}

// checkExit maps the policy's verdict to the exit code.
func checkExit(v policy.Verdict) int {
	switch v {
	case policy.Allow:
		return 0
	case policy.Deny:
		return exitCheckDeny
	}
	return exitCheckAsk
}

// makeAsker builds the judge chosen by ask.via. dir is the judges' working
// folder; notify is told about question files (ask.via file).
func makeAsker(c config.Config, dir string, notify func(string)) ask.Asker {
	claude := ask.Claude{Exe: c.Ask.ClaudeExe, Model: c.Ask.Model, Effort: c.Ask.Effort, Dir: dir}
	gemini := ask.Gemini{Exe: c.AgyExe, Model: c.Ask.Gemini.Model, Effort: c.Ask.Gemini.Effort, Dir: dir}
	switch c.Ask.Via {
	case "gemini-then-claude":
		// measured: the Gemini judge takes 8 to 20 s; half the wait leaves
		// Claude the other half
		return ask.Tiered{First: gemini, Second: claude, FirstShare: 0.5}
	case "gemini":
		return ask.Tiered{First: gemini}
	case "file":
		return ask.File{JobDir: dir, Notify: notify}
	case "deny":
		return ask.Deny{}
	}
	return claude
}

// resumable is what resume needs from an ended job.
type resumable struct {
	Folder    string
	AddDirs   []string
	SessionID string
}

func readResumable(dir string) (resumable, error) {
	var r resumable
	st, err := job.ReadStatus(dir)
	if err != nil {
		return r, fmt.Errorf("job %s: %w", filepath.Base(dir), err)
	}
	if job.Active(st.State) && proc.Alive(st.RunnerPID) {
		return r, fmt.Errorf("job %s is still %s: give it more work with task or say instead", filepath.Base(dir), st.State)
	}
	if st.SessionID == "" {
		return r, fmt.Errorf("job %s has no agy session to resume (it ended before one started)", filepath.Base(dir))
	}
	var meta struct {
		Folder  string   `json:"folder"`
		AddDirs []string `json:"addDirs"`
	}
	b, err := os.ReadFile(filepath.Join(dir, "job.json"))
	if err == nil {
		err = json.Unmarshal(b, &meta)
	}
	if err != nil || meta.Folder == "" {
		return r, fmt.Errorf("job %s: job.json has no folder", filepath.Base(dir))
	}
	return resumable{Folder: meta.Folder, AddDirs: meta.AddDirs, SessionID: st.SessionID}, nil
}
