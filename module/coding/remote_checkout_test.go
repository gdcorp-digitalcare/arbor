package coding_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workspace on a host moves its branch as a local one does: the host's
// git_reset is the engine's checkout. The tree is put at the ref, a dirty one
// is committed first as a checkpoint, and the commits the branch leaves are
// kept under a saved ref the reply names.
func TestARemoteCheckoutMovesTheBranchAndKeepsWhatItLeaves(t *testing.T) {
	h := newHosts(t)
	m := h.node("node-a")
	h.up(m, "p.w1")
	base := h.d.Git("rev-parse", "HEAD")

	_, err := h.callAs(m, "p.w1", "w1", "write", map[string]any{"path": "work.txt", "content": "work\n"})
	require.NoError(t, err)
	r, err := h.callAs(m, "p.w1", "c1", "commit", map[string]any{"message": "work"})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	tip := h.d.Git("rev-parse", "HEAD")
	require.NotEqual(t, base, tip)
	_, err = h.callAs(m, "p.w1", "w2", "write", map[string]any{"path": "dirty.txt", "content": "uncommitted\n"})
	require.NoError(t, err)

	r, err = h.callAs(m, "p.w1", "co1", "checkout", map[string]any{"ref": base})
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Equal(t, base, h.d.Git("rev-parse", "HEAD"), "the branch is at the ref")
	assert.Contains(t, r.text(t), "the dirty tree was committed first as checkpoint")
	_, statErr := os.Stat(filepath.Join(h.d.Root(), "work.txt"))
	assert.True(t, os.IsNotExist(statErr), "the files are the ref's")
	assert.Equal(t, base, r.State.Head)
	require.NotNil(t, r.Fact)
	assert.Contains(t, string(r.Fact.Body["saved"]), "refs/workspace/saved/", "what the branch left is kept")
	assert.Contains(t, h.d.Git("for-each-ref", "refs/workspace/saved"), "refs/workspace/saved/")

	r, err = h.callAs(m, "p.w1", "co2", "checkout", map[string]any{"ref": "no-such-ref"})
	require.NoError(t, err)
	require.NotNil(t, r.Error, "an unknown ref is the host's refusal")
	assert.NotEmpty(t, r.Error.Reason)
}
