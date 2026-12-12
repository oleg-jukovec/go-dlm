// Command go-dlm demonstrates the dlm library against a real
// cluster: it reads a Tarantool 3 cluster config file, discovers the
// dlm replicasets it declares and takes lock names to the replicaset
// the routing rule picks — the names sorted ascending, the fnv1a-32
// of the name modulo their count.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/cluster"
	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/lockflow"
	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/router"
)

const (
	defaultUser     = "app_user"
	defaultPassword = "secret"
	defaultTTL      = 60

	// releaseWindow bounds the signal-path release: the hold loop's
	// context is already canceled and the release must outlive it.
	releaseWindow = 5 * time.Second
)

const usage = `Usage:
  go-dlm --config <path> [--user <name>] [--password <pass>] [--token <token>] [--ttl <seconds>] lock <name>
  go-dlm --config <path> [--user <name>] [--password <pass>] --token <token> release <name>

Reads the Tarantool 3 cluster config, discovers the dlm replicasets
and routes every lock name to one of them: the names sorted ascending,
the fnv1a-32 of the name modulo their count.

Commands:
  lock     try the lock, then hold and refresh it; SIGINT/SIGTERM undo it
  release  undo the lock with --token

Exit codes:
  0  the asked-for outcome happened
  1  the server answered that the outcome did not happen
  2  usage, environment or transport failure
`

func main() {
	os.Exit(Run(os.Args[1:], os.Stdout, os.Stderr))
}

// Run parses the flags, boots the dlm pools of the config and
// dispatches the subcommand; the return value is the process exit
// code.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("go-dlm", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { _, _ = fmt.Fprint(stderr, usage) }
	config := fs.String("config", "", "path to the Tarantool 3 cluster config file")
	user := fs.String("user", defaultUser, "IPROTO user")
	password := fs.String("password", defaultPassword, "IPROTO password")
	token := fs.String("token", "", "token to fence with")
	ttl := fs.Uint("ttl", defaultTTL, "lease seconds for lock")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	subcommand, name := fs.Arg(0), fs.Arg(1)
	if *config == "" || fs.NArg() != 2 ||
		(subcommand != "lock" && subcommand != "release") {
		_, _ = fmt.Fprint(stderr, usage)
		return 2
	}
	tokenSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "token" {
			tokenSet = true
		}
	})
	if tokenSet && *token == "" {
		_, _ = fmt.Fprintln(stderr, "go-dlm: the --token flag must not be empty")
		return 2
	}
	switch subcommand {
	case "lock":
		if *ttl < 1 {
			_, _ = fmt.Fprintln(stderr, "go-dlm: the --ttl flag must be at least 1 second")
			return 2
		}
	case "release":
		if !tokenSet {
			_, _ = fmt.Fprintln(stderr, "go-dlm: the release subcommand requires --token")
			return 2
		}
	}

	pools, err := cluster.New(context.Background(), *config, *user, *password)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "go-dlm: %v\n", err)
		return 2
	}
	defer pools.Close()

	names := pools.Names()
	replicaset := names[router.Index(names, name)]
	sender, err := pools.Sender(replicaset)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "go-dlm: %v\n", err)
		return 2
	}

	in := lockflow.Input{
		Sender:        sender,
		Name:          name,
		Replicaset:    replicaset,
		Token:         *token,
		Stdout:        stdout,
		Stderr:        stderr,
		ReleaseWindow: releaseWindow,
	}
	switch subcommand {
	case "lock":
		return runLock(in, uint64(*ttl))
	case "release":
		return lockflow.ReleaseOnce(context.Background(), in)
	}
	return 2
}

// runLock wires the hold loop's tick source and the signal channel
// and runs the lock flow.
func runLock(in lockflow.Input, ttl uint64) int {
	in.TTL = ttl
	ticker := time.NewTicker(lockflow.RefreshInterval(ttl))
	defer ticker.Stop()
	in.Ticks = ticker.C
	in.StopTicks = ticker.Stop

	signals := make(chan os.Signal, 2)
	defer signal.Stop(signals)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM)
	in.Signals = signals

	return lockflow.Run(context.Background(), in)
}
