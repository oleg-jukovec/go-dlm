//go:build integration

package dlm_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/tarantool/go-tarantool/v3/test_helpers"

	"github.com/oleg-jukovec/go-dlm"
)

// The suite runs a real Tarantool with the dlm role. The go-tarantool
// test_helpers package owns the instance: it reads the server version,
// starts the process, waits for it to answer and tears it down with
// its working tree. The suite keeps only what the role adds - the rock
// copy, the instance config and the grants probe - and shares one
// dialer with the examples. Without a tarantool to run the suite
// skips; a present but broken environment fails loudly.
const (
	instanceName = "solo"
	userName     = "app_user"
	userPassword = "secret"
	grantProbe   = "go-dlm-grants-probe"

	readyRetries = 100
	retryTimeout = 100 * time.Millisecond
)

// The floor of the server contract the role answers, spelled out for
// test_helpers.IsTarantoolVersionLess.
const (
	floorMajor = 3
	floorMinor = 3
	floorPatch = 1
)

var errSkipSuite = errors.New("no cluster prerequisites")

var (
	conn          *tarantool.Connection
	instance      *test_helpers.TarantoolInstance
	instanceReady bool
	provisionDir  string

	// dialer reaches the booted instance: the harness connects with it
	// and the examples show it to the reader.
	dialer tarantool.NetDialer
)

func TestMain(m *testing.M) {
	_ = os.Unsetenv("TT_APP_NAME")
	_ = os.Unsetenv("TT_INSTANCE_NAME")

	code := 1
	err := bootstrap()
	switch {
	case err == nil:
		code = m.Run()
	case errors.Is(err, errSkipSuite):
		fmt.Println(err)
		os.Exit(0)
	default:
		fmt.Printf("integration suite bootstrap failed: %v\n", err)
	}
	shutdown()
	os.Exit(code)
}

func bootstrap() error {
	if err := checkTarantool(); err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "go-dlm-integration-")
	if err != nil {
		return fmt.Errorf("create the provisioning dir: %w", err)
	}
	provisionDir = dir

	if err := copyRock(); err != nil {
		return err
	}

	addr, err := freeAddress()
	if err != nil {
		return fmt.Errorf("pick a free address: %w", err)
	}
	dialer = tarantool.NetDialer{Address: addr, User: userName, Password: userPassword}
	configPath, err := writeConfig(addr)
	if err != nil {
		return err
	}

	instance, err = test_helpers.StartTarantool(test_helpers.StartOpts{
		ConfigFile:   configPath,
		InstanceName: instanceName,
		WorkDir:      provisionDir,
		Dialer:       dialer,
		ConnectRetry: readyRetries,
		RetryTimeout: retryTimeout,
	})
	if err != nil {
		return fmt.Errorf("start the dlm instance: %w", err)
	}
	instanceReady = true

	ctx, cancel := test_helpers.GetConnectContext()
	defer cancel()
	conn, err = tarantool.Connect(ctx, dialer, tarantool.Opts{})
	if err != nil {
		return fmt.Errorf("connect to the dlm instance: %w", err)
	}
	return waitGrants()
}

func shutdown() {
	if conn != nil {
		_ = conn.Close()
	}
	if instanceReady && instance != nil {
		test_helpers.StopTarantoolWithCleanup(instance)
		instanceReady = false
	} else if provisionDir != "" {
		_ = os.RemoveAll(provisionDir)
	}
}

// waitGrants holds the bootstrap open until the config's grants are in
// effect: the helper's readiness is a successful authenticated connect
// and proves nothing about the privilege section, which on the version
// floor can lag it - app_user authenticates while execute on the dlm
// functions is still denied. The probe takes and releases one lock,
// retrying the boot race within the helper's retry budget; any other
// probe failure fails loudly at once.
func waitGrants() error {
	budget := time.Duration(readyRetries) * retryTimeout
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	probe := dlm.NewAcquire(grantProbe, 1).Context(ctx)
	var last error
	for range readyRetries {
		var res dlm.AcquireResult
		if err := conn.Do(probe).GetTyped(&res); err != nil {
			if !grantsPending(err) {
				return fmt.Errorf("probe the dlm grants: %w", err)
			}
			last = err
			time.Sleep(retryTimeout)
			continue
		}
		release := dlm.NewRelease(grantProbe).Token(res.Token).Context(ctx)
		if _, err := conn.Do(release).Get(); err != nil {
			return fmt.Errorf("release the grant probe: %w", err)
		}
		return nil
	}
	return fmt.Errorf("the dlm grants are not in effect after %d probes: %w", readyRetries, last)
}

