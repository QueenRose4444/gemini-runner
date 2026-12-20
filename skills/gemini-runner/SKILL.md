---
name: gemini-runner
description: Delegate coding tasks to Gemini via the Antigravity CLI (`agy acp`) using `gemini-runner`, with automatic command-policy checks, a Claude judge for non-standard commands, mid-job steering, and an end-of-job diff and review. Use when the user asks to run a task with Gemini / `gemini-runner`, or when offloading a well-defined coding task to Gemini and reviewing the result before committing.
---

# Using `gemini-runner`

`gemini-runner` drives Gemini (`agy acp`) on a coding job inside a project folder. Plain build and
test commands run automatically; risky commands are blocked; anything in between goes to a judge;
and when Gemini finishes, `gemini-runner` writes `diff.patch`, `report.md`, and (by default) a
read-only `review.md`. **It never commits** — you review the diff and report, then commit.

## 1. Write the task file

Write a normal coding prompt to a markdown file in a **scratch folder outside the project** (for
example under your system temp folder; `/tmp` does not exist on Windows). A task file inside the
project would show up in `diff.patch`. Write it the way you would brief a coding subagent:

- What to build, change, or fix, and why.
- Relevant files, entry points, or conventions to follow.
- Any constraints (files not to touch, compatibility requirements, design choices).
- How to verify the work (which build/test commands to run) and what "done" looks like.

Do not ask Gemini to commit, push, or switch branches (the runner blocks those anyway). Gemini
cannot write agy's own config in the project (`.agents`, `.agent`, `_agents`, `_agent` folders,
`GEMINI.md`, `AGENTS.md`), so do not make that part of the task.

## 2. Before you start (free)

Check what the rules will do with the commands the job will need, mainly your test command:

```sh
gemini-runner check --folder "/path/to/project" "go test ./..."
```

Exit code: `0` allow (runs without asking), `10` ask (goes to the judge), `11` deny (never runs),
`2` empty command or no such folder. If it says `ask` for a plain project-local build or test
command, add `--safe "<regex>"` to the job (the regex must match the whole command segment).
Flags may come before or after the command; put `--` first if the command contains a flag name.

## 3. Start the job

Run `gemini-runner run` in the background (so you can watch progress or send messages while it
works):

```sh
gemini-runner run \
  --folder "/path/to/project" \
  --task-file "/path/to/task.md" \
  --name "short-task-name"
```

