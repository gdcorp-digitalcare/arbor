//go:build integration

package sqlite_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/sqlite"
)

// A stream's prev held to its definition on the generated sessions of
// coordtest.StreamPrevOnSeeds, which the contract suite does not run on
// this store (it skips it by name: seconds under the race detector). All six
// seeds, with the trimmed matrix of reads: every one of them was red with
// the shortcut streamPrev had (measured, each alone, trimmed and whole), so
// no smaller set of seeds holds what these hold. Not under the race
// detector, as CI's integration job runs it.
func TestAStreamsPrevIsTheDefinitionsOnEverySeed(t *testing.T) {
	skipUnderRace(t)
	coordtest.StreamPrevOnSeeds(t, openForPrev(t), []int{1, 2, 3, 4, 5, 6}, false)
}

// The same seeds with the whole matrix of reads (about 13 s without the
// detector, 380 s with it): full mode only, ARBOR_PLAN_SURVEY=full, which
// scripts/plan-survey.sh sets and names this test for (the Postgres plan
// tests read the same variable the same way).
func TestAStreamsPrevIsTheDefinitionsOnEverySeedWholeMatrix(t *testing.T) {
	if os.Getenv("ARBOR_PLAN_SURVEY") != "full" {
		t.Skip("the six generated seeds with the whole matrix of reads: ARBOR_PLAN_SURVEY=full")
	}
	skipUnderRace(t)
	coordtest.StreamPrevOnSeeds(t, openForPrev(t), []int{1, 2, 3, 4, 5, 6}, true)
}

func skipUnderRace(t *testing.T) {
	t.Helper()
	if raceEnabled {
		// the seeds take minutes under the detector (the whole matrix 143 s
		// for two of them on an M5), a nightly runs the package several times,
		// and the case is about what is served, not about goroutines
		t.Skip("the generated seeds run without the race detector, as CI's integration job runs them")
	}
}

func openForPrev(t *testing.T) *sqlite.Store {
	t.Helper()
	s, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	return s
}
