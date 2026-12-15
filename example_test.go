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

// A complete round trip: connect to the dlm instance the test
// harness started, take a lock for a minute, release it with the
// granted token. The harness provides the address, user and
// password; a real deployment substitutes its own.
func Example() {
	client, err := tarantool.Connect(context.Background(), tarantool.NetDialer{
		Address:  instanceAddr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var granted dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-lock", 60).Context(ctx)).GetTyped(&granted); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}
	fmt.Println("acquired:", granted.Token != "")

	if _, err := client.Do(dlm.NewRelease("example-lock").Token(granted.Token).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}
	fmt.Println("released")

	// Output:
	// acquired: true
	// released
}

// The token that already holds the lock refreshes its lease:
// acquiring again with the held token is a refresh, not a conflict.
func ExampleAcquire_Token() {
	client, err := tarantool.Connect(context.Background(), tarantool.NetDialer{
		Address:  instanceAddr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var held dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-refresh", 60).Context(ctx)).GetTyped(&held); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}

	var renewed dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-refresh", 60).Token(held.Token).Context(ctx)).GetTyped(&renewed); err != nil {
		log.Printf("refresh the lease: %v", err)
		return
	}
	fmt.Println("lease renewed:", renewed.Token == held.Token)

	if _, err := client.Do(dlm.NewRelease("example-refresh").Token(held.Token).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}

	// Output:
	// lease renewed: true
}

// A conflicting acquire with a timeout waits for the lock to free;
// the holder keeps it, so the wait ends in the server's conflict
// answer, classified with errors.Is and inspected with errors.As.
func ExampleAcquire_Timeout() {
	client, err := tarantool.Connect(context.Background(), tarantool.NetDialer{
		Address:  instanceAddr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var held dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-busy", 60).Context(ctx)).GetTyped(&held); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}

	busy := dlm.NewAcquire("example-busy", 60).Token("someone-else").Timeout(time.Second).Context(ctx)
	_, err = client.Do(busy).Get()

	var kind *dlm.Error
	fmt.Println(errors.Is(err, dlm.ErrInUse), errors.As(err, &kind), kind.Type)

	// Output:
	// true true DLM_IN_USE
}

// Only the token that holds the lock can release it: a foreign
// token answers DLM_STALE_TOKEN.
func ExampleNewRelease() {
	client, err := tarantool.Connect(context.Background(), tarantool.NetDialer{
		Address:  instanceAddr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var held dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-release", 60).Context(ctx)).GetTyped(&held); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}

	_, err = client.Do(dlm.NewRelease("example-release").Token("someone-else").Context(ctx)).Get()
	fmt.Println("stale token:", errors.Is(err, dlm.ErrStaleToken))

	if _, err := client.Do(dlm.NewRelease("example-release").Token(held.Token).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}

	// Output:
	// stale token: true
}

// A transaction conflict answer is a lost attempt, not a lock
// verdict: the aborted transaction granted nothing. The caller
// classifies it with errors.Is and re-sends the request a bounded
// number of times, carrying the token it holds so a re-send
// converges on the refresh path; the client itself never retries.
func ExampleErrTransactionConflict() {
	client, err := tarantool.Connect(context.Background(), tarantool.NetDialer{
		Address:  instanceAddr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var held dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-conflict", 60).Context(ctx)).GetTyped(&held); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}

	const attempts = 3
	var renewed dlm.AcquireResult
	for range attempts {
		err = client.Do(dlm.NewAcquire("example-conflict", 60).Token(held.Token).Context(ctx)).GetTyped(&renewed)
		if !errors.Is(err, dlm.ErrTransactionConflict) {
			break
		}
	}
	switch {
	case err == nil:
		fmt.Println("lease renewed:", renewed.Token == held.Token)
	case errors.Is(err, dlm.ErrTransactionConflict):
		fmt.Println("the lock decision kept losing the race")
	default:
		log.Printf("refresh the lease: %v", err)
		return
	}

	if _, err := client.Do(dlm.NewRelease("example-conflict").Token(held.Token).Context(ctx)).Get(); err != nil {
		log.Printf("release the lock: %v", err)
		return
	}

	// Output:
	// lease renewed: true
}

// A conflicting acquire without a timeout answers DLM_IN_USE at
// once - a verdict, not a lost attempt. Only the transaction
// conflict is a repeatable answer: the check extracts the answer
// with errors.As and IsRepeatable tells the two apart.
func ExampleError_IsRepeatable() {
	client, err := tarantool.Connect(context.Background(), tarantool.NetDialer{
		Address:  instanceAddr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		log.Printf("connect to the dlm instance: %v", err)
		return
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var held dlm.AcquireResult
	if err := client.Do(dlm.NewAcquire("example-repeatable", 60).Context(ctx)).GetTyped(&held); err != nil {
		log.Printf("acquire the lock: %v", err)
		return
	}

	_, err = client.Do(dlm.NewAcquire("example-repeatable", 60).Token("someone-else").Context(ctx)).Get()

	if kind, ok := errors.AsType[*dlm.Error](err); ok {
		fmt.Println(kind.Type, kind.IsRepeatable())
	}

	// Output:
	// DLM_IN_USE false
}
