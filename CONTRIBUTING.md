# Contributing to go-dlm

## Requirements

- Go 1.26 or newer: any newer toolchain builds the module unchanged,
  and no toolchain is pinned (`go.mod` carries no `toolchain` line).
- golangci-lint 2.x for the lint checks (verified against 2.15.0);
  it is a developer tool, not a module dependency.
- `tarantool` and `tt` on PATH to run the integration suite and the
  `deps` rock install; every other target runs without them.

## Make

The root `Makefile` has seven independent targets — no target chains
another, so each runs on its own:

| Target | Runs |
| ------ | ---- |
| `tests` | `go test ./...` in the root module and in the `cmd/go-dlm` module |
| `race` | `go test -race ./...` in the root module and in the `cmd/go-dlm` module |
| `lint` | the lint checks from the Lint section — both modules, with the `integration` build tag on the root run |
| `coverage` | the tests with `-covermode=atomic` and the `integration` build tag, writing `coverage.out` and printing the per-function table; fails when the total is under 90% |
| `deps` | `go mod download`, then installs the dlm rock the integration suite runs against (`tt rocks install dlm 0.1.0 --server=https://oleg-jukovec.github.io/dlm/`) |
| `test-integration` | the integration suite: `go test -tags=integration -count=1 ./...` |
| `bench` | the benchmarks: `go test -run='^$' -bench=. -benchmem ./...` |

Bare `make` runs the tests. `coverage` leaves the profile on disk
for `go tool cover -html=coverage.out`. The floor reads the same
`total:` line the table just printed, so the report and the gate
cannot disagree. There is no `go mod tidy` target on purpose: tidy
rewrites tracked files, and a dependency change belongs to the pull
request that deliberately makes it.

## Build and test

```
go build ./...
go vet ./...
go test ./...
```

Unit tests live next to the code they test (`foo.go` ->
`foo_test.go`) and run cluster-free; `gofmt`-clean sources are
expected (`gofmt -l .` prints nothing). The suite is a blackbox: every
test file declares `package dlm_test` and reaches the library only
through its exported API plus the public connector types
(`tarantool.Request`, `tarantool.Response`, `tarantool.BoxError`) —
the `testpackage` linter rejects a whitebox regression, no
`export_test.go` seam exists, and the coverage floor is met through
the public API alone, the unexported helpers reached transitively.

Assertions go through testify (`github.com/stretchr/testify`):
`require` is the default — a failed check ends the test at once, as
the hand-rolled `t.Fatal`/`t.Errorf` paths it replaced did — and
`assert` appears only off the test goroutine, where `FailNow` is
undefined behavior (the releaser goroutine of `TestAcquireWaitWins`
is the one such site today). Comparisons pass the expected value
first and let testify print the got/want diff; the trailing message
carries the intent only. No wrapper helpers sit over testify: the
calls are direct, so readers recognize the library and the linter
sees it.

Tests follow the AAA shape: arrange — build the inputs, act — exactly
one call whose outcome the test is about, assert — the verdict on that
outcome. The phases run in order, separated by blank lines; there are
no phase-marker comments (`// arrange`, `// act`, `// assert`) and no
narration — a comment survives only where it states an invariant the
code cannot show. One case at a time: several `require` calls on one
outcome are facets of that one case (an error's kind, its message and
its chain are one answer); a second call with its own verdict gets its
own test or subtest; a behavior with many input cases becomes a table
— a cases slice, one `t.Run` per row. A table row may run its act
while arranging — the subtest then only asserts.

The integration suite (`integration_test.go`, behind the
`integration` build tag) runs the same calls against a real Tarantool
3.3.1+ instance running the dlm rock: `make deps` installs the rock,
`make test-integration` boots the suite's own single-instance
cluster, exercises the wire verdicts and asserts the mirrored error
kinds on the real answers (`errors.Is(err, dlm.ErrInUse)` and
friends), and tears the instance down. A concurrent-acquire case
churns one lock from several goroutines under a context deadline and
asserts every outcome is success, `DLM_IN_USE`, `DLM_NOT_FOUND` or
the mirrored transaction conflict — no other error ever surfaces. The bootstrap also waits out a
boot race of the version floor: an instance may serve an authenticated
connection before the config's execute grants are in effect, so it
probes a real acquire and release first and retries only the server's
access-denied answer — any other failure ends the suite at once with
its cause. It also runs the package's
executable godoc examples (`example_test.go`, same tag): a full round
trip, a token refresh, a waiting conflict, a stale-token release and
a bounded transaction-conflict re-send, each opening its own
connection to the booted instance and passing only when the captured
stdout matches its `// Output:` block exactly.
The examples print only what the client decides — booleans,
`errors.Is`/`errors.As` results, the kind's `Type` name — never a
token or a server message: both vary between runs and between the
Tarantool minors CI covers, and the output comparison is exact.
Without `tarantool` on PATH the suite skips with a message: the
bootstrap prints the reason and exits 0 before anything runs, since a
registered example cannot skip; a present but broken environment (no
rock tree, an instance that dies at boot) fails loudly.

