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
