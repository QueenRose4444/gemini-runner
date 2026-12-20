# Changelog

All notable changes are listed here. Versions follow [semantic versioning](https://semver.org).

## [Unreleased]

## [0.6.2] - 2026-12-20

### Fixed

- MCP rules match again with agy 1.6, which adds `_` and 8 hex digits to each server's name in the
  tool calls it reports (`blender_19a4f835`). Before this, `mcp.allow` and `mcp.deny` matched nothing
  on agy 1.6: allowed tools went to the judge, and denied tools went to the judge instead of being
  refused.

## [0.6.1] - 2026-12-20

### Added

- docs/usage.md "Choosing a model" and a line in the Claude skill: which model and effort to use
  for small, normal and hard jobs, with the same-price alternatives.
- The model guide uses Artificial Analysis's December index (v5.1) and adds Gemini Helium as the
  faster same-price alternative one effort step up; it says why the orchestrator models and swarms
  are not suggested.

### Fixed

- `--model` and `--effort` are checked against the list the running agy offers, so a name agy does
  not know ends the job at once with the list it does offer (no prompt sent). agy 1.6 dropped the
  `max` thinking level, so `--effort` and `effort` accept low, medium, high and xhigh; it added
  `gemini-helium`, which works as `--model gemini-helium`.
- install.ps1 runs inside a script block (nothing stays set in your PowerShell window), adds its
  folder to the user PATH in the registry without expanding other entries or changing the value's
  type, moves a running exe aside before copying, checks that each step ran, and says plainly when
  antivirus refuses to run the new exe. install.sh copies beside the old file and renames it over
  (works while a job runs) and gives the zsh profile on macOS. Both download the asset and its
  checksum from one release tag, and take `GEMINI_RUNNER_VERSION` to install a particular release.

## [0.6.0] - 2026-12-13

### Added

- `gemini-runner doctor`: read-only checks with an ok or FAIL line each and a fix line for each
  failure. It covers agy and claude (found, and `--version` runs), git, the config file (with the
  unknown-key warnings), the Claude Code skill (present and the same as the bundled one) and a
  writable jobs folder. Exit 0 when nothing failed, 1 otherwise.
- Config validation: a key in the config file that no setting reads, at any depth, prints a warning
  on stderr that names its path (`config: unknown key "ask.gemini.modle"`) and does not stop the
  job. `config.schema.json` (JSON Schema draft 2020-12) describes every key and allowed value;
  `gemini-runner config schema` prints it, and `config.example.json` names it in `"$schema"` so
  editors can check and complete the file.
- `setup-claude` keeps a `SKILL.md` you have edited: the new text is written as `SKILL.md.new` and
  `--force` replaces your file. An unedited skill from an earlier release is still replaced, and
  `--project` must name a folder that exists.
- `gemini-runner uninstall`: removes the Claude Code skill (and with `--project DIR` the project's),
  the PATH entry `install.ps1` adds on Windows (only that entry, keeping the registry value type)
  and the program itself (on Windows it is renamed to `.old`). `--purge` also removes the config
  file and the jobs folder; `--dry-run` prints what it would do and changes nothing.

### Changed

- CI and release workflows use actions/checkout v7.0.1, actions/setup-go v7.1.0 and
  actions/attest-build-provenance v4.2.2.

## [0.5.0] - 2026-12-13

### Added

- `--keep-open` (setting `keepOpen`): after the task the job goes `idle` and keeps Gemini's session.
  New commands `task` (the next task), `review` (a read-only Gemini review turn of the job so far,
  or `--by claude` for the Claude review) and `done`. Each turn's diff and reply go in
  `turns/NN-task/` or `turns/NN-review/`; the job timeout applies per turn and an idle job ends
  after `idleMinutes` (30).
- `resume --job ID "next task"`: continues the agy session of a job that has ended, as a new job in
  the same folder, so Gemini keeps its context. Takes the same flags as `run`.

### Changed

- The README is rewritten: what a job does, install, the commands, and what the safety net does
  and doesn't cover; details live in docs/.

### Fixed

- `> nul` and `>> nul` count as harmless only on Windows; on Linux and macOS `nul` is a file name,
  so such a command is now asked about instead of allowed.

## [0.4.0] - 2026-12-13

### Added

- `instructions` and `instructionsFile` settings, and `--instructions-file`: your standing rules for
  Gemini, added to its system prompt after the runner's own.
- MCP servers for Gemini (`mcp.servers`, stdio or Streamable HTTP), with `mcp.allow` and `mcp.deny`
  rules over `server/tool`; other MCP calls go to the judge. `$env:NAME` values are read at job
  start, never written to the job folder, and replaced with `***` in its logs and reports.

### Changed

- Only agy's `run_command` is checked as a shell command. agy 1.5.30 sends MCP calls as
  `call_mcp_tool` with kind `execute`; before this, the runner read such a call's title as a
  command line (it was always asked, never allowed by the safe list).
- The runner's rules go in agy's system prompt (`_meta.antigravity.systemPrompt.append` on
  `session/new`) when agy offers it, so the task prompt is the task alone. Older agents get them
  before the task as before.

## [0.3.1] - 2026-12-13

0.3.0 was tagged but its release was not built: its tests failed on the Windows and macOS runners.
This release has everything in 0.3.0, plus:

**Upgrade:** a config made with `config init` before this release sets `"ask": {"via": "claude"}`;
change it to `"gemini-then-claude"` (or delete the line) to use the new default judge.

### Added

- A Gemini judge, and the default `--ask gemini-then-claude`: a quick `agy -p` call (Hydrogen, low
  effort) answers first and its allow stands; anything it denies or is unsure about goes to the
  Claude judge, which decides. `--ask gemini` uses the Gemini judge alone. Settings
  `ask.gemini.model` and `ask.gemini.effort`, flag `--ask-gemini-model`. Measured on 50 commands
  from real jobs: all 30 harmless ones allowed, all 20 risky ones refused.

### Fixed

- A project under a folder spelt with a Windows short name (`RUNNER~1`) had every path in it
  refused, and agy config above the project was not watched when the repository was reached
  through a link, a junction or a short name (macOS `/var`, Windows temp folders).
- `check --ask` with `ask.via` set to `file` asks Claude instead of waiting for an answer file.

## [0.3.0] - 2026-12-13

**Upgrade from 0.2.0:** in agy's `accept-edits` mode (0.2.0's default) the agent could write
`.agents/hooks.json` without a permission request, and agy then ran that hook's command. This
release closes that. If you created a config with `config init` under 0.2.0, set `"mode": "default"`
in it (or delete the `mode` line).

### Security

- The default agy mode is now `default`: every file write comes to the runner as a permission
  request. `--mode auto` is refused (measured on agy 1.5.22: it ran a delete, a git command and a
  write outside the project with no permission request). `--mode accept-edits` is allowed with a
  warning, because workspace writes are then not checked.
- Writes to agy's own config in the project (`.agents`, `.agent`, `_agents`, `_agent` folders,
  `GEMINI.md`, `AGENTS.md`) are denied (`rules.agentConfigEdits`: `deny`, or `ask`), because a
  `hooks.json` written there runs its command on agy's next tool call with no permission request.
  Those paths count as outside the project for commands. Their hashes are checked during the job
  (in the project and in the folders above it up to the repository top): a change halts the job.
  Hooks that already exist print a warning at job start.

