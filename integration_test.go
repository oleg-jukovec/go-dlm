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
	"regexp"
	"strconv"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/tarantool/go-tarantool/v3/test_helpers"

	"github.com/oleg-jukovec/go-dlm"
)

// The suite runs a real Tarantool with the dlm role: it copies the
// rock the deps gate installed into a private tree, boots a
// single-instance cluster in the go-tarantool test_helpers style and
// stops the instance on exit. Without tarantool on PATH the suite
// skips; a present but broken environment fails loudly.
const (
	instanceName = "solo"
	userName     = "app_user"
	userPassword = "secret"
	versionFloor = "3.3.1"
	grantProbe   = "go-dlm-grants-probe"

	readyRetries   = 100
	retryTimeout   = 100 * time.Millisecond
	connectTimeout = 10 * time.Second
)

var errSkipSuite = errors.New("no cluster prerequisites")

var (
	conn          *tarantool.Connection
	instance      *test_helpers.TarantoolInstance
	instanceReady bool
	provisionDir  string
	instanceAddr  string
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
	if _, err := exec.LookPath("tarantool"); err != nil {
		return fmt.Errorf("%w: tarantool is not on PATH", errSkipSuite)
	}
	if err := checkTarantoolVersion(); err != nil {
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
	instanceAddr = addr
	configPath, err := writeConfig(addr)
	if err != nil {
		return err
	}

	dialer := tarantool.NetDialer{
		Address:  addr,
		User:     userName,
		Password: userPassword,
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

	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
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
// floor can lag it — app_user authenticates while execute on the dlm
// functions is still denied. The probe takes and releases one lock,
// retrying the boot race within the helper's retry budget; any other
// probe failure fails loudly at once.
func waitGrants() error {
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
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
// worth waiting out — the server answering access denied while the
// config's privilege section is not in effect yet. Any other
// failure — another server error, a transport drop, an expired or
// cancelled context, a decode failure — is a broken environment the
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

func checkTarantoolVersion() error {
	out, err := exec.Command("tarantool", "--version").Output()
	if err != nil {
		return fmt.Errorf("read the tarantool version: %w", err)
	}
	first, _, _ := strings.Cut(string(out), "\n")
	m := regexp.MustCompile(`Tarantool (\d+)\.(\d+)\.(\d+)`).FindStringSubmatch(first)
	if m == nil {
		return fmt.Errorf("cannot parse the tarantool version from %q", first)
	}
	version := make([]int, 3)
	for i := range 3 {
		if version[i], err = strconv.Atoi(m[i+1]); err != nil {
			return fmt.Errorf("cannot parse the tarantool version from %q", first)
		}
	}
	floor := make([]int, 3)
	for i := range 3 {
		if floor[i], err = strconv.Atoi(strings.SplitN(versionFloor, ".", 4)[i]); err != nil {
			return fmt.Errorf("bad version floor %q", versionFloor)
		}
	}
	for i := range 3 {
		if version[i] != floor[i] {
			if version[i] < floor[i] {
				return fmt.Errorf("tarantool %q is older than the %s floor", first, versionFloor)
			}
			break
		}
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

// doCtx bounds one request's lifetime.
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
	if !errors.As(err, &serr) {
		t.Fatalf("error %v is not a server error", err)
	}
	if serr.ExtendedInfo == nil {
		t.Fatalf("error %v carries no extended info", err)
	}
	if kind := serr.ExtendedInfo.Type; strings.HasPrefix(kind, "DLM_") {
		return kind
	}
	if kind, ok := serr.ExtendedInfo.Fields["custom_type"].(string); ok {
		return kind
	}
	t.Fatalf("error %v carries no DLM kind", err)
	return ""
}

// assertMirrored checks the mirrored answer's shape: a *dlm.Error
// instance with the kind's pair and a non-empty server message,
// keeping the connector's server error in the chain.
func assertMirrored(t *testing.T, err error, kind *dlm.Error) {
	t.Helper()
	var mirrored *dlm.Error
	if !errors.As(err, &mirrored) {
		t.Fatalf("error %v carries no mirrored dlm.Error", err)
	}
	if mirrored.Type != kind.Type || mirrored.Code != kind.Code {
		t.Fatalf("mirrored error = %v, want the %s pair", mirrored, kind.Type)
	}
	if mirrored.Msg == "" {
		t.Fatalf("mirrored error = %v, want a non-empty server message", mirrored)
	}
	if _, ok := errors.AsType[tarantool.ServerError](err); !ok {
		t.Fatalf("error %v does not keep the connector's server error in the chain", err)
	}
}

// acquire runs a tokenless acquire and answers the granted token.
func acquire(t *testing.T, c *tarantool.Connection, name string) string {
	t.Helper()
	var res dlm.AcquireResult
	if err := c.Do(dlm.NewAcquire(name, 60).Context(doCtx(t))).GetTyped(&res); err != nil {
		t.Fatalf("acquire %q failed: %v", name, err)
	}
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
			if got := grantsPending(tc.err); got != tc.want {
				t.Fatalf("grantsPending(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestAcquireGrant(t *testing.T) {
	c := suiteConn(t)
	token := acquire(t, c, lockName(t))
	if token == "" {
		t.Fatal("acquire answered an empty token")
	}
}

func TestAcquireRefresh(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	held := acquire(t, c, name)

	var refreshed dlm.AcquireResult
	req := dlm.NewAcquire(name, 60).Token(held).Context(doCtx(t))
	if err := c.Do(req).GetTyped(&refreshed); err != nil {
		t.Fatalf("refresh failed: %v", err)
	}
	if refreshed.Token != held {
		t.Fatalf("refresh answered token %q, want the held %q", refreshed.Token, held)
	}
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
	if err == nil {
		t.Fatal("conflicting acquire succeeded, want DLM_IN_USE")
	}
	if kind := dlmKind(t, err); kind != "DLM_IN_USE" {
		t.Fatalf("conflicting acquire answered %q, want DLM_IN_USE", kind)
	}
	if !errors.Is(err, dlm.ErrInUse) {
		t.Fatalf("conflicting acquire error = %v, want errors.Is(err, dlm.ErrInUse)", err)
	}
	assertMirrored(t, err, dlm.ErrInUse)
	if elapsed > immediateMax {
		t.Fatalf("conflicting acquire took %v, want at most %v", elapsed, immediateMax)
	}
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
		if _, err := c.Do(req).Get(); err != nil {
			t.Errorf("release failed: %v", err)
		}
	}()

	var waited dlm.AcquireResult
	req := dlm.NewAcquire(name, 60).Token("waiter").Timeout(conflictWait).Context(doCtx(t))
	err := c.Do(req).GetTyped(&waited)
	<-released
	if err != nil {
		t.Fatalf("waiting acquire failed: %v", err)
	}
	if waited.Token != "waiter" {
		t.Fatalf("waiting acquire answered token %q, want the carried %q", waited.Token, "waiter")
	}
}

func TestReleaseThenFreshAcquire(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	held := acquire(t, c, name)

	req := dlm.NewRelease(name).Token(held).Context(doCtx(t))
	if _, err := c.Do(req).Get(); err != nil {
		t.Fatalf("release failed: %v", err)
	}

	fresh := acquire(t, c, name)
	if fresh == held {
		t.Fatalf("fresh acquire answered the stale token %q", held)
	}
}

func TestReleaseForeignToken(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	acquire(t, c, name)

	req := dlm.NewRelease(name).Token("intruder").Context(doCtx(t))
	_, err := c.Do(req).Get()
	if err == nil {
		t.Fatal("foreign-token release succeeded, want DLM_STALE_TOKEN")
	}
	if kind := dlmKind(t, err); kind != "DLM_STALE_TOKEN" {
		t.Fatalf("foreign-token release answered %q, want DLM_STALE_TOKEN", kind)
	}
	if !errors.Is(err, dlm.ErrStaleToken) {
		t.Fatalf("foreign-token release error = %v, want errors.Is(err, dlm.ErrStaleToken)", err)
	}
	assertMirrored(t, err, dlm.ErrStaleToken)
}

func TestReleaseNotFound(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)

	req := dlm.NewRelease(name).Token("intruder").Context(doCtx(t))
	_, err := c.Do(req).Get()
	if err == nil {
		t.Fatal("release of an absent lock succeeded, want DLM_NOT_FOUND")
	}
	if kind := dlmKind(t, err); kind != "DLM_NOT_FOUND" {
		t.Fatalf("release of an absent lock answered %q, want DLM_NOT_FOUND", kind)
	}
	if !errors.Is(err, dlm.ErrNotFound) {
		t.Fatalf("release of an absent lock error = %v, want errors.Is(err, dlm.ErrNotFound)", err)
	}
	assertMirrored(t, err, dlm.ErrNotFound)
}

func TestReleaseNullToken(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)
	acquire(t, c, name)

	req := dlm.NewRelease(name).Context(doCtx(t))
	if _, err := c.Do(req).Get(); err == nil {
		t.Fatal("tokenless release succeeded, want DLM_STALE_TOKEN")
	} else if kind := dlmKind(t, err); kind != "DLM_STALE_TOKEN" {
		t.Fatalf("tokenless release answered %q, want DLM_STALE_TOKEN", kind)
	}
}

func TestUntypedAnswers(t *testing.T) {
	c := suiteConn(t)
	name := lockName(t)

	acquireVals, err := c.Do(dlm.NewAcquire(name, 60).Context(doCtx(t))).Get()
	if err != nil {
		t.Fatalf("acquire failed: %v", err)
	}
	if len(acquireVals) != 1 {
		t.Fatalf("acquire answered %d values, want one", len(acquireVals))
	}
	answer, ok := acquireVals[0].(map[any]any)
	if !ok {
		t.Fatalf("acquire answered %T, want map[any]any", acquireVals[0])
	}
	token, ok := answer["token"].(string)
	if !ok || token == "" {
		t.Fatalf("acquire answer %v carries no token", answer)
	}

	releaseVals, err := c.Do(dlm.NewRelease(name).Token(token).Context(doCtx(t))).Get()
	if err != nil {
		t.Fatalf("release failed: %v", err)
	}
	if len(releaseVals) != 1 {
		t.Fatalf("release answered %d values, want one", len(releaseVals))
	}
	if releaseVals[0] != nil {
		t.Fatalf("release answered %v, want nil", releaseVals[0])
	}
}
