package cluster_test

import (
	"bytes"
	"context"
	"io"
	"log"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/oleg-jukovec/go-dlm/cmd/go-dlm/internal/cluster"
)

// TestPoolLifecycleQuietsTheStandardLogger pins the logger hygiene
// around the pool lifecycle: go-discovery logs the pool's internal
// events through the global standard logger, New silences it while
// the pools live and Close restores whatever ran before them.
func TestPoolLifecycleQuietsTheStandardLogger(t *testing.T) {
	prev := log.Writer()
	defer log.SetOutput(prev)

	noise := &bytes.Buffer{}
	log.SetOutput(noise)

	pools, err := cluster.New(context.Background(), fixture("group-roles.yaml"), "app_user", "secret")
	require.NoError(t, err)
	require.Equal(t, io.Discard, log.Writer())

	pools.Close()

	require.Equal(t, noise, log.Writer())
	require.Empty(t, noise.String())
}
