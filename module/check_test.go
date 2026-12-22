package module_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

type hostOf map[string]bool

func (h hostOf) SessionExists(_ context.Context, id string) (bool, error) { return h[id], nil }
func (h hostOf) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

// flicker answers "no" the first time it is asked of a session and "yes"
// after: a session the sweep read mid-write.
type flicker struct{ asked map[string]int }

func (f *flicker) SessionExists(_ context.Context, id string) (bool, error) {
	f.asked[id]++
	return f.asked[id] > 1, nil
}
func (f *flicker) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

func pageOf(ids ...string) func(context.Context, string, int) ([]string, error) {
	return func(_ context.Context, after string, n int) ([]string, error) {
		var out []string
		for _, id := range ids {
			if id > after && len(out) < n {
				out = append(out, id)
			}
		}
		return out, nil
	}
}

func TestCheckOrphanSessionsReportsTheSessionsTheKernelLacksAndPages(t *testing.T) {
	ctx := context.Background()
	host := hostOf{"a": true, "c": true}
	var got []domain.CheckFinding
	after, calls := "", 0
	for {
		calls++
		page, err := module.CheckOrphanSessions(ctx, host, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, After: after, Budget: 2}, "outbound", "cursors", pageOf("a", "b", "c", "d", "e"), nil)
		require.NoError(t, err)
		got = append(got, page.Findings...)
		if page.Next == "" {
			break
		}
		after = page.Next
		require.Less(t, calls, 10)
	}
	var ids []string
	for _, f := range got {
		ids = append(ids, f.Session)
		assert.Equal(t, domain.CheckOrphan, f.Check)
		assert.Equal(t, domain.CheckSeverityError, f.Severity)
		assert.Equal(t, "outbound.orphan", f.What)
		assert.Contains(t, f.Detail, "cursors")
	}
	assert.Equal(t, []string{"b", "d", "e"}, ids)
	assert.GreaterOrEqual(t, calls, 3, "a budget of two reads five rows in three calls")
}

func TestCheckOrphanSessionsAsksAgainBeforeItReportsAMiss(t *testing.T) {
	f := &flicker{asked: map[string]int{}}
	page, err := module.CheckOrphanSessions(context.Background(), f, domain.CheckRowsQuery{Budget: 10}, "m", "rows", pageOf("x"), nil)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
	assert.Equal(t, 2, f.asked["x"])
}

func TestCheckResidueSessionsReportsWhatEachSessionLeft(t *testing.T) {
	page, err := module.CheckResidueSessions(context.Background(), domain.CheckRowsQuery{
		What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "care", Partition: "p", Sessions: []string{"s1", "s2"}}}, "schedules",
		func(_ context.Context, s string) (string, error) {
			if s == "s2" {
				return "2 firings name it", nil
			}
			return "", nil
		})
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	f := page.Findings[0]
	assert.Equal(t, domain.CheckResidue, f.Check)
	assert.Equal(t, "schedules.residue", f.What)
	assert.Equal(t, "s2", f.Session)
	assert.Equal(t, "care", f.App)
	assert.Contains(t, f.Detail, "2 firings name it")
	assert.Equal(t, 2, page.Read)
}

// owedHost is a kernel that lacks every session and owes lifecycle calls of some.
type owedHost struct{ owed map[string]bool }

func (owedHost) SessionExists(context.Context, string) (bool, error) { return false, nil }
func (h owedHost) OwesLifecycleCalls(_ context.Context, id string) (bool, error) {
	return h.owed[id], nil
}

// A session that still owes a lifecycle call is a purge or an open in
// flight: its leftovers are the retry's, and the stale check judges the
// retry. It is not an orphan.
func TestCheckOrphanSessionsLeavesOutASessionThatStillOwesALifecycleCall(t *testing.T) {
	page, err := module.CheckOrphanSessions(context.Background(), owedHost{owed: map[string]bool{"b": true}}, domain.CheckRowsQuery{Budget: 10}, "m", "rows", pageOf("a", "b"), nil)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "a", page.Findings[0].Session)
}

