# Security policy

## Reporting a problem

Please report security problems privately, not in a public issue:
use **Report a vulnerability** on the repository's
[Security tab](https://github.com/QueenRose4444/gemini-runner/security/advisories/new).

Say what you found, the version (`gemini-runner version`), your OS, and the smallest command line or
steps that show it. You should get a first reply within a week.

## What counts

- A command that gemini-runner allows without asking (`gemini-runner check` says `allow`) but that
  can do something on the deny list, write or delete outside the project, or start a program the
  safe list did not name.
- A way around the git guards (changed git config or hooks, a nested repository) or the surface
  check.
- Problems in the installers (`install.ps1`, `install.sh`) or in `gemini-runner update`.

Not a bug: a hostile or prompt-injected agent getting code run through the project's own tests or
build scripts. gemini-runner catches mistakes, not a determined attacker; the README's "What the safety net covers"
section explains this and what to use instead (a sandbox).

## Supported versions

Only the latest release gets fixes. Update with `gemini-runner update`.
