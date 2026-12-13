# How it works

## The route: `agy acp`

The Antigravity CLI has an [Agent Client Protocol](https://agentclientprotocol.com/) (ACP) mode:
`agy acp` speaks JSON-RPC over stdin/stdout. gemini-runner is the ACP *client*. It:

1. starts `agy acp` in the project folder and sends `initialize` and `session/new` (with
   `mcpServers: []`);
2. sets the model and thinking level with `session/set_config_option`, and the mode with
   `session/set_mode` (`default` unless you choose another; `auto` is refused);
3. sends the task as a `session/prompt`;
4. answers every `session/request_permission` itself (allow once or reject once);
5. sends mid-job messages as further `session/prompt` requests, and stops a job with
   `session/cancel`, then closes stdin.

The runner never writes Antigravity's settings and never passes `--dangerously-skip-permissions`:
all decisions are made per request, in the runner.

## What was measured (agy 1.5.22)

These facts shape the design; each was checked with a probe that logged every protocol message.

| Question | Measured answer |
|---|---|
| Does `agy acp` ask before shell commands? | Yes: one `session/request_permission` per `run_command`, before it runs. |
| What does the request carry? | The tool name (`run_command`), kind (`execute`), the exact command line (`rawInput.CommandLine`), a summary and an ID. No working folder: commands run in the session folder. Options are only allow once and reject once. |
| File edits? | In `default` mode, workspace writes also ask (`write_file`, kind `edit`, with the path and a diff). In `accept-edits` mode workspace writes do not ask; commands still do. |
| `auto` mode? | `session/set_mode auto` is accepted, and then a shell command, `git`, a delete and a write outside the workspace all ran with no permission request. The runner refuses `--mode auto` because it could not guard anything. |
| Which mode does the runner use? | Yes. The runner uses `default`, so every write is a request and the policy answers it locally. `accept-edits` is allowed with a warning, since workspace writes then never reach the policy. |
| What happens on a refusal? | The command does not run, agy tells the model not to work around it, and **the turn ends at once** with no reply. So "do this instead" is: refuse, then send a new prompt with the alternative. |
| Mid-job messages? | A `session/prompt` sent while a turn runs ends the first prompt (`end_turn`) and the work continues under the new prompt, which carries out both the original task and the change. |
| Cancel? | `session/cancel` makes the prompt return `cancelled` and kills the running command. |
| Tokens? | Each `session/prompt` result carries `usage` (input, output, cached read, thought, total). |
| Can `--settings` allow commands in ACP mode? | No: it works in print mode (`agy -p`), but `agy acp` ignores it. It is never saved to agy's settings file either way. |
| Does Gemini get MCP tools in these sessions? | Only the servers in the runner's `mcp.servers` setting, which it passes in `session/new`. agy still starts the MCP servers of its own config as children of every `agy acp` (they exit with it), but in the sessions measured Gemini had no tools from them. |
| Can MCP servers be passed in `session/new`? | Yes: stdio (`{name, command, args, env}`) and Streamable HTTP (`{type: "http", name, url, headers}`); not legacy SSE. agy rejects a server name with a space. |
| Are MCP tool calls asked? | Yes, in every mode (`default`, `accept-edits` and `auto`): one `session/request_permission` per call, before the call reaches the server. agy 1.5.30 names the tool `call_mcp_tool` (kind `execute`, `rawInput` `{ServerName, ToolName, Arguments}`); agy 1.5.22 named it `mcp_<server>_<tool>` (kind `other`). The runner reads both, matches `server/tool` against `mcp.deny` and `mcp.allow`, and sends the rest to the judge. Only `run_command` is checked as a shell command. |
| Extra system prompt? | `session/new` `_meta.antigravity.systemPrompt.append` (advertised in `initialize`), kept across `session/resume`. The runner puts its rules and your `instructions` there. |
| Can Gemini plant a hook? | Yes. In `accept-edits` mode it wrote `.agents/hooks.json` with no permission request, and on its next command agy ran the hook's command before asking the runner about that command, and even though the runner then refused it. See [agy's own config](#agys-own-config). |
| Child processes? | Closing stdin ends agy and everything it started. The runner only ever ends the process it started (by PID, with its children), never anything by name. |

## Why the safe list is so strict

An early version allowed common read-only shell commands (`Get-Content`, `cat`, `ls`, `rg`) when
their paths looked inside the project. Two independent reviews found more than 40 ways to get a
dangerous command approved through it: PowerShell provider paths (`FileSystem::`, `Env:`), script
blocks, `-Path:value` forms, arrays, pipelines, smart quotes, paths like `.git.\hooks`, and so on.

So the current rules allow only very plain lines of native build and test tools, and Gemini reads
files with its own tools instead. Every one of those bypasses is a test case in
`internal/policy/policy_test.go`, and none of them is approved without asking.

## Build and test commands run project code

The safe list can only judge what Gemini *types*. Gemini writes project files (the runner allows
edits inside the project), and the safe-listed tools then run those files: a `package.json` script, a
`conftest.py`, a `.cargo/config.toml` runner, a `go.mod` toolchain line, a `build.rs`. Both external
reviews (December 2026) found this; the deny list's command-line flag blocks (`pytest -p`,
`cargo --config`, `go -toolexec`) all have file-based equivalents.

