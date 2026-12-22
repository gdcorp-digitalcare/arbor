package coding_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/storetest"
)

// runtimeOfPush is p.w1's runtime directory, present once its engine has
// been built by a call.
func runtimeOfPush(t *testing.T, f *pushFixture) string {
	t.Helper()
	require.Nil(t, call(t, f.gitFixture, "status", nil).Error)
	dir := filepath.Join(f.m.RuntimeRoot(), coding.RuntimeKey("p.w1"))
	_, err := os.Stat(dir)
	require.NoError(t, err, "a live workspace has its runtime directory")
	return dir
}

// A session's close ends its open workspaces, and with each ends its
// runtime directory (the engine's Close answered nil).
func TestASessionsCloseRemovesTheWorkspacesRuntimeDirectory(t *testing.T) {
	f := newPushFixture(t)
	dir := runtimeOfPush(t, f)
	require.NoError(t, f.m.SessionClosed(context.Background(), f.ref))
	assert.True(t, isGone(t, dir), "the directory went with the session's close")
}

// The prune lets go a runtime directory a close left (an engine that
// answered Unfinished leaves it), under the guard's age.
func TestThePruneRemovesARuntimeDirectoryACloseLeft(t *testing.T) {
	ctx := context.Background()
	f := newPushFixture(t)
	dir := runtimeOfPush(t, f)
	_, err := f.m.Close(ctx, "p.w1", "done")
	require.NoError(t, err)
	require.True(t, isGone(t, dir), "the clean close removed it")

	// what an Unfinished close leaves
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "out"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "out", "cmd-1.log"), []byte("spill"), 0o600))
	age(t, dir, storetest.T0)

	f.clock.Advance(8 * 24 * time.Hour)
	n, err := f.m.Prune(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	assert.True(t, isGone(t, dir), "the prune removed the left directory")
}
