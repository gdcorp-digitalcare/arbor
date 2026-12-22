package quality_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/storetest"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

var _ module.SessionChecker = (*quality.Module)(nil)

// A follow of a session the kernel does not have is an orphan.
func TestCheckRowsOrphansFindsTheFollowsOfSessionsTheKernelLacks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	for _, id := range []string{"s1", "s2", "s3"} {
		require.NoError(t, f.store.OpenFollow(ctx, storetest.SampleFollow("shop", id, T0)))
	}
	var found []string
	after, calls := "", 0
	for {
		calls++
		require.Less(t, calls, 10)
		page, err := f.m.CheckRows(ctx, kernelHas{"s1": true, "s3": true}, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		for _, x := range page.Findings {
			found = append(found, x.Session)
			assert.Equal(t, "quality.orphan", x.What)
			assert.Equal(t, "shop", x.App, "the finding names the app its follow names")
		}
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	assert.Equal(t, []string{"s2"}, found)
}

// What a purge takes of a live session (its follow, its matches, its
// grades as a live session, its probe runs) is looked for by the app;
// a replay's grades, which are its run's own, are not residue.
func TestCheckRowsResidueFindsTheRowsAPurgeTakes(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	require.NoError(t, f.store.OpenFollow(ctx, storetest.SampleFollow("shop", "s1", T0)))
	_, err := f.store.AddMatch(ctx, storetest.SampleMatch("shop", "m1", "asks-first", "s1", 3, T0))
	require.NoError(t, err)
	require.NoError(t, f.store.PutEval(ctx, storetest.SampleEval("shop", "asks-first", 1, T0)))
	g := quality.Grade{App: "shop", Eval: "asks-first", Version: 1, Session: "s1", Source: quality.GradeSource{Kind: quality.SourceOnDemand}, MatchedAt: T0, At: T0}
	require.NoError(t, f.store.PutGrade(ctx, g))
	replay := g
	replay.Session, replay.Run, replay.Source = "s2", "run1", quality.GradeSource{Kind: quality.SourceRun, Run: "run1", RunKind: quality.RunExperiment}
	require.NoError(t, f.store.PutGrade(ctx, replay))
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "shop", Sessions: []string{"s1", "s2"}}}

	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1, "%v", page.Findings)
	assert.Equal(t, "s1", page.Findings[0].Session)
	assert.Equal(t, "quality.residue", page.Findings[0].What)
	assert.Contains(t, page.Findings[0].Detail, "follow")
	assert.Contains(t, page.Findings[0].Detail, "match")
	assert.Contains(t, page.Findings[0].Detail, "grade")

	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s1", App: "shop"}))
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "a purge takes them")

	q.Residue.App = ""
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "without the app there is nothing to look in")
}

// Without an app the module cannot look (its rows are the app's), and says
// so rather than answering "nothing left".
func TestCheckRowsResidueWithoutAnAppSaysItWasNotChecked(t *testing.T) {
	f := newFixture(t)
	page, err := f.m.CheckRows(context.Background(), kernelHas{}, domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{Sessions: []string{"s1"}}})
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
	require.Len(t, page.Skipped, 1)
	assert.Equal(t, "quality: not checked, the answer names no app", page.Skipped[0].Reason)
}