// grantsPending reports whether a failed probe is the boot race
// worth waiting out - the server answering access denied while the
// config's privilege section is not in effect yet. Any other
// failure - another server error, a transport drop, an expired or
// cancelled context, a decode failure - is a broken environment the
// probe cannot fix by waiting, and is not pending.
func grantsPending(err error) bool {
	if serr, ok := errors.AsType[tarantool.ServerError](err); ok {
		return serr.Code == iproto.ER_ACCESS_DENIED
	}
	return false
}

// copyRock copies the dlm rock tree the deps gate installs at the
// repository root into the instance tree: tarantool resolves the
// roles against .rocks in its working directory.
func copyRock() error {
	dst := filepath.Join(provisionDir, ".rocks")
	if err := os.CopyFS(dst, os.DirFS(".rocks")); err != nil {
		return fmt.Errorf("copy the dlm rock (installed by make deps): %w", err)
	}
	return nil
}

// writeConfig renders the testdata/config.yml.template into the
// provisioning dir and returns the rendered file's path.
func writeConfig(addr string) (string, error) {
	tmpl, err := template.ParseFiles(filepath.Join("testdata", "config.yml.template"))
	if err != nil {
		return "", fmt.Errorf("parse the instance config template: %w", err)
	}
	data := struct {
		User     string
		Password string
		Instance string
		Listen   string
	}{userName, userPassword, instanceName, addr}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return "", fmt.Errorf("render the instance config: %w", err)
	}
	path := filepath.Join(provisionDir, "config.yml")
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("write the instance config: %w", err)
	}
	return path, nil
}

// checkTarantool gates the suite on the server the role needs, reading
// the version through test_helpers so the check is the one go-tarantool
// itself makes - the TARANTOOL_BIN override and its retry budget
// included, hence the few seconds a machine without a binary spends
// before the skip. A binary to run is a prerequisite: without one the
// suite skips. An older server is a contract the role cannot answer, so
// it fails loudly.
func checkTarantool() error {
	less, err := test_helpers.IsTarantoolVersionLess(floorMajor, floorMinor, floorPatch)
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w: no tarantool to run", errSkipSuite)
	}
	if err != nil {
		return fmt.Errorf("read the tarantool version: %w", err)
	}
	if less {
		return fmt.Errorf("tarantool is older than the %d.%d.%d floor",
			floorMajor, floorMinor, floorPatch)
	}
	return nil
}

func freeAddress() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listen on a free port: %w", err)
	}
	defer func() { _ = listener.Close() }()
	return listener.Addr().String(), nil
}

func suiteConn(t *testing.T) *tarantool.Connection {
	t.Helper()
	return conn
}

// The server answers a conflicting no-timeout acquire at once and
// repeats a waiting acquire's decision at most once every 0.1s, so
// the bands below leave a wide margin over the server's own pacing.
const (
	conflictWait = 5 * time.Second
	releaseDelay = 300 * time.Millisecond
	immediateMax = 2 * time.Second
	opDeadline   = 10 * time.Second
)

var lockSeq int

// lockName returns a lock name unique within the suite run.
func lockName(t *testing.T) string {
	t.Helper()
	lockSeq++
	sanitize := strings.NewReplacer("/", "_", " ", "_")
	return fmt.Sprintf("go-dlm-%s-%d", sanitize.Replace(t.Name()), lockSeq)
}

func doCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), opDeadline)
	t.Cleanup(cancel)
	return ctx
}

// dlmKind extracts the DLM error kind from a server error. Releases
// carry the kind in the extended type; newer builds wrap unregistered
// custom types as CustomError and move the kind into the fields.
func dlmKind(t *testing.T, err error) string {
	t.Helper()
	var serr tarantool.ServerError
	require.ErrorAs(t, err, &serr, "want a server error")
	require.NotNil(t, serr.ExtendedInfo, "want the extended info")
	if kind := serr.ExtendedInfo.Type; strings.HasPrefix(kind, "DLM_") {
		return kind
	}
	if kind, ok := serr.ExtendedInfo.Fields["custom_type"].(string); ok {
		return kind
	}
	require.FailNow(t, "the error carries no DLM kind")
	return ""
}

