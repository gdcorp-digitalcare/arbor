package coding_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
)

// A backend that cannot describe what it made answers StateUnknown (a node just restarted; a session left alone past the
// idle time it can be ended by). It is not lost and not gone: the open host's row is left as it is, with its address.
func TestAnOpenHostTheBackendCannotDescribeIsLeftAsItIs(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	before := h.row("p.w1")
	h.prov.SetUnknown(true)
	for i := 0; i < 3; i++ {
		h.sweep(m)
	}
	after := h.row("p.w1")
	assert.Equal(t, coding.HostOpen, after.Host.State)
	assert.Equal(t, before.Host.ID, after.Host.ID)
	assert.Equal(t, before.Host.Endpoint, after.Host.Endpoint, "an unknown host has no address to compare: the row's own stays")
	assert.Equal(t, before.Host.Generation, after.Host.Generation)
}

// A lost workspace on a backend that keeps no disk and cannot say whether the host exists is rebuilt from its saved branch at
// once: there is no left disk to hold work that was not saved, so unknown is not "a disk holds unsaved work".
func TestALostHostOnABackendThatKeepsNoDiskAndCannotDescribeItIsRebuiltAtOnce(t *testing.T) {
	h, m := unkeptWorld(t, unkeptCaps(), withAuth(), nil)
	h.lostHostKept(m) // the host is lost with work that was never saved, within its keep
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	h.prov.SetUnknown(true)

	r, err := h.callAs(m, "p.w1", "rb", "status", map[string]any{})
	require.NoError(t, err)
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeHostStarting, r.Error.Code, "the operation waits for the host built again, not refused for a disk that is not kept")
	assert.Equal(t, coding.HostProvisioning, h.row("p.w1").Host.State)
	assert.Equal(t, 2, h.row("p.w1").Host.Generation)
}

// On a backend that keeps its disk, unknown still protects it: the rebuild is refused while the left disk may hold work.
func TestALostHostOnABackendThatKeepsItsDiskIsNotRebuiltWhileItsDiskIsUnknown(t *testing.T) {
	h := newHosts(t)
	m := h.nodeTuned("node-a", nil)
	h.up(m, "p.w1")
	_, err := h.callAs(m, "p.w1", "wr", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	h.lostHostKept(m)
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	h.prov.SetUnknown(true)

	r, err := h.callAs(m, "p.w1", "rb", "status", map[string]any{})
	if err == nil {
		require.NotNil(t, r.Error)
		assert.NotEqual(t, coding.CodeHostStarting, r.Error.Code)
	}
	assert.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	assert.Equal(t, 1, h.row("p.w1").Host.Generation, "no new host was made over a disk that may hold work")
}
