//go:build integration

// The e2e suite runs the built go-dlm utility against a real
// multi-replicaset dlm cluster: the suite boots the 2x3 cluster from
// a rendered template with free ports, waits for both replicasets to
// elect, and drives the CLI cases. Without tarantool on PATH the
// suite skips; a present but broken environment fails loudly.
package integration_test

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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/tarantool/go-tarantool/v3"
	"github.com/tarantool/go-tarantool/v3/test_helpers"

	"github.com/oleg-jukovec/go-dlm"
)

const (
	userName     = "app_user"
	userPassword = "secret"
	versionFloor = "3.3.1"

	bootDeadline    = 2 * time.Minute
	electionTimeout = 90 * time.Second
	buildTimeout    = 2 * time.Minute
	instanceRetries = 600
	instanceTimeout = 100 * time.Millisecond
)

var errSkipSuite = errors.New("no cluster prerequisites")

var (
	suiteDir   string
	binaryPath string
	configPath string
	nodlmPath  string
	instances  []*test_helpers.TarantoolInstance
	// instanceAddrs maps an instance name to its listen address.
	instanceAddrs = map[string]string{
		"storage-1": "",
		"storage-2": "",
		"storage-3": "",
		"storage-4": "",
		"storage-5": "",
		"storage-6": "",
	}
	// replicasetInstances maps a dlm replicaset to its instance
	// names.
	replicasetInstances = map[string][]string{
		"replicaset-001": {"storage-1", "storage-2", "storage-3"},
		"replicaset-002": {"storage-4", "storage-5", "storage-6"},
	}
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
		fmt.Printf("e2e suite bootstrap failed: %v\n", err)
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

	dir, err := os.MkdirTemp("", "go-dlm-e2e-")
	if err != nil {
		return fmt.Errorf("create the suite dir: %w", err)
	}
	suiteDir = dir

	configPath, instanceAddrs, err = renderClusterConfig()
	if err != nil {
		return err
	}
	nodlmPath, err = renderNoDLMConfig()
	if err != nil {
		return err
	}
	binaryPath, err = buildBinary()
	if err != nil {
		return err
	}
	if err := startCluster(); err != nil {
		return err
	}
	return waitElection()
}

func shutdown() {
	for _, instance := range slices.Backward(instances) {
		test_helpers.StopTarantoolWithCleanup(instance)
	}
	instances = nil
	if suiteDir != "" {
		_ = os.RemoveAll(suiteDir)
	}
}

// clusterTemplate is the rendered cluster config's data: one free
// address per instance.
type clusterTemplate struct {
	Password string
	Addr1    string
	Addr2    string
	Addr3    string
	Addr4    string
	Addr5    string
	Addr6    string
}

// renderClusterConfig renders the 2x3 cluster config with free
// addresses and returns its path along with the per-instance
// addresses.
func renderClusterConfig() (string, map[string]string, error) {
	addrs := make(map[string]string, len(instanceAddrs))
	data := clusterTemplate{Password: userPassword}
	for _, name := range []string{"storage-1", "storage-2", "storage-3",
		"storage-4", "storage-5", "storage-6"} {
		addr, err := freeAddress()
		if err != nil {
			return "", nil, fmt.Errorf("pick a free address for %s: %w", name, err)
		}
		addrs[name] = addr
	}
	data.Addr1 = addrs["storage-1"]
	data.Addr2 = addrs["storage-2"]
	data.Addr3 = addrs["storage-3"]
	data.Addr4 = addrs["storage-4"]
	data.Addr5 = addrs["storage-5"]
	data.Addr6 = addrs["storage-6"]

	path := filepath.Join(suiteDir, "cluster.yaml")
	if err := renderTemplate("cluster.yml.template", path, data); err != nil {
		return "", nil, err
	}
	return path, addrs, nil
}

// renderNoDLMConfig renders the config without the dlm role.
func renderNoDLMConfig() (string, error) {
	path := filepath.Join(suiteDir, "nodlm.yaml")
	err := renderTemplate("nodlm.yml.template", path, nil)
	return path, err
}

func renderTemplate(name, path string, data any) error {
	tmpl, err := template.ParseFiles(filepath.Join("testdata", name))
	if err != nil {
		return fmt.Errorf("parse the %s template: %w", name, err)
	}
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("render the %s template: %w", name, err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		return fmt.Errorf("write the %s render: %w", name, err)
	}
	return nil
}

