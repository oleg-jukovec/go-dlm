//go:build integration

package integration_test

import (
	"bufio"
	"bytes"
	"context"
	"hash/fnv"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// replicasetNames is the sorted list of the cluster's dlm
// replicasets: the canonical routing list the demo config declares.
var replicasetNames = []string{"replicaset-001", "replicaset-002"}

// cliDeadline bounds one finished CLI run.
const cliDeadline = 60 * time.Second

var lockSeq int

// lockName returns a lock name unique within the suite run.
func lockName(t *testing.T) string {
	t.Helper()
	lockSeq++
	sanitize := strings.NewReplacer("/", "_", " ", "_")
	return "e2e-" + sanitize.Replace(t.Name()) + "-" + strconv.Itoa(lockSeq)
}

// route computes the routing rule independently: the sorted names,
// the fnv1a-32 of the name modulo their count.
func route(name string) string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return replicasetNames[h.Sum32()%uint32(len(replicasetNames))]
}

// cliRun is one finished CLI run.
type cliRun struct {
	code   int
	stdout string
	stderr string
}

// runCLI runs the utility once to completion.
func runCLI(t *testing.T, args ...string) cliRun {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cliDeadline)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run()
	state := cmd.ProcessState
	require.NotNil(t, state, "the CLI run left no process state; stderr: %s", stderr.String())
	return cliRun{
		code:   state.ExitCode(),
		stdout: stdout.String(),
		stderr: stderr.String(),
	}
}

// cliArgs prefixes the global flags to a subcommand invocation.
func cliArgs(args ...string) []string {
	return append([]string{"--config", configPath}, args...)
}

// hold is a lock subcommand run in the background.
type hold struct {
	cmd     *exec.Cmd
	stderr  *bytes.Buffer
	lines   chan string
	drained []string
	done    chan struct{}
	once    sync.Once
}

// startHold starts the lock subcommand in the background; the holder
// is stopped at the test's cleanup.
func startHold(t *testing.T, name string, extra ...string) *hold {
	t.Helper()
	args := cliArgs(append(extra, "lock", name)...)
	cmd := exec.Command(binaryPath, args...)
	pipe, err := cmd.StdoutPipe()
	require.NoError(t, err, "open the holder's stdout")
	stderr := &bytes.Buffer{}
	cmd.Stderr = stderr
	require.NoError(t, cmd.Start(), "start the holder")

	h := &hold{
		cmd:    cmd,
		stderr: stderr,
		lines:  make(chan string, 16),
		done:   make(chan struct{}),
	}
	go func() {
		scanner := bufio.NewScanner(pipe)
		for scanner.Scan() {
			h.lines <- scanner.Text()
		}
		close(h.lines)
	}()
	go func() {
		_ = cmd.Wait()
		close(h.done)
	}()
	t.Cleanup(func() { h.stop(t) })
	return h
}

// locked waits for the locked line and returns its parts: the token
// and the replicaset the acquire landed on.
func (h *hold) locked(t *testing.T) (token, replicaset string) {
	t.Helper()
	line := h.line(t)
	const prefix = "locked "
	require.True(t, strings.HasPrefix(line, prefix),
		"want a locked line, got %q", line)
	rest := strings.TrimPrefix(line, prefix)
	name, rest, ok := strings.Cut(rest, " ")
	require.True(t, ok, "want the name in the locked line, got %q", line)
	_ = name
	tokenField, rest, ok := strings.Cut(rest, " ")
	require.True(t, ok, "want the token in the locked line, got %q", line)
	require.True(t, strings.HasPrefix(tokenField, "token="),
		"want the token field in the locked line, got %q", line)
	replicasetField, ok := strings.CutPrefix(rest, "replicaset=")
	require.True(t, ok, "want the replicaset field in the locked line, got %q", line)
	return strings.TrimPrefix(tokenField, "token="), replicasetField
}

// line waits for the next stdout line.
func (h *hold) line(t *testing.T) string {
	t.Helper()
	select {
	case got, ok := <-h.lines:
		require.True(t, ok, "the holder exited before the line; stderr: %s", h.stderr.String())
		return got
	case <-time.After(cliDeadline):
		t.Fatalf("no stdout line within %s; stderr: %s", cliDeadline, h.stderr.String())
		return ""
	}
}

// stop ends the holder with SIGTERM, collects the remaining lines and
// returns the exit code.
func (h *hold) stop(t *testing.T) int {
	t.Helper()
	h.once.Do(func() {
		if h.cmd.ProcessState == nil {
			_ = h.cmd.Process.Signal(syscall.SIGTERM)
		}
		for line := range h.lines {
			h.drained = append(h.drained, line)
		}
		<-h.done
	})
	return h.cmd.ProcessState.ExitCode()
}

// sig sends a signal without waiting for the exit.
func (h *hold) sig(t *testing.T, s os.Signal) {
	t.Helper()
	require.NoError(t, h.cmd.Process.Signal(s), "signal the holder")
}

// wait reaps the holder and returns the exit code.
func (h *hold) wait(t *testing.T) int {
	t.Helper()
	select {
	case <-h.done:
	case <-time.After(cliDeadline):
		t.Fatal("the holder did not exit")
	}
	return h.cmd.ProcessState.ExitCode()
}

