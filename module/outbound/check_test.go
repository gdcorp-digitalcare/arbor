package outbound_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/outbound"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

// owing is a kernel that has no row for a session and says which ones still owe a lifecycle call.
type owing map[string]bool

func (owing) SessionExists(context.Context, string) (bool, error)             { return false, nil }
func (o owing) OwesLifecycleCalls(_ context.Context, id string) (bool, error) { return o[id], nil }

var _ module.SessionChecker = (*outbound.Module)(nil)

// A cursor of a session the kernel does not have is an orphan; one of a
// session it has is not.
func TestCheckRowsOrphansFindsTheCursorsOfSessionsTheKernelLacks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	for _, id := range []string{"s1", "s2", "s3"} {
		require.NoError(t, f.m.SessionOpening(ctx, module.SessionRef{ID: id, App: "support", Revision: 1}, decl(t, webhook("https://hooks.example/x"))))
	}
	page, err := f.m.CheckRows(ctx, kernelHas{"s1": true, "s3": true}, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10})
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "s2", page.Findings[0].Session)
	assert.Equal(t, "outbound.orphan", page.Findings[0].What)
	assert.Empty(t, page.Next)
	assert.Equal(t, 3, page.Read)

	// a budget of one reads one session a call and pages by the cursor it hands back
	var found []string
	after := ""
	for i := 0; i < 10; i++ {
		p, err := f.m.CheckRows(ctx, kernelHas{"s1": true, "s3": true}, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		for _, x := range p.Findings {
			found = append(found, x.Session)
		}
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	assert.Equal(t, []string{"s2"}, found)
}

func TestCheckRowsResidueFindsWhatAPurgedSessionLeft(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	require.NoError(t, f.m.SessionOpening(ctx, ref, decl(t, webhook("https://hooks.example/x"))))
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "support", Sessions: []string{"s1", "gone"}}}

	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "outbound.residue", page.Findings[0].What)
	assert.Equal(t, "s1", page.Findings[0].Session)

	require.NoError(t, f.m.SessionDeleted(ctx, ref))
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "a purge takes the module's rows")

	_, err = f.m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: "nonsense", Budget: 1})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

// A cursor younger than an hour with no kernel row is a session being
// opened (the module writes first) or a failed open: a warning, with its
// app; older, an error. A session that still owes a lifecycle call is not
// judged.
func TestCheckRowsOrphansWarnsOfAYoungCursorAndLeavesOutAnOwingSession(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	require.NoError(t, f.m.SessionOpening(ctx, ref, decl(t, webhook("https://hooks.example/x"))))
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10}

	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityWarn, page.Findings[0].Severity)
	assert.Equal(t, "support", page.Findings[0].App)

	f.clock.Advance(2 * time.Hour)
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityError, page.Findings[0].Severity)
	assert.Equal(t, "support", page.Findings[0].App)

	page, err = f.m.CheckRows(ctx, owing{"s1": true}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
}
