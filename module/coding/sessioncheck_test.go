package coding_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/storetest"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

var _ module.SessionChecker = (*coding.Module)(nil)

// rowsOf gives each session a workspace, an approval and a held wait.
func (f *fixture) rowsOf(t *testing.T, sessions ...string) {
	t.Helper()
	ctx := context.Background()
	for _, s := range sessions {
		_, _, err := f.store.Create(ctx, storetest.Sample(s+".ws", s))
		require.NoError(t, err)
		require.NoError(t, f.store.RememberApproval(ctx, s+"a", "shell:make", "ops", f.clock.Now()))
		require.NoError(t, f.store.AddWait(ctx, storetest.SampleWait("w-"+s, s+".ws", s+"w")))
	}
}

// A workspace, an approval or a held wait of a session the kernel does not
// have is an orphan (the workspaces first, then the approvals, then the
// waits); a session the kernel has is not.
func TestCheckRowsOrphansFindsTheRowsOfSessionsTheKernelLacks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.rowsOf(t, "s1", "s2")
	f.clock.Advance(2 * time.Hour)
	k := kernelHas{"s1": true, "s1a": true, "s1w": true}

	var found []string
	after := ""
	for i := 0; i < 20; i++ {
		p, err := f.m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		for _, x := range p.Findings {
			assert.Equal(t, "coding.orphan", x.What)
			assert.Equal(t, domain.CheckSeverityError, x.Severity)
			found = append(found, x.Session)
		}
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	assert.Equal(t, []string{"s2", "s2a", "s2w"}, found)

	_, err := f.m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10, After: "bogus"})
	assert.True(t, domain.HasCode(err, "req.invalid.params"), "%v", err)
}

// A workspace opened less than an hour ago with no kernel row is a warning,
// with its app; an hour on, an error.
func TestCheckRowsOrphansWarnsOfAYoungWorkspace(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, err := f.store.Create(ctx, storetest.Sample("s9.ws", "s9"))
	require.NoError(t, err)
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10}
	f.clock.Advance(10 * time.Minute)
	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityWarn, page.Findings[0].Severity)
	assert.Equal(t, "fixer", page.Findings[0].App)

	f.clock.Advance(2 * time.Hour)
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityError, page.Findings[0].Severity)
}

func TestCheckRowsResidueFindsWhatAPurgedSessionLeft(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.rowsOf(t, "s1")
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "fixer", Sessions: []string{"s1", "s1a", "s1w", "gone"}}}
	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 3)
	for _, x := range page.Findings {
		assert.Equal(t, "coding.residue", x.What)
	}

	for _, id := range []string{"s1", "s1a", "s1w"} {
		require.NoError(t, f.m.SessionDeleted(ctx, module.SessionRef{ID: id, App: "fixer"}))
	}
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
	for _, a := range []string{"s1.a", "s1.b", "s1.c"} {
		_, _, err := f.store.Create(ctx, storetest.Sample(a, "s1"))
		require.NoError(t, err)
	}
	f.clock.Advance(2 * time.Hour)
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1}

	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, 3+3, page.Read, "three workspaces swept, then the same three read for the orphan")
	require.NotEmpty(t, page.Next, "and a cursor that moves on")

	q.After = page.Next
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
	assert.Zero(t, page.Read)
}
