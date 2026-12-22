package coding_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine/gitws"
)

// moduleOn is a module over the coding home home, with a runtime root of
// the test's own.
func moduleOn(t *testing.T, home string) *coding.Module {
	t.Helper()
	clock := memory.NewClock(storetest.T0)
	g, err := gitws.New(gitws.Options{Runner: gitws.Exec{Path: gitBin(t)}, Home: home, Clock: clock, CheckpointPrefix: coding.CheckpointPrefix, SavedRefs: coding.SavedRefs})
	require.NoError(t, err)
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: codingmem.New(), Clock: clock, IDs: memory.NewIDGen("id"), Git: g,
		Logger: slog.New(slog.DiscardHandler)})
	require.NoError(t, err)
	t.Cleanup(m.Release)
	return m
}

// A second module on a coding home another holds is refused, with the code
// and the home's path; once the first lets go, it holds it.
func TestASecondNodeOnACodingHomeIsRefused(t *testing.T) {
	ctx := context.Background()
	home := realDir(t)
	first, second := moduleOn(t, home), moduleOn(t, home)
	require.NoError(t, first.Hold(ctx))
	assert.True(t, first.Holds())
	require.NoError(t, first.Hold(ctx), "a repeat while held changes nothing")

	err := second.Hold(ctx)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, coding.CodeHomeHeld), "%v", err)
	de := domain.As(err)
	require.NotNil(t, de)
	assert.Contains(t, de.Reason, home, "the refusal names the coding home")
	assert.Contains(t, de.Reason, "give each node a --coding-home of its own", "and says what to do: a home of its own")
	assert.Contains(t, de.Reason, "stop the other node", "or stop the other")
	assert.False(t, de.Retryable)
	require.Len(t, de.Details, 1)
	assert.Equal(t, home, de.Details[0].Value)
	assert.False(t, second.Holds())

	first.Release()
	assert.False(t, first.Holds())
	first.Release() // a repeat does nothing
	require.NoError(t, second.Hold(ctx), "the first let go")
	assert.True(t, second.Holds())
}

// A holder that dies (its descriptor closed, no unlock) leaves nothing
// that refuses the next node.
func TestADeadNodesLockHoldsNothing(t *testing.T) {
	ctx := context.Background()
	home := realDir(t)
	first, second := moduleOn(t, home), moduleOn(t, home)
	require.NoError(t, first.Hold(ctx))
	require.True(t, domain.HasCode(second.Hold(ctx), coding.CodeHomeHeld))
	first.DieHolding()
	require.NoError(t, second.Hold(ctx))
}

// Two coding homes do not interfere.
func TestTwoCodingHomesDoNotInterfere(t *testing.T) {
	ctx := context.Background()
	a, b := moduleOn(t, realDir(t)), moduleOn(t, realDir(t))
	require.NoError(t, a.Hold(ctx))
	require.NoError(t, b.Hold(ctx))
	assert.True(t, a.Holds())
	assert.True(t, b.Holds())
}

// The lock file holds nothing: it is no pid file, and nothing reads one
// from it.
func TestTheLockFileIsNoPidFile(t *testing.T) {
	home := realDir(t)
	m := moduleOn(t, home)
	require.NoError(t, m.Hold(context.Background()))
	fi, err := os.Lstat(filepath.Join(home, coding.LockFile))
	require.NoError(t, err)
	assert.True(t, fi.Mode().IsRegular())
	assert.Equal(t, int64(0), fi.Size())
	assert.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

// A node with no coding home holds nothing and is refused nothing.
func TestANodeWithNoCodingHomeHoldsNothing(t *testing.T) {
	m, err := coding.New(coding.Deps{Runtime: shortTemp(t), Store: codingmem.New(), Clock: memory.NewClock(storetest.T0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	require.NoError(t, m.Hold(context.Background()))
	assert.False(t, m.Holds())
}