Useful flags (override the user's `config.json` for one job):

- `--model gemini-4-neon` (or `gemini-helium`, `gemini-4-carbon`, or any model `agy` offers; a
  name agy does not offer ends the job at once with the list)
- `--effort low|medium|high|xhigh`. A rough guide: `gemini-4-neon low` for small, clear fixes,
  `neon medium` (the default) for normal tasks, `neon high` for hard bugs and changes across many
  files (about twice the cost and time of medium), `neon xhigh` only after `high` has failed.
  `gemini-helium` one step higher (`high` for a normal task, `xhigh` for a hard one) scores about
  the same for about the same quota and runs faster. Avoid the orchestrator models, and don't ask
  for `/swarm` in a task.
- `--safe "<regex>"` — allow an extra project-local build/test command segment for this job (repeatable)
- `--add-dir "/other/dir"` — extra folder Gemini may read/write (repeatable)
- `--ask gemini-then-claude|claude|gemini|file|deny` — default is `gemini-then-claude`: a quick
  Gemini judge may allow, and anything it would refuse goes to the Claude (Sonnet) judge, which
  decides. Use `file` to answer questions yourself (the answer wait is then 30 minutes;
  `--ask-timeout SECONDS` changes it)
- `--review claude|chat|none` — default is `claude` (`review.md` via Opus); use `chat` if you plan to review `diff.patch` yourself
- `--mode default|accept-edits|plan` — leave it at `default`: every file write is then checked by the
  runner. `accept-edits` skips that check for the project folder (the runner prints a warning).
  `auto` is refused.

Bad values for `--review`, `--effort`, `--mode`, `--ask` and `--surface` exit `2` before a job
folder is made.

The first output line is `JOB <job-folder>`. **Keep that folder path** and pass it as `--job` to
every later command: `say`, `stop`, `status` and `answer` default to the newest job, which may not
be yours when more than one job is running or has run.

## 4. Monitor and steer while it runs

One timestamped line per event:

- `ALLOW` / `DENY` — command decided by the rules or judge
- `ASK q001 …` — sent to the judge
- `QUESTION <path>` — (`--ask file` mode only) a question for you; see below
- `WARNING …` — at job start: `--mode accept-edits`, or agy hooks already in the project (they run commands without asking the runner); tell the user
- `message → Gemini: …` / `STOP requested` — your `say` or `stop` arrived
- `END <state> …` — Gemini finished (`finished`, `needs-help`, `timeout`, `stopped`, `cancelled`, `failed`)
- `REPORT <path>` — `report.md` written
- `REVIEW <path> · verdict ship|fix-first …` — review finished
- `HALT …` / `TAMPERED …` — a guarded file changed during the job: git files (the project's or a nested repository's), or agy's own config (`.agents` folders, `GEMINI.md`, `AGENTS.md`). The job ends as `needs-help`. Stop and inspect manually before running any git commands or starting another job.

Commands to steer (use `--job <job-folder>`):

```sh
gemini-runner jobs                                   # running jobs (marked *) and the last 24 h; --all for every job
gemini-runner say --job "<job-folder>" "Keep the existing public function signature unchanged."
gemini-runner status --job "<job-folder>"            # summary; --json for the raw status.json
gemini-runner stop --job "<job-folder>"
```

For several tasks in one Gemini session (it keeps its context), start the job with `--keep-open`.
After `IDLE …` appears, give the next task, ask for a review, or end it:

```sh
gemini-runner task --job "<job-folder>" "next task"
gemini-runner review --job "<job-folder>" "what to focus on"   # read-only Gemini review turn; --by claude for the Claude review
gemini-runner done --job "<job-folder>"                         # final diff, report and review
```

Each turn's diff and reply are in `<job-folder>/turns/NN-task/` (or `NN-review/`). An idle job ends
by itself after 30 minutes (`--idle-minutes`).

To continue a job that has already ended, with Gemini's context from it kept:

```sh
gemini-runner resume --job "<job-folder>" "follow-up task"   # a new job in the same folder; same flags as run
```

`say` and `stop` only work on a running (or idle) job. With no `--job` they use the only running job; if none
is running, or several are, they exit `2` (and list the running ones). `say` and `check` accept flags
after the text; use `--` before text that contains a flag name.

### Questions (`--ask file`)

When a `QUESTION <path>` line appears, read `<path>` (`questions/qNNN.json`). Decide yourself if
you can, otherwise ask the user. Then answer before the wait ends (no answer counts as deny):

```sh
gemini-runner answer --job "<job-folder>" --id q001 --decision allow|deny|instead --reason "..." [--instead "do X instead"]
```

## 5. Review and finish

When the job exits, check the exit code of `gemini-runner run`:

| Code | Meaning |
|---|---|
| `0` | finished |
| `1` | runner error (for example `agy` or `claude` would not start) |
| `2` | bad arguments or values; no job was made |
| `3` | needs help, timeout, or git or agy config files changed |
| `4` | stopped, cancelled, or failed without a runner error |

Other commands: `check` `0` allow / `10` ask / `11` deny / `2` empty command or bad folder;
`update --check` `0` up to date / `10` update available; `say` and `stop` `0` queued / `2` no
running job, or several and no `--job`.

Then:

1. Read `<job-folder>/report.md`, `<job-folder>/review.md` (if generated), and `<job-folder>/diff.patch`.
2. Verify the changes match the task (especially any edited tests, build scripts, or config files).
3. Treat the review's verdict as advice, not proof: the reviewer reads text Gemini wrote. If the verdict is `fix-first` or something is off, either fix it directly or run a follow-up job. Check the "Gitignored files written during the job" line in `report.md` too.
4. Commit only once you are satisfied with the changes.
