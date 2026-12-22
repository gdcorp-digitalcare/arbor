package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every command that hosts agents takes --demo-tools (ARBOR_DEMO_TOOLS=1):
// off by default, so a real model is not offered echo and wait.
func TestDemoToolsFlagOnEveryAgentHost(t *testing.T) {
	hosts := map[string]func(*cliConfig) *cobra.Command{"node": newNodeCmd, "serve": newServeCmd, "run": newRunCmd}
	for name, mk := range hosts {
		t.Run(name, func(t *testing.T) {
			cfg := &cliConfig{}
			c := mk(cfg)
			f := c.Flags().Lookup("demo-tools")
			require.NotNil(t, f, "the flag is declared")
			assert.Equal(t, "false", f.DefValue)
			require.NoError(t, c.Flags().Parse([]string{"--demo-tools"}))
			assert.True(t, cfg.DemoTools)

			t.Setenv("ARBOR_DEMO_TOOLS", "1")
			cfg = &cliConfig{}
			c = mk(cfg)
			require.NoError(t, c.Flags().Parse(nil))
			assert.True(t, cfg.DemoTools, "the environment turns it on")
		})
	}
}
