package main

import (
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/QueenRose4444/gemini-runner/internal/config"
	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
	"github.com/QueenRose4444/gemini-runner/internal/update"
)

func TestClassifyTop(t *testing.T) {
	for _, a := range []string{"version", "-v", "-V", "--v", "--version", "-version"} {
		if classifyTop(a) != topVersion {
			t.Errorf("%q is not version", a)
		}
	}
	for _, a := range []string{"help", "-h", "--h", "-help", "--help"} {
		if classifyTop(a) != topHelp {
			t.Errorf("%q is not help", a)
		}
	}
	for _, a := range []string{"run", "bogus", "-x", ""} {
		if classifyTop(a) != topCommand {
			t.Errorf("%q should be a command name", a)
		}
	}
}

func sayFlags() (*flag.FlagSet, *string, *string) {
	fs := flag.NewFlagSet("say", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	jobRef := fs.String("job", "latest", "")
	cfg := fs.String("config", "", "")
	return fs, jobRef, cfg
}

func TestParseInterspersed(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		wantText []string
		wantJob  string
		wantCfg  string
	}{
		{"plain text", []string{"hello", "there"}, []string{"hello", "there"}, "latest", ""},
		{"flag first", []string{"--job", "A", "hello"}, []string{"hello"}, "A", ""},
		{"flag after the text", []string{"hello", "--job", "A"}, []string{"hello"}, "A", ""},
		{"flag with = after the text", []string{"hello", "--job=A", "--config", "c.json"}, []string{"hello"}, "A", "c.json"},
		{"single dash after the text", []string{"hello", "-job", "A"}, []string{"hello"}, "A", ""},
		{"-- ends the flags", []string{"--", "--job is a word"}, []string{"--job is a word"}, "latest", ""},
		{"-- after a flag", []string{"--job", "A", "--", "--job", "B"}, []string{"--job", "B"}, "A", ""},
		{"text with spaces that starts with -", []string{"--fix it"}, []string{"--fix it"}, "latest", ""},
		{"number is text", []string{"-5", "is", "negative"}, []string{"-5", "is", "negative"}, "latest", ""},
		{"unknown flag after the text is text", []string{"go", "test", "-v", "--short"}, []string{"go", "test", "-v", "--short"}, "latest", ""},
		{"flag value that looks like a flag", []string{"hi", "--job", "--x"}, []string{"hi"}, "--x", ""},
		{"nothing", nil, nil, "latest", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fs, jobRef, cfg := sayFlags()
			got := parseInterspersed(fs, c.args)
			if !reflect.DeepEqual(got, c.wantText) {
				t.Errorf("text = %q, want %q", got, c.wantText)
			}
			if *jobRef != c.wantJob || *cfg != c.wantCfg {
				t.Errorf("job=%q config=%q, want %q %q", *jobRef, *cfg, c.wantJob, c.wantCfg)
			}
		})
	}
}

func TestParseInterspersedBoolFlag(t *testing.T) {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	askToo := fs.Bool("ask", false, "")
	folder := fs.String("folder", ".", "")
	got := parseInterspersed(fs, []string{"go test ./...", "--ask", "--folder", "X", "tail"})
	if !*askToo || *folder != "X" || !reflect.DeepEqual(got, []string{"go test ./...", "tail"}) {
		t.Fatalf("ask=%v folder=%q text=%q", *askToo, *folder, got)
	}
}