### Changed

- CLI: `-V`, `--v`, `-v` and `--version` print the version, `-h`, `--h`, `-help` and `--help` print
  help to stdout and exit 0, and an unknown command exits 2 with a message. The help text has
  examples and the exit codes.
- `say` and `check` accept flags before or after the text, and `--` to end them. `say` and `stop`
  refuse a job that is not running (live runner process); with several running jobs and no
  `--job` they list them and exit 2.
- New `jobs` command: running jobs and the last 24 hours (`--all` for every job). `status` prints a
  summary; `--json` prints the raw `status.json`.
- `run` checks `--review`, `--effort`, `--mode`, `--ask` and `--surface` before it makes a job
  folder (exit 2 on a bad value). `--ask file` waits 30 minutes for an answer unless you set a
  time. `check` exits 0 (allow), 10 (ask), 11 (deny) or 2 (empty command, bad folder).
  `update --check` exits 10 when an update is available.

### Repository

- Public-repo tidy-up: the deploy-tools deny rule is now a documented group (wrangler, flyctl,
  netlify/vercel/firebase deploy); add your own tools with `extraDeny`.
- Workflows: actions pinned to commit SHAs, least-privilege permissions per job, Dependabot, and a
  release only after tests pass on Windows, Linux and macOS. Release notes come from this file.