The example utility lives in a nested Go module, `cmd/go-dlm`, with
its own `go.mod` carrying a `replace` to the parent checkout: the
demo always builds against the checkout it sits in, and the
discovery and config stacks it needs (go-discovery, go-config) never
enter the library's dependency graph. `make tests`, `make race` and
`make lint` run inside the nested module too; it carries its own
`.golangci.yml`, a byte-identical copy of the root one — the nested
module path starts with the root path, so the goimports
`local-prefixes` value holds for both. Its unit tests are blackbox
(`*_test` packages), the root suite's own shape.

`test/integration/e2e_test.go` (the same `integration` tag, root
module) runs the built utility against a real cluster: it renders
the two-dlm-replicasets demo shape with free local ports, waits for
both replicasets to elect, builds the `go-dlm` binary and drives the
CLI — the routing formula's pick, exclusivity under a held lock,
independent domains, a refresh holding past the lease, a release
with the holder's and with a foreign token, and a config without the
dlm role. Without `tarantool` on PATH it skips with a message, the
bootstrap contract of the wire suite above.

## Lint

```
golangci-lint run --build-tags=integration ./...
golangci-lint fmt --diff ./...
```

The run carries the `integration` build tag: build tags only add
files, so one tagged run covers the whole module including the
integration suite's file.

`.golangci.yml` pins a strict rule set: the upstream `standard`
defaults plus linters that guard the library contract — the error
surface (`errorlint`, `errname`, `nilerr`, `nilnesserr`,
`wrapcheck`), checked type assertions on decoded wire values
(`forcetypeassert`), godoc-form comments (`revive`, `godot`), and
the test suite's testify idioms (`testifylint`: `require` over
hand-rolled failure paths, `assert` off the test goroutine,
expected value first, `ErrorIs`/`ErrorAs` over raw
`errors.Is`/`errors.As`) — and the `gofmt`/`goimports` formatters
with the module import group. Tests lint like code; there are no
exclusion presets or per-path skips.

`run` does not report formatter diffs in golangci-lint 2.x, hence
the second command. The only accepted suppression is an inline
`//nolint` directive naming its linter and carrying an explanation
(`nolintlint` enforces both and reports directives that no longer
hide anything).

## CI

GitHub Actions run the same checks on every branch push and pull
request: `.github/workflows/` holds one workflow per gate —
`unit.yml` (the tests), `race.yml` (the tests under the race
detector), `lint.yml` (the lint check), `coverage.yml` (the coverage
report), `integration.yml` (the integration suite) and
`benchmark.yml` (the benchmarks). Every job runs inside a
`tarantool/tarantool` container picked by a Tarantool version matrix
— `unit`, `race` and `integration` cover the contract floor `3.3.1`
and the newest stable minor `3.9`; the single-verdict `lint`,
`coverage` and `benchmark` jobs run the newest cell only. The
integration gate is the only one that exercises the wire behavior on
the version floor: its suite boots its own single-instance dlm
cluster inside the container and tears it down after, and runs the
CLI example's e2e (`test/integration/`), which boots the
two-replicaset demo shape and drives the built binary. The jobs call
the make targets (`make deps`, then the gate), so CI runs exactly
what a developer runs; the workflow files name no module paths — the
cmd example rides the same gates through the Makefile targets. Go
comes from `go.mod` via
`actions/setup-go`; golangci-lint is pinned to the version the
Requirements section verifies. The WAN downloads the workflows own —
the Node tarball in each toolchain step and the golangci-lint
installer — retry transient failures (`--retry 5 --retry-all-errors
--retry-delay 2`), so one blip of DNS or connectivity no longer turns
a whole gate red. The coverage job uploads the
`coverage.out` profile as a run artifact unless the repository
Actions variable `COVERAGE_UPLOAD_PROFILE` is set to `off` — an
instance whose artifact backend rejects uploads opts out this way,
while any other value or no variable (GitHub included) keeps the
upload. The variable never affects the verdict: the coverage report
step is unconditional.

## Dependencies

The module depends on five direct requirements, pinned by `go.mod`:
`github.com/tarantool/go-tarantool/v3` (the IPROTO connector the
request values are sent with), `github.com/tarantool/go-option` (the
optional-field types behind the request setters),
`github.com/tarantool/go-iproto` (the wire constants),
`github.com/vmihailenco/msgpack/v5` (the codec of the request bodies
and the typed decode) and `github.com/stretchr/testify` (the
assertion library of the test suite). Keep the set minimal unless a
change deliberately adds a dependency. The example utility's own
graph (go-discovery, go-config and their pulls) lives in the nested
`cmd/go-dlm` module and never enters the root graph — that is what
the nesting is for.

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
