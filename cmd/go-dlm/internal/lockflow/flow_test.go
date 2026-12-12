package lockflow_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/oleg-jukovec/go-dlm"

	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/lockflow"
)

// kind mirrors one dlm kind: a *dlm.Error with the pair set, the way
// a real server answer arrives at the flows.
func kind(base *dlm.Error, msg string) error {
	return &dlm.Error{Type: base.Type, Code: base.Code, Msg: msg}
}

// answer scripts one send's outcome.
type answer func(req tarantool.Request) tarantool.Future

// granted answers an acquire with the holding token.
func granted(token string) answer {
	return func(req tarantool.Request) tarantool.Future {
		return answerFuture(req, func(enc *msgpack.Encoder) {
			_ = enc.EncodeArrayLen(1)
			_ = enc.EncodeMapLen(1)
			_ = enc.EncodeString("token")
			_ = enc.EncodeString(token)
		})
	}
}

// released answers a release with the server's NULL.
func released() answer {
	return func(req tarantool.Request) tarantool.Future {
		return answerFuture(req, func(enc *msgpack.Encoder) {
			_ = enc.EncodeArrayLen(1)
			_ = enc.EncodeNil()
		})
	}
}

// refused answers with an error, the way a mirrored server verdict or
// a transport failure arrives.
func refused(err error) answer {
	return func(req tarantool.Request) tarantool.Future {
		return tarantool.NewFutureWithErr(req, err)
	}
}

// answerFuture builds a successful CALL answer: the IPROTO body map
// carrying the encoded data.
func answerFuture(req tarantool.Request, data func(enc *msgpack.Encoder)) tarantool.Future {
	var buf bytes.Buffer
	enc := msgpack.NewEncoder(&buf)
	_ = enc.EncodeMapLen(1)
	_ = enc.EncodeUint(uint64(iproto.IPROTO_DATA))
	data(enc)
	fut, err := tarantool.NewFutureWithResponse(req, tarantool.Header{}, &buf)
	if err != nil {
		return tarantool.NewFutureWithErr(req, err)
	}
	return fut
}

// send is one recorded send: what the flows asked and under which
// context, with the context's state at send time.
type send struct {
	function string
	args     []any
	ctx      context.Context
	ctxErr   error
}

// fakeSender records every send and serves the scripted answers in
// order; an exhausted script refuses the send.
type fakeSender struct {
	mu       sync.Mutex
	sends    []send
	observed chan send
	script   []answer
}

func newFakeSender(script ...answer) *fakeSender {
	return &fakeSender{
		observed: make(chan send, 64),
		script:   script,
	}
}

func (f *fakeSender) Do(req tarantool.Request) tarantool.Future {
	rec := send{ctx: req.Ctx()}
	if rec.ctx != nil {
		rec.ctxErr = rec.ctx.Err()
	}
	function, args := decodeCall(req)
	rec.function = function
	rec.args = args

	f.mu.Lock()
	if len(f.script) > 0 {
		next := f.script[0]
		f.script = f.script[1:]
		f.mu.Unlock()
		f.sends = append(f.sends, rec)
		f.observed <- rec
		return next(req)
	}
	f.mu.Unlock()
	f.sends = append(f.sends, rec)
	f.observed <- rec
	return tarantool.NewFutureWithErr(req, errors.New("unexpected send"))
}

// recorded snapshots the sends so far.
func (f *fakeSender) recorded() []send {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]send(nil), f.sends...)
}

// decodeCall renders the request's full body encoding and reads the
// procedure name and its argument array back.
func decodeCall(req tarantool.Request) (string, []any) {
	var buf bytes.Buffer
	_ = req.Body(nil, msgpack.NewEncoder(&buf))
	dec := msgpack.NewDecoder(&buf)
	n, err := dec.DecodeMapLen()
	if err != nil {
		return "", nil
	}
	var function string
	var args []any
	for ; n > 0; n-- {
		key, err := dec.DecodeUint32()
		if err != nil {
			return "", nil
		}
		switch iproto.Key(key) {
		case iproto.IPROTO_FUNCTION_NAME:
			function, err = dec.DecodeString()
		case iproto.IPROTO_TUPLE:
			alen, lenErr := dec.DecodeArrayLen()
			if lenErr != nil {
				return "", nil
			}
			args = make([]any, 0, alen)
			for ; alen > 0; alen-- {
				v, valErr := dec.DecodeInterface()
				if valErr != nil {
					return "", nil
				}
				args = append(args, v)
			}
		default:
			err = dec.Skip()
		}
		if err != nil {
			return "", nil
		}
	}
	return function, args
}

// flowInput assembles an Input over a fake sender with the test's
// channels.
type harness struct {
	sender  *fakeSender
	stdout  bytes.Buffer
	stderr  bytes.Buffer
	ticks   chan time.Time
	signals chan os.Signal
}

func newHarness(script ...answer) *harness {
	return &harness{
		sender:  newFakeSender(script...),
		ticks:   make(chan time.Time),
		signals: make(chan os.Signal, 2),
	}
}

