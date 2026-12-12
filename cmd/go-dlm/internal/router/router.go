// Package router binds lock names to dlm lock domains: the dlm
// replicaset names sorted ascending, the fnv1a-32 of the name modulo
// their count. The same name maps to the same domain in every
// process, for acquire and for release alike: a token is only valid
// in the domain that minted it, and routing by anything but the same
// formula would strand it.
package router

import (
	"hash/fnv"
	"slices"
)

// Index returns the position of the dlm replicaset a lock name
// belongs to: the fnv1a-32 of the name modulo len(names). The names
// must be the canonical list sorted ascending in byte order, the
// order cluster.Pools.Names carries; the index is always within the
// list.
func Index(names []string, name string) int {
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return int(h.Sum32() % uint32(len(names)))
}

// Sort returns the names sorted ascending in byte order: the
// canonical form the routing rule needs.
func Sort(names []string) []string {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	return sorted
}
