package arbor_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	qualitymod "github.com/loaapp/arbor/module/quality"
	qmemory "github.com/loaapp/arbor/module/quality/store/memory"
	qsqlite "github.com/loaapp/arbor/module/quality/store/sqlite"
	"github.com/loaapp/arbor/module/quality/storetest"
	kernelsqlite "github.com/loaapp/arbor/store/sqlite"
)

// The order the views read a session's grades in (and the activity walk's
// judge places them in) is a function of the set: the window's first
// position ascending, the eval's name ascending, then the grade's key
// descending (the later version first, by its number: 10 before 9; then the
// source's key), on the memory store and SQLite (Postgres under the
// integration tag). A regrade that moves only matched_at (the same key and
// value put again at a later clock) moves nothing: the same grades in the
// same order, so the same view, state print and cache key, which are
// functions of that slice.
func TestSessionGradesAreOrderedByTheirSetOnTheMemoryStore(t *testing.T) {
	checkSessionGradesOrder(t, qmemory.New())
}

func TestSessionGradesAreOrderedByTheirSetOnSQLite(t *testing.T) {
	k, err := kernelsqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = k.DB().Close() })
	st, err := qsqlite.New(k.DB())
	require.NoError(t, err)
	checkSessionGradesOrder(t, st)
}

func checkSessionGradesOrder(t *testing.T, st qualitymod.Store) {
	t.Helper()
	ctx := context.Background()
	t0 := storetest.T0
	for _, e := range []struct {
		name string
		v    int
	}{{"tone", 1}, {"tone", 9}, {"tone", 10}, {"accuracy", 1}} {
		require.NoError(t, st.PutEval(ctx, storetest.SampleEval("shop", e.name, e.v, t0)))
	}
	put := func(eval string, v int, from int64, matched time.Duration, src qualitymod.GradeSource) {
		t.Helper()
		g := storetest.SampleGrade("shop", eval, v, "s1", from, t0.Add(matched))
		g.Source, g.At = src, t0.Add(time.Hour) // At fixed: only matched_at moves between puts
		require.NoError(t, st.PutGrade(ctx, g))
	}
	onDemand := qualitymod.GradeSource{Kind: qualitymod.SourceOnDemand}
	probe := qualitymod.GradeSource{Kind: qualitymod.SourceProbe, Probe: "p1"}
	// the store lists an eval's grades newest matched first: each tie below
	// is put so that order is not this one
	put("tone", 1, 12, 5*time.Minute, onDemand)
	put("tone", 9, 12, 4*time.Minute, onDemand)
	put("tone", 10, 12, 1*time.Minute, onDemand)
	put("tone", 10, 12, 2*time.Minute, probe)
	put("accuracy", 1, 12, 9*time.Minute, onDemand)
	put("tone", 1, 4, 0, onDemand)
	read := arbor.SessionGradesOver(t, st)
	got, err := read(ctx, "shop", "s1")
	require.NoError(t, err)
	names := make([]string, 0, len(got))
	for _, g := range got {
		names = append(names, fmt.Sprintf("%d %s v%d %s", g.FromPos, g.Eval, g.Version, g.Source.Kind))
	}
	require.Equal(t, []string{
		"4 tone v1 on_demand",
		"12 accuracy v1 on_demand",
		"12 tone v10 probe", // source key probe:p1 after on_demand, descending
		"12 tone v10 on_demand",
		"12 tone v9 on_demand", // 10 before 9: by number, not by the key's text
		"12 tone v1 on_demand",
	}, names)
	before, err := json.Marshal(got)
	require.NoError(t, err)
	// a regrade moving only matched_at: v9 and v1 put again, now matched last
	put("tone", 9, 12, 30*time.Minute, onDemand)
	put("tone", 1, 12, 31*time.Minute, onDemand)
	again, err := read(ctx, "shop", "s1")
	require.NoError(t, err)
	after, err := json.Marshal(again)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "the same grades in the same order")
}
