// Package config holds the runner's settings: built-in defaults, overridden by
// a JSON file (gemini-runner/config.json in the user config folder, or
// --config), overridden by command-line flags. The user config folder is
// %APPDATA% on Windows, ~/Library/Application Support on macOS and
// $XDG_CONFIG_HOME or ~/.config on Linux.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/QueenRose4444/gemini-runner/internal/mcp"
	"github.com/QueenRose4444/gemini-runner/internal/policy"
)

// Ask says how questions about commands outside the safe list are answered.
type Ask struct {
	// Via: "gemini-then-claude" (default: a Gemini judge may allow; what it
	// denies or is unsure about goes to Claude, which decides), "claude" (a
	// tool-less `claude -p` call), "gemini" (the Gemini judge alone; unsure
	// counts as deny), "file" (write a question file and wait for
	// `gemini-runner answer`), or "deny" (refuse all).
	Via            string `json:"via"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	TimeoutSeconds int    `json:"timeoutSeconds"`
	// ClaudeExe is the claude CLI to run for the Claude judge.
	ClaudeExe string `json:"claudeExe"`
	// Gemini is the Gemini judge: a one-shot `agy -p` call in plan mode.
	Gemini GeminiJudge `json:"gemini"`
	// TimeoutSet is true when the user chose TimeoutSeconds (config file or
	// --ask-timeout). Without it, Finish picks a default that suits Via.
	TimeoutSet bool `json:"-"`
}

// GeminiJudge picks the model and effort of the Gemini judge.
type GeminiJudge struct {
	Model  string `json:"model"`
	Effort string `json:"effort"`
}

// Default answer waits: a tool-less claude call answers in seconds; a person
// answering a question file may take much longer.
const (
	DefaultClaudeAskSeconds = 90
	DefaultFileAskSeconds   = 30 * 60
)

// Review says how the finished job is reviewed.
type Review struct {
	// Via: "claude" (a read-only `claude -p` review written to review.md),
	// "chat" (no review; the calling chat reviews diff.patch and report.md),
	// or "none".
	Via            string `json:"via"`
	Model          string `json:"model"`
	Effort         string `json:"effort"`
	TimeoutMinutes int    `json:"timeoutMinutes"`
}

// SchemaURL is where config.schema.json is published. A config file may name
// it in "$schema" so an editor can check and complete the file.
const SchemaURL = "https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/config.schema.json"

// Config is every setting the runner reads.
type Config struct {
	// Schema is the "$schema" key an editor reads; the runner ignores it.
	Schema            string `json:"$schema,omitempty"`
	Review            Review `json:"review"`
	AgyExe            string `json:"agyExe"`
	Model             string `json:"model"`
	Effort            string `json:"effort"`
	Mode              string `json:"mode"`
	JobsDir           string `json:"jobsDir"`
	JobTimeoutMinutes int    `json:"jobTimeoutMinutes"`
	// KeepOpen: a job waits for more tasks after the first ends (see
	// `gemini-runner task`, `review`, `done`), up to IdleMinutes idle.
	KeepOpen    bool `json:"keepOpen"`
	IdleMinutes int  `json:"idleMinutes"`
	MaxDenies   int  `json:"maxDenies"`
	// MaxRedirects caps the judge's "do this instead" answers, which are
	// not refusals and so do not count toward MaxDenies.
	MaxRedirects int `json:"maxRedirects"`
	// SurfaceCheck: once build, test or tool-config files changed during
	// the job, safe-listed commands go to the judge with the diff. "config"
	// (build scripts, package scripts, tool config), "tests" (config plus
	// test files) or "off".
	SurfaceCheck string       `json:"surfaceCheck"`
	Ask          Ask          `json:"ask"`
	Rules        policy.Rules `json:"rules"`
	// ExtraSafe is added to Rules.Safe (so a config file can extend the
	// defaults instead of replacing them).
	ExtraSafe []string `json:"extraSafe"`
	ExtraDeny []string `json:"extraDeny"`
	// Instructions are standing rules added to Gemini's system prompt after
	// the runner's own (e.g. "never edit generated files"). InstructionsFile
	// is read at job start and added after them; a relative path is from
	// the config file's folder.
	Instructions     string `json:"instructions,omitempty"`
	InstructionsFile string `json:"instructionsFile,omitempty"`
	// MCP gives Gemini MCP servers and decides their tool calls. Values may
	// name environment variables ($env:NAME), read at job start and never
	// written to the job folder.
	MCP mcp.Config `json:"mcp"`
}

// MaxInstructions caps the instructions text (setting and file together).
const MaxInstructions = 32 << 10

// ReadInstructions returns Instructions and the InstructionsFile's text
// together.
func (c Config) ReadInstructions() (string, error) {
	parts := []string{}
	if s := strings.TrimSpace(c.Instructions); s != "" {
		parts = append(parts, s)
	}
	if c.InstructionsFile != "" {
		b, err := os.ReadFile(c.InstructionsFile)
		if err != nil {
			return "", fmt.Errorf("instructionsFile: %w", err)
		}
		if s := strings.TrimSpace(string(b)); s != "" {
			parts = append(parts, s)
		}
	}
	out := strings.Join(parts, "\n\n")
	if len(out) > MaxInstructions {
		return "", fmt.Errorf("instructions are %d bytes; the limit is %d", len(out), MaxInstructions)
	}
	return out, nil
}

// DefaultSafe: commands that only build, test, format or read.
var DefaultSafe = []string{
	// Only checked after the line is plain (no quotes, braces, parentheses,
	// $, @, redirects to files) and every path argument is inside the project.
	// Note: test and build commands run the project's own code, which the
	// agent can edit. The surface check (surfaceCheck) sends them to the
	// judge once build or tool config changed; see docs/how-it-works.md.
	//
	// No PowerShell cmdlets and no shell readers (cat, ls, rg, ...): cmdlet
	// arguments can be provider paths (FileSystem::, Env:, HKCU:), arrays
	// or come from the pipeline, which text checks cannot follow. Gemini
	// reads files with its own view_file, grep_search and list_dir tools,
	// which need no command.
	`go (build|test|vet|fmt|version|doc)( .*)?`,
	`go env( [A-Z0-9_ ]+)?`,
	`go mod (tidy|verify|why|graph)( .*)?`,
	`gofmt( .*)?`,
	`staticcheck( .*)?`,
	`golangci-lint run( .*)?`,
	`cargo (build|test|check|clippy|fmt|tree|metadata)( .*)?`,
	`(npm|pnpm|yarn) (test|run (build|test|lint|typecheck|check))( .*)?`,
	// pytest with only common flags and test paths (-p would load a plugin)
	`((python|py|python3) -m )?pytest( (-q|-v|-vv|-x|-s|--tb=[a-z]+|--lf|--ff|[A-Za-z0-9_.][A-Za-z0-9_./\\-]*\.py|[A-Za-z0-9_.][A-Za-z0-9_./\\-]*/))*`,
	`git (status|diff|log|show|ls-files|rev-parse|blame|describe)( .*)?`,
	`pwd|Get-Location`,
	// output filters for a pipeline: a bare pattern or a count, nothing else
	`(Select-String|sls) [A-Za-z0-9_.-]+`,
	`Select-Object -(First|Last) [0-9]+`,
	`Out-Null`,
}

// DefaultAskIf: options that move a safe-listed tool to another folder or
// another config file, where the surface and repository checks do not look.
// A segment with one is asked instead of allowed.
var DefaultAskIf = []string{
	`\bgo(\.exe)?\s.*\s((?-i:-C)(\s|=|$)|-modfile\b)`,
	`\b(npm|pnpm|yarn)\s.*\s(--prefix|--dir|--cwd|(?-i:-C)(\s|=|$)|--userconfig|--globalconfig|--script-shell|--node-options|--workspace-root)`,
	`\bcargo(\.exe)?\s.*\s(--manifest-path|(?-i:-Z)|(?-i:-C)(\s|=|$))`,
	`\bgolangci-lint\s.*\s((?-i:-c)|--config)`,
}

// gitOpts matches git's options before the subcommand, -C <dir> and other
// options that take a separate value included.
const gitOpts = `\bgit(\.exe)?\s+((?-i:-C)\s+("[^"]*"|'[^']*'|\S+)\s+|--(namespace|config-env|exec-path|super-prefix|list-cmds)\s+\S+\s+|-\S+\s+)*`

// DefaultDeny: never allowed, whoever asks. Matched anywhere in the line.
var DefaultDeny = []string{
	// tree-changing git (only the orchestrating chat commits)
	// (options before the subcommand are skipped, -C <dir> with its value)
	gitOpts + `(commit|push|reset|checkout|switch|restore|stash|rebase|merge|pull|fetch|clean|rm|mv|cherry-pick|revert|am|apply|tag|worktree|submodule|filter-branch|filter-repo|update-ref|update-index|gc|prune|reflog\s+expire|init|clone|remote|config)\b`,
	gitOpts + `branch\s+(-\S*[dDmMcCf]|--delete|--move|--force)`,
	// -c sets config for one call (lower case only: -C <dir> is harmless)
	gitOpts + `(?-i:-c)(\s|$)`,
	`\bgit(\.exe)?\b.*\s--config-env\b`,
	// git options that write files or run programs
	// (abbreviated long options and the attached -O<pager> form included)
	`\bgit(\.exe)?\b.*\s(--(out|open|ext|exec|git-d|work-t|upload|receive|textc)\S*|(?-i:-O)\S*)`,
	// ripgrep options that run programs
	`\brg(\.exe)?\b.*\s--(pre|hostname-bin)\b`,
	// go: external linker and file overlays; cargo: config overrides
	`\bgo(\.exe)?\b.*-(extld|extldflags|overlay)\b`,
	`\bcargo(\.exe)?\b.*\s(--config|(?-i:-Z))`,
	`\bgo(\.exe)?\s+env\s+.*-[wu]\b`,
	// publishing and uploads
	`\b(npm|pnpm|yarn|cargo)\s+publish\b`,
	`\bdocker\s+(push|login)\b`,
	`\bgh\s+(pr|release|repo|api|gist|secret|workflow)\b`,
	`\bcurl\b.*\s(-T|--upload-file|-d|--data\S*|-F|--form|-X\s*(POST|PUT|PATCH|DELETE))\b`,
	`\bInvoke-(WebRequest|RestMethod)\b.*-Method\s+(Post|Put|Patch|Delete)`,
	`\b(scp|sftp|rsync|ftp)\b`,
	// deploy tools (add your own with extraDeny)
	`\b(wrangler|flyctl|netlify\s+deploy|vercel\s+(deploy|--prod)|firebase\s+deploy)\b`,
	// Antigravity's own settings, and skipping its permissions
	`antigravity-cli[\\/]+settings\.json`,
	`--dangerously-skip-permissions`,
	// ending processes by name
	`\btaskkill\b.*\s/IM\b`,
	`\bStop-Process\b.*-(Name|ProcessName)\b`,
	`\b(pkill|killall)\b`,
	// system-level changes
	`\b(shutdown|diskpart|bcdedit|format\.com|cipher\s+/w|vssadmin|wmic)\b`,
	`\breg(\.exe)?\s+(add|delete|import)\b`,
	`\b(Set|New|Remove)-ItemProperty\b.*\b(HKLM|HKCU|Registry)`,
	`\bSet-ExecutionPolicy\b`,
	`\b(runas|sudo|gsudo)\b`,
	`\b(winget|choco|scoop)\s+(install|uninstall|upgrade)\b`,
	`\bnpm\s+(install|i|uninstall)\s+(-g|--global)\b`,
	`\bgo(\.exe)?\s+install\b`,
	`\bgo(\.exe)?\s+\w+\b.*--?(toolexec|exec|vettool)\b`,
	`\bGOFLAGS\b`,
	`\bcargo(\.exe)?\s+install\b`,
	`\bsetx\b`,
	`\b(net\s+(user|localgroup|share)|netsh|New-NetFirewallRule)\b`,
}

// Default returns the built-in settings.
func Default() Config {
	return Config{
		AgyExe:            "",
		Model:             "gemini-4-neon",
		Effort:            "medium",
		Mode:              "default",
		JobsDir:           "",
		JobTimeoutMinutes: 90,
		IdleMinutes:       30,
		MaxDenies:         8,
		MaxRedirects:      20,
		SurfaceCheck:      "config",
		Ask: Ask{
			Via:            "gemini-then-claude",
			Model:          "sonnet",
			Effort:         "low",
			TimeoutSeconds: DefaultClaudeAskSeconds,
			ClaudeExe:      "claude",
			// measured: Hydrogen low allowed 30/30 routine asks
			// from real jobs and denied 20/20 risky ones, about 8.5 s a call
			Gemini: GeminiJudge{Model: "gemini-4-hydrogen", Effort: "low"},
		},
		Review: Review{Via: "claude", Model: "opus", Effort: "medium", TimeoutMinutes: 15},
		Rules: policy.Rules{Safe: append([]string(nil), DefaultSafe...), Deny: append([]string(nil), DefaultDeny...),
			AskIf: append([]string(nil), DefaultAskIf...)},
	}
}

// DefaultPath is gemini-runner/config.json inside os.UserConfigDir: under
// %APPDATA% on Windows, ~/Library/Application Support on macOS, and
// $XDG_CONFIG_HOME or ~/.config on Linux.
func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "gemini-runner", "config.json")
}