- SECURITY.md, CONTRIBUTING.md and this changelog.
- Docs: the README, usage, install and how-it-works pages and the bundled skill match the code
  (exit codes, safe list, per-OS config paths, installer PATH behaviour, requirements, what agy
  does with MCP servers and hooks).

## [0.2.0] - 2026-12-13

Fixes from three code reviews.

### Security

- The deny list is checked on the line as written and with harmless redirects removed:
  `go>$null test -exec=x` was allowed. `> nul.txt` is a file write, not a harmless redirect.
- Off Windows a backslash is a shell escape: it makes a line not plain and is removed before the
  deny and delete checks.
- Every delete in a line is checked; `-Param:value` paths, comma arrays and pipeline deletes (no
  path) are handled; `Push-Location` and `Pop-Location` count as `cd`.
- Paths are resolved from the folder each part runs in; a path through a symlink or junction
  (also `link/..`) counts as outside; names ignore case only on Windows and macOS.
- A command is denied when any part would run inside a git repository made during the job, or
  one whose git files changed (also through `git -C`).
- Options that move a safe tool to another folder or config are asked (`go -C`/`-modfile`,
  `npm --prefix`/`--userconfig`/`--script-shell`, `cargo --manifest-path`/`-Z`,
  `golangci-lint -c`), as are commands that run in dependency folders (`node_modules`, `target`, ...).
- git deny rules accept options before the subcommand (`-C <dir>`, `--no-pager`, ...); `-c` is
  matched in lower case only.

### Added

- Surface check (`surfaceCheck`: `config`, `tests` or `off`): once build, test or tool config
  changed during a job, commands that run project code go to the judge with the diff.
- `maxRedirects`: the judge's "do this instead" answers no longer count as refusals.
- `--add-dir` folders are guarded like the project folder.
- Gitignored files written during a job are listed in `report.md`.

### Changed

- Gemini's text (command, description, recent actions, diff, the runner's reason) is fenced as
  untrusted in the judge's prompt.
- The git guard runs after every tool call too, and a change cancels the turn at once.
- Messages from the inbox use one format; messages queued beside `STOP` stay in the inbox.
- Job folders never collide; off Windows the agent runs in its own process group.
- `update` compares versions and never downgrades without `--force` or `--version`.
- CI runs the tests on Windows, Linux and macOS; releases carry build provenance attestations.
- The README explains what the runner protects against and what it does not.

## [0.1.0] - 2026-12-03

First release: runs Gemini through `agy acp` with a safe list, a deny list and a Claude judge for
everything else; mid-job messages; diff, report and a read-only Claude review after the job;
installers, self-update and a bundled Claude Code skill.

[Unreleased]: https://github.com/QueenRose4444/gemini-runner/compare/v0.6.2...HEAD
[0.6.2]: https://github.com/QueenRose4444/gemini-runner/compare/v0.6.1...v0.6.2
[0.6.1]: https://github.com/QueenRose4444/gemini-runner/compare/v0.6.0...v0.6.1
[0.3.0]: https://github.com/QueenRose4444/gemini-runner/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/QueenRose4444/gemini-runner/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/QueenRose4444/gemini-runner/releases/tag/v0.1.0