// T1: the locked line names the replicaset the routing formula picks.
func TestRoutingPicksTheFormulaReplicaset(t *testing.T) {
	name := lockName(t)
	want := route(name)

	h := startHold(t, name)
	_, got := h.locked(t)
	require.Equal(t, want, got, "want the formula's replicaset")
	require.Equal(t, 0, h.stop(t), "want a clean release")
	require.Contains(t, h.drained, "released", "want the released line")
}

// T2: a conflicting lock of the held name is refused at once.
func TestExclusivity(t *testing.T) {
	name := lockName(t)

	h := startHold(t, name)
	h.locked(t)

	run := runCLI(t, cliArgs("lock", name)...)
	require.Equal(t, 1, run.code, "want the server-verdict exit code")
	require.Equal(t, "in use\n", run.stdout, "want the in-use line")

	require.Equal(t, 0, h.stop(t))
}

// T3: a name the formula maps to the other replicaset locks and
// releases while the first hold is alive.
func TestDomainsAreIndependent(t *testing.T) {
	heldName := lockName(t)
	otherName := ""
	for i := range 100 {
		candidate := lockName(t) + "-" + strconv.Itoa(i)
		if route(candidate) != route(heldName) {
			otherName = candidate
			break
		}
	}
	require.NotEmpty(t, otherName, "want a name for the other replicaset")
	require.NotEqual(t, route(otherName), route(heldName),
		"want a name the formula maps to the other replicaset")

	held := startHold(t, heldName)
	held.locked(t)

	other := startHold(t, otherName, "--token", "domain-token")
	_, otherReplicaset := other.locked(t)
	require.Equal(t, route(otherName), otherReplicaset,
		"want the other hold on its formula's replicaset")
	require.NotEqual(t, route(heldName), otherReplicaset,
		"want the two holds on different replicasets")

	release := runCLI(t, cliArgs("--token", "domain-token", "release", otherName)...)
	require.Equal(t, 0, release.code, "want the other domain's lock released: %s", release.stderr)
	require.Equal(t, "released\n", release.stdout)

	// The other holder's own release attempt finds the lock already
	// gone and answers 1; the first hold is unaffected.
	require.Equal(t, 1, other.stop(t), "want the other domain's hold ended")
	require.Equal(t, 0, held.stop(t), "want the first hold intact")
	require.Contains(t, held.drained, "released")
}

// T4: the hold outlives its original lease past two refresh ticks,
// the concurrent probes keep seeing the lock in use, and the release
// frees the name at once.
func TestRefreshHoldsPastTheLease(t *testing.T) {
	name := lockName(t)

	h := startHold(t, name, "--ttl", "3")
	h.locked(t)
	start := time.Now()

	// The probes at 3.3s and 4.3s run past the original 3s lease: a
	// lease no refresh kept would be free there.
	for _, delay := range []time.Duration{
		800 * time.Millisecond, 1800 * time.Millisecond,
		3300 * time.Millisecond, 4300 * time.Millisecond,
	} {
		if wait := delay - time.Since(start); wait > 0 {
			time.Sleep(wait)
		}
		run := runCLI(t, cliArgs("lock", name)...)
		require.Equal(t, 1, run.code, "want the probe refused at %s: %s", delay, run.stderr)
		require.Equal(t, "in use\n", run.stdout, "want the probe refused at %s", delay)
	}

	require.Equal(t, 0, h.stop(t), "want the release on SIGTERM")
	require.Contains(t, h.drained, "released")

	again := startHold(t, name)
	again.locked(t)
	require.Equal(t, 0, again.stop(t), "want the name to lock again at once")
}

// T5: a killed holder leaves the lock taken; the holder's token
// releases it, a foreign token does not.
func TestReleaseWithToken(t *testing.T) {
	name := lockName(t)

	h := startHold(t, name, "--token", "holder-token", "--ttl", "60")
	token, _ := h.locked(t)
	require.Equal(t, "holder-token", token,
		"want the locked line to carry the fencing token")
	h.sig(t, syscall.SIGKILL)
	require.Equal(t, -1, h.wait(t), "want the holder killed")

	release := runCLI(t, cliArgs("--token", "holder-token", "release", name)...)
	require.Equal(t, 0, release.code, "want the holder's token to release: %s", release.stderr)
	require.Equal(t, "released\n", release.stdout)

	foreign := runCLI(t, cliArgs("--token", "foreign-token", "release", name)...)
	require.Equal(t, 1, foreign.code, "want the foreign token refused")
	require.Empty(t, foreign.stdout, "want no outcome line")
	require.NotEmpty(t, foreign.stderr, "want the refusal on stderr")
}

// T6: a config without the dlm role is a usage error naming the
// config.
func TestNoDLMConfig(t *testing.T) {
	run := runCLI(t, "--config", nodlmPath, "lock", "foo")
	require.Equal(t, 2, run.code, "want the environment exit code")
	require.Contains(t, run.stderr, "no roles.dlm replicasets",
		"want the no-dlm message")
	require.Empty(t, run.stdout, "want no outcome line")
}