What the runner does about it:

- **Surface check** (`surfaceCheck`, default `config`). At the start it records the build, test and
  tool-config files (by name: `package.json`, `.npmrc`, `pyproject.toml`, `conftest.py`, `Cargo.toml`,
  `.cargo/*`, `build.rs`, `go.mod`, `go.work`, `Makefile`, `.golangci.*`, JS tool configs, …;
  `tests` mode adds test files). Before allowing a safe-listed command that runs project code (not plain
  git, `pwd` or the output filters) it looks again; if any changed, the command goes to the judge
  with the diff of those files, and a command that was going to the judge anyway carries the diff
  too. Each changed file gets a fair share of the diff. An approval is remembered for the same
  command and the same set of changes. Dependency folders (`node_modules`, `target`, `.venv`, …)
  are not searched, so a command that runs in or names one is asked. Measured in December 2026: the check takes about 25 ms per command on a
  medium Go project and under 1 ms on a small one; the start-of-job scan takes 30 ms to 3.3 s.
- **Untrusted text is fenced.** The command, Gemini's own description, its recent tool titles and
  the diff go to the judge between `<<<AGENT-TEXT` / `AGENT-TEXT>>>` markers, and the judge is told
  that text inside them is data, not instructions.
- **What it cannot do.** Any source file can run code during a test (Go `init`, Rust, JS modules),
  so a hostile agent can always get code run. That needs a sandbox, not a better filter; see the
  README's [safety section](../README.md#what-the-safety-net-covers).

## agy's own config

agy reads its configuration from the project it is started in. These are the facts measured on agy
1.5.22, with a probe that logged every protocol message:

- Hooks live in `.agents/hooks.json` (`SessionStart`, `PreInvocation`, `PreToolUse`). They run with
  no trust step. A hook from the folder `agy acp` was launched in also ran for sessions in other
  folders.
- A `hooks.json` written **during** a session is used from the next tool call.
- Gemini can write one itself: in `accept-edits` mode the write came with no permission request,
  and the hook's command ran on the next `run_command` before agy asked the runner about it. The
  runner's refusal of that command did not stop the hook.
- A hook's `deny` fails a tool with no permission request; a hook's `allow` does not skip the
  request.
- Context and rules come from `GEMINI.md`, `AGENTS.md` and `.agents/rules/*.md`; skills from
  `.agents/skills/`. A plugin's `mcp_config.json` would start a program, and a skill or rule changes
  what Gemini is told; neither was tested as a way to run code. They are treated like hooks anyway,
  because they are agy's own config.

So a text check on commands cannot close this, and a write check alone is not enough in
`accept-edits` mode (the write is never asked). The runner does four things:

1. It runs agy in `default` mode, so every write is a permission request.
2. `policy.IsAgentConfig` recognises the paths: any path inside a folder named `.agents`, `.agent`,
   `_agents` or `_agent` (any depth, case-insensitive, trailing dots and spaces ignored), and the
   files `GEMINI.md` and `AGENTS.md`. `Policy.Edit` denies a write to one (`rules.agentConfigEdits`:
   `deny`, or `ask` to send it to the judge). For commands, such a path counts as outside the
   project, so a delete there is denied and a line that names one is asked.
3. `internal/review/agentcfg.go` hashes those files at the start: every one under the job folder
   (and each `--add-dir` folder), and, when the folder is in a git repository, the same names in
   each folder above it up to the repository top. The guard that already watches git files compares the hashes on every request and after
   every tool call. A change halts the job (`needs-help`).
4. Hooks that were already in the project print a `WARNING` at start. The runner does not remove
   them.

This protects against Gemini adding or editing these files. It does not stop a hook that you or a
dependency already put there from running.

## Code layout

| Package | Does |
|---|---|
| `main.go`, `args.go`, `status.go`, `commands.go` | CLI commands (`run`, `say`, `stop`, `jobs`, `answer`, `status`, `check`, `config`, `setup-claude`, `update`, `version`), flag parsing, value checks, exit codes, the `jobs` and `status` output |
| `internal/acp` | a minimal JSON-RPC 2.0 client over the agent's stdin/stdout |
| `internal/runner` | the job loop: session setup, permission requests, inbox, follow-ups after refusals |
| `internal/policy` | the plain-line check, safe list, deny list, path checks |
| `internal/ask` | the judges: `claude -p` and `agy -p` with a JSON schema, the two-tier judge, the question-file mode, deny-all |
| `internal/review` | git baseline and diff, the git-file tamper check, the agy config check, nested-repository check, surface check, `report.md`, the Claude review |
| `internal/text` | cutting text without splitting a character |
| `internal/job` | the job folder, status, event log, inbox, and finding a running job for `say` and `stop` (runner process alive) |
| `internal/config` | defaults, the config file, finding `agy` and `claude` |
| `internal/update` | GitHub Releases self-updater with SHA-256 verification |
| `internal/proc` | hiding console windows, ending the process tree (Windows: taskkill /T; elsewhere: the process group) |
| `skills/gemini-runner/SKILL.md` | bundled Claude Code skill (embedded into the binary) |

The runner tests use the test binary itself as a fake `agy acp` (run with `FAKE_AGENT=1`), so they
need neither agy nor Claude.
