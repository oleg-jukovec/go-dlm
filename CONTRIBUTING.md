# Contributing to go-dlm

This guide covers developing and contributing to the module. Usage,
installation and the public API live in [README.md](README.md); the
release history is in [CHANGELOG.md](CHANGELOG.md).

## Table of contents

- [Requirements](#requirements)
- [Build and test](#build-and-test)
- [Lint](#lint)
- [CI](#ci)
- [Dependencies](#dependencies)
- [Commit messages](#commit-messages)
- [Pull requests](#pull-requests)
- [Changelog](#changelog)

## Requirements

- Go 1.26 or newer; no toolchain is pinned (`go.mod` carries no
  `toolchain` line).
- golangci-lint 2.x (verified against 2.15.0) - a developer tool, not
  a module dependency.
- `tarantool` and `tt` on PATH, needed only for the integration gate.

## Build and test

The root `Makefile` has seven independent targets - no target chains
another:

| Target | Runs |
| ------ | ---- |
| `tests` | `go test ./...` |
| `race` | `go test -race ./...` |
| `lint` | the lint checks from the Lint section |
| `coverage` | the tests with the `integration` build tag and `-covermode=atomic`; fails when coverage is under the 90% floor |
| `deps` | `go mod download`, then installs the dlm rock the integration suite runs against |
| `test-integration` | the integration suite: `go test -tags=integration -count=1 ./...` |
| `bench` | the benchmarks: `go test -run='^$' -bench=. -benchmem ./...` |

Bare `make` runs the tests. There is no `go mod tidy` target on
purpose: a dependency change belongs to the pull request that
deliberately makes it.

Test style:

- The suite is blackbox: test files declare `package dlm_test` and
  reach the library only through its exported API.
- Assertions go through testify - `require` by default, `assert` off
  the test goroutine.
- Tests follow the AAA shape, one case per test or subtest; a
  behavior with many input cases becomes a table.

The integration suite sits behind the `integration` build tag and
runs against a real Tarantool 3.3.1+ instance running the dlm rock:
`make deps` installs the rock, `make test-integration` boots the
suite's own single-instance cluster and tears it down, and the
executable godoc examples run under the same tag. Without
`tarantool` on PATH the suite skips with a message.

## Lint

```
golangci-lint run --build-tags=integration ./...
golangci-lint fmt --diff ./...
```

`run` does not report formatter diffs in golangci-lint 2.x, hence the
second command. The rule set is the upstream `standard` defaults plus
linters guarding the library contract - the error surface, checked
type assertions on decoded wire values, godoc-form comments and the
testify idioms - and the `gofmt`/`goimports` formatters. There are no
exclusion presets or per-path skips. The only accepted suppression is
an inline `//nolint` naming its linter and carrying an explanation.

## CI

GitHub Actions run one workflow per gate under `.github/workflows/` -
the tests, the race detector, lint, coverage, integration and the
benchmarks - on every branch push and pull request. Every job runs
inside a `tarantool/tarantool` container picked by a Tarantool
version matrix whose floor is 3.3.1. The jobs call the make targets,
so CI runs exactly what a developer runs.

The setup and gate steps every workflow repeats live in two local
composite actions under `.github/actions/`: `ci-prepare` sets up Go
from `go.mod` and downloads the modules; `ci-gate` runs a make
target with the tt instance environment (`TT_APP_NAME`,
`TT_INSTANCE_NAME`) unset. The suite workflows gate through
`ci-gate`; lint keeps a plain `make lint`. A new gate reuses the
actions instead of copying their steps.

## Dependencies

The module pins five direct requirements in `go.mod`:
`github.com/tarantool/go-tarantool/v3` (the IPROTO connector the
requests are sent with), `github.com/tarantool/go-option` (the
optional-field types behind the request setters),
`github.com/tarantool/go-iproto` (the wire constants),
`github.com/vmihailenco/msgpack/v5` (the msgpack codec of the request
bodies) and `github.com/stretchr/testify` (the assertion library of
the test suite). Keep the set minimal unless a change deliberately
adds a dependency.

## Commit messages

- `prefix: lowercase imperative title` of at most 50 characters, the
  prefix one of: `api:`, `core:`, `test:`, `doc:`, `build:`, `ci:`.
- The body explains why the change is needed, wrapped at 72
  characters.

## Pull requests

- Issues, commits and pull requests in English.
- Reference the issue the change addresses (`Part of #N`).

## Changelog

CHANGELOG.md follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/).

- A change that module users observe gets one bullet under
  `[Unreleased]` in the pull request that documents it.
- Entries group under `###` headers from the fixed set: Added,
  Changed, Deprecated, Removed, Fixed, Security.
- Release sections appear only when a release is cut; cutting
  releases is the maintainer's step, never a regular pull request's.
