// Package lockflow drives the lock subcommand's flows: one bounded
// acquire attempt, the hold loop refreshing the lease, and the
// releases — the signal path of lock and the one-shot release
// subcommand. The flows write the outcome lines to stdout and
// everything else to stderr, and answer with the process exit code.
package lockflow

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/tarantool/go-tarantool/v3"

	"github.com/oleg-jukovec/go-dlm"
)

// sendBound is the per-attempt send budget: a transaction conflict
// re-sends the same request, three sends per attempt at most. A
// conflict after the third send is not a verdict: the one-shot flows
// report it as an environment failure, a hold-loop tick waits for the
// next one.
const sendBound = 3

// Sender is the send surface of the flows: one request in, one future
// out. A connection and a discovery pool's adapter both fit.
type Sender interface {
	Do(req tarantool.Request) tarantool.Future
}

// Input is one flow run: where the requests go, what the lock is, and
// where the lines are written. Ticks and Signals feed the hold loop;
// a nil channel simply never fires.
type Input struct {
	// Sender sends the library's request values.
	Sender Sender
	// Name is the lock name, passed to the library verbatim.
	Name string
	// TTL is the lease seconds of the lock subcommand.
	TTL uint64
	// Token is the token to fence with: the resume token of an
	// acquire, the holder's token of a release.
	Token string
	// Replicaset is the routed dlm replicaset, named in the locked
	// line.
	Replicaset string
	// Stdout carries exactly the outcome lines, one per event.
	Stdout io.Writer
	// Stderr carries progress and every error.
	Stderr io.Writer
	// Ticks feeds the hold loop its refresh moments.
	Ticks <-chan time.Time
	// StopTicks stops the tick source before a signal-path release.
	StopTicks func()
	// Signals carries SIGINT/SIGTERM for the hold loop and the
	// release window.
	Signals <-chan os.Signal
	// ReleaseWindow bounds the signal-path release: the loop context
	// is already canceled and the release must outlive it.
	ReleaseWindow time.Duration
}

// RefreshInterval is the hold loop's refresh period: a third of the
// lease, never below a second.
func RefreshInterval(ttl uint64) time.Duration {
	third := ttl / 3
	if third < 1 {
		return time.Second
	}
	if third > uint64(math.MaxInt64/int64(time.Second)) {
		return time.Duration(math.MaxInt64)
	}
	return time.Duration(third) * time.Second
}

// Run executes the lock subcommand: one acquire attempt, then the
// hold loop refreshing the lease until a signal or a loss ends it;
// the signal path releases on a fresh context. The return value is
// the process exit code.
func Run(ctx context.Context, in Input) int {
	loopCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	token, err := Acquire(loopCtx, in.Sender, in.Name, in.TTL, in.Token)
	if err != nil {
		if errors.Is(err, dlm.ErrInUse) {
			_, _ = fmt.Fprintln(in.Stdout, "in use")
			return 1
		}
		report(in.Stderr, err)
		return 2
	}
	_, _ = fmt.Fprintf(in.Stdout, "locked %s token=%s replicaset=%s\n",
		in.Name, token, in.Replicaset)

	for {
		select {
		case <-in.Signals:
			cancel()
			return releaseOnLoopEnd(in, token)
		case <-loopCtx.Done():
			return releaseOnLoopEnd(in, token)
		case <-in.Ticks:
			if _, err := Acquire(loopCtx, in.Sender, in.Name, in.TTL, token); err != nil {
				if errors.Is(err, dlm.ErrStaleToken) {
					_, _ = fmt.Fprintf(in.Stdout, "lost %s\n", in.Name)
					return 1
				}
				report(in.Stderr, err)
			}
		}
	}
}

// ReleaseOnce executes the release subcommand: one bounded release
// with the given token. The return value is the process exit code.
func ReleaseOnce(ctx context.Context, in Input) int {
	if err := Release(ctx, in.Sender, in.Name, in.Token); err != nil {
		report(in.Stderr, err)
		return failedCode(err)
	}
	_, _ = fmt.Fprintln(in.Stdout, "released")
	return 0
}

// Acquire sends one acquire attempt: the token, when set, fences with
// it and refreshes a lock it already holds. A transaction conflict
// re-sends the same request, three sends per attempt at most.
func Acquire(ctx context.Context, s Sender, name string, ttl uint64, token string) (string, error) {
	req := dlm.NewAcquire(name, ttl).Context(ctx)
	if token != "" {
		req = req.Token(token)
	}
	var res dlm.AcquireResult
	if err := sendAttempt(s, req, &res, "acquire"); err != nil {
		return "", err
	}
	return res.Token, nil
}

// Release sends one release with the token. A transaction conflict
// re-sends the same request, three sends per attempt at most.
func Release(ctx context.Context, s Sender, name, token string) error {
	req := dlm.NewRelease(name).Token(token).Context(ctx)
	return sendAttempt(s, req, nil, "release")
}

// sendAttempt sends req and decodes the answer into res, nil for a
// request with no useful answer, re-sending on a transaction conflict
// up to sendBound sends per attempt. The verb names the request in
// the errors it reports.
func sendAttempt(s Sender, req tarantool.Request, res any, verb string) error {
	var err error
	for range sendBound {
		if res == nil {
			_, err = s.Do(req).Get()
		} else {
			err = s.Do(req).GetTyped(res)
		}
		if !errors.Is(err, dlm.ErrTransactionConflict) {
			break
		}
	}
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	return nil
}

// releaseOnLoopEnd stops the tick source and releases on a fresh
// short context: the loop context is already canceled and must not
// carry the request, the release has to outlive that cancel to reach
// the server. A second signal during the window exits at once, the
// release skipped.
func releaseOnLoopEnd(in Input, token string) int {
	if in.StopTicks != nil {
		in.StopTicks()
	}
	ctx, cancel := context.WithTimeout(context.Background(), in.ReleaseWindow)
	defer cancel()

	done := make(chan error, 1)
	go func() {
		done <- Release(ctx, in.Sender, in.Name, token)
	}()
	select {
	case err := <-done:
		if err != nil {
			report(in.Stderr, err)
			return failedCode(err)
		}
		_, _ = fmt.Fprintln(in.Stdout, "released")
		return 0
	case <-in.Signals:
		_, _ = fmt.Fprintln(in.Stderr, "go-dlm: interrupted, the release is skipped")
		return 2
	}
}

// failedCode maps a failed send to the exit code: a transaction
// conflict that survived the re-sends is not a verdict, a server
// verdict is one, everything else is environment.
func failedCode(err error) int {
	if errors.Is(err, dlm.ErrTransactionConflict) {
		return 2
	}
	if _, ok := errors.AsType[*dlm.Error](err); ok {
		return 1
	}
	return 2
}

// report prints a failure to stderr.
func report(w io.Writer, err error) {
	_, _ = fmt.Fprintf(w, "go-dlm: %v\n", err)
}
