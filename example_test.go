//go:build integration

package dlm_test

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/tarantool/go-tarantool/v3"

	"github.com/oleg-jukovec/go-dlm"
)

// The examples run against the instance the harness booted: it hands
// over `conn` for the calls under test and `dialer` for the example
// that shows a connection of its own. The two helpers only set a lock
// up or clear it away: the call under test always belongs to the
// example itself, and an example that takes a lock its own call does
// not release clears it away on the way out. A helper that fails ends
// the run - a broken environment is not the example's to report -
// while an example logs its reason and fails its own output
// comparison. The helpers keep the suite's opDeadline band; an example
// spells its deadline out for the reader.
func mustAcquire(name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), opDeadline)
	var granted dlm.AcquireResult
	err := conn.Do(dlm.NewAcquire(name, 60).Context(ctx)).GetTyped(&granted)
	cancel()
	if err != nil {
		log.Fatalf("acquire %q: %v", name, err)
	}
	return granted.Token
}

func mustRelease(name, token string) {
	ctx, cancel := context.WithTimeout(context.Background(), opDeadline)
	_, err := conn.Do(dlm.NewRelease(name).Token(token).Context(ctx)).Get()
	cancel()
	if err != nil {
		log.Fatalf("release %q: %v", name, err)
	}
}

// A complete round trip: connect to the dlm instance, take a lock for
// a minute, release it with the granted token.
func Example() {
	client, err := tarantool.Connect(context.Background(), dialer, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var granted dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-round-trip", 60).Context(ctx)).GetTyped(&granted); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}
	fmt.Println("acquired:", granted.Token != "")

	if _, err := client.Do(dlm.NewRelease("example-round-trip").Token(granted.Token).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}
	fmt.Println("released")

	// Output:
	// acquired: true
	// released
}

// A tokenless acquire is granted the lock and a token that fences it.
func ExampleAcquire() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var granted dlm.AcquireResult
	if err := conn.Do(dlm.NewAcquire("example-acquire", 60).Context(ctx)).GetTyped(&granted); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}
	defer mustRelease("example-acquire", granted.Token)

	fmt.Println("granted:", granted.Token != "")

	// Output:
	// granted: true
}

// The token that holds the lock refreshes its lease: acquiring again
// with it is a refresh, not a conflict.
func ExampleAcquire_Token() {
	held := mustAcquire("example-refresh")
	defer mustRelease("example-refresh", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var renewed dlm.AcquireResult
	if err := conn.Do(dlm.NewAcquire("example-refresh", 60).Token(held).Context(ctx)).GetTyped(&renewed); err != nil {
		log.Printf("refresh the lease: %v", err)
		return
	}
	fmt.Println("lease renewed:", renewed.Token == held)

	// Output:
	// lease renewed: true
}

// A waiting acquire that keeps losing ends in the in-use verdict.
func ExampleAcquire_Timeout() {
	held := mustAcquire("example-busy")
	defer mustRelease("example-busy", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewAcquire("example-busy", 60).Token("someone-else").
		Timeout(time.Second).Context(ctx)).Get()
	fmt.Println(errors.Is(err, dlm.ErrInUse))

	// Output:
	// true
}

// A cancelled context abandons the wait: the request is bound to the
// context it carries.
func ExampleAcquire_Context() {
	held := mustAcquire("example-cancelled")
	defer mustRelease("example-cancelled", held)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := conn.Do(dlm.NewAcquire("example-cancelled", 60).Token("someone-else").
		Timeout(time.Minute).Context(ctx)).Get()
	fmt.Println(errors.Is(err, context.Canceled))

	// Output:
	// true
}

// The answer decodes into an AcquireResult, and its token is what
// fences the release.
func ExampleAcquireResult() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var granted dlm.AcquireResult
	if err := conn.Do(dlm.NewAcquire("example-result", 60).Context(ctx)).GetTyped(&granted); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}

	if _, err := conn.Do(dlm.NewRelease("example-result").Token(granted.Token).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}
	fmt.Println("released with the granted token")

	// Output:
	// released with the granted token
}

