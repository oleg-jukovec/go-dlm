package main_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	// The alias keeps the self-import visible to goimports, which
	// cannot track the package's own uninformative name.
	dlmcmd "github.com/oleg-jukovec/go-dlm/cmd/go-dlm"
)

func TestUsageErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"no arguments", nil},
		{"no config", []string{"lock", "foo"}},
		{"no subcommand", []string{"--config", "config.yaml"}},
		{"unknown subcommand", []string{"--config", "config.yaml", "take", "foo"}},
		{"no lock name", []string{"--config", "config.yaml", "lock"}},
		{"extra argument", []string{"--config", "config.yaml", "lock", "foo", "bar"}},
		{"unknown flag", []string{"--config", "config.yaml", "--wait", "lock", "foo"}},
		{"ttl below one", []string{"--config", "config.yaml", "--ttl", "0", "lock", "foo"}},
		{"release without token", []string{"--config", "config.yaml", "release", "foo"}},
		{"empty token", []string{"--config", "config.yaml", "--token", "", "lock", "foo"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			code := dlmcmd.Run(tc.args, &stdout, &stderr)
			require.Equal(t, 2, code, "want the usage exit code")
			require.Empty(t, stdout.String(), "want nothing on stdout")
			require.NotEmpty(t, stderr.String(), "want the reason on stderr")
		})
	}
}