// Load returns the defaults overlaid with the file at path (a missing file at
// the default path is not an error). It ignores the warnings LoadChecked
// returns.
func Load(path string) (Config, error) {
	c, _, err := LoadChecked(path)
	return c, err
}

// LoadChecked is Load that also returns a warning for each key in the file
// that no setting reads (see UnknownKeys). A warning is not an error: the
// settings that are known are used as usual.
func LoadChecked(path string) (Config, []string, error) {
	c := Default()
	explicit := path != ""
	if path == "" {
		path = DefaultPath()
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !explicit {
			return c, nil, nil
		}
		return c, nil, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, nil, err
	}
	warnings := UnknownKeys(b)
	// a pointer tells "not in the file" from "set to 0"
	var probe struct {
		Ask struct {
			TimeoutSeconds *int `json:"timeoutSeconds"`
		} `json:"ask"`
	}
	if json.Unmarshal(b, &probe) == nil && probe.Ask.TimeoutSeconds != nil && c.Ask.TimeoutSeconds > 0 {
		c.Ask.TimeoutSet = true
	}
	if c.InstructionsFile != "" && !filepath.IsAbs(c.InstructionsFile) {
		c.InstructionsFile = filepath.Join(filepath.Dir(path), c.InstructionsFile)
	}
	return c, warnings, nil
}

