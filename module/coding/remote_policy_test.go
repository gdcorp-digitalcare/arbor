package coding_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
)

// A workspace on a host honours the policy a local one does: the paths the
// owner hides (coding.paths.deny_read) and the names Arbor protects are sent
// in the setup, the host holds them (its status says how many, never what),
// and its tools refuse a hidden path to read and a protected name to write.
func TestARemoteWorkspaceHonoursWhatTheOwnerHidesAndProtects(t *testing.T) {
	h := newHostsOf(t, daemontest.Config{})
	h.set.s.Paths = &coding.Paths{DenyRead: []string{"secrets/**"}}
	m := h.node("node-a")
	h.up(m, "p.w1")

	spec := h.d.Control().Spec()
	assert.Equal(t, []any{"secrets/**"}, spec["deny_read"])
	assert.ElementsMatch(t, []any{".arbor", "arbor.yaml"}, spec["protect"])

	require.NoError(t, os.MkdirAll(filepath.Join(h.d.Root(), "secrets"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(h.d.Root(), "secrets", "customers.csv"), []byte("acme\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(h.d.Root(), "plain.txt"), []byte("plain\n"), 0o644))

	r, err := h.callAs(m, "p.w1", "r1", "read", map[string]any{"path": "plain.txt"})
	require.NoError(t, err)
	assert.Nil(t, r.Error, "%+v", r.Error)

	r, err = h.callAs(m, "p.w1", "r2", "read", map[string]any{"path": "secrets/customers.csv"})
	require.NoError(t, err)
	require.NotNil(t, r.Error, "a hidden path is not read on the host")
	assert.Equal(t, "auth.forbidden.read", r.Error.Code)

	r, err = h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "arbor.yaml", "content": "secrets: x\n"})
	require.NoError(t, err)
	require.NotNil(t, r.Error, "a protected name is not written on the host")
	_, statErr := os.Stat(filepath.Join(h.d.Root(), "arbor.yaml"))
	assert.True(t, os.IsNotExist(statErr))
}

// A host whose daemon took fewer entries of the policy than it was sent is not opened: it would read what the owner hid.
func TestAHostThatHoldsFewerEntriesThanWereSentIsNotOpened(t *testing.T) {
	h := newHosts(t)
	h.set.s.Paths = &coding.Paths{DenyRead: []string{"secrets/**", "*.pem", "logs/**"}}
	h.d.Control().HoldFewerOf(1)
	m := h.node("node-a")
	h.begin(m, "p.w1")
	h.ready()
	h.sweep(m)
	w := h.row("p.w1")
	assert.Equal(t, coding.HostLost, w.Host.State, "reason %q", w.Host.Reason)
	assert.Contains(t, w.Host.Reason, "deny_read")
	assert.NotContains(t, w.Host.Reason, "secrets", "counts, never a pattern")
}
