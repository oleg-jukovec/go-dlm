package cluster_test

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tarantool/go-config/v2"
	ttconfig "github.com/tarantool/go-config/v2/tarantool"
	"github.com/tarantool/go-discovery/v3"

	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/cluster"
)

// fixture returns the path of a testdata file.
func fixture(name string) string {
	return "testdata/" + name
}

// discovered is the shape of one discovered instance the tests
// compare.
type discovered struct {
	Group      string
	Replicaset string
	Name       string
	Mode       discovery.Mode
	URI        []string
	Roles      []string
}

// discover reads a config file and returns the discovered instances
// ordered by name.
func discover(t *testing.T, path string) []discovered {
	t.Helper()
	instances, err := cluster.NewFileDiscoverer(path).Discovery(context.Background())
	require.NoError(t, err)
	out := make([]discovered, 0, len(instances))
	for _, instance := range instances {
		out = append(out, discovered{
			Group:      instance.Group,
			Replicaset: instance.Replicaset,
			Name:       instance.Name,
			Mode:       instance.Mode,
			URI:        instance.URI,
			Roles:      instance.Roles,
		})
	}
	slices.SortFunc(out, func(a, b discovered) int {
		switch {
		case a.Name < b.Name:
			return -1
		case a.Name > b.Name:
			return 1
		default:
			return 0
		}
	})
	return out
}

func TestDiscoverInheritance(t *testing.T) {
	instances := discover(t, fixture("group-roles.yaml"))
	require.Equal(t, []discovered{
		{
			Group:      "g1",
			Replicaset: "rs-a",
			Name:       "inst-1",
			Mode:       discovery.ModeAny,
			URI:        []string{"127.0.0.1:4001"},
			Roles:      []string{"roles.dlm"},
		},
		{
			Group:      "g1",
			Replicaset: "rs-b",
			Name:       "inst-2",
			Mode:       discovery.ModeAny,
			URI:        []string{"127.0.0.1:4002"},
			Roles:      []string{"other.role", "roles.dlm"},
		},
		{
			Group:      "g1",
			Replicaset: "rs-b",
			Name:       "inst-3",
			Mode:       discovery.ModeAny,
			URI:        []string{"127.0.0.1:4003"},
			Roles:      []string{"roles.dlm"},
		},
	}, instances, "want the group-level roles inherited, every listen shape read")
}

func TestDiscoverNoDLMIsPoolsError(t *testing.T) {
	path := fixture("no-dlm.yaml")
	_, err := cluster.New(context.Background(), path, "app_user", "secret")
	require.ErrorContains(t, err, "no roles.dlm replicasets",
		"want the no-dlm error")
	require.ErrorContains(t, err, path, "want the error to name the config")
}

func TestDiscoverNoListenIsError(t *testing.T) {
	_, err := cluster.NewFileDiscoverer(fixture("no-listen.yaml")).Discovery(context.Background())
	require.ErrorContains(t, err, "no-listen",
		"want the error to name the instance")
}

func TestDiscoverNonDLMWithoutListenIsFine(t *testing.T) {
	instances := discover(t, fixture("non-dlm-no-listen.yaml"))
	require.Equal(t, []discovered{
		{
			Group:      "g1",
			Replicaset: "rs-a",
			Name:       "plain",
			Mode:       discovery.ModeAny,
			Roles:      []string{"other.role"},
		},
	}, instances, "want the non-dlm instance emitted, its listen never probed")
}

// TestShippedConfig the shipped demo config parses into the cluster
// it promises: two dlm replicasets of three instances each, the
// deployment requirements set.
func TestShippedConfig(t *testing.T) {
	instances := discover(t, "../../config.yaml")
	require.Len(t, instances, 6, "want two replicasets of three instances")
	replicasets := make(map[string]int)
	for _, instance := range instances {
		require.Equal(t, "storage", instance.Group)
		require.Contains(t, instance.Roles, "roles.dlm",
			"want every instance to carry the dlm role")
		require.NotEmpty(t, instance.URI, "want a listen address")
		replicasets[instance.Replicaset]++
	}
	require.Equal(t, map[string]int{"replicaset-001": 3, "replicaset-002": 3},
		replicasets, "want three instances per replicaset")

	cfg, err := ttconfig.New().WithConfigFile("../../config.yaml").WithoutSchema().
		Build(context.Background())
	require.NoError(t, err)
	var failover string
	var mvcc bool
	_, err = cfg.Get(config.NewKeyPath("replication/failover"), &failover)
	require.NoError(t, err)
	_, err = cfg.Get(config.NewKeyPath("database/use_mvcc_engine"), &mvcc)
	require.NoError(t, err)
	require.Equal(t, "election", failover, "want the elected failover")
	require.True(t, mvcc, "want the MVCC engine")
}