func (h *harness) input(name string) lockflow.Input {
	return lockflow.Input{
		Sender:        h.sender,
		Name:          name,
		TTL:           60,
		Replicaset:    "replicaset-001",
		Stdout:        &h.stdout,
		Stderr:        &h.stderr,
		Ticks:         h.ticks,
		StopTicks:     func() {},
		Signals:       h.signals,
		ReleaseWindow: time.Second,
	}
}

// waitSend waits for the next recorded send.
func (h *harness) waitSend(t *testing.T) send {
	t.Helper()
	select {
	case got := <-h.sender.observed:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("no send arrived")
		return send{}
	}
}

// asUint reads a decoded msgpack integer of any width.
func asUint(t *testing.T, v any) uint64 {
	t.Helper()
	switch n := v.(type) {
	case int8:
		return uint64(n)
	case int16:
		return uint64(n)
	case int32:
		return uint64(n)
	case int64:
		return uint64(n)
	case uint8:
		return uint64(n)
	case uint16:
		return uint64(n)
	case uint32:
		return uint64(n)
	case uint64:
		return n
	default:
		require.Failf(t, "not an integer", "%#v", v)
		return 0
	}
}

func TestRunInUse(t *testing.T) {
	t.Parallel()
	h := newHarness(refused(kind(dlm.ErrInUse, `lock "foo" is held`)))
	code := lockflow.Run(context.Background(), h.input("foo"))
	require.Equal(t, 1, code, "want the server-verdict exit code")
	require.Equal(t, "in use\n", h.stdout.String(), "want the in-use line")
	require.Empty(t, h.stderr.String(), "want nothing on stderr")
	require.Len(t, h.sender.recorded(), 1, "want nothing sent further")
}

func TestRunHoldsAndReleases(t *testing.T) {
	t.Parallel()
	h := newHarness(granted("held-token"), granted("held-token"), granted("held-token"), released())

	done := make(chan int, 1)
	go func() { done <- lockflow.Run(context.Background(), h.input("foo")) }()

	first := h.waitSend(t)
	require.Equal(t, "dlm.acquire", first.function)
	require.Len(t, first.args, 2, "want the tokenless acquire")
	require.Equal(t, "foo", first.args[0])
	require.Equal(t, uint64(60), asUint(t, first.args[1]))

	h.ticks <- time.Now()
	second := h.waitSend(t)
	require.Equal(t, "dlm.acquire", second.function)
	require.Len(t, second.args, 3, "want the refresh with the options map")
	require.Equal(t, "foo", second.args[0])
	require.Equal(t, uint64(60), asUint(t, second.args[1]))
	require.Equal(t, map[string]any{"token": "held-token"}, second.args[2],
		"want the refresh to carry the held token")

	h.ticks <- time.Now()
	third := h.waitSend(t)
	require.Equal(t, "dlm.acquire", third.function)

	h.signals <- syscall.SIGTERM
	release := h.waitSend(t)
	require.Equal(t, "dlm.release", release.function)
	require.Equal(t, []any{"foo", "held-token"}, release.args,
		"want the release to carry the held token")

	code := <-done
	require.Equal(t, 0, code)
	require.Equal(t, "locked foo token=held-token replicaset=replicaset-001\nreleased\n",
		h.stdout.String())
	require.Empty(t, h.stderr.String())

	sends := h.sender.recorded()
	require.NotEqual(t, sends[0].ctx, sends[len(sends)-1].ctx,
		"want the release on a context of its own")
	require.ErrorIs(t, sends[0].ctx.Err(), context.Canceled,
		"want the loop context canceled by the signal")
	require.NoError(t, sends[len(sends)-1].ctxErr,
		"want the release context alive when the send went out")
}

func TestRunLostLease(t *testing.T) {
	t.Parallel()
	h := newHarness(granted("held-token"), refused(kind(dlm.ErrStaleToken, "the token is not the holder")))

	done := make(chan int, 1)
	go func() { done <- lockflow.Run(context.Background(), h.input("foo")) }()

	h.waitSend(t)
	h.ticks <- time.Now()
	h.waitSend(t)

	code := <-done
	require.Equal(t, 1, code, "want the lost-lease exit code")
	require.Equal(t, "locked foo token=held-token replicaset=replicaset-001\nlost foo\n",
		h.stdout.String())
}

func TestRunTickFailureKeepsTicking(t *testing.T) {
	t.Parallel()
	h := newHarness(granted("held-token"), refused(errors.New("transport down")),
		granted("held-token"), released())

	done := make(chan int, 1)
	go func() { done <- lockflow.Run(context.Background(), h.input("foo")) }()

	h.waitSend(t)
	h.ticks <- time.Now()
	h.waitSend(t)
	h.ticks <- time.Now()
	h.waitSend(t)

	h.signals <- syscall.SIGINT
	h.waitSend(t)

	code := <-done
	require.Equal(t, 0, code, "want the signal-path release to succeed")
	require.Contains(t, h.stderr.String(), "transport down",
		"want the tick failure reported")
	require.Contains(t, h.stdout.String(), "released\n")
}

