package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/QueenRose4444/gemini-runner/internal/job"
	"github.com/QueenRose4444/gemini-runner/internal/update"
)

// Exit codes. They are listed in the usage text; keep both in step.
const (
	exitError       = 1  // the runner failed, or any other error
	exitUsage       = 2  // bad flag, bad value, unknown command, nothing to say/stop to
	exitNeedsHelp   = 3  // run: needs help, timed out, or git files changed
	exitStopped     = 4  // run: stopped, cancelled or failed
	exitCheckAsk    = 10 // check: the policy says ask; update --check: update available
	exitCheckDeny   = 11 // check: the policy says deny
	exitUpdateAvail = exitCheckAsk
)

// codedError carries the exit code a command wants.
type codedError struct {
	code int
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// usageErr is an error that exits with code 2.
func usageErr(format string, a ...any) error {
	return &codedError{exitUsage, fmt.Errorf(format, a...)}
}

// codeOf is the exit code for an error: a coded error or a job refusal
// (nothing to say or stop to) is a usage problem; anything else is exit 1.
func codeOf(err error) int {
	var ce *codedError
	if errors.As(err, &ce) {
		return ce.code
	}
	var r *job.Refusal
	if errors.As(err, &r) {
		return exitUsage
	}
	return exitError
}

// topKind says what a first argument means.
type topKind int

const (
	topCommand topKind = iota
	topVersion
	topHelp
)

// classifyTop tells the version and help spellings from a command name. Every
// spelling a person is likely to type is accepted.
func classifyTop(arg string) topKind {
	switch arg {
	case "version", "-v", "-V", "--v", "-version", "--version":
		return topVersion
	case "help", "-h", "--h", "-help", "--help":
		return topHelp
	}
	return topCommand
}

const repoURL = "https://github.com/" + update.DefaultRepo

func usage(w io.Writer) {
	fmt.Fprintf(w, `gemini-runner: drive Gemini (agy acp) with a command policy and Claude as the reviewer

Commands:
  run           start a job and wait for it to end (prints one line per event)
  say           send Gemini a message mid-job
  stop          end a running job
  resume        continue an ended job's Gemini session with a new task (a new job)
  task          give a --keep-open job its next task (same session)
  review        review a --keep-open job so far (--by gemini or claude)
  done          end a --keep-open job
  jobs          list jobs, newest first (running ones marked *)
  answer        answer a question in --ask file mode
  status        summary of a job (--json for the raw status.json)
  check         show what the policy does with a command line
  config        path, init, show or schema for your config file
  setup-claude  install or remove the Claude Code skill
  doctor        check that agy, claude, git, the config and the skill are in order
  update        check for and install the latest release
  uninstall     remove the skill, the PATH entry and the program (--purge: config and jobs too)
  version       print the version

Examples:
  gemini-runner run --task-file task.md --folder . --model gemini-4-neon
  gemini-runner say --job latest "also cover the empty-input case"
  gemini-runner check --folder . "go test ./..."

Exit codes:
  run, resume         0 finished  3 needs help, timed out or git files changed
                      4 stopped, cancelled or failed  1 runner error  2 usage error
  check               0 allow  10 ask  11 deny  2 empty command or bad folder
  update --check      0 up to date  10 update available
  doctor              0 every check passed  1 a check failed
  say, stop, task,    0 queued  2 no running job, or several (name one with --job)
  review, done
  any command         2 usage error (bad flag or value, unknown command)  1 other error

Run "gemini-runner <command> -h" for its flags.
More: %s
`, repoURL)
}

var flagTokenRe = regexp.MustCompile(`^--?[A-Za-z][A-Za-z0-9_-]*(=.*)?$`)

// flagName returns the flag name in a token like --job or -job=ID, and
// whether the token carries its own value (=).
func flagName(tok string) (name string, hasValue, ok bool) {
	if !flagTokenRe.MatchString(tok) {
		return "", false, false
	}
	name = strings.TrimLeft(tok, "-")
	if i := strings.IndexByte(name, '='); i >= 0 {
		name, hasValue = name[:i], true
	}
	return name, hasValue, true
}

func isBoolFlag(f *flag.Flag) bool {
	b, ok := f.Value.(interface{ IsBoolFlag() bool })
	return ok && b.IsBoolFlag()
}

// parseInterspersed parses fs's flags wherever they appear, and returns the
// other arguments in order. It is for commands that take free text (say,
// check): Go's flag package stops at the first non-flag, so a flag written
// after the text would otherwise become part of it.
//
//   - "--" ends the flags; everything after it is text, unchanged.
//   - A token that is not a defined flag, once text has started, is text
//     (check go test -v ./...).
//   - Before any text, an unknown flag is an error, as usual.
//
// Bad flags and -h are handled by fs (its error handling decides the exit).
func parseInterspersed(fs *flag.FlagSet, args []string) []string {
	var flagArgs, text []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			text = append(text, args[i+1:]...)
			break
		}
		name, hasValue, ok := flagName(tok)
		if !ok {
			text = append(text, tok)
			continue
		}
		f := fs.Lookup(name)
		if f == nil && len(text) > 0 {
			text = append(text, tok)
			continue
		}
		flagArgs = append(flagArgs, tok)
		if f != nil && !hasValue && !isBoolFlag(f) && i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	_ = fs.Parse(flagArgs)
	return text
}

// Allowed values, checked before a job folder is created.
var (
	reviewValues = []string{"claude", "chat", "none"}
	effortValues = []string{"low", "medium", "high", "xhigh", "max"}
	modeValues   = []string{"accept-edits", "default", "plan"}
	askValues    = []string{"gemini-then-claude", "claude", "gemini", "file", "deny"}
	surfaceVals  = []string{"config", "tests", "off"}
)

// oneOf checks a value for the named setting. empty says whether "" passes
// (the runner skips an empty effort or mode).
func oneOf(setting, v string, allowed []string, empty bool) error {
	if v == "" && empty {
		return nil
	}
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return usageErr("%s must be %s, not %q", setting, orList(allowed), v)
}

func orList(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
}

// checkMode validates --mode. "auto" is refused: in auto mode agy runs
// commands and writes files without sending the runner a permission request
// (measured), so the policy never sees them.
func checkMode(v string) error {
	if v == "auto" {
		return usageErr("--mode auto is refused: auto mode runs commands and writes without asking the runner (measured), so the runner cannot guard it; use default or plan, or accept-edits (then workspace writes are not checked)")
	}
	return oneOf("--mode", v, modeValues, true)
}

// modeWarning is the line printed at job start for a mode whose writes the
// runner does not see, or "" for a mode it checks fully.
func modeWarning(mode string) string {
	if mode == "accept-edits" {
		return "WARNING mode accept-edits: workspace writes are not checked by the runner (agy applies them without a permission request); use --mode default to have every edit checked"
	}
	return ""
}
