// Package cluster turns a Tarantool 3 cluster config file into live
// connections to the dlm replicasets it declares: a file-backed
// discoverer feeds one discovery pool per dlm replicaset, and every
// request a pool sends lands on the replicaset's live elected master.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/tarantool/go-config/v2"
	ttconfig "github.com/tarantool/go-config/v2/tarantool"
	"github.com/tarantool/go-discovery/v3"
)

// dlmRole is the role name the dlm README writes into roles:.
const dlmRole = "roles.dlm"

var (
	pathListen = config.NewKeyPath("iproto/listen")
	pathRoles  = config.NewKeyPath("roles")
)

// FileDiscoverer implements discovery.Discoverer over a Tarantool 3
// cluster config file. Every instance of the file becomes a
// discovery.Instance carrying the roles the config resolves for it,
// inheritance included; the elected master is not knowable from a
// static file, so the mode stays ModeAny and the pool learns the real
// roles live.
type FileDiscoverer struct {
	path string
}

// NewFileDiscoverer returns a discoverer reading the cluster config
// at path.
func NewFileDiscoverer(path string) *FileDiscoverer {
	return &FileDiscoverer{path: path}
}

// Discovery reads the config file and returns one instance value per
// config instance, ordered by their config paths. An instance's roles
// decide whether its listen addresses are read at all: an instance
// without the dlm role is never probed for them, and a dlm instance
// whose listen address cannot be read is an error naming the
// instance.
func (d *FileDiscoverer) Discovery(ctx context.Context) ([]discovery.Instance, error) {
	cfg, err := ttconfig.New().WithConfigFile(d.path).WithoutSchema().Build(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the cluster config %q: %w", d.path, err)
	}
	all, err := cfg.EffectiveAll()
	if err != nil {
		return nil, fmt.Errorf("resolve the cluster config %q: %w", d.path, err)
	}

	keys := make([]string, 0, len(all))
	for key := range all {
		if _, _, _, ok := parseInstanceKey(key); ok {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)

	instances := make([]discovery.Instance, 0, len(keys))
	for _, key := range keys {
		group, replicaset, name, _ := parseInstanceKey(key)
		instCfg := all[key]

		var roles []string
		if _, err := instCfg.Get(pathRoles, &roles); err != nil && !errors.Is(err, config.ErrKeyNotFound) {
			return nil, fmt.Errorf("read the roles of instance %q: %w", name, err)
		}

		instance := discovery.Instance{
			Group:      group,
			Replicaset: replicaset,
			Name:       name,
			Mode:       discovery.ModeAny,
			Roles:      roles,
		}
		if slices.Contains(roles, dlmRole) {
			uri, err := listenURI(instCfg)
			if err != nil {
				return nil, fmt.Errorf("instance %q: %w", name, err)
			}
			instance.URI = []string{uri}
		}
		instances = append(instances, instance)
	}
	return instances, nil
}

// listenURI extracts the first usable address of the iproto/listen
// value: a plain string or a list of strings and {uri: ...} maps.
func listenURI(cfg config.Config) (string, error) {
	var listen any
	if _, err := cfg.Get(pathListen, &listen); err != nil {
		if errors.Is(err, config.ErrKeyNotFound) {
			return "", errors.New("the listen address is not set")
		}
		return "", fmt.Errorf("read the listen address: %w", err)
	}
	switch v := listen.(type) {
	case string:
		if v != "" {
			return v, nil
		}
	case []any:
		for _, item := range v {
			switch it := item.(type) {
			case string:
				if it != "" {
					return it, nil
				}
			case map[string]any:
				if uri, ok := it["uri"].(string); ok && uri != "" {
					return uri, nil
				}
			case map[any]any:
				if uri, ok := it["uri"].(string); ok && uri != "" {
					return uri, nil
				}
			}
		}
	}
	return "", errors.New("the listen address carries no usable uri")
}

// parseInstanceKey splits a leaf config path into the entity names:
// the hierarchy is groups/<group>/replicasets/<replicaset>/instances/
// <instance>.
func parseInstanceKey(key string) (group, replicaset, name string, ok bool) {
	parts := strings.Split(key, "/")
	if len(parts) != 6 ||
		parts[0] != "groups" || parts[2] != "replicasets" || parts[4] != "instances" {
		return "", "", "", false
	}
	return parts[1], parts[3], parts[5], true
}