func TestRunConflictReSends(t *testing.T) {
	t.Parallel()
	conflict := refused(kind(dlm.ErrTransactionConflict, "transaction conflict"))
	h := newHarness(conflict, conflict, granted("third-try"), released())

	done := make(chan int, 1)
	go func() { done <- lockflow.Run(context.Background(), h.input("foo")) }()

	h.waitSend(t)
	h.waitSend(t)
	h.waitSend(t)

	h.signals <- syscall.SIGTERM
	h.waitSend(t)

	code := <-done
	require.Equal(t, 0, code)
	require.Contains(t, h.stdout.String(), "locked foo token=third-try")
	sends := h.sender.recorded()
	require.Len(t, sends, 4, "want three acquire sends and the release")
	require.Equal(t, "dlm.acquire", sends[0].function)
	require.Equal(t, "dlm.acquire", sends[1].function)
	require.Equal(t, "dlm.acquire", sends[2].function)
}

func TestRunConflictExhausted(t *testing.T) {
	t.Parallel()
	conflict := refused(kind(dlm.ErrTransactionConflict, "transaction conflict"))
	h := newHarness(conflict, conflict, conflict)
	code := lockflow.Run(context.Background(), h.input("foo"))
	require.Equal(t, 2, code, "want the environment exit code")
	require.Len(t, h.sender.recorded(), 3, "want exactly the three sends")
	require.Empty(t, h.stdout.String(), "want no outcome line")
	require.NotEmpty(t, h.stderr.String(), "want the failure reported")
}

func TestRunSecondSignalSkipsRelease(t *testing.T) {
	t.Parallel()
	h := newHarness(granted("held-token"), released())

	done := make(chan int, 1)
	go func() { done <- lockflow.Run(context.Background(), h.input("foo")) }()
	h.waitSend(t)

	h.signals <- syscall.SIGINT
	h.signals <- syscall.SIGTERM

	code := <-done
	require.Equal(t, 2, code, "want the second signal to skip the release")
	require.Contains(t, h.stderr.String(), "the release is skipped")
	require.NotContains(t, h.stdout.String(), "released")
}

func TestReleaseOnce(t *testing.T) {
	t.Parallel()
	t.Run("released", func(t *testing.T) {
		t.Parallel()
		h := newHarness(released())
		code := lockflow.ReleaseOnce(context.Background(), h.input("foo"))
		require.Equal(t, 0, code)
		require.Equal(t, "released\n", h.stdout.String())
		require.Empty(t, h.stderr.String())
	})
	t.Run("stale token", func(t *testing.T) {
		t.Parallel()
		h := newHarness(refused(kind(dlm.ErrStaleToken, "not the holder")))
		code := lockflow.ReleaseOnce(context.Background(), h.input("foo"))
		require.Equal(t, 1, code, "want the server-verdict exit code")
		require.Empty(t, h.stdout.String())
		require.NotEmpty(t, h.stderr.String())
	})
	t.Run("not found", func(t *testing.T) {
		t.Parallel()
		h := newHarness(refused(kind(dlm.ErrNotFound, "absent")))
		code := lockflow.ReleaseOnce(context.Background(), h.input("foo"))
		require.Equal(t, 1, code)
	})
	t.Run("conflict exhausted", func(t *testing.T) {
		t.Parallel()
		conflict := refused(kind(dlm.ErrTransactionConflict, "transaction conflict"))
		h := newHarness(conflict, conflict, conflict)
		code := lockflow.ReleaseOnce(context.Background(), h.input("foo"))
		require.Equal(t, 2, code, "want the environment exit code")
		require.Len(t, h.sender.recorded(), 3, "want exactly the three sends")
	})
}

func TestRefreshInterval(t *testing.T) {
	for _, tc := range []struct {
		ttl  uint64
		want time.Duration
	}{
		{1, time.Second},
		{2, time.Second},
		{3, time.Second},
		{4, time.Second},
		{6, 2 * time.Second},
		{60, 20 * time.Second},
		{61, 20 * time.Second},
	} {
		require.Equal(t, tc.want, lockflow.RefreshInterval(tc.ttl),
			"want a third of the lease, never below a second")
	}
	require.Positive(t, lockflow.RefreshInterval(^uint64(0)),
		"want a sane period for any ttl the flag accepts")
}

// The lib constraint checks stay visible here: the flows pass the
// name through verbatim and the library's client-side validation
// surfaces as a non-verdict failure.
func TestRunBadName(t *testing.T) {
	t.Parallel()
	h := newHarness()
	code := lockflow.Run(context.Background(), h.input(strings.Repeat("x", 256)))
	require.Equal(t, 2, code, "want the client-side validation exit code")
	require.NotEmpty(t, h.stderr.String())
	require.Empty(t, h.stdout.String())
}