// assertMirrored checks the mirrored answer's shape: a *dlm.Error
// instance with the kind's pair and a non-empty server message,
// keeping the connector's server error in the chain.
func assertMirrored(t *testing.T, err error, kind *dlm.Error) {
	t.Helper()
	var mirrored *dlm.Error
	require.ErrorAs(t, err, &mirrored, "want a mirrored dlm.Error")
	require.Equal(t, kind.Type, mirrored.Type, "want the kind's type")
	require.Equal(t, kind.Code, mirrored.Code, "want the kind's code")
	require.NotEmpty(t, mirrored.Msg, "want a non-empty server message")
	_, ok := errors.AsType[tarantool.ServerError](err)
	require.True(t, ok, "the error keeps the connector's server error in the chain")
}

// assertNotRepeatable reaches the mirrored answer with errors.As and
// checks the answer is not repeatable: the verdicts under test ask
// for a remedy, not a re-send.
func assertNotRepeatable(t *testing.T, err error) {
	t.Helper()
	var mirrored *dlm.Error
	require.ErrorAs(t, err, &mirrored, "want a mirrored dlm.Error")
	require.False(t, mirrored.IsRepeatable(), "want a verdict, not a repeatable lost attempt")
}

// acquire runs a tokenless acquire and answers the granted token.
func acquire(t *testing.T, c *tarantool.Connection, name string) string {
	t.Helper()
	var res dlm.AcquireResult
	err := c.Do(dlm.NewAcquire(name, 60).Context(doCtx(t))).GetTyped(&res)
	require.NoError(t, err, "acquire %q failed", name)
	return res.Token
}

func TestGrantsPending(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"access denied", tarantool.ServerError{Code: iproto.ER_ACCESS_DENIED}, true},
		{"foreign server error", tarantool.ServerError{Code: iproto.ER_NO_SUCH_PROC}, false},
		{"transport failure", tarantool.ErrConnectionClosed, false},
		{"context deadline exceeded", context.DeadlineExceeded, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, grantsPending(tc.err), "want the grantsPending verdict")
		})
	}
}

func TestAcquireGrant(t *testing.T) {
	c := suiteConn(t)
	token := acquire(t, c, lockName(t))
	require.NotEmpty(t, token, "want a granted token")
}

func TestAcquireRefresh(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	held := acquire(t, c, name)

	var refreshed dlm.AcquireResult
	req := dlm.NewAcquire(name, 60).Token(held).Context(doCtx(t))
	err := c.Do(req).GetTyped(&refreshed)
	require.NoError(t, err, "refresh the lease")
	require.Equal(t, held, refreshed.Token, "want the held token back")
}

func TestAcquireConflictImmediate(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	acquire(t, c, name)

	var unused dlm.AcquireResult
	req := dlm.NewAcquire(name, 60).Token("intruder").Context(doCtx(t))
	start := time.Now()
	err := c.Do(req).GetTyped(&unused)
	elapsed := time.Since(start)
	require.Error(t, err, "conflicting acquire succeeded, want DLM_IN_USE")
	require.Equal(t, "DLM_IN_USE", dlmKind(t, err), "want the in-use kind")
	require.ErrorIs(t, err, dlm.ErrInUse, "want the mirrored kind")
	assertMirrored(t, err, dlm.ErrInUse)
	assertNotRepeatable(t, err)
	require.LessOrEqual(t, elapsed, immediateMax, "want an immediate answer")
}

func TestAcquireWaitWins(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	held := acquire(t, c, name)

	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(releaseDelay)
		req := dlm.NewRelease(name).Token(held).Context(doCtx(t))
		_, err := c.Do(req).Get()
		assert.NoError(t, err, "release failed")
	}()

	var waited dlm.AcquireResult
	req := dlm.NewAcquire(name, 60).Token("waiter").Timeout(conflictWait).Context(doCtx(t))
	err := c.Do(req).GetTyped(&waited)
	<-released
	require.NoError(t, err, "the waiting acquire failed")
	require.Equal(t, "waiter", waited.Token, "want the carried token")
}

