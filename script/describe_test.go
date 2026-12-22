package script_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/store/memory"
)

func newDescribeLoader(t *testing.T) *script.Loader {
	t.Helper()
	l, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	return l
}

// DescribeAgents reads what a manifest does not carry: the modules attached
// to each agent and the tools each one gives the model, names and
// descriptions, in attach order. The build's linter reads it.
func TestDescribeAgents(t *testing.T) {
	l := newDescribeLoader(t)
	bundle := `var __arbor_app = { default: {
  agents: new Map([
    ['front', { name: 'front', modules: [
      { name: 'wake', host: 'wake', config: {} },
      { name: 'note', tools: [{ name: 'note', description: 'Keep a note.', handler() {} }] },
      { name: 'kit', tools: [{ name: 'a', description: '' }, { name: 'b' }] },
    ] }],
    ['quiet', { name: 'quiet', modules: [] }],
  ]),
  manifest() { return { app: 'x', roots: ['front'], agents: {} }; },
} };`
	got, err := script.DescribeAgents(context.Background(), l, []byte(bundle))
	require.NoError(t, err)
	assert.Equal(t, map[string][]script.ModuleInfo{
		"front": {
			{Name: "wake", Host: "wake"},
			{Name: "note", Tools: []script.ToolInfo{{Name: "note", Description: "Keep a note."}}},
			{Name: "kit", Tools: []script.ToolInfo{{Name: "a"}, {Name: "b"}}},
		},
		"quiet": {},
	}, got)
}

// A bundle without the SDK's agents map (a hand-written one) describes as
// nothing, not as an error: the manifest is all there is.
func TestDescribeAgentsWithoutAgents(t *testing.T) {
	got, err := script.DescribeAgents(context.Background(), newDescribeLoader(t), []byte(`var __arbor_app = { manifest() { return {}; } };`))
	require.NoError(t, err)
	assert.Empty(t, got)
}

// The loader's host module names include a registered one's.
func TestLoaderModuleNames(t *testing.T) {
	assert.Equal(t, []string{"arbor:crypto", "arbor:prompt"}, newDescribeLoader(t).ModuleNames())
}