// A row the module calls young is a warning, not an error (a session being
// opened is written by the module before the kernel), and carries the app
// the row names.
func TestCheckOrphanSessionsWarnsOfAYoungOrphanAndNamesItsApp(t *testing.T) {
	inspect := func(_ context.Context, id string) (module.OrphanInfo, error) {
		return module.OrphanInfo{App: "care-" + id, Young: id == "a"}, nil
	}
	page, err := module.CheckOrphanSessions(context.Background(), owedHost{}, domain.CheckRowsQuery{Budget: 10}, "m", "rows", pageOf("a", "b"), inspect)
	require.NoError(t, err)
	require.Len(t, page.Findings, 2)
	assert.Equal(t, domain.CheckSeverityWarn, page.Findings[0].Severity)
	assert.Equal(t, "care-a", page.Findings[0].App)
	assert.Equal(t, domain.CheckSeverityError, page.Findings[1].Severity)
	assert.Equal(t, "care-b", page.Findings[1].App)
}

func TestCheckOrphanSourcesSweepsEachTableInOrderAndRefusesAForeignCursor(t *testing.T) {
	ctx := context.Background()
	host := hostOf{"a": true}
	sources := []module.SessionSource{
		{Tag: "x", What: "xs", Page: pageOf("a", "b")},
		{Tag: "y", What: "ys", Page: pageOf("a", "c")},
	}
	var found []string
	after := ""
	for i := 0; i < 10; i++ {
		page, err := module.CheckOrphanSources(ctx, host, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, After: after, Budget: 1}, "m", sources, nil)
		require.NoError(t, err)
		for _, f := range page.Findings {
			found = append(found, f.Session+":"+f.Detail[:0])
		}
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	assert.Equal(t, []string{"b:", "c:"}, found)

	_, err := module.CheckOrphanSources(ctx, host, domain.CheckRowsQuery{After: "z:a", Budget: 1}, "m", sources, nil)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
	_, err = module.CheckOrphanSources(ctx, host, domain.CheckRowsQuery{After: "nocolon", Budget: 1}, "m", sources, nil)
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

func sweepAll(t *testing.T, host domain.CheckHost, sources []module.SessionSource, budget int, after string) (found []string, nexts []string) {
	t.Helper()
	for i := 0; i < 20; i++ {
		page, err := module.CheckOrphanSources(context.Background(), host, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, After: after, Budget: budget}, "m", sources, nil)
		require.NoError(t, err)
		for _, f := range page.Findings {
			found = append(found, f.Session)
		}
		nexts = append(nexts, page.Next)
		if page.Next == "" {
			return found, nexts
		}
		after = page.Next
	}
	t.Fatal("the sweep did not end")
	return
}

// The seams of CheckOrphanSources: a table that ends on a partial page hands
// over to the next at its tag with no cursor; an empty first table is one
// empty page; a resume in the middle of the second table starts after the
// session it names; a session id with a colon survives the cursor.
func TestCheckOrphanSourcesSeams(t *testing.T) {
	ctx := context.Background()
	host := hostOf{}
	x := module.SessionSource{Tag: "x", What: "xs", Page: pageOf("a", "b")}
	y := module.SessionSource{Tag: "y", What: "ys", Page: pageOf("c", "d", "e", "f")}

	// budget 3: x holds two, a partial page, so the call ends at the next tag
	page, err := module.CheckOrphanSources(ctx, host, domain.CheckRowsQuery{Budget: 3}, "m", []module.SessionSource{x, y}, nil)
	require.NoError(t, err)
	assert.Equal(t, "y:", page.Next)
	assert.Equal(t, 2, page.Read)
	require.Len(t, page.Findings, 2)
	// then y from its start, a full page, then the rest
	found, nexts := sweepAll(t, host, []module.SessionSource{x, y}, 3, "y:")
	assert.Equal(t, []string{"c", "d", "e", "f"}, found)
	assert.Equal(t, []string{"y:e", ""}, nexts)

	// a resume in the middle of the second table
	found, _ = sweepAll(t, host, []module.SessionSource{x, y}, 3, "y:c")
	assert.Equal(t, []string{"d", "e", "f"}, found)

	// an empty first table
	empty := module.SessionSource{Tag: "x", What: "xs", Page: pageOf()}
	page, err = module.CheckOrphanSources(ctx, host, domain.CheckRowsQuery{Budget: 3}, "m", []module.SessionSource{empty, y}, nil)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
	assert.Zero(t, page.Read)
	assert.Equal(t, "y:", page.Next)

	// a session id with a colon in it, as a cursor "y:y:a:b"
	odd := module.SessionSource{Tag: "y", What: "ys", Page: pageOf("y:a:b", "y:a:c")}
	found, nexts = sweepAll(t, host, []module.SessionSource{x, odd}, 1, "y:")
	assert.Equal(t, []string{"y:a:b", "y:a:c"}, found)
	assert.Equal(t, "y:y:a:b", nexts[0])
}
