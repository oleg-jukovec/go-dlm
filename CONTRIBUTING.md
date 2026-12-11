# Contributing to go-dlm

## Requirements

- Go 1.26 or newer: any newer toolchain builds the module unchanged,
  and no toolchain is pinned (`go.mod` carries no `toolchain` line).
- golangci-lint 2.x for the lint checks (verified against 2.15.0);
  it is a developer tool, not a module dependency.

## Make

The root `Makefile` has five independent targets — no target chains
another, so each runs on its own:

| Target | Runs |
| ------ | ---- |
| `tests` | `go test ./...` |
| `race` | `go test -race ./...` |
| `lint` | the two-command lint check from the Lint section |
| `coverage` | the tests with `-covermode=atomic`, writing `coverage.out` and printing the per-function table |
| `deps` | `go mod download` |

Bare `make` runs the tests. `coverage` leaves the profile on disk
for `go tool cover -html=coverage.out`; the file is not gitignored
yet. There is no `go mod tidy` target on purpose: tidy rewrites
tracked files, and a dependency change belongs to the pull request
that deliberately makes it.

## Build and test

```
go build ./...
go vet ./...
go test ./...
```

Unit tests live next to the code they test (`foo.go` ->
`foo_test.go`); `gofmt`-clean sources are expected (`gofmt -l .`
prints nothing).

## Lint

```
golangci-lint run
golangci-lint fmt --diff
```

`.golangci.yml` pins a strict rule set: the upstream `standard`
defaults plus linters that guard the library contract — the error
surface (`errorlint`, `errname`, `nilerr`, `nilnesserr`,
`wrapcheck`), checked type assertions on decoded wire values
(`forcetypeassert`), godoc-form comments (`revive`, `godot`) — and
the `gofmt`/`goimports` formatters with the module import group.
Tests lint like code; there are no exclusion presets or per-path
skips.

`run` does not report formatter diffs in golangci-lint 2.x, hence
the second command. The only accepted suppression is an inline
`//nolint` directive naming its linter and carrying an explanation
(`nolintlint` enforces both and reports directives that no longer
hide anything).

## CI

GitHub Actions run the same checks on every branch push and pull
request: `.github/workflows/` holds one workflow per gate —
`unit.yml` (the tests), `race.yml` (the tests under the race
detector), `lint.yml` (the lint check) and `coverage.yml` (the
coverage report). Every job runs inside a `tarantool/tarantool`
container picked by a Tarantool version matrix — the suite gates
cover the contract floor `3.3.1` and the newest stable minor `3.9`,
the single-verdict lint and coverage jobs run the newest cell only.
The jobs call the make targets (`make deps`, then the gate), so CI
runs exactly what a developer runs. Go comes from `go.mod` via
`actions/setup-go`; golangci-lint is pinned to the version the
Requirements section verifies. The coverage job uploads the
`coverage.out` profile as a run artifact unless the repository
Actions variable `COVERAGE_UPLOAD_PROFILE` is set to `off` — an
instance whose artifact backend rejects uploads opts out this way,
while any other value or no variable (GitHub included) keeps the
upload. The variable never affects the verdict: the coverage report
step is unconditional.

## Dependencies

The module is dependency-free: `go.sum` is committed empty and
`go mod tidy` on it changes nothing. Keep it that way unless a
change deliberately adds a dependency.

## Commit messages

- `prefix: lowercase imperative title` (<= 50 characters), the
  prefix one of: `api:`, `core:`, `test:`, `doc:`, `build:`, `ci:`.
- The body explains why the change is needed, wrapped at 72
  characters.

## Pull requests

- Issues, commits and pull requests in English.
- Reference the issue the change addresses (`Part of #N`).

## Changelog

CHANGELOG.md follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

- A change that module users observe — the public API, the error
  surface, the supported Go version, dependencies, the docs — gets
  one bullet under `[Unreleased]` in the pull request that documents
  it. Internal or commit-level noise gets no entry.
- Group entries under `###` headers from the fixed set: Added,
  Changed, Deprecated, Removed, Fixed, Security. Never leave a
  header without entries.
- Release sections (`## [<version>] - <YYYY-MM-DD>`) appear only when
  a release is cut. Cutting releases is the maintainer's step:
  renaming `[Unreleased]` into a version and its date never happens
  in a regular pull request.
