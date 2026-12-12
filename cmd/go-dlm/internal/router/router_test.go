package router_test

import (
	"hash/fnv"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/router"
)

// referenceIndex computes the routing rule independently: the sorted
// names, the fnv1a-32 of the name modulo their count.
func referenceIndex(names []string, name string) int {
	sorted := slices.Clone(names)
	slices.Sort(sorted)
	h := fnv.New32a()
	_, _ = h.Write([]byte(name))
	return int(h.Sum32() % uint32(len(sorted)))
}

func TestIndex(t *testing.T) {
	for _, tc := range []struct {
		names []string
	}{
		{[]string{"solo"}},
		{[]string{"replicaset-001", "replicaset-002"}},
		{[]string{"dlm-a", "dlm-b", "dlm-c"}},
		{[]string{"one", "two", "three", "four", "five"}},
	} {
		sorted := router.Sort(tc.names)
		for _, name := range []string{"foo", "bar", "report-builder", "ключ", "", "x"} {
			t.Run(name, func(t *testing.T) {
				index := router.Index(sorted, name)
				require.GreaterOrEqual(t, index, 0, "want an index within the list")
				require.Less(t, index, len(sorted), "want an index within the list")
				require.Equal(t, referenceIndex(tc.names, name), index,
					"want the fnv1a-32 modulo rule over the sorted names")
			})
		}
	}
}

func TestIndexSingleName(t *testing.T) {
	require.Equal(t, 0, router.Index([]string{"solo"}, "anything"),
		"one replicaset always takes the lock")
}

func TestIndexStable(t *testing.T) {
	sorted := []string{"replicaset-001", "replicaset-002"}
	first := router.Index(sorted, "report-builder")
	for range 10 {
		require.Equal(t, first, router.Index(sorted, "report-builder"),
			"want the same name to route to the same replicaset every time")
	}
}

func TestSort(t *testing.T) {
	require.Equal(t, []string{"a", "b", "c"}, router.Sort([]string{"b", "c", "a"}))
	require.Equal(t, []string{"B", "a"}, router.Sort([]string{"a", "B"}),
		"byte order puts the uppercase first")
	require.Empty(t, router.Sort(nil))
}
