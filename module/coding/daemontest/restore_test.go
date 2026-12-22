package daemontest_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/control"
	"github.com/loaapp/arbor/module/coding/daemontest"
)

// A host built again from a save: the setup says existing_branch open, the tree
// opens at the head of the branch the save pushed, and the workspace tool says
// what it restored and what a save never carries.
func TestAHostBuiltAgainOpensTheSavedBranchAndSaysItRestoredIt(t *testing.T) {
	d, c, now := savable(t)
	res, err := c.Save(context.Background(), control.SaveRequest{Credential: pushCredential(now, daemontest.MadeUpGitToken)})
	require.NoError(t, err)
	require.True(t, res.Saved)

	d.RestartLosingTree() // the volume is gone: the daemon is placing and needs its spec again
	spec := specOf("")
	spec.ExistingBranch = control.ExistingBranchOpen
	spec.Credential = &control.Credential{Remote: pushRemote, Token: daemontest.MadeUpGitToken, Operations: []string{control.OpFetch}, ExpiresAt: now.Add(time.Hour)}
	_, err = c.Setup(context.Background(), spec)
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()

	_ = d.ToolNames()
	r := dial(t, d, "")
	read := call(t, r, "read", map[string]any{"path": "unsaved.txt"}, nil)
	assert.Contains(t, read.Text, "work", "the saved work is in the tree")
	info := ok(t, r, "workspace", map[string]any{}, nil)
	restored, _ := info["restored"].(map[string]any)
	require.NotNil(t, restored, "the workspace says it restored a branch: %v", info)
	assert.Equal(t, res.Branch, restored["from"])
	assert.Equal(t, res.Head, restored["at"])
	assert.NotEmpty(t, restored["saved_at"])
	notRestored := strings.Join(toStrings(restored["not_restored"]), "\n")
	assert.Contains(t, notRestored, "ignored files")
	assert.Contains(t, notRestored, "processes that are running")
}

// With no branch of the name on the remote a setup that says open begins at the
// ref, and the workspace says nothing was restored.
func TestASetupThatSaysOpenBeginsAtTheRefWhereTheRemoteHasNoBranch(t *testing.T) {
	d := daemontest.New(t, daemontest.Config{Token: token})
	spec := specOf("")
	spec.ExistingBranch = control.ExistingBranchOpen
	_, err := controlOf(t, d, token).Setup(context.Background(), spec)
	require.NoError(t, err)
	d.Control().Advance()
	d.Control().Advance()
	info := ok(t, dial(t, d, ""), "workspace", map[string]any{}, nil)
	assert.NotContains(t, info, "restored")
}

func toStrings(v any) []string {
	var out []string
	if l, ok := v.([]any); ok {
		for _, x := range l {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}