// A release of an absent lock answers not-found: the lock was never
// taken, or its lease already expired.
func ExampleNewRelease() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewRelease("example-absent").Context(ctx)).Get()
	fmt.Println(errors.Is(err, dlm.ErrNotFound))

	// Output:
	// true
}

// The holder releases the lock with the token it was granted.
func ExampleRelease() {
	held := mustAcquire("example-release")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, err := conn.Do(dlm.NewRelease("example-release").Token(held).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}
	fmt.Println("released")

	// Output:
	// released
}

// A foreign token cannot release the lock: it answers stale-token.
func ExampleRelease_Token() {
	held := mustAcquire("example-stale")
	defer mustRelease("example-stale", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewRelease("example-stale").Token("someone-else").Context(ctx)).Get()
	fmt.Println(errors.Is(err, dlm.ErrStaleToken))

	// Output:
	// true
}

// A classified answer arrives as an *Error wearing the server's pair:
// the kind's name and its code.
func ExampleError() {
	held := mustAcquire("example-kind")
	defer mustRelease("example-kind", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewAcquire("example-kind", 60).Context(ctx)).Get()
	kind, ok := errors.AsType[*dlm.Error](err)
	if !ok {
		log.Printf("want a *dlm.Error, got %v", err)
		return
	}
	fmt.Println(kind.Type, kind.Code)

	// Output:
	// DLM_IN_USE 4475983
}

// A kind value formats as its bare name.
func ExampleError_Error() {
	fmt.Println(dlm.ErrNotFound)

	// Output:
	// DLM_NOT_FOUND
}

// Matching an answer goes through errors.Is on the whole pair: the
// in-use answer matches its kind and not the neighbouring one.
func ExampleError_Is() {
	held := mustAcquire("example-is")
	defer mustRelease("example-is", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewAcquire("example-is", 60).Context(ctx)).Get()
	fmt.Println(errors.Is(err, dlm.ErrInUse), errors.Is(err, dlm.ErrStaleToken))

	// Output:
	// true false
}

// A transaction conflict is a lost attempt: the aborted transaction
// granted nothing, so re-sending the request a bounded number of
// times is safe. The client never retries on its own, and a re-send
// carries the token it holds, converging on the refresh path.
func ExampleErrTransactionConflict() {
	held := mustAcquire("example-conflict")
	defer mustRelease("example-conflict", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const attempts = 3
	var renewed dlm.AcquireResult
	var err error
	for range attempts {
		err = conn.Do(dlm.NewAcquire("example-conflict", 60).Token(held).Context(ctx)).GetTyped(&renewed)
		if !errors.Is(err, dlm.ErrTransactionConflict) {
			break
		}
	}
	if err != nil {
		log.Printf("refresh the lease: %v", err)
		return
	}
	fmt.Println("lease renewed:", renewed.Token == held)

	// Output:
	// lease renewed: true
}

// An in-use verdict asks for a remedy, not for the same request
// again: only a transaction conflict is repeatable.
func ExampleError_IsRepeatable() {
	held := mustAcquire("example-repeatable")
	defer mustRelease("example-repeatable", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewAcquire("example-repeatable", 60).Token("someone-else").Context(ctx)).Get()
	kind, ok := errors.AsType[*dlm.Error](err)
	if !ok {
		log.Printf("want a *dlm.Error, got %v", err)
		return
	}
	fmt.Println(kind.IsRepeatable())

	// Output:
	// false
}

// The answer keeps the connector's server error in its chain.
func ExampleError_Unwrap() {
	held := mustAcquire("example-unwrap")
	defer mustRelease("example-unwrap", held)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := conn.Do(dlm.NewAcquire("example-unwrap", 60).Context(ctx)).Get()
	_, ok := errors.AsType[tarantool.ServerError](err)
	fmt.Println(ok)

	// Output:
	// true
}
