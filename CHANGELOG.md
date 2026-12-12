# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- Go module `github.com/oleg-jukovec/go-dlm` (`go 1.26`).
- The request API: `Acquire` and `Release` — the dlm role's
  `dlm.acquire` and `dlm.release` calls as go-tarantool v3 request
  values with chainable setters, client-side validation and a
  zero-allocation encode — and `AcquireResult`, the typed decode of
  the acquire answer.
- The error API: the six error kinds of the dlm server mirrored as
  Go error values — the `Error` type carrying the kind's name, wire
  code and the server's message, and the `ErrIllegalParams`,
  `ErrInUse`, `ErrNotFound`, `ErrStaleToken`, `ErrNotInitialized`,
  `ErrReadOnly` sentinels — matched with `errors.Is`. A server
  answer of a published kind surfaces from a `Future` as
  `*dlm.Error` wrapping the connector's `ServerError`.
- Direct dependencies: `github.com/tarantool/go-tarantool/v3`
  v3.0.2, `github.com/tarantool/go-option` v1.1.0,
  `github.com/tarantool/go-iproto` v1.1.0,
  `github.com/vmihailenco/msgpack/v5` v5.4.1.
- Direct dependency `github.com/stretchr/testify` v1.11.1 — the
  assertion library of the test suite (`require`/`assert`); it was
  already in the module graph as an indirect require.
- Public documentation: README.md (usage), CONTRIBUTING.md
  (development), CHANGELOG.md (release history, this file).

### Removed

- `dlm.Foo() string` — the placeholder call proving the module
  builds and imports; the request API replaces it.
