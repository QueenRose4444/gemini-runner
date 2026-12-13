# Contributing

Thanks for helping. Bug reports, policy bypasses (privately, see [SECURITY.md](SECURITY.md)) and
small focused pull requests are all welcome.

## Build and test

You need Go (the version in `go.mod`) and git.

```sh
go build ./...
go vet ./...
go test ./...
```

The tests need neither `agy` nor Claude: the runner tests start the test binary itself as a fake
`agy acp` (see `internal/runner/runner_test.go`, `FAKE_AGENT=1`). CI runs them on Windows, Linux
and macOS.

## Changing the rules

- Try a command line against the rules without running anything:
  `go run . check --folder path/to/project "the command"`.
- Every bypass that is fixed gets a regression test in `internal/policy` (the table in
  `policy_test.go`, or `posix_test.go` for Linux and macOS shell rules), so it can never come back.
- Keep the safe list small. A new entry must only build, test, format or read, and must not take
  options that run programs or point the tool at another folder or config.

## Cutting a release

1. Move the `Unreleased` notes in `CHANGELOG.md` under a new `## [X.Y.Z] - date` heading.
2. Commit, then tag and push: `git tag -a vX.Y.Z -m "vX.Y.Z" && git push origin vX.Y.Z`.
3. The release workflow runs the full tests, builds every target, attests the archives and
   publishes the release with that changelog section as its notes. A tag with a suffix
   (`v1.2.3-rc.1`) is published as a pre-release.
