# How it works

## The route: `agy acp`

The Antigravity CLI has an [Agent Client Protocol](https://agentclientprotocol.com/) (ACP) mode:
`agy acp` speaks JSON-RPC over stdin/stdout. gemini-runner is the ACP *client*. It:

1. starts `agy acp` in the project folder and sends `initialize` and `session/new` (with
   `mcpServers: []`);
2. sets the model and thinking level with `session/set_config_option`, and the mode with
   `session/set_mode` (`accept-edits`);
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
| What happens on a refusal? | The command does not run, agy tells the model not to work around it, and **the turn ends at once** with no reply. So "do this instead" is: refuse, then send a new prompt with the alternative. |
| Mid-job messages? | A `session/prompt` sent while a turn runs ends the first prompt (`end_turn`) and the work continues under the new prompt, which carries out both the original task and the change. |
| Cancel? | `session/cancel` makes the prompt return `cancelled` and kills the running command. |
| Tokens? | Each `session/prompt` result carries `usage` (input, output, cached read, thought, total). |
| Can `--settings` allow commands in ACP mode? | No: it works in print mode (`agy -p`), but `agy acp` ignores it. It is never saved to agy's settings file either way. |
| Does Gemini get MCP tools in these sessions? | No. agy still starts its configured MCP server processes as children (they exit with it), but Gemini has no MCP tool to call, so MCP is not a way around the runner. |
| Child processes? | Closing stdin ends agy and everything it started. The runner only ever ends the process it started (by PID, with its children), never anything by name. |

## Why the safe list is so strict

An early version allowed common read-only shell commands (`Get-Content`, `cat`, `ls`, `rg`) when
their paths looked inside the project. Two independent reviews found more than 40 ways to get a
dangerous command approved through it: PowerShell provider paths (`FileSystem::`, `Env:`), script
blocks, `-Path:value` forms, arrays, pipelines, smart quotes, paths like `.git.\hooks`, and so on.

So the current rules allow only very plain lines of native build and test tools, and Gemini reads
files with its own tools instead. Every one of those bypasses is a test case in
`internal/policy/policy_test.go`, and none of them is approved without asking.

## Code layout

| Package | Does |
|---|---|
| `main.go`, `commands.go` | CLI commands (`run`, `say`, `stop`, `answer`, `status`, `check`, `config`, `setup-claude`, `update`, `version`) |
| `internal/acp` | a minimal JSON-RPC 2.0 client over the agent's stdin/stdout |
| `internal/runner` | the job loop: session setup, permission requests, inbox, follow-ups after refusals |
| `internal/policy` | the plain-line check, safe list, deny list, path checks |
| `internal/ask` | the judge: `claude -p` with a JSON schema, the question-file mode, deny-all |
| `internal/review` | git baseline and diff, the git-file tamper check, `report.md`, the Claude review |
| `internal/job` | the job folder, status, event log, inbox |
| `internal/config` | defaults, the config file, finding `agy` and `claude` |
| `internal/update` | GitHub Releases self-updater with SHA-256 verification |
| `internal/proc` | hiding console windows and ending the process tree on Windows |
| `skills/gemini-runner/SKILL.md` | bundled Claude Code skill (embedded into the binary) |

The runner tests use the test binary itself as a fake `agy acp` (run with `FAKE_AGENT=1`), so they
need neither agy nor Claude.