func TestReleaseThenFreshAcquire(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	held := acquire(t, c, name)

	req := dlm.NewRelease(name).Token(held).Context(doCtx(t))
	_, err := c.Do(req).Get()
	require.NoError(t, err, "release failed")

	fresh := acquire(t, c, name)
	require.NotEqual(t, held, fresh, "want a fresh token")
}

func TestReleaseForeignToken(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	acquire(t, c, name)

	req := dlm.NewRelease(name).Token("intruder").Context(doCtx(t))
	_, err := c.Do(req).Get()
	require.Error(t, err, "foreign-token release succeeded, want DLM_STALE_TOKEN")
	require.Equal(t, "DLM_STALE_TOKEN", dlmKind(t, err), "want the stale-token kind")
	require.ErrorIs(t, err, dlm.ErrStaleToken, "want the mirrored kind")
	assertMirrored(t, err, dlm.ErrStaleToken)
	assertNotRepeatable(t, err)
}

func TestReleaseNotFound(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)

	req := dlm.NewRelease(name).Token("intruder").Context(doCtx(t))
	_, err := c.Do(req).Get()
	require.Error(t, err, "release of an absent lock succeeded, want DLM_NOT_FOUND")
	require.Equal(t, "DLM_NOT_FOUND", dlmKind(t, err), "want the not-found kind")
	require.ErrorIs(t, err, dlm.ErrNotFound, "want the mirrored kind")
	assertMirrored(t, err, dlm.ErrNotFound)
	assertNotRepeatable(t, err)
}

func TestReleaseNullToken(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	acquire(t, c, name)

	req := dlm.NewRelease(name).Context(doCtx(t))
	_, err := c.Do(req).Get()
	require.Error(t, err, "tokenless release succeeded, want DLM_STALE_TOKEN")
	require.Equal(t, "DLM_STALE_TOKEN", dlmKind(t, err), "want the stale-token kind")
}

func TestUntypedAnswers(t *testing.T) {
	c := suiteConn(t)

	t.Run("acquire answer", func(t *testing.T) {
		name := lockName(t)
		acquireVals, err := c.Do(dlm.NewAcquire(name, 60).Context(doCtx(t))).Get()
		require.NoError(t, err, "acquire failed")
		require.Len(t, acquireVals, 1, "want one answer value")
		answer, ok := acquireVals[0].(map[any]any)
		require.True(t, ok, "want a map[any]any answer")
		token, ok := answer["token"].(string)
		require.True(t, ok, "want a string token entry")
		require.NotEmpty(t, token, "want a non-empty token")
	})

	t.Run("release answer", func(t *testing.T) {
		name := lockName(t)
		token := acquire(t, c, name)
		releaseVals, err := c.Do(dlm.NewRelease(name).Token(token).Context(doCtx(t))).Get()
		require.NoError(t, err, "release failed")
		require.Len(t, releaseVals, 1, "want one answer value")
		require.Nil(t, releaseVals[0], "want a nil answer")
	})
}

func TestConcurrentAcquireOutcomes(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)

	const (
		workers = 4
		rounds  = 25
		// The churn must finish well inside the bound: a deadline
		// outcome is a foreign error like any other.
		bound = 15 * time.Second
	)
	ctx, cancel := context.WithTimeout(context.Background(), bound)
	defer cancel()

	outcomes := make(chan error, workers*rounds)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range rounds {
				var res dlm.AcquireResult
				err := c.Do(dlm.NewAcquire(name, 60).Context(ctx)).GetTyped(&res)
				if err == nil {
					_, err = c.Do(dlm.NewRelease(name).Token(res.Token).Context(ctx)).Get()
				}
				outcomes <- err
			}
		})
	}
	wg.Wait()
	close(outcomes)

	granted := 0
	for err := range outcomes {
		switch {
		case err == nil:
			granted++
		case errors.Is(err, dlm.ErrInUse),
			errors.Is(err, dlm.ErrNotFound),
			errors.Is(err, dlm.ErrTransactionConflict):
		default:
			require.FailNow(t, "an outcome outside the allowed set", "%v", err)
		}
	}
	require.Positive(t, granted, "want the churn to grant the lock at least once")
}
