# Contributing to go-dlm

## Requirements

- Go 1.26 or newer: any newer toolchain builds the module unchanged,
  and no toolchain is pinned (`go.mod` carries no `toolchain` line).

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
```

The lint runs with the default configuration; there is no
`.golangci.yml` yet.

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
