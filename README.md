# gemini-runner

gemini-runner lets Gemini work on a coding job unattended, through Google's
[Antigravity CLI](https://antigravity.google/) (`agy`), while something checks what it does.
Ordinary build and test commands run straight away. Anything unusual goes to a judge first, and
anything dangerous is refused. When Gemini finishes you get the diff, a report of every decision,
and a review by [Claude Code](https://docs.claude.com/en/docs/claude-code). It never commits:
that stays with you.

It is meant for people who already use Claude Code and want to hand Gemini well-defined jobs. A
Claude Code chat can drive it (the bundled skill shows Claude how), or you can run it yourself
from a terminal.

## What happens in a job

You give it a project folder and a task. Gemini works on it, and every command and file write it
wants to make comes to the runner first:

- **Build, test and read-only commands** (`go test`, `cargo build`, `npm test`, `pytest`,
  `git diff`) inside the project run at once.
- **Commands it doesn't recognise** go to a judge, which allows them, refuses them or suggests
  something else. A quick Gemini judge answers first and can only approve; anything it won't
  approve goes to a Claude judge, which decides. A question costs about a cent.
- **Dangerous commands** are refused: commits, pushes, uploads, deleting outside the project,
  global installs, system settings. Gemini is told why and carries on without them.
- **File writes** inside the project are allowed. Writes outside it, and writes to agy's own
  config (where a planted hook would run code), are refused.

You can steer it while it works (`gemini-runner say "use tick boxes, not switches"`), give it more
tasks in the same session, or pick an ended job back up later. At the end it writes `diff.patch`,
`report.md` and `review.md`, which ends in `VERDICT: ship` or `VERDICT: fix-first`.

```text
$ gemini-runner run --folder ./my-project --task "Add a --verbose flag and show it works"
JOB C:\Users\you\AppData\Local\gemini-runner\jobs\20261213-143310-add-a-verbose-flag
    0.5s  agy acp started (pid 50768) in C:\code\my-project
    2.6s  session … · gemini-4-neon medium · mode default · ask via gemini-then-claude
    5.3s  ALLOW   write_file: C:\code\my-project\main.go  [policy: edit inside the project]
    8.3s  ASK q001 execute: go run . --verbose (not on the safe list: go run . --verbose)
   21.1s  ALLOW   run_command: go run . --verbose  [gemini gemini-4-hydrogen (13s): a normal local step the task asked for]
   22.7s  ALLOW   run_command: go vet ./...  [policy: safe list]
   29.3s  END finished · 1 prompts · 41668 tokens · 29s · allowed 3, denied 0, asked 1
   29.8s  REPORT …\report.md (1 files changed)
   29.8s  review started (claude opus, medium)
   41.0s  REVIEW …\review.md · verdict ship · $0.0612 · 11s
```

## Install

You need `agy` (signed in) and, for the Claude judge and review, the `claude` CLI (signed in).
The project should be a git repository.

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.ps1 | iex
```

macOS and Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/QueenRose4444/gemini-runner/master/install.sh | sh
```

The installer checks the download's checksum, writes a starter `config.json` if you don't have
one, and installs the Claude Code skill. With Go 1.27 or newer you can instead run
`go install github.com/QueenRose4444/gemini-runner@latest`, then `gemini-runner setup-claude`.
Archives are on the [releases page](https://github.com/QueenRose4444/gemini-runner/releases/latest).
Step by step, including installing `agy` and `claude`: [docs/install.md](docs/install.md).

Without Claude it still works: `--ask gemini` lets the Gemini judge decide alone, and
`--review none` skips the review.

## Commands

| Command | What it does |
|---|---|
| `run --folder DIR --task-file task.md` | start a job and print one line per event until it ends |
| `say "message"` | steer the running job |
| `run --keep-open …`, then `task`, `review`, `done` | several tasks in one Gemini session, with read-only review turns |
| `resume --job ID "next task"` | continue an ended job's session, with Gemini's context kept |
| `jobs`, `status`, `stop` | list jobs, summarise one, end one |
| `check --folder DIR "command"` | show what the rules would do with a command |
| `config init`, `config path`, `config schema` | write or find your config file; print its JSON Schema |
| `setup-claude`, `update` | install the Claude Code skill; update to the latest release |
| `doctor` | check that agy, claude, git, your config, the skill and the jobs folder are in order |
| `uninstall` | remove the skill, the installer's PATH entry and the program (`--purge`: config and jobs too; `--dry-run` first) |

A task file is plain text or markdown: the same kind of prompt you would give a coding subagent.
Every flag and setting, MCP servers, your own standing instructions, the job folder, and using it
from Claude Code: [docs/usage.md](docs/usage.md).

## What the safety net covers

It catches honest mistakes well: Gemini reaching for `git push`, deleting the wrong folder, or
installing something globally.

It is not a sandbox. The commands it lets through (`go test`, `npm test`, `pytest`) run the
project's own code, and Gemini can edit that code, so a Gemini that has been prompt-injected by
something it read could get around the rules. The runner narrows that gap: once build or test
config changes, those commands go to the judge with the diff; git files and agy's config are
watched and a change stops the job; agy's `auto` mode is refused. If you need protection from a
hostile agent, run `agy` somewhere it can't do harm (a VM, a container, or a separate low-privilege
user). Read `review.md` and `diff.patch` before you commit.

How it talks to `agy`, and why the rules are what they are: [docs/how-it-works.md](docs/how-it-works.md).

## Platforms

It is built and used day to day on Windows. Linux and macOS builds come from the same code and
pass the same tests in CI, but have seen less real use: reports are welcome. Tested with agy
1.5.22 and 1.5.30.

## License

[MIT](LICENSE)
