# go-dlm

A Go client for [dlm](https://github.com/oleg-jukovec/dlm) - the
cluster-wide exclusive lock manager for Tarantool 3. The module
provides the role's `acquire` and `release` calls as go-tarantool
v3 request values and mirrors the role's error kinds as Go errors.

## Table of contents

- [Requirements](#requirements)
- [Install](#install)
- [Usage](#usage)
- [Errors](#errors)
- [API](#api)
- [License](#license)

## Requirements

- Go 1.26 or newer.
- A Tarantool 3.3.1+ instance running the dlm role. The transport
  is [go-tarantool v3](https://github.com/tarantool/go-tarantool),
  a direct dependency of the module.

## Install

```
go get github.com/oleg-jukovec/go-dlm
```

## Usage

```go
package main

import (
	"context"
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
	var res dlm.AcquireResult
	err = conn.Do(dlm.NewAcquire("report-builder", 60).Context(ctx)).GetTyped(&res)
	if err != nil {
		log.Fatal(err)
	}
	release := dlm.NewRelease("report-builder").Token(res.Token)
	if _, err := conn.Do(release).Get(); err != nil {
		log.Fatal(err)
	}
}
```

- `Acquire` and `Release` are `tarantool.Request` values:
  connection-agnostic, safe to share and resend, sent with
  `Connection.Do`. Setters return modified copies.
- Token fencing: a tokenless acquire makes the server mint a token,
  returned as `AcquireResult.Token`; re-acquiring with the held
  token refreshes the lease; only the holding token releases the lock.
- `Timeout` makes a conflicting acquire wait for the lock to free
  instead of answering at once. Waits meter in whole seconds: a
  sub-second duration rounds up, zero means one attempt.
- The client validates against the server's constraints (name and
  token 1..255 bytes, ttl at least 1) and fails the `Future` before
  anything is sent.

## Errors

Match a server answer with `errors.Is` against the `Err*` values -
`ErrIllegalParams`, `ErrInUse`, `ErrNotFound`, `ErrStaleToken`,
`ErrNotInitialized`, `ErrReadOnly`, `ErrTransactionConflict` - never
by the message text:

```go
switch {
case errors.Is(err, dlm.ErrInUse):
	log.Print("the lock is held by someone else")
case errors.Is(err, dlm.ErrStaleToken):
	log.Print("the lease died, the token no longer holds the lock")
}
```

`errors.As` with a `*dlm.Error` extracts the classified answer;
the connector's `ServerError` behind it carries the extended info.

`ErrTransactionConflict` is a lost attempt, not a lock verdict;
re-send the same request a bounded number of times, carrying the
token you hold; the client never retries on its own.

## API

| Call | Description |
| ---- | ----------- |
| `NewAcquire(name string, ttl uint64) Acquire` | Take the named lock for `ttl` seconds. |
| `Acquire.Token(token string) Acquire` | Fence with the token; holding the lock, it refreshes the lease. |
| `Acquire.Timeout(timeout time.Duration) Acquire` | Wait up to the duration for a conflicting holder to let go. |
| `Acquire.Context(ctx context.Context) Acquire` | Bind the request lifetime to the context. |
| `NewRelease(name string) Release` | Delete the named lock. |
| `Release.Token(token string) Release` | Release with the token; only the holder's token deletes the lock. |
| `Release.Context(ctx context.Context) Release` | Bind the request lifetime to the context. |
| `AcquireResult{Token string}` | The acquire answer: the token that now holds the lock. |
| `Error`, `Err*` | A classified server answer; match with `errors.Is` against the sentinels. |

Both `Acquire` and `Release` implement the go-tarantool v3
`tarantool.Request` interface; the full reference lives on
[pkg.go.dev](https://pkg.go.dev/github.com/oleg-jukovec/go-dlm).

## License

[Beerware](LICENSE).
