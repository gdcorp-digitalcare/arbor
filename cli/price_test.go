package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/model/price"
)

// arbor admin price get on a node with no live sheet prints the built-in
// sheet, which prices every call, and says so on stderr (field report
// 2026-10-28, finding 6); after a put, the effective live sheet, each
// absent cache rate written in at the input rate (decision 5).
func TestAdminPriceGetPrintsTheEffectiveSheet(t *testing.T) {
	t.Chdir(t.TempDir())
	n := arbortest.New(t)
	tok := operatorToken(n)

	out, errOut, err := runArbor(t, "", "admin", "price", "get", "--server", n.URL(), "--token", tok)
	require.NoError(t, err, errOut)
	assert.Equal(t, string(price.BuiltInYAML()), out)
	assert.Contains(t, errOut, "no live sheet: the built-in sheet applies")

	out, errOut, err = runArbor(t, "", "admin", "price", "get", "--json", "--server", n.URL(), "--token", tok)
	require.NoError(t, err, errOut)
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, "builtin", got["source"])
	assert.Equal(t, price.BuiltIn().Version(), got["version"])

	sheet := filepath.Join(t.TempDir(), "prices.yaml")
	require.NoError(t, os.WriteFile(sheet, []byte("version: v1\nmodels:\n  - {match: qwen, per_million: {input: 2, output: 8}}\n"), 0o644))
	mustArbor(t, "admin", "price", "set", sheet, "--server", n.URL(), "--token", tok)
	out, errOut, err = runArbor(t, "", "admin", "price", "get", "--server", n.URL(), "--token", tok)
	require.NoError(t, err, errOut)
	assert.NotContains(t, errOut, "built-in")
	assert.Contains(t, out, "cache_read: 2 # assumed: the input rate")
	assert.Contains(t, out, "cache_write: 2 # assumed: the input rate")
}
