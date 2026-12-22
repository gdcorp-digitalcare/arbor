package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --model-header is repeatable (header=value) and available on every
// command that hosts agents (node, serve, run); ARBOR_MODEL_HEADERS is its
// comma-separated env form, a value may itself contain "=" after the first.
func TestModelHeaderFlagOnEveryAgentHost(t *testing.T) {
	hosts := map[string]func(*cliConfig) *cobra.Command{"node": newNodeCmd, "serve": newServeCmd, "run": newRunCmd}
	for name, mk := range hosts {
		t.Run(name, func(t *testing.T) {
			cfg := &cliConfig{}
			c := mk(cfg)
			f := c.Flags().Lookup("model-header")
			require.NotNil(t, f, "the flag is declared")

			require.NoError(t, c.Flags().Parse([]string{"--model-header", "cf-aig-gateway-id=my-gw", "--model-header", "X-Extra=a=b"}))
			assert.Equal(t, []string{"cf-aig-gateway-id=my-gw", "X-Extra=a=b"}, cfg.modelHeaderPairs, "repeatable, a value may contain '='")

			t.Setenv("ARBOR_MODEL_HEADERS", "cf-aig-gateway-id=my-gw,X-Extra=a=b")
			cfg = &cliConfig{}
			c = mk(cfg)
			require.NoError(t, c.Flags().Parse(nil))
			assert.Equal(t, []string{"cf-aig-gateway-id=my-gw", "X-Extra=a=b"}, cfg.modelHeaderPairs, "the environment is the flag's default, comma-separated")
		})
	}
}

// parseModelHeaders is the flag's own validation: a pair with no "=" is a
// usage error, not a silently empty value.
func TestParseModelHeaders(t *testing.T) {
	got, err := parseModelHeaders(nil)
	require.NoError(t, err)
	assert.Nil(t, got)

	got, err = parseModelHeaders([]string{"cf-aig-gateway-id=my-gw", "Authorization=Bearer x=y"})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"cf-aig-gateway-id": "my-gw", "Authorization": "Bearer x=y"}, got, "a value may itself contain '=' after the first")

	_, err = parseModelHeaders([]string{"no-equals-sign"})
	require.Error(t, err, "a pair without '=' is a usage error")

	_, err = parseModelHeaders([]string{"=no-name"})
	require.Error(t, err, "an empty header name is a usage error too")
}

// A bad --model-header fails the node before it builds: RunE validates
// before calling arbor.Build, so a typo refuses the start rather than
// running with a bogus header.
func TestNodeRunERejectsBadModelHeaderPair(t *testing.T) {
	cfg := &cliConfig{}
	c := newNodeCmd(cfg)
	require.NoError(t, c.Flags().Parse([]string{"--model-header", "bad-pair-no-equals"}))
	err := c.RunE(c, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bad-pair-no-equals")
}
