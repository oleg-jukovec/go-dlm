# go-dlm

[![Go Reference](https://pkg.go.dev/badge/github.com/oleg-jukovec/go-dlm.svg)](https://oleg-jukovec.github.io/go-dlm/)
[![docs](https://github.com/oleg-jukovec/go-dlm/actions/workflows/docs.yml/badge.svg)](https://oleg-jukovec.github.io/go-dlm/)
![coverage](https://raw.githubusercontent.com/oleg-jukovec/go-dlm/badge/coverage.svg)
[![unit](https://github.com/oleg-jukovec/go-dlm/actions/workflows/unit.yml/badge.svg)](https://github.com/oleg-jukovec/go-dlm/actions/workflows/unit.yml)
[![integration](https://github.com/oleg-jukovec/go-dlm/actions/workflows/integration.yml/badge.svg)](https://github.com/oleg-jukovec/go-dlm/actions/workflows/integration.yml)
[![race](https://github.com/oleg-jukovec/go-dlm/actions/workflows/race.yml/badge.svg)](https://github.com/oleg-jukovec/go-dlm/actions/workflows/race.yml)
[![lint](https://github.com/oleg-jukovec/go-dlm/actions/workflows/lint.yml/badge.svg)](https://github.com/oleg-jukovec/go-dlm/actions/workflows/lint.yml)

A Go client for [Tarantool 3 DLM](https://github.com/oleg-jukovec/dlm) - the
cluster-wide exclusive lock manager for Tarantool 3. The client
acquires a named lock that is exclusive across the whole cluster,
holds it for a lease, refreshes the lease with the granted token
and releases it. The module provides the role's `acquire` and
`release` calls as go-tarantool v3 request values and mirrors the
role's error kinds as Go errors.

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
  instead of answering at once; a refresh never waits, whatever the
  timeout. Waits meter in whole seconds: a sub-second duration
  rounds up, zero means one attempt.
- The client validates against the server's constraints (name and
  token 1..255 bytes, ttl at least 1) and fails the `Future` before
  anything is sent.

## Errors

Match a server answer with `errors.Is` against the `Err*` values -
never by the message text:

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
Everything else - transport failures, context deadlines,
unclassified core errors, the client's validation failures - is
not a `*dlm.Error`.

The table names every classified answer - the `Err*` value, the
server's answer its `Error()` prints, what it means and what to do
about it:

| Error value | Server answer | Meaning | What to do |
| --- | --- | --- | --- |
| `ErrIllegalParams` | `DLM_ILLEGAL_PARAMS` | an argument breaks the server's parameter constraints | fix the argument |
| `ErrInUse` | `DLM_IN_USE` | the lock is held by another token, at once or after a wait | pass `Timeout` and let the server wait, or back off and retry later |
| `ErrNotFound` | `DLM_NOT_FOUND` | release of an absent or already expired lock | nothing to release; treat the lock as gone |
| `ErrStaleToken` | `DLM_STALE_TOKEN` | the token is not the one that holds the lock | re-acquire the lock |
| `ErrNotInitialized` | `DLM_NOT_INITIALIZED` | the lock space is missing | check the dlm deployment |
| `ErrReadOnly` | `DLM_READ_ONLY` | a write on a follower | send lock calls to the read-write master |
| `ErrTransactionConflict` | `ClientError` | the lock decision lost a race to a concurrent write and granted, refreshed or deleted nothing | re-send the same request unchanged, a bounded number of times |

Every kind is a verdict or a refusal: the same request answers it
the same way until something changes - the lock frees, the argument
is fixed, the call lands on the master. `ErrTransactionConflict` is
the one exception - a lost attempt that granted, refreshed or
deleted nothing, safe to re-send the same request a bounded number
of times, carrying the token you hold. `IsRepeatable` asks an
extracted answer whether it is that exception:

```go
var kind *dlm.Error
if errors.As(err, &kind) && kind.IsRepeatable() {
	// The attempt granted, refreshed or deleted nothing;
	// re-send the same request unchanged.
}
```

The client never retries on its own.

## API

The full reference lives on the
[documentation site](https://oleg-jukovec.github.io/go-dlm/).
The package also carries runnable godoc examples covering complete
rounds: acquiring and releasing a lock, refreshing the lease with
the held token, waiting on a busy lock, hitting a stale token,
retrying a transaction conflict and checking `IsRepeatable`.

## License

[Beerware](LICENSE).
