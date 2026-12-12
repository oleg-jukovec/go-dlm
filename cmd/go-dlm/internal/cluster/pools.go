package cluster

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"time"

	"github.com/tarantool/go-discovery/v3"
	"github.com/tarantool/go-discovery/v3/dial"
	"github.com/tarantool/go-discovery/v3/discoverer"
	"github.com/tarantool/go-discovery/v3/filter"
	"github.com/tarantool/go-discovery/v3/pool"
	"github.com/tarantool/go-discovery/v3/scheduler"
	"github.com/tarantool/go-discovery/v3/subscriber"
	"github.com/tarantool/go-tarantool/v3"
)

// discoveryPeriod is how often every pool re-reads the config file
// for its replicaset's membership.
const discoveryPeriod = time.Second

// readinessWindow bounds one send's wait for a replicaset that has no
// connected instance yet: a freshly subscribed pool fills its
// balancer as the connections come up, and a failover empties it
// until a new master is elected.
const readinessWindow = 10 * time.Second

// readinessRetry is the pause between two readiness probes.
const readinessRetry = 100 * time.Millisecond

// Pools holds one discovery pool per dlm replicaset of a cluster
// config: the pools discover their instances through the shared file
// discoverer and track the elected master of every replicaset live,
// whatever the static file could say about it.
type Pools struct {
	names      []string
	pools      []*pool.Pool
	schedules  []*subscriber.Schedule
	schedulers []discovery.Scheduler
	logOutput  io.Writer
}

// New reads the cluster config at path and builds the dlm pools: one
// dlm-wide filter over the file discoverer selects the dlm
// instances, one pool per dlm replicaset is fed by its own periodic
// subscription. A config with zero dlm replicasets is an error naming
// the config.
func New(ctx context.Context, path, user, password string) (*Pools, error) {
	file := NewFileDiscoverer(path)
	dlm := discoverer.NewFilter(file, filter.RolesContain{Roles: []string{dlmRole}})

	instances, err := dlm.Discovery(ctx)
	if err != nil {
		return nil, fmt.Errorf("discover the dlm instances of %q: %w", path, err)
	}
	names := replicasetNames(instances)
	if len(names) == 0 {
		return nil, fmt.Errorf("no %s replicasets in %q", dlmRole, path)
	}

	// go-discovery logs the pool's internal events through the global
	// standard logger; this CLI's stderr carries only its own go-dlm:
	// lines, so the pools live with the logger quiet and Close
	// restores whatever ran before them.
	p := &Pools{names: names, logOutput: log.Writer()}
	log.SetOutput(io.Discard)
	for _, name := range names {
		sched := scheduler.NewPeriodic(discoveryPeriod)
		schedule := subscriber.NewSchedule(
			sched,
			discoverer.NewFilter(dlm, filter.ReplicasetOneOf{Replicasets: []string{name}}),
		)
		pool, err := pool.NewPool(
			dial.NewNetDialerFactory(user, password, tarantool.Opts{}),
			pool.NewRoundRobinBalancer(),
		)
		if err != nil {
			p.Close()
			return nil, fmt.Errorf("create the pool of replicaset %q: %w", name, err)
		}
		if err := schedule.Subscribe(ctx, pool); err != nil {
			p.Close()
			return nil, fmt.Errorf("subscribe the pool of replicaset %q: %w", name, err)
		}
		p.pools = append(p.pools, pool)
		p.schedules = append(p.schedules, schedule)
		p.schedulers = append(p.schedulers, sched)
	}
	return p, nil
}

// Names returns the dlm replicaset names sorted ascending in byte
// order: the canonical list the lock routing binds names with.
func (p *Pools) Names() []string {
	return p.names
}

// Sender returns the read-write sender of the named dlm replicaset:
// requests land on the live elected master.
func (p *Pools) Sender(replicaset string) (tarantool.Doer, error) {
	for i, name := range p.names {
		if name == replicaset {
			return &readySender{doer: pool.NewDoerAdapter(p.pools[i], discovery.ModeRW)}, nil
		}
	}
	return nil, fmt.Errorf("no dlm replicaset %q", replicaset)
}

// Close unsubscribes every pool and stops every scheduler.
func (p *Pools) Close() {
	for i := range p.schedules {
		p.schedules[i].Unsubscribe(p.pools[i])
		p.schedulers[i].Stop()
	}
	p.pools = nil
	p.schedules = nil
	p.schedulers = nil
	log.SetOutput(p.logOutput)
}

// replicasetNames collects the sorted unique replicaset names of the
// instances.
func replicasetNames(instances []discovery.Instance) []string {
	seen := make(map[string]struct{}, len(instances))
	names := make([]string, 0, len(instances))
	for _, instance := range instances {
		if _, ok := seen[instance.Replicaset]; ok {
			continue
		}
		seen[instance.Replicaset] = struct{}{}
		names = append(names, instance.Replicaset)
	}
	slices.Sort(names)
	return names
}

// readySender retries a send the pool refuses while its replicaset
// has no connected instance, until the readiness window runs out or
// the request's context is done; every other answer, including one
// still in flight, passes through untouched.
type readySender struct {
	doer tarantool.Doer
}

// Do sends the request, waiting out a replicaset that is not
// connected yet.
func (s *readySender) Do(req tarantool.Request) tarantool.Future {
	deadline := time.Now().Add(readinessWindow)
	for {
		fut := s.doer.Do(req)
		select {
		case <-fut.WaitChan():
		default:
			return fut
		}
		_, err := fut.GetResponse()
		if !errors.Is(err, pool.ErrNoConnectedInstances) {
			return fut
		}
		if ctx := req.Ctx(); ctx != nil && ctx.Err() != nil {
			return fut
		}
		if time.Now().After(deadline) {
			return fut
		}
		time.Sleep(readinessRetry)
	}
}
