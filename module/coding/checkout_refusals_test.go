package coding_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/workspace/engine/sandbox"
)

// The workspace module's checkout refuses what would lose or mix work, and
// its refusals cross the module with their codes and readable reasons: a
// process still running, a tree whose head is on another branch (or on none),
// and a hidden file of the owner's that the target would overwrite.

func TestACheckoutIsRefusedWhileAProcessRuns(t *testing.T) {
	f := newProcFixture(t)
	openShell(t, f.shellFixture, "p.bg", sandbox.None)
	w, err := f.store.Get(context.Background(), "p.bg")
	require.NoError(t, err)
	id, _ := f.start(t, "sleep 60")
	r := f.call(t, "p.bg", "checkout", map[string]any{"ref": w.Base})
	require.NotNil(t, r.Error)
	assert.Equal(t, "conflict.process_running", r.Error.Code)
	assert.Contains(t, r.Error.Reason, id)
	assert.Contains(t, r.Error.Reason, "still running")
}

func TestACheckoutIsRefusedOffTheWorkspacesBranch(t *testing.T) {
	f := newPushFixture(t)
	w, err := f.store.Get(context.Background(), "p.w1")
	require.NoError(t, err)

	git(t, f.clone(t), "checkout", "-q", "-b", "elsewhere")
	r := call(t, f.gitFixture, "checkout", map[string]any{"ref": w.Base})
	require.NotNil(t, r.Error, "another branch's head is never moved")
	assert.Equal(t, "conflict.git_checkout_branch", r.Error.Code)
	assert.Contains(t, r.Error.Reason, "elsewhere")
	assert.Contains(t, r.Error.Reason, "nothing was committed or moved")

	git(t, f.clone(t), "checkout", "-q", "--detach", w.Base)
	r = call(t, f.gitFixture, "checkout", map[string]any{"ref": w.Base})
	require.NotNil(t, r.Error, "a detached head has no branch to move")
	assert.Contains(t, r.Error.Reason, "detached")
}

func TestACheckoutNeverOverwritesAnUntrackedHiddenFile(t *testing.T) {
	f := newConfiguredPushFixture(t, nil, nil, func(c *coding.Config) {
		c.Paths = &coding.Paths{DenyRead: []string{"secrets/**"}}
	})
	// a history that tracked a hidden file, then dropped it; the owner's copy is back, untracked
	f.write(t, hiddenFile, "tracked once\n")
	f.commit(t, "a hidden file, by hand")
	tracked := git(t, f.clone(t), "rev-parse", "HEAD")
	git(t, f.clone(t), "rm", "-q", "-r", "secrets")
	git(t, f.clone(t), "commit", "-q", "-m", "dropped")
	f.write(t, hiddenFile, "the owner's own copy\n")

	head := git(t, f.clone(t), "rev-parse", "HEAD")
	commits := git(t, f.clone(t), "rev-list", "--count", "HEAD")
	r := call(t, f.gitFixture, "checkout", map[string]any{"ref": tracked})
	require.NotNil(t, r.Error, "the owner's copy is not overwritten")
	assert.Equal(t, "auth.forbidden.protected_path", r.Error.Code, "a hidden file is counted with the protected ones, and never named")
	assert.Equal(t, head, git(t, f.clone(t), "rev-parse", "HEAD"), "the branch did not move")
	assert.Equal(t, commits, git(t, f.clone(t), "rev-list", "--count", "HEAD"), "no checkpoint was made")
	assert.NotContains(t, git(t, f.clone(t), "log", "-1", "--format=%s"), coding.CheckpointPrefix)
	assert.NotContains(t, r.Error.Reason, "customers", "the hidden name is not said")
	assert.NotContains(t, r.Error.Reason, "secrets/")
	got, err := os.ReadFile(filepath.Join(f.clone(t), filepath.FromSlash(hiddenFile)))
	require.NoError(t, err)
	assert.Equal(t, "the owner's own copy\n", string(got))
	assert.False(t, strings.Contains(string(got), "tracked once"))
}
