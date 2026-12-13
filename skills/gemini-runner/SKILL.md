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

Write a normal coding prompt to a temporary markdown file (for example `/tmp/task.md` or a scratch
folder) — the same kind of clear instructions you would give to a coding subagent:

- What to build, change, or fix, and why.
- Relevant files, entry points, or conventions to follow.
- Any constraints (files not to touch, compatibility requirements, design choices).
- How to verify the work (which build/test commands to run) and what "done" looks like.

Do not ask Gemini to commit, push, or switch branches (the runner blocks those anyway).

## 2. Start the job

Run `gemini-runner run` in the background (so you can watch progress or send messages while it
works):

```sh
gemini-runner run \
  --folder "/path/to/project" \
  --task-file "/path/to/task.md" \
  --name "short-task-name"
```

Useful flags (override the user's `config.json` for one job):

- `--model gemini-4-neon` (or `gemini-4-carbon`, `gemini-4-hydrogen`, etc.)
- `--effort low|medium|high|xhigh|max` (`low` is plenty for small, clear fixes)
- `--safe "<regex>"` — allow an extra project-local build/test command segment for this job (repeatable)
- `--add-dir "/other/dir"` — extra folder Gemini may read/write (repeatable)
- `--ask claude|file|deny` — default is `claude` (Sonnet judge); use `file` if you want to answer questions yourself
- `--review claude|chat|none` — default is `claude` (`review.md` via Opus); use `chat` if you plan to review `diff.patch` directly yourself

## 3. Monitor and steer while it runs

The first output line is `JOB <job-folder>`, followed by one timestamped line per event:

- `ALLOW` / `DENY` — command decided by the rules or judge
- `ASK q001 …` — sent to the judge
- `QUESTION <path>` — (`--ask file` mode only) answer before the timeout:
  ```sh
  gemini-runner answer --id q001 --decision allow|deny|instead --reason "..." [--instead "do X instead"]
  ```
- `END <state> …` — Gemini finished (`finished`, `needs-help`, `timeout`, `stopped`, `cancelled`, `failed`)
- `REPORT <path>` — `report.md` written
- `REVIEW <path> · verdict ship|fix-first …` — review finished
- `TAMPERED …` / `HALT git files changed …` — `.git` config/hooks (the project's or a nested repository's) changed during the job; stop and inspect manually before running any git commands

While the job is running you can steer or stop it from another command:

```sh
gemini-runner say "Keep the existing public function signature unchanged."
gemini-runner status
gemini-runner stop
```

## 4. Review and finish

When the job exits:

1. Check the exit code (`0` finished, `3` needs-help/timeout/tampered, `4` stopped/cancelled/failed, `1` runner error).
2. Read `<job-folder>/report.md`, `<job-folder>/review.md` (if generated), and `<job-folder>/diff.patch`.
3. Verify the changes match the task (especially any edited tests, build scripts, or config files).
4. Treat the review's verdict as advice, not proof: the reviewer reads text Gemini wrote. If the verdict is `fix-first` or something is off, either fix it directly or run a follow-up job. Check the "Gitignored files written during the job" line in `report.md` too.
5. Commit only once you are satisfied with the changes.
