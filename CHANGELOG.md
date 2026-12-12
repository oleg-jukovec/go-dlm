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
- The transaction conflict error: the Tarantool core error a dlm
  transaction can answer by design (type `ClientError`, code 97,
  `ER_TRANSACTION_CONFLICT`) mirrored as `ErrTransactionConflict`
  beside the six published kinds and classified by `errors.Is`; the
  client never retries on its own — re-send the request, fenced with
  a held token.
- The `(*Error).IsRepeatable` predicate: reports whether re-sending
  the same request, unchanged, can end differently than the answer
  did — true only for the transaction conflict, a lost attempt; the
  six kinds are verdicts or refusals the same request re-answers
  identically, and an unclassified pair is not repeatable. Caller
  guidance only: the client still never retries on its own.
- The `cmd/go-dlm` example utility: a nested-module CLI that reads a
  Tarantool 3 cluster config file, pools the replicasets running the
  dlm role and takes lock names to the one the routing rule picks
  (names sorted ascending, fnv1a-32 modulo their count) — an
  immediate acquire, a hold loop refreshing the lease, token release
  and signal handling, e2e-tested against a real cluster.
- Direct dependencies: `github.com/tarantool/go-tarantool/v3`
  v3.0.2, `github.com/tarantool/go-option` v1.1.0,
  `github.com/tarantool/go-iproto` v1.1.0,
  `github.com/vmihailenco/msgpack/v5` v5.4.1.
- Direct dependency `github.com/stretchr/testify` v1.11.1 — the
  assertion library of the test suite (`require`/`assert`); it was
  already in the module graph as an indirect require.
- Public documentation: README.md (usage), CONTRIBUTING.md
  (development), CHANGELOG.md (release history, this file).

### Changed

- The `Error` godoc documents the extraction form and the no-hook
  decision: `var e *dlm.Error; errors.As(err, &e)` matches any
  `*Error` in the wrap chain by concrete type, pair-blind, and the
  type defines no `As` hook — the whole-pair match lives in `Is`
  for `errors.Is`.

### Removed

- `dlm.Foo() string` — the placeholder call proving the module
  builds and imports; the request API replaces it.
