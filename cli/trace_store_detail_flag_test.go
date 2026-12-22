package cli

import (
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// --trace-store-detail keeps every span in the fleet's trace store: off by
// default, an ARBOR_TRACE_STORE_DETAIL=1 default, a flag over it, and its
// help gives the measured cost.
func TestTraceStoreDetailFlag(t *testing.T) {
	parse := func(args ...string) (*cliConfig, *cobra.Command) {
		cfg := &cliConfig{}
		c := &cobra.Command{Use: "x"}
		addNodeEventFlags(c, cfg)
		require.NoError(t, c.Flags().Parse(args))
		return cfg, c
	}
	t.Setenv("ARBOR_TRACE_STORE_DETAIL", "")
	cfg, c := parse()
	assert.False(t, cfg.TraceStoreDetail, "off by default")
	assert.Contains(t, c.Flags().Lookup("trace-store-detail").Usage, "76 KB")

	t.Setenv("ARBOR_TRACE_STORE_DETAIL", "1")
	cfg, _ = parse()
	assert.True(t, cfg.TraceStoreDetail, "the environment's default")

	t.Setenv("ARBOR_TRACE_STORE_DETAIL", "")
	cfg, _ = parse("--trace-store-detail")
	assert.True(t, cfg.TraceStoreDetail, "the flag")
}
