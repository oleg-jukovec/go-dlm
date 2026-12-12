# go-dlm

A Go client for [dlm](https://github.com/oleg-jukovec/dlm) - the
cluster-wide lock manager for Tarantool 3, a distributed lock manager
packaged as an application role. The module provides the request
layer: the acquire and release calls of the role's public box.func
API as plain go-tarantool v3 request values, and mirrors the role's
error kinds and the core transaction-conflict error as Go error
values.

## Requirements

- Go 1.26 or newer. Any newer toolchain builds the module unchanged.
- A Tarantool 3.3.1+ instance running the dlm role to talk to. The
  transport is [go-tarantool v3](https://github.com/tarantool/go-tarantool),
  a direct dependency of the module.

## Install

```
go get github.com/oleg-jukovec/go-dlm
```

## Usage

`Acquire` and `Release` are plain `tarantool.Request` values:
connection-agnostic, safe to share and resend, sendable with
`Connection.Do` or through any pool that dispatches go-tarantool v3
requests. Setters return modified copies and never mutate the
receiver.

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/oleg-jukovec/go-dlm"
	"github.com/tarantool/go-tarantool/v3"
)

func main() {
	ctx := context.Background()
	conn, err := tarantool.Connect(ctx,
		tarantool.NetDialer{Address: "127.0.0.1:3301"}, tarantool.Opts{})
	if err != nil {
		log.Fatal(err)
	}
	defer conn.Close()

	// Take the lock for 60 seconds; the answer carries the token
	// that now holds it.
	var res dlm.AcquireResult
	err = conn.Do(dlm.NewAcquire("report-builder", 60).Context(ctx)).GetTyped(&res)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("holding", res.Token)

	// The token fences the lock: releasing with it deletes the lock.
	if _, err := conn.Do(dlm.NewRelease("report-builder").Token(res.Token)).Get(); err != nil {
		log.Fatal(err)
	}
}
```

The client wraps the server's semantics, it does not add its own:

- `NewAcquire(name, ttl)` takes the named lock for `ttl` seconds.
  Without a token the server mints one and returns it as
  `AcquireResult.Token`; an acquire carrying the token that already
  holds the lock refreshes the lease.
- `Timeout` makes a conflicting acquire wait for the lock to free
  instead of answering at once. The server meters waits in whole
  seconds: a sub-second duration rounds up, zero means one attempt.
  A refresh never waits, whatever the timeout.
- `NewRelease(name).Token(...)` deletes the lock when the token is
  the one that holds it. A release without a token carries the
  server's NULL token and can only end in the server's stale-token
  or not-found answers.
- The client validates against the server's constraints - name and
  token 1..255 bytes, ttl at least 1, timeout not negative - and
  fails the `Future` before anything is sent: an explicitly empty
  token is an error, not a silent tokenless acquire. Tokens travel
  byte for byte in both directions.
- A canceled context fails the `Future` client-side; the server
  keeps no link to the caller. A client that may abandon a wait and
  retry should fence with its own token, so the retry converges on
  the refresh path.
- An acquire answer reads through `GetTyped(&dlm.AcquireResult{})`;
  a release answers no payload - the outcome is the `Future`'s
  error. A verdict of one of the published kinds (`DLM_IN_USE`,
  `DLM_STALE_TOKEN`, ...) - or the core transaction conflict -
  surfaces as a `*dlm.Error`; everything else passes through as the
  connector's or the client's own error.

Match the mirrored verdicts with `errors.Is` against the `Err*`
values - the whole type-and-code pair decides, never the message -
and reach the connector's `ServerError` with `errors.As` when the
extended info is needed:

```go
err = conn.Do(dlm.NewAcquire("report-builder", 60).Context(ctx)).GetTyped(&res)
switch {
case errors.Is(err, dlm.ErrInUse):
	log.Print("the lock is held by someone else")
case errors.Is(err, dlm.ErrStaleToken):
	log.Print("the lease died, the token no longer holds the lock")
}
```

The same `errors.As` extracts the mirrored answer itself when the
pair is not the question: `var e *dlm.Error; errors.As(err, &e)`
matches any `*Error` in the wrap chain by its concrete type,
whatever pair it carries, through `fmt.Errorf` wraps like
`errors.Is` does.

One core error needs handling too. The dlm role decides every lock
operation in one MVCC transaction, and the core aborts such a
transaction when it races a concurrent write to the same row. The
server re-runs a conflict-aborted attempt once - a waiting
acquire spends its patience instead, so only an acquire without
`Timeout` and a release can surface the abort - and re-raises it
when the re-run loses identically. That answer is the core's own
error, type `ClientError` code 97 (`ER_TRANSACTION_CONFLICT`),
mirrored as `ErrTransactionConflict` beside the published kinds. It
is a lost attempt, not a lock verdict - the aborted transaction
granted or deleted nothing - so re-sending the request is safe.
`(*Error).IsRepeatable` puts the question in the API: of the
classified answers, only the transaction conflict is repeatable -
every published kind is a verdict or a refusal the same request
re-answers identically, asking for a remedy other than the same
request again. The client never retries on its own: classify with
`errors.Is` and re-send a bounded number of times, carrying the
token you hold so a re-send converges on the refresh path.
`ExampleErrTransactionConflict` shows the loop.

## Command-line example

The [`cmd/go-dlm`](cmd/go-dlm) directory holds a runnable example: a
small CLI demonstrating the library against a real multi-replicaset
cluster. It lives in a nested Go module on purpose - `go get` of the
library pulls none of the example's discovery and config
dependencies into your graph.

The utility reads a Tarantool 3 cluster config file and keeps one
connection pool per replicaset running the dlm role (`roles.dlm`);
every request goes out with `ModeRW` and lands on the live elected
master, whatever the static config says about leadership. Each dlm
replicaset is an independent lock domain, and the routing rule binds
a lock name to one of them: the names sorted ascending, the
fnv1a-32 of the name modulo their count. The same name maps to the
same domain for acquire and release alike - a token is only valid
in the domain that minted it.

`cmd/go-dlm/config.yaml` is the demo cluster the example runs
against: two dlm replicasets of three instances each with the dlm
deployment requirements in place. Starting that cluster is a manual
step with tt - the [dlm
repository](https://github.com/oleg-jukovec/dlm) carries the role's
deployment requirements. With the cluster up:

```
cd cmd/go-dlm
go build -o go-dlm .
./go-dlm --config config.yaml lock "foo"
./go-dlm --config config.yaml --token <token> release "foo"
```

`lock` is an immediate acquire - the library's `Timeout` wait is not
exposed - followed by a hold loop refreshing the lease at a third of
`--ttl` (never below a second) with the held token; SIGINT/SIGTERM
release it on the way out. A transaction conflict re-sends the
request up to three sends per attempt - the bounded re-send the
library prescribes; a conflict that survives them is an environment
failure, and inside the hold loop the tick simply waits for the next
one. Flags: `--config` (required), `--user` and `--password`
(default the demo config's `app_user`/`secret`), `--token` (on
`lock`, resume a lock the token already holds; on `release`,
required), `--ttl` (lease seconds for `lock`, default 60).

stdout carries exactly the outcome lines, one per event; progress
and errors go to stderr:

| stdout line | When |
| ----------- | ---- |
| `locked <name> token=<token> replicaset=<replicaset>` | the acquire won; the hold loop starts |
| `in use` | another holder has the lock |
| `lost <name>` | the lease died, another token holds the lock |
| `released` | the release succeeded - the `release` subcommand, or the signal path of `lock` |

Exit codes: 0 - the asked-for outcome happened; 1 - the server
answered that it did not (`in use`, `lost`, a release with a foreign
token); 2 - usage, environment or transport failure.

## API

| Call | Description |
| ---- | ----------- |
| `NewAcquire(name string, ttl uint64) Acquire` | Builds a `dlm.acquire` CALL: take the named lock for `ttl` seconds. |
| `Acquire.Token(token string) Acquire` | Fences with the token; holding the lock it refreshes the lease. |
| `Acquire.Timeout(timeout time.Duration) Acquire` | Waits up to the duration for a conflicting holder (whole seconds, rounds up; zero is one attempt). |
| `Acquire.Context(ctx context.Context) Acquire` | Binds the request lifetime to the context. |
| `NewRelease(name string) Release` | Builds a `dlm.release` CALL for the lock name. |
| `Release.Token(token string) Release` | Releases with the token; only the holder's token deletes the lock. |
| `Release.Context(ctx context.Context) Release` | Binds the request lifetime to the context. |
| `AcquireResult{Token string}` | The acquire answer: the token that now holds the lock. |
| `(*AcquireResult).DecodeMsgpack(*msgpack.Decoder) error` | Reads the CALL answer: an array of one map whose token entry carries the holding token. |
| `Error{Type string, Code uint64, Msg string}` | One classified answer of the dlm server, mirrored from a server answer: a kind's name and wire code - or the core transaction conflict's - plus the server's message. |
| `ErrIllegalParams`, `ErrInUse`, `ErrNotFound`, `ErrStaleToken`, `ErrNotInitialized`, `ErrReadOnly`, `ErrTransactionConflict` | The six error kinds the dlm server publishes plus the core transaction conflict (`ClientError`, code 97); match server answers with `errors.Is` against them. |
| `(*Error).Error() string` | Formats the answer's name and, when the answer carries it, the server's message. |
| `(*Error).Unwrap() error` | Exposes the `tarantool.ServerError` the answer arrived in. |
| `(*Error).Is(target error) bool` | Whole-pair match - type name and code, never the message - in either direction. |
| `(*Error).IsRepeatable() bool` | Reports whether re-sending the same request, unchanged, can end differently than the answer did - true only for the transaction conflict; the kinds are verdicts or refusals, unclassified pairs are not repeatable. |

Both `Acquire` and `Release` implement the `tarantool.Request`
interface of go-tarantool v3.

## License

[Beerware](LICENSE).