// resolveShim turns an npm .cmd shim into the exe it calls. Go runs a .cmd
// through cmd.exe, which cuts arguments at newlines and mangles quotes (the
// judge prompt came back as non-JSON).
func resolveShim(exe string) string {
	p, err := exec.LookPath(exe)
	if err != nil {
		return exe
	}
	if !strings.EqualFold(filepath.Ext(p), ".cmd") {
		return p
	}
	real := filepath.Join(filepath.Dir(p), "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	if _, err := os.Stat(real); err == nil {
		return real
	}
	return p
}

// Finish fills derived values: extra rules, the agy path and the jobs folder.
func (c *Config) Finish() {
	if c.Ask.TimeoutSeconds <= 0 {
		c.Ask.TimeoutSeconds = DefaultClaudeAskSeconds
		c.Ask.TimeoutSet = false
	}
	// a person answers a question file: unless the user chose a wait, give
	// them the long default instead of the claude one
	if c.Ask.Via == "file" && !c.Ask.TimeoutSet && c.Ask.TimeoutSeconds == DefaultClaudeAskSeconds {
		c.Ask.TimeoutSeconds = DefaultFileAskSeconds
	}
	c.Rules.Safe = append(c.Rules.Safe, c.ExtraSafe...)
	c.Rules.Deny = append(c.Rules.Deny, c.ExtraDeny...)
	if c.AgyExe == "" {
		if local, err := os.UserCacheDir(); err == nil { // %LOCALAPPDATA%
			p := filepath.Join(local, "agy", "bin", "agy.exe")
			if _, err := os.Stat(p); err == nil {
				c.AgyExe = p
			}
		}
		if c.AgyExe == "" {
			c.AgyExe = "agy"
		}
	}
	c.Ask.ClaudeExe = resolveShim(c.Ask.ClaudeExe)
	if c.JobsDir == "" {
		if local, err := os.UserCacheDir(); err == nil {
			c.JobsDir = filepath.Join(local, "gemini-runner", "jobs")
		}
	}
}
