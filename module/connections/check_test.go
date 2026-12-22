package connections_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/connections"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

var _ module.SessionChecker = (*connections.Module)(nil)

func (f *fixture) holdFor(t *testing.T, session string) {
	t.Helper()
	ctx := context.Background()
	alice := connections.ParticipantHolder("support", "okta|alice")
	require.NoError(t, f.store.PutState(ctx, connections.State{ID: "st-" + session, Holder: alice, Name: "jira", Session: session, CreatedAt: f.clock.Now(), ExpiresAt: f.clock.Now().Add(time.Hour * 24)}))
	require.NoError(t, f.store.PutWait(ctx, connections.Wait{Holder: alice, Name: "jira", Session: session + "w", Agent: "a", CallID: "c1", CreatedAt: f.clock.Now(), ExpiresAt: f.clock.Now().Add(time.Hour * 24)}))
}

// A flow or a held call of a session the kernel does not have is an
// orphan (the flows first, then the calls); one of a session it has is not.
func TestCheckRowsOrphansFindsTheFlowsAndCallsOfSessionsTheKernelLacks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.holdFor(t, "s1")
	f.holdFor(t, "s2")
	f.clock.Advance(2 * time.Hour)
	k := kernelHas{"s1": true, "s1w": true}

	var found []string
	after := ""
	for i := 0; i < 20; i++ {
		p, err := f.m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		for _, x := range p.Findings {
			assert.Equal(t, "connections.orphan", x.What)
			assert.Equal(t, domain.CheckSeverityError, x.Severity)
			assert.Equal(t, "support", x.App)
			found = append(found, x.Session)
		}
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	assert.Equal(t, []string{"s2", "s2w"}, found)

	page, err := f.m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10, After: "bogus"})
	assert.True(t, domain.HasCode(err, "req.invalid.params"), "%v %v", err, page)
}

// A row younger than an hour with no kernel row is a session being
// opened: a warning, with its app.
func TestCheckRowsOrphansWarnsOfAYoungRow(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.holdFor(t, "s9")
	page, err := f.m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10})
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityWarn, page.Findings[0].Severity)
	assert.Equal(t, "support", page.Findings[0].App)
}

func TestCheckRowsResidueFindsWhatAPurgedSessionLeft(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.holdFor(t, "s1")
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "support", Sessions: []string{"s1", "s1w", "gone"}}}
	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 2)
	assert.Equal(t, "connections.residue", page.Findings[0].What)
	assert.Equal(t, "s1", page.Findings[0].Session)
	assert.Equal(t, "s1w", page.Findings[1].Session)

	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s1", App: "support"}))
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s1w", App: "support"}))
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "a purge takes the module's rows")

	_, err = f.m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: "nonsense", Budget: 1})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

// A call's Read is the rows it touched, not the sessions it judged: the
// rows the sweep read for each session it returned and the rows of an
// orphan's follow-up read. A budget of one still advances.
func TestCheckRowsOrphansCountsTheRowsItTouched(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	alice := connections.ParticipantHolder("support", "okta|alice")
	for _, id := range []string{"st1", "st2", "st3"} {
		require.NoError(t, f.store.PutState(ctx, connections.State{ID: id, Holder: alice, Name: "jira", Session: "s1", CreatedAt: f.clock.Now(), ExpiresAt: f.clock.Now().Add(24 * time.Hour)}))
	}
	f.clock.Advance(2 * time.Hour)
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1}

	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, 3+3, page.Read, "three flows swept, then the same three read for the orphan")
	require.NotEmpty(t, page.Next, "and a cursor that moves on")

	q.After = page.Next
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
	assert.Zero(t, page.Read)
}
