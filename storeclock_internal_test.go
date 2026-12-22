package arbor

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// A SQLite node compares no clock (storeClockFor): its store is its own
// file on its own machine, so a skew it measured would only be the gap
// between a test's injected clock and the wall clock, and would widen every
// lapse. With no store clock the runtime reports no offset, warns nothing and
// lapses at the unwidened margin (runtime: TestANodeWithNoStoreClockComparesNothing,
// TestFailingRenewalsGiveATurnUpAtTheMargin). The memory store keeps its
// clock (the node's own, set by the root).
func TestASQLiteNodeComparesNoClock(t *testing.T) {
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	assert.Nil(t, storeClockFor(s), "a SQLite node compares nothing")

	m := memory.NewCoordinationStore()
	assert.NotNil(t, storeClockFor(m), "the memory store keeps its clock")
}
