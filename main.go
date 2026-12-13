// gemini-runner drives Gemini (agy acp) on a coding job: it approves safe
// commands itself, asks Claude about the rest, takes mid-job messages, and
// reports tokens, time and every decision.
//
//	gemini-runner run          --task-file task.md [--folder DIR] [--model M] [--effort E] ...
//	gemini-runner say          [--job ID|DIR|latest] "message for Gemini"
//	gemini-runner stop         [--job ...]
//	gemini-runner answer       [--job ...] --id q001 --decision allow|deny|instead [--reason R] [--instead TEXT]
//	gemini-runner status       [--job ...]
//	gemini-runner check        [--folder DIR] "command line"
//	gemini-runner config       path|init|show
//	gemini-runner setup-claude [--project DIR] [--remove]
//	gemini-runner update       [--check] [--force] [--version TAG]
//	gemini-runner version
package main

import (
	"context"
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
	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/review"
	"github.com/QueenRose4444/gemini-runner/internal/runner"
	"github.com/QueenRose4444/gemini-runner/internal/update"
)

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

func main() {
	update.CleanupOldExe()
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	code := 0
	switch os.Args[1] {
	case "run":
		code, err = cmdRun(os.Args[2:])
	case "say":
		err = cmdSay(os.Args[2:])
	case "stop":
		err = cmdStop(os.Args[2:])
	case "answer":
		err = cmdAnswer(os.Args[2:])
	case "status":
		err = cmdStatus(os.Args[2:])
	case "check":
		err = cmdCheck(os.Args[2:])
	case "config":
		err = cmdConfig(os.Args[2:])
	case "setup-claude":
		err = cmdSetupClaude(os.Args[2:])
	case "update", "self-update":
		err = cmdUpdate(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println("gemini-runner", versionString())
	case "-h", "--help", "help":
		usage()
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "gemini-runner:", err)
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprint(os.Stderr, `gemini-runner: drive Gemini (agy acp) with a command policy and Claude as the reviewer

  run           start a job and wait for it to end (prints one line per event)
  say           send Gemini a message mid-job
  stop          end a running job
  answer        answer a question in --ask file mode
  status        print a job's status.json
  check         show what the policy does with a command line
  config        path, init, or show your config file
  setup-claude  install or remove the Claude Code skill
  update        check for and install the latest release
  version       print the version

Run "gemini-runner <command> -h" for its flags.
`)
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

func loadConfig(path string) (config.Config, error) {
	c, err := config.Load(path)
	if err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	return c, nil
}

func cmdRun(args []string) (int, error) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file (default %APPDATA%/gemini-runner/config.json)")
	folder := fs.String("folder", "", "project folder Gemini works in (default: current folder)")
	task := fs.String("task", "", "the task text")
	taskFile := fs.String("task-file", "", "read the task from this file")
	name := fs.String("name", "", "short job name (default: from the task)")
	model := fs.String("model", "", "model: gemini-4-neon, gemini-4-carbon, gemini-4-hydrogen, ...")
	effort := fs.String("effort", "", "thinking level: low, medium, high, xhigh, max")
	mode := fs.String("mode", "", "agy mode: accept-edits (default), default, auto, plan")
	askVia := fs.String("ask", "", "who decides commands off the safe list: claude, file, deny")
	askModel := fs.String("ask-model", "", "Claude model for --ask claude (default sonnet)")
	askTimeout := fs.Int("ask-timeout", 0, "seconds to wait for an answer before denying")
	jobsDir := fs.String("jobs-dir", "", "where job folders go")
	timeoutMin := fs.Int("timeout", 0, "job time limit in minutes")
	reviewVia := fs.String("review", "", "after the job: claude (read-only review to review.md), chat, none")
	reviewModel := fs.String("review-model", "", "Claude model for --review claude (default opus)")
	surface := fs.String("surface", "", "after build/test config changes, ask the judge before safe commands: config (default), tests, off")
	var addDirs, safe, deny multi
	fs.Var(&addDirs, "add-dir", "extra folder Gemini may use (repeatable)")
	fs.Var(&safe, "safe", "extra safe-list regex for this job, whole command segment (repeatable)")
	fs.Var(&deny, "deny", "extra deny regex for this job (repeatable)")
	fs.Parse(args)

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
	set(&c.JobsDir, *jobsDir)
	set(&c.Review.Via, *reviewVia)
	set(&c.Review.Model, *reviewModel)
	set(&c.SurfaceCheck, *surface)
	switch c.SurfaceCheck {
	case "config", "tests", "off":
	default:
		return 2, fmt.Errorf("--surface must be config, tests or off, not %q", c.SurfaceCheck)
	}
	if *askTimeout > 0 {
		c.Ask.TimeoutSeconds = *askTimeout
	}
	if *timeoutMin > 0 {
		c.JobTimeoutMinutes = *timeoutMin
	}
	c.ExtraSafe = append(c.ExtraSafe, safe...)
	c.ExtraDeny = append(c.ExtraDeny, deny...)
	c.Finish()

	text := *task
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
	defer j.Close()
	j.Status.Folder, j.Status.Model, j.Status.Effort, j.Status.Mode, j.Status.Ask = dir, c.Model, c.Effort, c.Mode, c.Ask.Via
	_ = ask.WriteJSON(filepath.Join(j.Dir, "job.json"), map[string]any{
		"task": text, "folder": dir, "addDirs": addDirs, "config": c, "created": time.Now(),
	})
	j.Save()
	fmt.Printf("JOB %s\n", j.Dir)

	var asker ask.Asker
	switch c.Ask.Via {
	case "claude":
		asker = ask.Claude{Exe: c.Ask.ClaudeExe, Model: c.Ask.Model, Effort: c.Ask.Effort, Dir: j.Dir}
	case "file":
		asker = ask.File{JobDir: j.Dir, Notify: func(p string) { j.Say("QUESTION %s", p) }}
	case "deny":
		asker = ask.Deny{}
	default:
		return 2, fmt.Errorf("--ask must be claude, file or deny, not %q", c.Ask.Via)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	base := review.Take(dir)
	_ = ask.WriteJSON(filepath.Join(j.Dir, "baseline.json"), base)
	w := watchFolders(dir, addDirs, base, c.SurfaceCheck)
	st, runErr := runner.Run(ctx, runner.Options{Cfg: c, Folder: dir, AddDirs: addDirs, Task: text, Job: j, Asker: asker,
		Guard: w.tampered, RepoCheck: w.repoCheck, Surface: w.surface, Version: versionString()})
	finish(c, j, dir, text, base, &st, runErr)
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
		for _, f := range b.Tampered() {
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
	j.Say("review started (claude %s, %s)", c.Review.Model, c.Review.Effort)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(c.Review.TimeoutMinutes)*time.Minute)
	defer cancel()
	r, err := review.Claude{Exe: c.Ask.ClaudeExe, Model: c.Review.Model, Effort: c.Review.Effort}.Review(ctx, dir, j.Dir, task)
	if err != nil {
		j.Say("REVIEW failed: %v", err)
		j.Event("review", map[string]any{"error": err.Error()})
		return
	}
	_ = j.WriteFile("review.md", r.Text)
	j.Update(func(s *job.Status) {
		s.Review = &job.ReviewInfo{Verdict: r.Verdict, Cost: fmt.Sprintf("$%.4f", r.Cost), Seconds: r.Seconds, Model: c.Review.Model}
	})
	*st = j.Snapshot()
	writeReport()
	j.Event("review", map[string]any{"verdict": r.Verdict, "cost": r.Cost, "seconds": r.Seconds})
	j.Say("REVIEW %s · verdict %s · $%.4f · %.0fs", filepath.Join(j.Dir, "review.md"), orDash(r.Verdict), r.Cost, r.Seconds)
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

func resolveJob(ref, cfgPath string) (string, error) {
	c, err := loadConfig(cfgPath)
	if err != nil {
		return "", err
	}
	c.Finish()
	return job.Resolve(c.JobsDir, ref)
}

func cmdSay(args []string) error {
	fs := flag.NewFlagSet("say", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	fs.Parse(args)
	text := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf(`usage: gemini-runner say [--job ID] "message"`)
	}
	dir, err := resolveJob(*ref, *cfgPath)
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
	dir, err := resolveJob(*ref, *cfgPath)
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

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	ref, cfgPath := jobFlag(fs)
	fs.Parse(args)
	dir, err := resolveJob(*ref, *cfgPath)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		return err
	}
	fmt.Printf("%s\n%s\n", dir, b)
	return nil
}

func cmdCheck(args []string) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	cfgPath := fs.String("config", "", "config file")
	folder := fs.String("folder", ".", "project folder")
	askToo := fs.Bool("ask", false, "when the policy says ask, ask Claude too (costs a claude -p call)")
	task := fs.String("task", "general development work in this project", "task text for --ask")
	var safe multi
	fs.Var(&safe, "safe", "extra safe-list regex (repeatable)")
	fs.Parse(args)
	c, err := loadConfig(*cfgPath)
	if err != nil {
		return err
	}
	c.ExtraSafe = append(c.ExtraSafe, safe...)
	c.Finish()
	dir, _ := filepath.Abs(*folder)
	p, err := policy.New(c.Rules, []string{dir})
	if err != nil {
		return err
	}
	line := strings.Join(fs.Args(), " ")
	d := p.Command(line)
	fmt.Printf("%s: %s\n", d.Verdict, d.Reason)
	if *askToo && d.Verdict == policy.Ask {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(c.Ask.TimeoutSeconds)*time.Second)
		defer cancel()
		t0 := time.Now()
		a, err := ask.Claude{Exe: c.Ask.ClaudeExe, Model: c.Ask.Model, Effort: c.Ask.Effort, Dir: os.TempDir()}.Ask(ctx,
			ask.Question{ID: "check", Task: *task, Folder: dir, Kind: "execute", Action: line, Why: d.Reason})
		if err != nil {
			return err
		}
		fmt.Printf("claude (%.1fs, %s): %s: %s %s\n", time.Since(t0).Seconds(), a.By, a.Decision, a.Reason, a.Instead)
	}
	return nil
}
