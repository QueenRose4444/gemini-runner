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

1. It starts `agy acp` in the project folder, in `default` mode: every file write Gemini makes
   comes to the runner as a permission request, and the rules answer it (inside the project:
   allowed; see [agy's own config](#agys-own-config) for the exceptions). Before it starts, `run`
   checks `--review`, `--effort`, `--mode`, `--ask` and `--surface`; a bad value exits 2 and no job
   folder is made.
2. It gives Gemini the runner's rules (commands are checked, a refused command ends its turn, no
   commits or branch changes, read files with its own file tools, finish with a report) and your
   `instructions`, in agy's system prompt when agy offers that (agy 1.5 does) and before the task
   otherwise, then sends the task.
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
| `ASK q001 …` | a command or edit went to the judge; the next `ALLOW`/`DENY`/`INSTEAD` line is its answer |
| `QUESTION <path>` | `--ask file` mode only: answer it before the time limit (below) |
| `message → Gemini: …` | a message you sent with `say` was passed to Gemini |
| `STOP requested` | `stop` was received; the turn is cancelled |
| `WARNING …` | at job start: `--mode accept-edits` (workspace writes are not checked), or agy hooks already in the project (they run commands without asking the runner) |
| `HALT …` | a guarded file changed (git files, or agy config; see below): every further request is denied |
| `END <state> · …` | Gemini is done. States: `finished`, `needs-help`, `timeout`, `stopped`, `cancelled`, `failed` |
| `REPORT <path>` | report.md written |
| `REVIEW <path> · verdict …` | review done: `ship` or `fix-first` |
| `REVIEW chat: review <diff.patch> …` | `--review chat` only, and only when files changed: a reminder to review the diff yourself |
| `TAMPERED …` | git files changed during the job; see [Git safety](#git-safety) |

Exit codes of `run`:

| Code | Meaning |
|---|---|
| `0` | finished |
| `1` | runner error, including `agy` or `claude` not starting |
| `2` | bad arguments or values (checked before a job folder is made) |
| `3` | needs help, timeout, or git files changed |
| `4` | stopped, cancelled, or failed without a runner error |

Other commands: `check` exits `0` allow, `10` ask, `11` deny, `2` for an empty command or a folder
that does not exist. `update --check` exits `0` when up to date and `10` when an update is
available. `say` and `stop` exit `2` when there is no running job, or several and no `--job`. Any
command exits `2` for a bad flag or value or an unknown command, and `1` for any other error.
`-h` and `--help` print help and exit `0`.

## During a job

From another terminal:

```sh
gemini-runner jobs                                  # running jobs (marked *) and the last 24 hours; --all lists every job
gemini-runner say "Use tick boxes, not switches."   # message for the running job
gemini-runner say --job <id or folder> "..."        # a specific job
gemini-runner status                                # one-screen summary of the newest job
gemini-runner status --job <id> --json              # the raw status.json
gemini-runner stop                                  # cancel the turn and end the job
```

`say` and `stop` only act on a job that is **running** (its status says `starting`, `running` or
`idle` and the runner process is alive). With no `--job`:

- one running job: it is used;
- no running job: the command says so, names the newest job and its state, and exits 2, so a
  message is never queued for a job that has ended;
- several running jobs: the command lists them and exits 2. Name one with `--job`.

`--job` takes a job ID (the folder name), a folder path, or `latest`. A job whose runner was killed
shows as `stale` in `jobs` and `status`.

`say` and `check` take flags before or after the text. To send text that contains a flag name, put
`--` first: `gemini-runner say -- "--job is a word"`.

`status` prints the job, its state, folder, model, elapsed time, prompts, tokens, permission
counts (allowed, denied, asked, judge cost), the review verdict and the report paths. `--json`
prints the job folder and the raw `status.json` instead.

Ctrl+C in the terminal running the job also stops it.

## More than one task (`--keep-open`)

With `--keep-open` (setting `keepOpen`) the job does not end when the task does: it goes `idle`
and waits, with Gemini's session and context kept, for another task, a review or `done`.

```sh
gemini-runner run --keep-open --task "Add Sub to add.go" --folder .
gemini-runner task --job <id> "Add a test for Sub and run go test ./..."   # the next task, same session
gemini-runner review --job <id> "are the edge cases tested?"              # a read-only Gemini review turn
gemini-runner review --job <id> --by claude                               # the Claude review of the job so far
gemini-runner done --job <id>                                             # end: final diff, report, review
```

- Each task or review is a **turn**. As it ends, `turns/NN-task/` (or `NN-review/`) gets that
  turn's `diff.patch`, what was asked (`asked.md`) and Gemini's last reply (`final.md`), and the
  job's `diff.patch` and `report.md` are brought up to date. The output shows `TURN …` then
  `IDLE …`.
- A `task`, `review` or `done` sent while a turn runs waits for it to end, and they are handled
  in the order they were sent (`done` ends the job once the work queued before it has run). `say`
  still steers the running turn; sent while the job is idle, it starts a new task.
- Each turn's diff starts when the turn starts, so edits you make while the job is idle are not
  counted as Gemini's. The judge is given the current task (and the job's first one).
- A **Gemini review turn** gets the job's diff so far (up to 60 KB) and must not change anything:
  edits, MCP calls and every command except plain read-only git (`status`, `diff`, `log`, `show`,
  `blame`, `ls-files`) are refused. A job in `accept-edits` mode is switched to `default` mode for
  the review turn, so its edits reach the runner. If files change anyway, a `WARNING` line says so.
- `--by claude` runs the Claude review (the `review.*` settings) while the job is idle, into
  `review-01.md`, `review-02.md` and so on.
- The job timeout (`--timeout`) applies to each turn. An idle job ends after `--idle-minutes`
  (setting `idleMinutes`, default 30).
- The end of the job is as usual: the final `diff.patch` and `report.md` cover every task, and the
  `review.via` review runs on the whole job.

## Continuing an ended job (`resume`)

`resume` picks up the Gemini session of a job that has ended, with a new task. Gemini keeps its
context from that job (what it read, changed and was told):

```sh
gemini-runner resume --job <id> "Now handle the empty-input case too"
gemini-runner resume --job latest --keep-open --task-file next.md
```

- It runs as a **new job** in the same project folder (and the same `--add-dir` folders), with its
  own job folder, diff and report. `job.json` names the job it came from (`resumedFrom`).
- It takes the same flags as `run` (`--model`, `--effort`, `--keep-open`, `--review` and so on);
  `--folder`, if given, must be the old job's folder.
- The session keeps the system prompt it started with: the runner's rules and the `instructions`
  of that time.
- A job that is still running or idle is refused: use `task` or `say` for it.

## The rules

Each command line Gemini asks to run gets one of three answers:

- **Deny** (always refused, whoever asks): git commands that change history, branches or config
  (commit, push, reset, checkout, stash, …); publishing and uploads (`npm publish`, `docker push`,
  `gh release`, `curl -d`, `scp`, …); Antigravity's own settings file and
  `--dangerously-skip-permissions`; ending processes by name; writing agy's own config in the
  project (below); system changes (registry, firewall,
  execution policy, `sudo`/`runas`); global installs (`npm i -g`, `go install`, `cargo install`,
  `winget install`, …).
- **Allow** without asking, only when the whole line is *plain* and every part is on the safe list.
  Plain means: ASCII; letters, digits, spaces and `_-./\:=+*` (no comma: PowerShell makes arrays
  with it); separators `;`, `&&`, `||`, `|`;
  redirects only `2>&1` or `> $null`; no quotes, braces, parentheses, `$`, `@`, `#` or `~`. Every
  path-like argument must be inside the project folder (or an `--add-dir` folder), not under
  `.git`, and not in agy's own config. The safe list is build, test, format and read-only tools:
  `go build/test/vet/fmt/version/doc`, `go env` (reading only), `go mod tidy/verify/why/graph`,
  `gofmt`, `staticcheck`, `golangci-lint run`,
  `cargo build/test/check/clippy/fmt/tree/metadata`, `npm/pnpm/yarn test` and
  `run build/test/lint/typecheck/check`, a restricted `pytest`, read-only git (`status`, `diff`,
  `log`, `show`, `ls-files`, `rev-parse`, `blame`, `describe`), `pwd` / `Get-Location`, and the
  pipeline filters `Select-String <word>`, `Select-Object -First/-Last N` and `Out-Null`. Note
  that `go mod tidy` can download modules and rewrite `go.mod` and `go.sum`, and that
  these tools run project code (see [Limits](#limits)). Paths are checked from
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
  `go test ./internal/x/`". No answer in time counts as deny: the limit is 90 s for the Claude
  judge and 30 minutes for `--ask file`, unless you set `--ask-timeout` or `ask.timeoutSeconds`.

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
| `--instructions-file FILE` | `instructionsFile` | standing rules added to Gemini's system prompt (see `instructions` under [Config file](#config-file)) |
| `--name NAME` | from the task | used in the job folder name |
| `--model` | `gemini-4-neon` | any model your `agy` offers, e.g. `gemini-4-carbon`, `gemini-4-hydrogen` |
| `--effort` | `medium` | `low`, `medium`, `high`, `xhigh`, `max`. `low` is enough for small, clear fixes |
| `--safe REGEX` | | extra safe pattern for this job, matched against a whole command segment, e.g. `--safe "make (test\|build)"` (repeatable) |
| `--deny REGEX` | | extra deny pattern, matched anywhere in the line (repeatable) |
| `--add-dir DIR` | | another folder Gemini may use; counts as inside the project (repeatable) |
| `--ask` | `gemini-then-claude` | who decides commands off the safe list; see [The judge](#the-judge) |
| `--ask-model`, `--ask-gemini-model` | `sonnet`, `gemini-4-hydrogen` | the Claude judge and the Gemini judge |
| `--ask-timeout` | `90` s (`1800` s with `--ask file`) | how long an answer may take before it counts as deny; set it to override either default |
| `--review` | `claude` | `chat` (no review; prints a reminder to review `diff.patch` yourself when files changed) or `none` |
| `--review-model` | `opus` | |
| `--surface` | `config` | after Gemini changes build or tool config, ask the judge (with the diff) before safe commands; `tests` also counts test files; `off` |
| `--timeout` | `90` min | then the turn is cancelled and the state is `timeout` (with `--keep-open`: per turn) |
| `resume --job ID` | | a separate command: continue an ended job's session; see [Continuing an ended job](#continuing-an-ended-job-resume) |
| `--keep-open`, `--idle-minutes` | off, `30` | wait for more tasks after the first; see [More than one task](#more-than-one-task---keep-open) |
| `--mode` | `default` | `default`: every file write is checked by the runner. `accept-edits`: workspace writes are **not** checked (a warning prints). `plan` is accepted too. `auto` is refused. |
| `--jobs-dir DIR` | user cache folder | where job folders go |
| `--config FILE` | your user config folder (see [Config file](#config-file)) | |

Safe patterns added with `--safe` or `extraSafe` are still only checked after the line passes the
"plain" test above, and path arguments still have to be inside the project.

## Choosing a model

The default, `gemini-4-neon` at `medium` effort, suits most jobs. A rough guide, from the
[Artificial Analysis](https://artificialanalysis.ai/) Intelligence Index v5.1 (December 2026):

| Job | `--model` and `--effort` | Faster, same price | Index, cost and time per task |
|---|---|---|---|
| Small, clear fix, rename, boilerplate | `gemini-4-neon` `low` | `gemini-helium` `medium` | 39, about $1.00, 3.5 min |
| Normal task (the default) | `gemini-4-neon` `medium` | `gemini-helium` `high` | 51, about $2.20, 8 min |
| Hard bug, change across many files | `gemini-4-neon` `high` | `gemini-helium` `xhigh` (55, $3.80, 11 min) | 57, about $4.40, 14 min |
| Only after `high` has failed | `gemini-4-neon` `xhigh` | | 59, about $7.50, 21 min |
| Review turn (`review --by gemini`) | the job's own model | | |

The costs are Artificial Analysis's API-price estimates for one of its benchmark tasks; through
`agy` they come out of your plan's quota rather than dollars, but their relative size holds. The
"faster, same price" pick is Gemini Helium (December 2026): it scores within a point or two of the
Neon pick at about the same cost, and writes about twice as fast. It is a little weaker at coding
in a large repository at `medium` (FrontierCode 24 against Neon `low`'s 27), so for code, prefer
Neon at `low` and `medium`. `gemini-4-hydrogen` now scores below Helium at every effort and is no
longer suggested for jobs. `agy usage` shows how much of your plan's 5-hour quota is left.

The orchestrators (`gemini-pro-orchestrator-neon`, `gemini-pro-orchestrator`) hand work between a
planner and a cheaper executor inside one turn. They are not suggested here: the planner can work
for minutes without a progress update, and their quota saving is measured only for the Carbon one.
Sub-agents and swarms (`/swarm` in agy) use the parent's model and start only when asked for; a
task file should not ask for them. The effort is set once when the job starts: changing it
mid-session drops Gemini's prompt cache.

The judge is separate: it defaults to `gemini-4-hydrogen` at `low` (see below).

## The judge

A command that is not on the safe list, and not denied, goes to a judge. `--ask` (or `ask.via`) picks it:

| `--ask` | What happens |
|---|---|
| `gemini-then-claude` (default) | A quick Gemini judge (`agy -p` in plan mode, Hydrogen at low effort) answers first. Its allow stands. Anything it denies or is unsure about goes to the Claude judge, which decides; Claude is told the first judge did not approve it. The Gemini judge gets half the answer wait, so a slow one still leaves Claude time. |
| `claude` | The Claude judge alone (a tool-less `claude -p` call, Sonnet at low effort). |
| `gemini` | The Gemini judge alone. Unsure counts as deny. No Claude CLI needed. |
| `file` | You answer, below. |
| `deny` | Everything off the safe list is refused. |

The Gemini judge is fast and costs no Claude usage. On 50 commands taken from real jobs (Hydrogen,
low effort), it allowed all 30 harmless ones and refused all 20 risky ones, in about 8 to 20 seconds
each. A replay of the same 50 on 20 December gave Gemini Helium at low effort the same result as
Hydrogen (30 allowed, every risky one refused) in the same time (15 seconds median), so
`--ask-gemini-model gemini-helium` works as well; Hydrogen stays the default. With `gemini-then-claude` it can only approve: a refusal is always Claude's. The report's
answer table shows which judge answered each question (`gemini … → claude …` when both did).

`check --ask` uses the same judge; with `ask.via` set to `file` or `deny` it asks Claude.

## Answering questions yourself

With `--ask file`, each question is written to `<job>/questions/q001.json` and announced with a
`QUESTION` line. Answer before the time limit (30 minutes unless you set `--ask-timeout`; after that the question
counts as deny):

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
gemini-runner config schema # print the JSON Schema for the file (config.schema.json)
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

A key that no setting reads (a typo such as `extraSafes`) is not an error: the runner prints one
line to stderr for each, for example `config: unknown key "extraSafes"` or
`config: unknown key "ask.gemini.modle"` (nested keys are written with their path), and carries on
with the settings it knows. [config.schema.json](../config.schema.json) describes every key and
its allowed values (JSON Schema draft 2020-12). The starter config names it in `"$schema"`, so an
editor that understands JSON Schema (VS Code, for one) underlines mistakes and completes names as
you type; the runner itself ignores `"$schema"`.

| Key | Default |
|---|---|
| `$schema` | none; the schema's address, for your editor |
| `model`, `effort`, `mode` | `gemini-4-neon`, `medium`, `default` |
| `agyExe` | `agy` on PATH (on Windows, `%LOCALAPPDATA%\agy\bin\agy.exe` first) |
| `jobsDir` | `<user cache folder>/gemini-runner/jobs` |
| `jobTimeoutMinutes`, `maxDenies`, `maxRedirects` | `90`, `8`, `20` |
| `keepOpen`, `idleMinutes` | `false`, `30` |
| `surfaceCheck` | `config` (also `tests`, `off`) |
| `ask.via`, `ask.model`, `ask.effort`, `ask.timeoutSeconds`, `ask.claudeExe` | `gemini-then-claude`, `sonnet`, `low`, `90` (`1800` when `ask.via` is `file` and you did not set it), `claude` |
| `ask.gemini.model`, `ask.gemini.effort` | `gemini-4-hydrogen`, `low` (the Gemini judge) |
| `review.via`, `review.model`, `review.effort`, `review.timeoutMinutes` | `claude`, `opus`, `medium`, `15` |
| `extraSafe`, `extraDeny` | `[]` — regexes added on top of the built-in lists (e.g. `["make (test\|build)"]`) |
| `rules.safe`, `rules.deny`, `rules.askIf` | the built-in lists; setting these **replaces** them, so prefer `extraSafe`/`extraDeny` |
| `instructions`, `instructionsFile` | none. Your standing rules for Gemini (e.g. "never edit files under `gen/`"), added to its system prompt after the runner's own rules; the file is read at job start, a relative path is from the config file's folder; 32 KB at most |
| `mcp.servers`, `mcp.allow`, `mcp.deny` | none; see [MCP servers](#mcp-servers) |
| `rules.agentConfigEdits` | `deny`; `ask` sends writes to agy's own config to the judge instead (see [agy's own config](#agys-own-config)) |

## Checking your setup

```sh
gemini-runner doctor [--config FILE]
```

`doctor` changes nothing and prints one line for each check, then a `fix:` line under each one that
did not pass. It exits `0` when no check failed and `1` otherwise. Each program it runs gets 20
seconds.

| Check | Passes when |
|---|---|
| `config` | the config file parses (unknown keys are listed as warnings; no file is fine) |
| `agy` | `agyExe` (or `agy` on PATH) is found and `agy --version` runs |
| `claude` | `ask.claudeExe` (or `claude` on PATH) is found and `claude --version` runs. Only a warning when `ask.via` is `gemini`, `deny` or `file` and `review.via` is not `claude`, since Claude is not used then |
| `git` | `git` is on PATH |
| `skill` | `~/.claude/skills/gemini-runner/SKILL.md` is the one this version ships. A skill from an older release fails (run `setup-claude`); one you edited is a warning. Missing or older is also only a warning when Claude is not used |
| `jobs folder` | a temporary file can be created and deleted in the jobs folder (or, if the first job has not made it yet, in the nearest folder that exists) |

## MCP servers

Give Gemini MCP servers in the config file. Each tool call is checked by its `server/tool` name:
`mcp.deny` refuses it, `mcp.allow` runs it, anything else goes to the judge. The patterns are regular
expressions matched against the whole name, case ignored.

```json
"mcp": {
  "servers": [
    { "name": "docs", "command": "node", "args": ["tools/docs-mcp.js"], "env": { "DOCS_TOKEN": "$env:DOCS_TOKEN" } },
    { "name": "tracker", "type": "http", "url": "https://example.com/mcp", "headers": { "Authorization": "Bearer $env:TRACKER_KEY" } }
  ],
  "allow": ["docs/(search|read_.*)"],
  "deny":  ["tracker/delete_.*"]
}
```

- `$env:NAME` in a value is read from the environment when the job starts. A job does not start if a
  named variable is unset. The values are kept out of `job.json` and replaced with `***` in
  everything the job folder holds.
- Server names: letters, digits, `_` and `-` (agy refuses spaces). HTTP servers must speak Streamable
  HTTP; agy does not support SSE servers.
- An MCP tool can do anything its server can: the runner's path and command checks don't reach
  inside it. Only allow tools whose effects you would accept without being asked.
- A local server runs as a child of agy with the project folder as its working folder.
- The MCP servers in agy's own config are started by agy but Gemini gets no tools from them.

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
| `baseline.json` | the git state at the start, and hashes of agy's own config files |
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
`report.md` says which files changed. The same check watches agy's own config files; see
[agy's own config](#agys-own-config).

A command is denied when any part of it would run inside a git repository made during the job (a
`.git` file or folder that was not there at the start, found in the part's folder or any folder
above it up to the project folder, also for `git -C <dir>`), because git there, or a build tool that
calls git, could start a program named in that repository's config. This applies to lines that
would go to the judge as well. `--add-dir` folders are watched the same way as the project folder.

The runner's own git calls run with fsmonitor, hooks, external diff and textconv turned off, take no
optional locks (so an editor's git integration is not disturbed), and diff with `--text` (so a
`.gitattributes` line cannot hide a file's contents). Gitignored files written during the job
(`node_modules`, build output) are not in the patch; `report.md` lists them by name.

## agy's own config

agy reads its own configuration from the project: hooks, rules, skills and plugins from folders
named `.agents`, `.agent`, `_agents` or `_agent`, and context from `GEMINI.md` and `AGENTS.md`.
A `hooks.json` there makes agy run a command of its choice on its next tool call, with no
permission request to the runner (measured on agy 1.5.22: Gemini wrote one in `accept-edits` mode
and the hook ran before the next command was even asked about). The policy therefore guards these
paths:

- **A write to one is denied.** That is the default (`rules.agentConfigEdits`: `deny`). Set it to
  `ask` to send such writes to the judge instead.
- **They count as outside the project for commands.** A command that names one is not allowed
  without asking, and a delete there is denied. This also covers `--add-dir` folders.
- **They are checked for changes.** At the start the runner hashes these files in the project (not
  inside dependency folders such as `node_modules`), and the same names in each folder above the
  project up to the repository top, which agy also reads. On every request and after every tool
  call it compares. A file added, changed or removed halts the job like a git-file change: every
  further request is denied and the job ends as `needs-help` (exit 3). The `HALT` line names the
  files.
- **Hooks that were there before the job** print a `WARNING` at job start, because their commands
  run without asking the runner. Remove them, or run the job in a copy of the project, if you do
  not trust them.

This covers the project's folders only. A write anywhere else outside the project is denied by the
ordinary outside-the-project rule.

## Using it from a Claude Code chat

gemini-runner was built so that a Claude Code session can hand work to Gemini and review the result.

Install the bundled Claude Code skill (the one-line installer does this automatically when Claude
Code is present):

```sh
gemini-runner setup-claude
```

That writes `~/.claude/skills/gemini-runner/SKILL.md` so Claude Code knows how to write a task
file, check risky commands with `gemini-runner check`, start `gemini-runner run` in the background,
watch its output, steer it with `gemini-runner say --job <folder>`, relay `--ask file` questions to
you, and read `report.md`, `review.md`, and `diff.patch` before committing.

You can also add a short line in your `CLAUDE.md` telling Claude when to use it proactively, for
example: *"For well-defined coding tasks, delegate to Gemini via the `gemini-runner` skill and
review before committing."*

## Limits

- Build and test commands are safe-listed, and they run the project's own code, which Gemini can
  edit. The surface check catches changed build and tool config, not ordinary source files (any Go
  file's `init`, any Rust file, any JS module can run code during a test). See "What the safety net covers" in the
  README for what that means and when to sandbox.
- The rules are pattern-based. An odd spelling of a dangerous command goes to the judge, not
  straight through, because only safe-list matches are allowed without asking.
- A refused command ends Gemini's turn; the runner's follow-up starts a new one, which costs more
  tokens.
- Gemini's final reply can start with a stale line ("I'm waiting for go test…") before its report.
- Measured on small Go fixes (Neon, low effort): a fix-and-test job took 40–85 s and 70–85k Gemini
  tokens (mostly cached); a judge question 4–7 s and \$0.005–0.02; a review about 10 s and
  \$0.05–0.08.