// buildBinary builds the utility from the nested module and returns
// the binary's path.
func buildBinary() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	path := filepath.Join(suiteDir, "go-dlm")
	cmd := exec.CommandContext(ctx, "go", "build", "-o", path, ".")
	cmd.Dir = filepath.Join("..", "..", "cmd", "go-dlm")
	if out, err := cmd.CombinedOutput(); err != nil {
		wd, _ := os.Getwd()
		return "", fmt.Errorf("build the go-dlm binary (cwd %s): %w: %s", wd, err, out)
	}
	return path, nil
}

// startCluster boots the six instances of the config, all at once
// like a real cluster start: every instance needs its replicaset
// peers listening within the replication bootstrap window, and each
// instance runs in its own work directory with the dlm rock resolved
// in it.
func startCluster() error {
	names := []string{"storage-1", "storage-2", "storage-3",
		"storage-4", "storage-5", "storage-6"}
	type started struct {
		instance *test_helpers.TarantoolInstance
		err      error
	}
	results := make([]started, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Go(func() {
			workDir := filepath.Join(suiteDir, "work-"+name)
			if err := copyRock(workDir); err != nil {
				results[i] = started{err: err}
				return
			}
			instance, err := test_helpers.StartTarantool(test_helpers.StartOpts{
				ConfigFile:   configPath,
				InstanceName: name,
				WorkDir:      workDir,
				Dialer: tarantool.NetDialer{
					Address:  instanceAddrs[name],
					User:     userName,
					Password: userPassword,
				},
				ConnectRetry: instanceRetries,
				RetryTimeout: instanceTimeout,
			})
			results[i] = started{instance: instance, err: err}
		})
	}
	wg.Wait()
	for i, name := range names {
		if results[i].err != nil {
			return fmt.Errorf("start the instance %s: %w", name, results[i].err)
		}
		instances = append(instances, results[i].instance)
	}
	return nil
}

// waitElection holds the bootstrap open until both replicasets have
// an elected master serving the dlm calls: the helper's readiness is
// an authenticated connect and proves nothing about the election or
// the role's init.
func waitElection() error {
	for replicaset, names := range replicasetInstances {
		if err := waitMaster(replicaset, names); err != nil {
			return err
		}
	}
	return nil
}

func waitMaster(replicaset string, names []string) error {
	probe := "e2e-probe-" + replicaset
	deadline := time.Now().Add(electionTimeout)
	var last error
	for time.Now().Before(deadline) {
		for _, name := range names {
			err := probeLock(instanceAddrs[name], probe)
			if err == nil {
				return nil
			}
			last = err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return fmt.Errorf("the replicaset %s elected no master within %s: %w",
		replicaset, electionTimeout, last)
}

// probeLock takes and releases one lock over a private connection:
// only the elected read-write master grants it.
func probeLock(addr, name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	conn, err := tarantool.Connect(ctx, tarantool.NetDialer{
		Address:  addr,
		User:     userName,
		Password: userPassword,
	}, tarantool.Opts{})
	if err != nil {
		return fmt.Errorf("connect to %s: %w", addr, err)
	}
	defer func() { _ = conn.Close() }()

	var res dlm.AcquireResult
	if err := conn.Do(dlm.NewAcquire(name, 1).Context(ctx)).GetTyped(&res); err != nil {
		return fmt.Errorf("probe %q on %s: %w", name, addr, err)
	}
	if _, err := conn.Do(dlm.NewRelease(name).Token(res.Token).Context(ctx)).Get(); err != nil {
		return fmt.Errorf("release the probe %q on %s: %w", name, addr, err)
	}
	return nil
}

// copyRock copies the dlm rock tree the deps gate installs at the
// repository root into the instance work dir: tarantool resolves the
// roles against .rocks in its working directory.
func copyRock(workDir string) error {
	root := filepath.Join("..", "..", ".rocks")
	if _, err := os.Stat(root); err != nil {
		return fmt.Errorf("%w: the dlm rock is not installed, run make deps: %w",
			errSkipSuite, err)
	}
	dst := filepath.Join(workDir, ".rocks")
	if err := os.CopyFS(dst, os.DirFS(root)); err != nil {
		return fmt.Errorf("copy the dlm rock into %s: %w", workDir, err)
	}
	return nil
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
