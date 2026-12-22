package artifacts_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/artifacts"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

var _ module.SessionChecker = (*artifacts.Module)(nil)

// put writes a version with content of its own (the store keeps no version
// for content the instance already has).
func (f *fixture) put(t *testing.T, app, scope string, at time.Time) {
	t.Helper()
	f.n++
	_, _, err := f.store.Put(context.Background(), artifacts.Version{ID: artifacts.ID{App: app, Scope: scope, Kind: "draft", Name: "plan"}, Ref: fmt.Sprintf("r%d", f.n), CreatedBy: "a1", CreatedAt: at}, nil)
	require.NoError(t, err)
}

// An instance of a session the kernel does not have is an orphan, whatever
// the scope under the session (its own, an agent's); the app's and a
// partition's instances name no session; the sweep pages by scope.
func TestCheckRowsOrphansFindsTheInstancesOfSessionsTheKernelLacks(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old := f.clock.t.Add(-3 * time.Hour)
	f.put(t, "rpg", "session:s1", old)
	f.put(t, "rpg", "session:s2", old)
	f.put(t, "rpg", "session:s2/agent:a1", old)
	f.put(t, "rpg", "partition:vale", old)
	f.put(t, "rpg", "app", old)
	k := kernelHas{"s1": true}

	var found []domain.CheckFinding
	after := ""
	for i := 0; i < 10; i++ {
		p, err := f.m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		found = append(found, p.Findings...)
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	require.NotEmpty(t, found)
	for _, x := range found {
		assert.Equal(t, "s2", x.Session, "a session reported once, whatever its scopes")
		assert.Equal(t, "artifacts.orphan", x.What)
		assert.Equal(t, "rpg", x.App)
		assert.Equal(t, domain.CheckSeverityError, x.Severity)
	}
	assert.Len(t, found, 1)

	_, err := f.m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10, After: "no-separator"})
	assert.True(t, domain.HasCode(err, "req.invalid.params"), "%v", err)
}

// An instance written less than an hour ago with no kernel row is a session
// being opened: a warning.
func TestCheckRowsOrphansWarnsOfAYoungInstance(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.put(t, "rpg", "session:s9", f.clock.t)
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10}
	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityWarn, page.Findings[0].Severity)

	f.clock.t = f.clock.t.Add(2 * time.Hour)
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Equal(t, domain.CheckSeverityError, page.Findings[0].Severity)
}

func TestCheckRowsResidueFindsWhatAPurgedSessionLeft(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.put(t, "rpg", "session:s1/agent:a1", f.clock.t)
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "rpg", Sessions: []string{"s1", "gone"}}}
	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "artifacts.residue", page.Findings[0].What)
	assert.Equal(t, "s1", page.Findings[0].Session)

	require.NoError(t, f.m.SessionDeleted(ctx, module.SessionRef{ID: "s1", App: "rpg", Partition: "vale"}))
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "a purge takes the module's rows")

	page, err = f.m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{Sessions: []string{"s1"}}})
	require.NoError(t, err)
	assert.Len(t, page.Skipped, 1, "the rows are the app's: with no app it says it did not look")

	_, err = f.m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: "nonsense", Budget: 1})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

// A call's Read is the rows it touched, not the sessions it judged: the
// index entries of every scope the sweep fetched (a session of many
// versions is many) and the rows of an orphan's follow-up read. A budget
// smaller than one session's rows still advances: it judges one session.
func TestCheckRowsOrphansCountsTheRowsItTouched(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old := f.clock.t.Add(-3 * time.Hour)
	for range 3 {
		f.put(t, "rpg", "session:s2", old)
	}
	for range 2 {
		f.put(t, "rpg", "session:s2/agent:a1", old)
	}
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1}

	page, err := f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1, "a budget of one row judges the one session")
	assert.Equal(t, 3+5, page.Read, "the three versions the sweep read and the five its tree holds")
	require.NotEmpty(t, page.Next, "and a cursor that moves on")

	q.After = page.Next
	page, err = f.m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "the agent's scope is the session already judged")
	assert.Equal(t, 2, page.Read, "its two versions were read to see it")
	assert.Empty(t, page.Next)
}
