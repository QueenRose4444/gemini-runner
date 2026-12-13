# Installing gemini-runner

gemini-runner is one small program for people who use Claude Code and want Gemini (through
Antigravity) to do well-defined coding jobs under supervision. You can use it from Claude Code (the
bundled skill) or by hand. It needs two other command-line tools to do its job:

| Tool | What it is used for | Required? |
|---|---|---|
| **Antigravity CLI** (`agy`) | runs Gemini, the agent that does the work | yes; tested with 1.5.22 and 1.5.30 |
| **Claude Code** (`claude`) | the judge for unusual commands, and the end-of-job review | yes with the default settings (see [Without Claude](#without-claude)); a recent version, see below |
| **git** | the diff of what changed, and the git safety checks | strongly recommended; the project folder should be a git repository |
| **Go** 1.27 or newer | only to build from source or use `go install` | no |

## 1. Install the Antigravity CLI and sign in

**Windows (PowerShell):**

```powershell
irm https://antigravity.google/cli/install.ps1 | iex
```

**macOS / Linux:**

```sh
curl -fsSL https://antigravity.google/cli/install.sh | bash
```

Then run `agy` once in any folder and follow the browser prompt to sign in with your Google
account. Check it works:

```sh
agy --version
```

gemini-runner finds `agy` on your PATH. On Windows it also looks in `%LOCALAPPDATA%\agy\bin\agy.exe`,
where the installer puts it. If yours is somewhere else, set `agyExe` in your
[config file](usage.md#config-file).

## 2. Install Claude Code and sign in

Follow [Anthropic's install guide](https://docs.claude.com/en/docs/claude-code/setup). The short version:

**Windows (PowerShell):**

```powershell
irm https://claude.ai/install.ps1 | iex
```

**macOS / Linux:**

```sh
curl -fsSL https://claude.ai/install.sh | bash
```

(`npm install -g @anthropic-ai/claude-code` works too.) Run `claude` once to sign in, then check:

```sh
claude --version
```

Use a recent version: the runner relies on `claude -p` with `--json-schema`, `--effort` and
`--tools`. No minimum version has been worked out; if `claude -p` rejects one of those flags,
update Claude Code. Each question that reaches the Claude judge costs about \$0.01 (the default Gemini judge answers
most routine ones first, at no Claude cost) and each review about \$0.05–0.10 on a typical
small change (billed to your Claude account or plan).

## 3. Install gemini-runner

Pick one.

### Windows: one-line installer (recommended)

```powershell
irm https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.ps1 | iex
```

No admin needed. It:
1. Downloads the latest release, verifies its SHA-256 checksum, puts `gemini-runner.exe` in
   `%LOCALAPPDATA%\Programs\gemini-runner`, and adds that folder to your user PATH.
2. Writes a suggested `config.json` if you don't already have one (never overwrites your custom
   settings).
3. Installs the Claude Code skill (`~/.claude/skills/gemini-runner/SKILL.md`) if Claude Code is
   present (set `$env:GEMINI_RUNNER_NO_SKILL = '1'` before running to skip).

Open a new terminal afterwards so your PATH picks it up. The PATH entry is added in the registry
as your PATH is stored: other entries, `%VARIABLE%` entries included, and the value's type are left
as they were. Running the installer again while a job is running works (the running exe is moved
aside). To install a particular release, set `$env:GEMINI_RUNNER_VERSION = 'v0.6.0'` first.

If the installer stops with "Windows would not run …gemini-runner.exe", antivirus refused the new,
unsigned program: SmartScreen, or a Microsoft Defender attack surface reduction rule such as "Use
advanced protection against ransomware". Allow that file (or add an ASR-only exclusion for
`%LOCALAPPDATA%\Programs\gemini-runner` in an admin PowerShell:
`Add-MpPreference -AttackSurfaceReductionOnlyExclusions "$env:LOCALAPPDATA\Programs\gemini-runner"`),
then run `gemini-runner version`.

### macOS / Linux: one-line installer

```sh
curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | sh
```

Installs to `~/.local/bin`, verifies the SHA-256 checksum, writes a suggested `config.json` if
missing, and installs the Claude Code skill if Claude Code is present. It does not change your
PATH: if `~/.local/bin` is not on it, the installer prints the line to add to your shell profile.

To install somewhere else, or to skip the skill, put the variable on the `sh` side of the pipe (a
variable before `curl` is set for curl, not for `sh`):

```sh
curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | INSTALL_DIR="$HOME/bin" sh
curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | GEMINI_RUNNER_NO_SKILL=1 sh
curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | GEMINI_RUNNER_VERSION=v0.6.0 sh
```

Re-running it while a job is running works: the new file is copied beside the old one and renamed
over it.

### Download by hand

From the [latest release](https://github.com/QueenRose4444/gemini-runner/releases/latest), download
the archive for your system:

| System | File |
|---|---|
| Windows, most PCs | `gemini-runner-windows-amd64.zip` |
| Windows on ARM | `gemini-runner-windows-arm64.zip` |
| macOS, Apple silicon | `gemini-runner-darwin-arm64.tar.gz` |
| macOS, Intel | `gemini-runner-darwin-amd64.tar.gz` |
| Linux, x86-64 | `gemini-runner-linux-amd64.tar.gz` |
| Linux, ARM64 | `gemini-runner-linux-arm64.tar.gz` |

Unpack it and put `gemini-runner` (`gemini-runner.exe` on Windows) in a folder on your PATH.
`SHA256SUMS.txt` in the release lists each file's checksum. Then run:

```sh
gemini-runner config init    # optional: write a suggested config.json to customize
gemini-runner setup-claude   # optional: install the Claude Code skill
```

On macOS, a downloaded binary may be blocked the first time ("cannot be opened because the developer
cannot be verified"). Clear the quarantine flag with `xattr -d com.apple.quarantine gemini-runner`,
or use `go install` below, which builds it on your machine.

To check a download, run `gh attestation verify <file> --repo QueenRose4444/gemini-runner`.
The checksum file proves the download isn't corrupt. The attestation proves it was built by this
repo's release workflow.

### With Go

If you have [Go](https://go.dev/dl/) 1.27 or newer:

```sh
go install github.com/QueenRose4444/gemini-runner@latest
gemini-runner config init    # optional: write a suggested config.json to customize
gemini-runner setup-claude   # optional: install the Claude Code skill
```

The program lands in `$(go env GOPATH)/bin` (on Windows usually `%USERPROFILE%\go\bin`); make sure
that folder is on your PATH.

### From source

```sh
git clone https://github.com/QueenRose4444/gemini-runner.git
cd gemini-runner
go test ./...
go build -o bin/ .
```

## 4. Teach Claude Code how to use it

If you used the one-line installer after installing Claude Code, the skill is already installed.
Otherwise (or to install it for a single repository instead of user-wide):

```sh
gemini-runner setup-claude                     # installs ~/.claude/skills/gemini-runner/SKILL.md
gemini-runner setup-claude --project ./my-app  # or for one repo only
gemini-runner setup-claude --remove            # uninstall the skill
```

`--project` needs a folder that exists (a typo is refused with exit 2, rather than creating a stray
`.claude` folder). If the installed `SKILL.md` is one an earlier release shipped, `setup-claude`
(and `update`) replaces it with the new one. If you have edited it, the edit is kept: the new text
is written beside it as `SKILL.md.new`, the command says so, and `setup-claude --force` replaces
your file (and removes the `.new` copy). Project-level copies are only written by
`setup-claude --project`; `update` does not refresh them, so re-run that command in each project.

Claude Code discovers the skill automatically (and you can also call it directly with
`/gemini-runner`). If you want Claude to reach for `gemini-runner` proactively without being asked
each time, add one line to your `~/.claude/CLAUDE.md`:

```markdown
For well-defined coding tasks, delegate to Gemini via the `gemini-runner` skill and review before committing.
```

## 5. Customize your config (optional)

gemini-runner ships with sensible defaults and a suggested `config.json` you can edit freely —
updates and re-installs never overwrite your config:

```sh
gemini-runner config path   # prints where config.json lives on your OS
gemini-runner config init   # creates a suggested config.json (if you don't have one yet)
gemini-runner config show   # prints the active merged config
```

Edit that file to pick your preferred Gemini/Claude models, effort levels, timeouts, or add
project-specific `extraSafe` / `extraDeny` rules. See [usage.md](usage.md#config-file) for every key.

## 6. Check it works

```sh
gemini-runner version
gemini-runner doctor                               # agy, claude, git, config, skill and jobs folder: ok or FAIL with a fix line
gemini-runner check --folder . "go test ./..."     # should print: allow: ...
gemini-runner check --folder . "git push"          # should print: deny: ...
```

`check` only shows what the rules would do; it runs nothing and costs nothing. Its exit code is `0`
for allow, `10` for ask, `11` for deny, and `2` for an empty command or a folder that does not
exist.

Then try a real job in a git project with a small, clear task:

```sh
cd path/to/your/project
gemini-runner run --task "Add a unit test for the parseDate function and make sure all tests pass" --effort low
```

You should see `JOB …`, a few `ALLOW` lines, then `END finished`, `REPORT …` and `REVIEW … verdict …`.
Open the `report.md` and `review.md` it names. See [usage.md](usage.md) for everything else.

## Without Claude

If you don't want to use Claude Code, the runner still works:

```sh
gemini-runner run --ask deny --review none --task "..."
```

- `--ask gemini` lets the Gemini judge decide alone (an `agy -p` call; unsure counts as deny).
- `--ask deny` refuses every command that is not on the safe list (Gemini is told, and carries on
  without it).
- `--ask file` writes each question to a file and waits for you to answer with
  `gemini-runner answer` (see [usage.md](usage.md#answering-questions-yourself)). The wait is 30
  minutes unless you set `--ask-timeout` (or `ask.timeoutSeconds`); a question not answered by then
  counts as deny.
- `--review none` skips the review; `diff.patch` and `report.md` are still written.

Put these in your [config file](usage.md#config-file) to make them the default.

## Updating and uninstalling

### Update

```sh
gemini-runner update --check   # check if a newer release is available (exit 10 if there is one, 0 if up to date)
gemini-runner update           # download, verify SHA-256, replace binary, and refresh Claude skill
gemini-runner update --version v0.1.0   # install a specific release tag
```

`gemini-runner update` verifies the release's `SHA256SUMS.txt`, replaces the binary in place,
refreshes `~/.claude/skills/gemini-runner/SKILL.md` if you have it installed (pass `--no-skill` to
skip), and leaves your `config.json` untouched.

(You can also re-run `install.ps1` / `install.sh`, or `go install github.com/QueenRose4444/gemini-runner@latest`.)

### Uninstall

```sh
gemini-runner uninstall --dry-run   # print what it would do and change nothing
gemini-runner uninstall             # do it
gemini-runner uninstall --purge     # also remove your config file and the jobs folder
gemini-runner uninstall --project ./my-app   # also remove that project's copy of the skill
```

It prints each thing it does, and by default removes:

- the Claude Code skill in `~/.claude/skills/gemini-runner` (and the `.new` copy `setup-claude`
  may have left); with `--project DIR`, the one in `DIR/.claude/skills/gemini-runner` too (the
  folder must exist);
- on Windows, the entry `%LOCALAPPDATA%\Programs\gemini-runner` that `install.ps1` adds to your
  user PATH. It changes only that entry; every other entry stays as it was, and the PATH value keeps
  its registry type. Open a new terminal to see the change;
- the program itself. On macOS and Linux the file is deleted. Windows does not delete a program that
  is running, so `gemini-runner.exe` is renamed to `gemini-runner.exe.old` in the same folder; delete
  that file (and the folder, if empty) yourself afterwards.

With `--purge` it also removes your config file and the jobs folder (every job in it). Without
`--purge` it keeps both. A jobs folder you moved with `jobsDir` is never deleted: uninstall says so
and leaves it. If you added a line about gemini-runner to a `CLAUDE.md`, remove that by hand.

A program installed with `go install` is uninstalled the same way (it is deleted from your Go bin
folder); `uninstall` never touches PATH entries other than the installer's.

## Troubleshooting

| Problem | Fix |
|---|---|
| Not sure what is wrong | run `gemini-runner doctor`: it checks agy, claude, git, your config file, the skill and the jobs folder, and prints a fix for each failure |
| `config: unknown key "…"` on stderr | a key in your config file is spelled wrongly or does not exist; the job still runs without it. Compare with `gemini-runner config schema` |
| `gemini-runner` is not recognised | open a new terminal; check the install folder is on your PATH |
| `END failed (start agy: … not found …)` | install the Antigravity CLI, or set `agyExe` in your config file to the full path of `agy` |
| `REVIEW failed: …` or judge errors in `report.md` | check `claude --version` works and that `claude` is signed in; update Claude Code; or set `ask.claudeExe` in your config file |
| `END failed` right after `agy acp started` | run `agy` on its own in that folder to check it is signed in and working |
| `REPORT … (0 files changed)` but Gemini edited files | the diff needs a git repository: run `git init` (and ideally commit) before the job |
