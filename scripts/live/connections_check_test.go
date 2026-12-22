// Package live_test checks the live runs' scripts against sample data:
// no node, no network, no token.
package live_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/tooltest"
)

// scan runs connections-check.sh --scan over files written from samples:
// the markers each holds, one line per file.
func scan(t *testing.T, samples ...string) []string {
	t.Helper()
	tooltest.Path(t, tooltest.Bash)
	dir := t.TempDir()
	args := []string{"connections-check.sh", "--scan"}
	for i, s := range samples {
		p := filepath.Join(dir, "sample"+string(rune('a'+i))+".json")
		require.NoError(t, os.WriteFile(p, []byte(s), 0o600))
		args = append(args, p)
	}
	cmd := exec.Command("bash", args...)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", out)
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	require.Len(t, lines, len(samples), "%s", out)
	for i, l := range lines {
		_, hits, _ := strings.Cut(l, ": ")
		lines[i] = hits
	}
	return lines
}

// The Bearer marker exempts a reference (the live test's false positive:
// the model configuration's header, Bearer ${CLOUDFLARE_GW_API_TOKEN}, in
// the session's pinned params) and a bare prefix with nothing after it; a
// bearer with a value is still a hit, beside a reference or not.
func TestTheBearerMarkerExemptsAReference(t *testing.T) {
	got := scan(t,
		`{"params":{"headers":{"Authorization":"Bearer ${CLOUDFLARE_GW_API_TOKEN}"}}}`,
		`{"auth":{"header":"Authorization","value":"Bearer secret:jira_client"}}`,
		`{"auth":{"prefix":"Bearer "}}`,
		`{"headers":{"Authorization":"Bearer abc123.def"}}`,
		`{"a":"Bearer ${X}","b":"Bearer leaked-value"}`,
		"Authorization: Bearer ${NAME}suffix\n",
		`{"token":"eyJhbGciOi","refresh_token":"r","x":"Bearer ${OK}"}`,
		`{"nothing":"here"}`,
	)
	assert.Equal(t, []string{
		"none",
		"none",
		"none",
		"'Bearer '",
		"'Bearer '",
		"'Bearer '",
		"'refresh_token' 'eyJ'",
		"none",
	}, got)
}

// --explain names the exemption, and reads nothing.
func TestExplainNamesTheExemption(t *testing.T) {
	tooltest.Path(t, tooltest.Bash)
	out, err := exec.Command("bash", "connections-check.sh", "--explain").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Contains(t, string(out), "Bearer ${NAME}")
	assert.Contains(t, string(out), "Bearer secret:<name>")
	assert.Contains(t, string(out), "a reference, not a value")
}
