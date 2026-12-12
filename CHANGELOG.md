# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]
## [v0.1.0] - 2026-12-12

The first release: go-dlm gives a Go application the acquire and
release of cluster-wide exclusive locks on a Tarantool 3 cluster
running the dlm role, through the role's acquire and release calls,
with the role's error kinds mirrored as Go errors.

### Added

- The Go module `github.com/oleg-jukovec/go-dlm`, Go 1.26 or newer.
- The request API: `Acquire` and `Release` - the dlm role's
  `dlm.acquire` and `dlm.release` calls as go-tarantool v3 request
  values with chainable setters and client-side validation - and
  `AcquireResult`, the acquire answer carrying the granted token.
- The error API: the six error kinds of the dlm server mirrored as
  Go error values - `ErrIllegalParams`, `ErrInUse`, `ErrNotFound`,
  `ErrStaleToken`, `ErrNotInitialized`, `ErrReadOnly` - plus
  `ErrTransactionConflict` for the Tarantool core error a dlm
  transaction can answer by design; match answers with `errors.Is`.
- The repeatable conflict: a transaction-conflict answer is a lost
  attempt, safe to re-send the same request carrying the held token;
  the client never retries on its own. The `(*Error).IsRepeatable`
  predicate tells repeatable answers from verdicts and refusals.
- The transport: the module builds on go-tarantool v3 as a direct
  dependency.
- Public documentation: README.md (usage), CONTRIBUTING.md
  (development), CHANGELOG.md (release history, this file).

[Unreleased]: https://github.com/oleg-jukovec/go-dlm/compare/v0.1.0...HEAD
[v0.1.0]: https://github.com/oleg-jukovec/go-dlm/releases/tag/v0.1.0
