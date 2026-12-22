package schedules_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/schedules"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

var _ module.SessionChecker = (*schedules.Module)(nil)

// fired records two firings of one schedule, the second of session s2: the
// firing log names both sessions and the run's last firing names s2.
func (f *fixture) fired(t *testing.T, sessions ...string) {
	t.Helper()
	ctx := context.Background()
	tick := t0.Add(time.Hour)
	_, err := f.store.Arm(ctx, "brief", "morning", "0 * * * *", tick, t0)
	require.NoError(t, err)
	for i, s := range sessions {
		at := tick.Add(time.Duration(i) * time.Hour)
		ok, err := f.store.Claim(ctx, "brief", "morning", at, "n1", at.Add(time.Minute), at)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, f.store.Record(ctx, "n1", schedules.Firing{App: "brief", Name: "morning", Tick: at, At: at, Outcome: domain.ScheduleFired, Session: s, Opened: true},
			at.Add(time.Hour), time.Time{}, 0))
	}
}

func TestCheckRowsOrphansSweepsTheFiringsThenTheRuns(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.fired(t, "s1", "s2")
	kernel := kernelHas{"s1": true}

	var found []string
	after, calls := "", 0
	for {
		calls++
		require.Less(t, calls, 20)
		page, err := f.m.CheckRows(ctx, kernel, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		for _, x := range page.Findings {
			found = append(found, x.Session)
			assert.Equal(t, "schedules.orphan", x.What)
		}
		if page.Next == "" {
			break
		}
		after = page.Next
	}
	assert.Equal(t, []string{"s2", "s2"}, found, "the firing log and the run's last firing each name s2")

	// a purge clears the session from both
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s2", App: "brief"}))
	page, err := f.m.CheckRows(ctx, kernel, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 100})
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
}

func TestCheckRowsResidueCountsWhatStillNamesAPurgedSession(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.fired(t, "s1", "s2")
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "brief", Sessions: []string{"s1", "s2", "s3"}}}
	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 2)
	assert.Equal(t, "s1", page.Findings[0].Session)
	assert.Equal(t, "s2", page.Findings[1].Session)
	assert.Equal(t, "schedules.residue", page.Findings[0].What)

	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s1", App: "brief"}))
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s2", App: "brief"}))
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
}