func TestValidateRun(t *testing.T) {
	mk := func(f func(c *config.Config)) config.Config {
		c := config.Default()
		f(&c)
		return c
	}
	cases := []struct {
		name string
		c    config.Config
		want string // "" means valid; otherwise a part of the message
	}{
		{"defaults", config.Default(), ""},
		{"review chat", mk(func(c *config.Config) { c.Review.Via = "chat" }), ""},
		{"review none", mk(func(c *config.Config) { c.Review.Via = "none" }), ""},
		{"review bogus", mk(func(c *config.Config) { c.Review.Via = "bogus" }), `--review must be claude, chat or none, not "bogus"`},
		{"effort xhigh", mk(func(c *config.Config) { c.Effort = "xhigh" }), ""},
		{"effort empty is skipped by the runner", mk(func(c *config.Config) { c.Effort = "" }), ""},
		{"effort bogus", mk(func(c *config.Config) { c.Effort = "huge" }), `--effort must be low, medium, high, xhigh or max, not "huge"`},
		{"mode plan", mk(func(c *config.Config) { c.Mode = "plan" }), ""},
		{"mode default", mk(func(c *config.Config) { c.Mode = "default" }), ""},
		{"mode accept-edits", mk(func(c *config.Config) { c.Mode = "accept-edits" }), ""},
		{"mode bogus", mk(func(c *config.Config) { c.Mode = "yolo" }), `--mode must be accept-edits, default or plan, not "yolo"`},
		{"mode auto is refused", mk(func(c *config.Config) { c.Mode = "auto" }), "auto mode runs commands and writes without asking the runner"},
		{"ask bogus", mk(func(c *config.Config) { c.Ask.Via = "ask" }), `--ask must be gemini-then-claude, claude, gemini, file or deny, not "ask"`},
		{"surface bogus", mk(func(c *config.Config) { c.SurfaceCheck = "all" }), `--surface must be config, tests or off, not "all"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateRun(c.c)
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want it to contain %q", err, c.want)
			}
			if codeOf(err) != 2 {
				t.Fatalf("exit code %d, want 2", codeOf(err))
			}
		})
	}
}

func TestDefaultModeIsDefaultAndAcceptEditsWarns(t *testing.T) {
	if config.Default().Mode != "default" {
		t.Fatalf("default mode = %q, want default", config.Default().Mode)
	}
	if modeWarning("default") != "" || modeWarning("plan") != "" {
		t.Fatal("no warning expected for default or plan")
	}
	w := modeWarning("accept-edits")
	if !strings.Contains(w, "accept-edits") || !strings.Contains(w, "not checked") {
		t.Fatalf("warning = %q", w)
	}
}

// testConfig writes a config file that points the jobs folder at a temp dir.
func testConfig(t *testing.T, extra map[string]any) (cfgPath, jobsDir string) {
	t.Helper()
	root := t.TempDir()
	jobsDir = filepath.Join(root, "jobs")
	m := map[string]any{"jobsDir": jobsDir}
	for k, v := range extra {
		m[k] = v
	}
	b, _ := json.Marshal(m)
	cfgPath = filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return cfgPath, jobsDir
}

func TestRunRejectsBadValuesBeforeCreatingAJob(t *testing.T) {
	cfg, jobsDir := testConfig(t, nil)
	for _, bad := range [][]string{
		{"--review", "bogus"}, {"--effort", "huge"}, {"--mode", "yolo"}, {"--mode", "auto"}, {"--ask", "maybe"}, {"--surface", "all"},
	} {
		args := append([]string{"--config", cfg, "--task", "x"}, bad...)
		code, err := cmdRun(args)
		if code != 2 || err == nil {
			t.Fatalf("%v: code %d, err %v", bad, code, err)
		}
	}
	if _, err := os.Stat(jobsDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a jobs folder was created: %v", err)
	}
}

func TestCheckExitCodes(t *testing.T) {
	cfg, _ := testConfig(t, nil)
	dir := t.TempDir()
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"allow", []string{"--config", cfg, "--folder", dir, "go test ./..."}, 0},
		{"allow with flags after", []string{"--config", cfg, "go test ./...", "--folder", dir}, 0},
		{"ask", []string{"--config", cfg, "--folder", dir, "some-unknown-tool --go"}, 10},
		{"deny", []string{"--config", cfg, "--folder", dir, "git commit -m x"}, 11},
		{"empty", []string{"--config", cfg, "--folder", dir}, 2},
		{"blank", []string{"--config", cfg, "--folder", dir, "   "}, 2},
		{"missing folder", []string{"--config", cfg, "--folder", filepath.Join(dir, "nope"), "go test ./..."}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, err := cmdCheck(c.args)
			if code != c.want {
				t.Fatalf("code = %d (err %v), want %d", code, err, c.want)
			}
		})
	}
	if checkExit(policy.Allow) != 0 || checkExit(policy.Ask) != 10 || checkExit(policy.Deny) != 11 {
		t.Fatal("checkExit table wrong")
	}
}

// A flag written after the command must be used, not folded into the command.
func TestCheckTrailingFolderIsUsed(t *testing.T) {
	cfg, _ := testConfig(t, nil)
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "elsewhere")
	// "go test <path>" is allowed only for paths inside the folder; with the
	// folder taken from the trailing flag the path is outside it
	code, _ := cmdCheck([]string{"--config", cfg, "go test " + outside, "--folder", dir})
	if code != 10 {
		t.Fatalf("path outside --folder: code %d, want 10 (ask)", code)
	}
	code, _ = cmdCheck([]string{"--config", cfg, "go test " + dir, "--folder", dir})
	if code != 0 {
		t.Fatalf("path inside --folder: code %d, want 0", code)
	}
}

func TestUpdateExit(t *testing.T) {
	if updateExit(true, update.Result{Available: true}) != 10 {
		t.Fatal("update available with --check must exit 10")
	}
	if updateExit(true, update.Result{UpToDate: true}) != 0 || updateExit(true, update.Result{Newer: true}) != 0 {
		t.Fatal("no update must exit 0")
	}
	if updateExit(false, update.Result{Available: true}) != 0 {
		t.Fatal("only --check exits 10")
	}
}

func writeFakeJob(t *testing.T, jobsDir, id, state string, pid int) string {
	t.Helper()
	dir := filepath.Join(jobsDir, id)
	if err := os.MkdirAll(filepath.Join(dir, "inbox"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(job.Status{ID: id, State: state, Folder: "/proj/" + id, Started: time.Now(), RunnerPID: pid})
	if err := os.WriteFile(filepath.Join(dir, "status.json"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func inboxFiles(t *testing.T, dir string) []string {
	t.Helper()
	ents, _ := os.ReadDir(filepath.Join(dir, "inbox"))
	var out []string
	for _, e := range ents {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	return out
}

func TestSayAndStopTargeting(t *testing.T) {
	cfg, jobsDir := testConfig(t, nil)
	done := writeFakeJob(t, jobsDir, "20261213-100000-done", "finished", os.Getpid())
	live := writeFakeJob(t, jobsDir, "20261213-090000-live", "running", os.Getpid())

	// the newest job is finished: say goes to the one running job, text unchanged
	if err := cmdSay([]string{"--config", cfg, "--", "--job is a word"}); err != nil {
		t.Fatal(err)
	}
	files := inboxFiles(t, live)
	if len(files) != 1 {
		t.Fatalf("inbox of the running job: %v", files)
	}
	b, _ := os.ReadFile(filepath.Join(live, "inbox", files[0]))
	if string(b) != "--job is a word" {
		t.Fatalf("message = %q", b)
	}
	// a trailing --job picks the job and is not part of the message
	err := cmdSay([]string{"--config", cfg, "hello", "--job", "20261213-100000-done"})
	if codeOf(err) != 2 || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("finished job: err = %v", err)
	}
	if len(inboxFiles(t, done)) != 0 {
		t.Fatal("a message was queued for a finished job")
	}
	if err := cmdStop([]string{"--config", cfg, "--job", "20261213-100000-done"}); codeOf(err) != 2 {
		t.Fatalf("stop on a finished job: err = %v", err)
	}
	// two running jobs and no --job: refuse and list both
	writeFakeJob(t, jobsDir, "20261213-110000-two", "running", os.Getpid())
	err = cmdSay([]string{"--config", cfg, "hi"})
	if codeOf(err) != 2 || !strings.Contains(err.Error(), "20261213-090000-live") || !strings.Contains(err.Error(), "20261213-110000-two") {
		t.Fatalf("two running: err = %v", err)
	}
	err = cmdStop([]string{"--config", cfg})
	if codeOf(err) != 2 {
		t.Fatalf("stop with two running: err = %v", err)
	}
	if err := cmdStop([]string{"--config", cfg, "--job", "20261213-090000-live"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(live, "inbox", "STOP")); err != nil {
		t.Fatal(err)
	}
	if err := cmdSay([]string{"--config", cfg}); codeOf(err) != 2 {
		t.Fatalf("empty message: err = %v", err)
	}
}

const fixtureStatus = `{
  "id": "20261213-110000-fix-parser",
  "state": "finished",
  "detail": "task done",
  "folder": "C:/work/app",
  "model": "gemini-4-neon",
  "effort": "medium",
  "mode": "default",
  "ask": "claude",
  "started": "2026-12-13T11:00:00Z",
  "ended": "2026-12-13T11:04:12Z",
  "seconds": 252.4,
  "prompts": 3,
  "usage": {"inputTokens": 120345, "outputTokens": 2210, "cachedReadTokens": 90000, "thoughtTokens": 800, "totalTokens": 123355},
  "permissions": {"allowed": 12, "denied": 1, "asked": 2, "askedCost": "$0.0150"},
  "runnerPid": 4242,
  "review": {"verdict": "approve", "model": "opus", "cost": "$0.0400", "seconds": 41.2}
}`

func TestWriteStatusSummary(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.UTC
	t.Cleanup(func() { time.Local = oldLocal })

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "status.json"), []byte(fixtureStatus), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"report.md", "diff.patch"} {
		os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644)
	}
	in := job.Load(dir)
	if !in.HasStatus || in.Running() {
		t.Fatalf("loaded %+v", in)
	}
	var sb strings.Builder
	writeStatus(&sb, in, time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC))
	want := `Job         20261213-110000-fix-parser
State       finished (ended)
Detail      task done
Folder      C:/work/app
Model       gemini-4-neon, effort medium, mode default, ask via claude
Started     2026-12-13 11:00:00
Elapsed     4m12s
Prompts     3
Tokens      123,355 total (input 120,345, output 2,210, cached read 90,000, thought 800)
Permissions allowed 12, denied 1, asked 2 ($0.0150)
Review      verdict approve, opus, $0.0400, 41s
Job folder  ` + dir + `
Report      ` + filepath.Join(dir, "report.md") + `
Diff        ` + filepath.Join(dir, "diff.patch") + `
`
	if sb.String() != want {
		t.Fatalf("summary differs.\ngot:\n%s\nwant:\n%s", sb.String(), want)
	}
}

func TestWriteStatusStaleAndRunning(t *testing.T) {
	jobsDir := t.TempDir()
	live := writeFakeJob(t, jobsDir, "20261213-110000-live", "running", os.Getpid())
	var sb strings.Builder
	writeStatus(&sb, job.Load(live), time.Now())
	if !strings.Contains(sb.String(), "running (runner pid") || !strings.Contains(sb.String(), "Review      none") {
		t.Fatalf("running summary:\n%s", sb.String())
	}
	stale := writeFakeJob(t, jobsDir, "20261213-120000-gone", "running", 0)
	sb.Reset()
	writeStatus(&sb, job.Load(stale), time.Now())
	if !strings.Contains(sb.String(), "stale") {
		t.Fatalf("stale summary:\n%s", sb.String())
	}
}

func TestWriteJobs(t *testing.T) {
	jobsDir := t.TempDir()
	now := time.Now()
	writeAt := func(id, state string, pid int, age time.Duration) {
		dir := writeFakeJob(t, jobsDir, id, state, pid)
		b, _ := json.Marshal(job.Status{ID: id, State: state, Folder: "/p/" + id, Started: now.Add(-age), RunnerPID: pid, Seconds: 65})
		os.WriteFile(filepath.Join(dir, "status.json"), b, 0o644)
	}
	writeAt("20261201-000000-old", "finished", 1, 300*time.Hour)
	writeAt("20261213-100000-recent", "finished", 1, 2*time.Hour)
	writeAt("20261212-000000-oldrun", "running", os.Getpid(), 30*time.Hour)
	list, err := job.List(jobsDir)
	if err != nil {
		t.Fatal(err)
	}
	var sb strings.Builder
	writeJobs(&sb, list, now, false)
	out := sb.String()
	if strings.Contains(out, "-old ") || !strings.Contains(out, "recent") || !strings.Contains(out, "1 older job(s)") {
		t.Fatalf("default window:\n%s", out)
	}
	// a running job is listed however old, and marked *
	var runLine string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, "oldrun") {
			runLine = l
		}
	}
	if !strings.HasPrefix(runLine, "*") || strings.Index(out, "recent") > strings.Index(out, "oldrun") {
		t.Fatalf("running job not marked or order wrong:\n%s", out)
	}
	sb.Reset()
	writeJobs(&sb, list, now, true)
	if !strings.Contains(sb.String(), "-old") || strings.Contains(sb.String(), "not shown") {
		t.Fatalf("--all:\n%s", sb.String())
	}
	sb.Reset()
	writeJobs(&sb, nil, now, false)
	if !strings.Contains(sb.String(), "no jobs") {
		t.Fatalf("empty:\n%s", sb.String())
	}
}

func TestUsageHasExamplesCodesAndRepo(t *testing.T) {
	var sb strings.Builder
	usage(&sb)
	for _, s := range []string{"Examples:", "Exit codes:", "10 update available", "0 allow  10 ask  11 deny", "jobs ", "https://github.com/QueenRose4444/gemini-runner"} {
		if !strings.Contains(sb.String(), s) {
			t.Errorf("usage lacks %q", s)
		}
	}
}

func TestReadResumable(t *testing.T) {
	write := func(dir string, st job.Status, folder string) {
		os.MkdirAll(dir, 0o755)
		b, _ := json.Marshal(st)
		os.WriteFile(filepath.Join(dir, "status.json"), b, 0o644)
		b, _ = json.Marshal(map[string]any{"folder": folder, "addDirs": []string{"x"}})
		os.WriteFile(filepath.Join(dir, "job.json"), b, 0o644)
	}
	base := t.TempDir()
	ended := filepath.Join(base, "ended")
	write(ended, job.Status{State: "finished", SessionID: "S9"}, "C:/proj")
	r, err := readResumable(ended)
	if err != nil || r.SessionID != "S9" || r.Folder != "C:/proj" || len(r.AddDirs) != 1 {
		t.Fatalf("got %+v, %v", r, err)
	}
	live := filepath.Join(base, "live")
	write(live, job.Status{State: "idle", SessionID: "S1", RunnerPID: os.Getpid()}, "C:/proj")
	if _, err := readResumable(live); err == nil || !strings.Contains(err.Error(), "still idle") {
		t.Fatalf("a live job must not be resumed: %v", err)
	}
	none := filepath.Join(base, "none")
	write(none, job.Status{State: "failed"}, "C:/proj")
	if _, err := readResumable(none); err == nil {
		t.Fatal("a job with no session must not be resumed")
	}
}
