package arbor

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	qualitymod "github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// SessionGradesOver is the root's hook of a session's grades (sessionGrades)
// over a quality module on st: the tests' seam, for the order the views read
// grades in on every store.
func SessionGradesOver(t testing.TB, st qualitymod.Store) func(context.Context, string, string) ([]usecase.LedgerGrade, error) {
	t.Helper()
	m, err := qualitymod.New(qualitymod.Deps{Store: st, Blobs: memory.NewArtifactStore(), Archiver: noArchiver{},
		Clock: memory.NewClock(time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)), IDs: &countIDs{}})
	require.NoError(t, err)
	return sessionGrades(m)
}

type noArchiver struct{}

func (noArchiver) Archive(context.Context, string, int64) (qualitymod.Captured, error) {
	return qualitymod.Captured{}, nil
}

type countIDs struct{ n int }

func (c *countIDs) NewID() string { c.n++; return time.Duration(c.n).String() }
