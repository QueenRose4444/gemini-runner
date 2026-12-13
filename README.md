# gemini-runner

Hand a coding job to **Gemini** (through the [Antigravity CLI](https://antigravity.google/), `agy`)
and let it work unattended, with a safety net. It is for people who use Claude Code and want
Gemini to do well-defined coding jobs under supervision. You can drive it two ways: from Claude
Code (the bundled skill teaches Claude how), or by hand from a terminal.

- **Plain build and test commands run straight away**: `go test`, `cargo build`, `npm test`,
  `pytest`, read-only `git`, and so on.
- **Anything else goes to a judge**, which says allow, deny, or "do this instead". By default a
  quick Gemini judge answers first and may allow; anything it would refuse goes to a tool-less
  [Claude Code](https://docs.claude.com/en/docs/claude-code) call (about 5 s and \$0.01 per
  question), which decides.
- **Dangerous commands are refused** (commits, pushes, uploads, deleting outside the project,
  global installs, system settings…). Gemini is told why and what to do instead.
- **You can talk to it mid-job**: `gemini-runner say "use tick boxes, not switches"`.
- **One session, several tasks**: with `--keep-open`, give the next task with `gemini-runner task`,
  ask for a read-only Gemini review turn or the Claude review with `gemini-runner review`, and end
  with `gemini-runner done`.
- **At the end** it writes `diff.patch` and `report.md` (tokens, time, every decision) and runs a
  read-only Claude review into `review.md`, ending in `VERDICT: ship` or `VERDICT: fix-first`.
- **It never commits.** You (or the Claude chat that started it) read the review and commit.

```text
$ gemini-runner run --folder ./my-project --task "Fix the failing test in parser_test.go"
JOB C:\Users\you\AppData\Local\gemini-runner\jobs\20261203-091500-fix-the-failing-test-in-parser-test-go
    0.1s  agy acp started (pid 12345) in C:\code\my-project
    2.4s  session … · gemini-4-neon medium · mode default · ask via gemini-then-claude
    2.4s  prompt 1 (task) sent
   14.0s  ALLOW   run_command: go test ./...  [policy: safe list]
   21.3s  ASK q001 execute: go run ./cmd/gen (not on the safe list: go run ./cmd/gen)
   26.1s  ALLOW   run_command: go run ./cmd/gen  [claude: …]
   52.0s  END finished · 1 prompts · 74210 tokens (5120 in, 1830 out, 67260 cached) · 52s · allowed 3, denied 0, asked 1
   52.6s  REPORT …\report.md (2 files changed)
   52.6s  review started (claude opus, medium)
   63.9s  REVIEW …\review.md · verdict ship · $0.0612 · 11s
```

## Install

Requirements:

| Need | Notes |
|---|---|
| **Antigravity CLI** (`agy`), signed in | tested with 1.5.22 |
| **Claude Code CLI** (`claude`), signed in | for the judge and the review; a recent version, since the runner uses `claude -p` with `--json-schema`, `--effort` and `--tools` (no minimum version has been worked out). Not needed with `--ask gemini` or `--ask deny`, and `--review none`. |
| **git** | for `diff.patch` and the git safety checks; the project should be a git repository |
| Go 1.27 or newer | only to build from source or use `go install` |

Then install gemini-runner:

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.ps1 | iex
```

**macOS / Linux:**

```sh
curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | sh
```

The installer verifies the checksum, writes a suggested `config.json` (if you don't already have
one), and installs the **Claude Code skill** (`~/.claude/skills/gemini-runner/SKILL.md`) so Claude
Code knows how to run and steer Gemini jobs. On Windows it adds the program to your user PATH. On
macOS and Linux it installs to `~/.local/bin` and tells you if that folder is not on your PATH.

**Any OS with Go 1.27+**, or download an archive from
[Releases](https://github.com/QueenRose4444/gemini-runner/releases/latest):

```sh
go install github.com/QueenRose4444/gemini-runner@latest
gemini-runner setup-claude   # install the Claude Code skill
gemini-runner config init    # write a suggested config.json to customize
```

Full step-by-step instructions (including installing `agy` and `claude`, updating, and
troubleshooting): **[docs/install.md](docs/install.md)**.

## Use

```sh
gemini-runner run --folder <project> --task-file task.md   # start a job, wait for it to end
gemini-runner jobs                                          # running jobs and the last 24 hours
gemini-runner say "message for Gemini"                      # steer the running job
gemini-runner status                                        # summary: state, tokens, time, counts
gemini-runner stop                                          # end the job
gemini-runner check --folder <project> "go run ."           # what would the policy do?
gemini-runner config path                                   # locate your config.json to customize
gemini-runner setup-claude                                  # install or refresh the Claude Code skill
gemini-runner update                                        # update to the latest release
```

`task.md` is just plain-text or markdown instructions — the same kind of prompt you (or Claude)
would normally give to a coding subagent.

`say` and `stop` only act on a job that is running. With more than one running, name the job with
`--job` (without it they list the running jobs and exit 2).

Everything else (flags, customizing your config, the job folder, using it from Claude Code):
**[docs/usage.md](docs/usage.md)**. How it talks to `agy` and why the rules look the way they do:
**[docs/how-it-works.md](docs/how-it-works.md)**.

## Platform support

Windows is where it is built and tested on real jobs. Linux and macOS binaries are built from the
same code and the unit tests pass, but it has not been run on real jobs there yet: reports welcome.

## Safety notes

**What it protects against.** gemini-runner catches *honest mistakes*: Gemini running `git push`,
deleting outside the project, or reaching for a command it shouldn't. It does that well.

**What it does not protect against.** A Gemini that is misbehaving or has been prompt-injected (by
a README, an issue or a web page it read) can get around the rules, because the commands it is
allowed to run (`go test`, `npm test`, `cargo build`, `pytest`) run the project's own code, and
Gemini can edit that code. No check on command text can close that. If you need protection from a
hostile agent, run `agy` where it can't do damage: Windows Sandbox, a separate low-privilege user
that can't read your profile or git credentials, or a container or VM with only the project mounted.

What narrows the gap:

- Once Gemini changes a build, test or tool-config file (`package.json`, `.cargo/config.toml`,
  `conftest.py`, `go.mod`, `Makefile`, …), safe-listed commands go to the judge **with the diff of
  those files** instead of running at once (`surfaceCheck`: `config` by default, `tests` to include
  test files, `off`).
- Git won't run from a git repository made during the job, and the git files of the project's
  repository (and of repositories nested in it) are watched; a change stops the job.
- **Gemini cannot write agy's own config.** agy reads hooks, rules, skills and plugins from
  `.agents`, `.agent`, `_agents` and `_agent` folders, and context from `GEMINI.md` and
  `AGENTS.md`. A `hooks.json` written there runs its command on agy's next tool call, with no
  permission request (measured on agy 1.5.22). So the runner denies writes to those paths, treats
  them as outside the project for commands, and checks them (in the project and in the folders
  above it up to the repository top) for changes: a change halts the job. Hooks that already exist
  in the project print a `WARNING` at job start, because their commands run without asking the
  runner. See [docs/usage.md](docs/usage.md#agys-own-config).
- **The default mode is `default`**, where every file write reaches the runner as a permission
  request. `--mode accept-edits` skips that check for files in the project folder (the runner
  prints a warning). `--mode auto` is refused: in auto mode agy ran a delete, a git command and a
  write outside the project with no permission request (measured), so the runner could not guard it.
- Everything Gemini wrote is marked as untrusted text in the judge's prompt.
- The review is told to treat changed test, build and script files with suspicion, but read
  `review.md` and `diff.patch` before you commit: the review happens after those files have run.
- Gemini can edit any other file inside the project folder (that is the point). Use git, so the diff and
  your own undo are one command away.

## License

[MIT](LICENSE)
