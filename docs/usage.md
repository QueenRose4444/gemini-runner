# Using gemini-runner

## Running a job

Write the task in a file (or pass it with `--task "..."`) and start the job in your project folder:

```sh
gemini-runner run --folder path/to/project --task-file task.md --name short-name
```

`--folder` defaults to the current folder. The runner waits until the job is over and prints one
line per event, each starting with the seconds since the job began.

`task.md` has no special format — it is just plain text or markdown, the same kind of instructions
you (or Claude) would give to a coding subagent: what to change, which files to look at, any
constraints, which tests to run, and what "done" looks like.

What happens:

1. It starts `agy acp` in the project folder, in `accept-edits` mode: Gemini can create and edit
   files inside the folder freely.
2. It sends the task with a short preamble: commands are checked, a refused command ends its turn,
   no commits or branch changes, read files with its own file tools, finish with a report.
3. Every shell command Gemini wants to run comes to the runner first (see [The rules](#the-rules)).
4. Messages you send with `gemini-runner say` are passed to Gemini straight away and steer the turn
   it is on.
5. When Gemini finishes, the runner writes `diff.patch` and `report.md`, then runs a read-only
   Claude review into `review.md`.

The runner **never commits**. You read the review, check the diff, and commit.

### Output lines worth watching

| Line | Meaning |
|---|---|
| `JOB <folder>` | always the first line: where this job's files go |
| `ALLOW` / `DENY` … `[policy: …]` | decided by the rules |
| `ASK q001 …` | a command went to the judge; the next `ALLOW`/`DENY`/`INSTEAD` line is its answer |
| `QUESTION <path>` | `--ask file` mode only: answer it before the time limit (below) |
| `END <state> · …` | Gemini is done. States: `finished`, `needs-help`, `timeout`, `stopped`, `cancelled`, `failed` |
| `REPORT <path>` | report.md written |
| `REVIEW <path> · verdict …` | review done: `ship` or `fix-first` |
| `TAMPERED …` | git config or hooks changed during the job; see [Git safety](#git-safety) |

Exit codes: `0` finished, `3` needs-help or timeout (or git files changed), `4` stopped, cancelled
or failed, `1` runner error, `2` bad arguments.

## During a job

From another terminal:

```sh
gemini-runner say "Use tick boxes, not switches."   # message for Gemini (the latest job by default)
gemini-runner say --job <id or folder> "..."        # a specific job
gemini-runner status                                # state, tokens, time, counts (status.json)
gemini-runner stop                                  # cancel the turn and end the job
```

Ctrl+C in the terminal running the job also stops it.

## The rules

Each command line Gemini asks to run gets one of three answers:

- **Deny** (always refused, whoever asks): git commands that change history, branches or config
  (commit, push, reset, checkout, stash, …); publishing and uploads (`npm publish`, `docker push`,
  `gh release`, `curl -d`, `scp`, …); Antigravity's own settings file and
  `--dangerously-skip-permissions`; ending processes by name; system changes (registry, firewall,
  execution policy, `sudo`/`runas`); global installs (`npm i -g`, `go install`, `cargo install`,
  `winget install`, …).
- **Allow** without asking, only when the whole line is *plain* and every part is on the safe list.
  Plain means: ASCII; letters, digits, spaces and `_-./\:=+*` (no comma: PowerShell makes arrays
  with it); separators `;`, `&&`, `||`, `|`;
  redirects only `2>&1` or `> $null`; no quotes, braces, parentheses, `$`, `@`, `#` or `~`. Every
  path-like argument must be inside the project folder (or an `--add-dir` folder) and not under
  `.git`. The safe list is build, test and format tools only: `go build/test/vet/fmt`, `gofmt`,
  `staticcheck`, `golangci-lint run`, `cargo build/test/check/clippy/fmt`,
  `npm/pnpm/yarn test` and `run build/test/lint/typecheck/check`, a restricted `pytest`, read-only
  git (`status`, `diff`, `log`, `show`, `ls-files`, `rev-parse`, `blame`, `describe`), and the
  pipeline filters `Select-String <word>` and `Select-Object -First/-Last N`. Paths are checked from
  the folder each part runs in (after any `cd`), and a path through a symlink or junction counts as
  outside. On Linux and macOS a `\` (the shell's escape character) makes a line not plain. A part
  is asked instead of allowed when it runs in, or names a path through, a folder the runner does not
  watch (`node_modules`, `target`, `.venv`, `venv`, `__pycache__`, `.next`), or uses an option that
  moves the tool to another folder or config (`go -C`/`-modfile`, `npm --prefix`/`--userconfig`/
  `--script-shell`, `cargo --manifest-path`/`-Z`, `golangci-lint -c`, …; the `rules.askIf` list).
  Even then it is asked, not allowed, once build or tool config changed (see `surfaceCheck` below).
  The deny list is checked on the line as written and with harmless redirects taken out, since a
  redirect needs no space before it (`go>$null test …` runs `go test …`).
- **Ask** everything else. By default the judge is a tool-less `claude -p` call (Sonnet, low effort;
  about 5 s and \$0.01). It answers allow, deny, or "instead" with an instruction such as "run only
  `go test ./internal/x/`". No answer within 90 s counts as deny.

There are deliberately **no shell readers** (`cat`, `ls`, `Get-Content`, `rg`, …) on the safe list:
their arguments can point outside the project in ways a text check cannot follow. Gemini reads,
searches and lists files with its own built-in tools, which need no command.

A refused command ends Gemini's turn (that is how `agy` works). The runner then sends a new prompt
saying why, plus the judge's "do this instead" if there was one. More than 8 refusals in one job end
it as `needs-help`. A "do this instead" is not a refusal; more than 20 of them also end the job.

Deletes are checked part by part: one delete outside the project denies the whole line, however
many harmless ones come before it. A delete that names no path (its input comes from a pipeline) is
denied too.

Try the rules without running anything (free, unless you add `--ask`):

```sh
gemini-runner check --folder path/to/project "go run ."
gemini-runner check --folder path/to/project --ask "go run ."   # also ask the judge
```

## Flags for `run`

| Flag | Default | Notes |
|---|---|---|
| `--folder DIR` | current folder | the project Gemini works in |
| `--task TEXT` / `--task-file FILE` | | one of them is required |
| `--name NAME` | from the task | used in the job folder name |
| `--model` | `gemini-4-neon` | any model your `agy` offers, e.g. `gemini-4-carbon`, `gemini-4-hydrogen` |
| `--effort` | `medium` | `low`, `medium`, `high`, `xhigh`, `max`. `low` is enough for small, clear fixes |
| `--safe REGEX` | | extra safe pattern for this job, matched against a whole command segment, e.g. `--safe "make (test\|build)"` (repeatable) |
| `--deny REGEX` | | extra deny pattern, matched anywhere in the line (repeatable) |
| `--add-dir DIR` | | another folder Gemini may use; counts as inside the project (repeatable) |
| `--ask` | `claude` | `file` (you answer, below) or `deny` (refuse everything off the safe list) |
| `--ask-model`, `--ask-timeout` | `sonnet`, `90` s | |
| `--review` | `claude` | `chat` (no review; prints a reminder to review `diff.patch` yourself) or `none` |
| `--review-model` | `opus` | |
| `--surface` | `config` | after Gemini changes build or tool config, ask the judge (with the diff) before safe commands; `tests` also counts test files; `off` |
| `--timeout` | `90` min | then the turn is cancelled and the state is `timeout` |
| `--mode` | `accept-edits` | best left alone: `default` makes every file edit a question too |
| `--jobs-dir DIR` | user cache folder | where job folders go |
| `--config FILE` | see below | |

Safe patterns added with `--safe` or `extraSafe` are still only checked after the line passes the
"plain" test above, and path arguments still have to be inside the project.

## Answering questions yourself

With `--ask file`, each question is written to `<job>/questions/q001.json` and announced with a
`QUESTION` line. Answer before the time limit:

```sh
gemini-runner answer --id q001 --decision allow --reason "regenerating the parser is part of the task"
gemini-runner answer --id q002 --decision deny --reason "no network access needed"
gemini-runner answer --id q003 --decision instead --reason "too broad" --instead "run go test ./parser/ only"
```

## Config file

Defaults can be customized in a JSON file. The runner ships a suggested starter config you can
create and edit freely — updates never overwrite it:

```sh
gemini-runner config path   # show where config.json lives
gemini-runner config init   # write the suggested starter config (won't overwrite an existing one)
gemini-runner config show   # print the active merged config
```

The runner reads the file from your user config folder if it exists, or from `--config FILE`:

| System | Path |
|---|---|
| Windows | `%APPDATA%\gemini-runner\config.json` |
| macOS | `~/Library/Application Support/gemini-runner/config.json` |
| Linux | `~/.config/gemini-runner/config.json` (or `$XDG_CONFIG_HOME`) |

Any key you leave out keeps its built-in default (including the built-in security rules, which stay
up to date automatically unless you override `rules`). See
[config.example.json](../config.example.json):

| Key | Default |
|---|---|
| `model`, `effort`, `mode` | `gemini-4-neon`, `medium`, `accept-edits` |
| `agyExe` | `agy` on PATH (on Windows, `%LOCALAPPDATA%\agy\bin\agy.exe` first) |
| `jobsDir` | `<user cache folder>/gemini-runner/jobs` |
| `jobTimeoutMinutes`, `maxDenies`, `maxRedirects` | `90`, `8`, `20` |
| `surfaceCheck` | `config` (also `tests`, `off`) |
| `ask.via`, `ask.model`, `ask.effort`, `ask.timeoutSeconds`, `ask.claudeExe` | `claude`, `sonnet`, `low`, `90`, `claude` |
| `review.via`, `review.model`, `review.effort`, `review.timeoutMinutes` | `claude`, `opus`, `medium`, `15` |
| `extraSafe`, `extraDeny` | `[]` — regexes added on top of the built-in lists (e.g. `["make (test\|build)"]`) |
| `rules.safe`, `rules.deny`, `rules.askIf` | the built-in lists; setting these **replaces** them, so prefer `extraSafe`/`extraDeny` |

## The job folder

Each job gets `<jobs dir>/<date-time-name>/`:

| File | What |
|---|---|
| `job.json` | the task and the settings used |
| `status.json` | live state, tokens, time, counts |
| `events.jsonl` | every decision, one JSON object per line |
| `acp.jsonl` | every raw protocol message to and from `agy` |
| `transcript.md` | everything Gemini said, by prompt |
| `final.md` | Gemini's last reply (its closing report) |
| `baseline.json` | the git state at the start |
| `diff.patch` | everything that changed since the start |
| `report.md` | summary: tokens, time, files changed (and gitignored files written), every command and its decision, costs |
| `review.md` | the Claude review, ending in `VERDICT: ship` or `VERDICT: fix-first` |
| `inbox/`, `questions/`, `answers/` | messages, and `--ask file` questions and answers |

## Git safety

The diff is taken against the folder **as it was at the start** of the job, so edits you had not
committed yet are left out of `diff.patch`. The snapshot uses `git stash create`, which only writes
an object: no ref, index or working-tree change. Untracked files that existed at the start and are
gone at the end are listed as deleted.

At the start the runner also hashes the repository's `config`, `config.worktree`, `hooks/*`,
`info/attributes` and `info/exclude` (files that can make git run programs or hide files from the
diff), and the same files of any repository nested inside the project (submodules, vendored repos).
It checks them on every request and after every tool call. If any of them changes, every further
request is denied, the job ends as `needs-help`, and the runner runs no git and no review afterwards;
`report.md` says which files changed.

A command is denied when any part of it would run inside a git repository made during the job (a
`.git` file or folder that was not there at the start, found in the part's folder or any folder
above it up to the project folder, also for `git -C <dir>`), because git there, or a build tool that
calls git, could start a program named in that repository's config. This applies to lines that
would go to the judge as well. `--add-dir` folders are watched the same way as the project folder.

The runner's own git calls run with fsmonitor, hooks, external diff and textconv turned off, take no
optional locks (so an editor's git integration is not disturbed), and diff with `--text` (so a
`.gitattributes` line cannot hide a file's contents). Gitignored files written during the job
(`node_modules`, build output) are not in the patch; `report.md` lists them by name.

## Using it from a Claude Code chat

gemini-runner was built so that a Claude Code session can hand work to Gemini and review the result.

Install the bundled Claude Code skill (the one-line installer does this automatically when Claude
Code is present):

```sh
gemini-runner setup-claude
```

That writes `~/.claude/skills/gemini-runner/SKILL.md` so Claude Code knows how to write a task
file, start `gemini-runner run` in the background, watch its output, steer it with
`gemini-runner say`, and read `report.md`, `review.md`, and `diff.patch` before committing.

You can also add a short line in your `CLAUDE.md` telling Claude when to use it proactively, for
example: *"For well-defined coding tasks, delegate to Gemini via the `gemini-runner` skill and
review before committing."*

## Limits

- Build and test commands are safe-listed, and they run the project's own code, which Gemini can
  edit. The surface check catches changed build and tool config, not ordinary source files (any Go
  file's `init`, any Rust file, any JS module can run code during a test). See "Safety notes" in the
  README for what that means and when to sandbox.
- The rules are pattern-based. An odd spelling of a dangerous command goes to the judge, not
  straight through, because only safe-list matches are allowed without asking.
- A refused command ends Gemini's turn; the runner's follow-up starts a new one, which costs more
  tokens.
- Gemini's final reply can start with a stale line ("I'm waiting for go test…") before its report.
- Measured on small Go fixes (Neon, low effort): a fix-and-test job took 40–85 s and 70–85k Gemini
  tokens (mostly cached); a judge question 4–7 s and \$0.005–0.02; a review about 10 s and
  \$0.05–0.08.
