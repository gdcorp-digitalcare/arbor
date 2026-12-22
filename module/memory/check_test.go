package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/memory"
)

type kernelHas map[string]bool

func (k kernelHas) SessionExists(_ context.Context, id string) (bool, error) { return k[id], nil }
func (k kernelHas) OwesLifecycleCalls(context.Context, string) (bool, error) { return false, nil }

var _ module.SessionChecker = (*mem.Module)(nil)

func noteOf(t *testing.T, m *mem.Module, app, session string, at time.Time) {
	t.Helper()
	_, err := m.Store().Put(context.Background(), mem.Write{Ref: mem.Ref{App: app, Session: session, Among: mem.AmongAll, Key: "k"}, Text: "x",
		Call: mem.Call{App: app, Session: session, By: "a1", ID: "c-" + session, At: at}})
	require.NoError(t, err)
}

// A note of a session the kernel does not have is an orphan, with its app;
// one of a session it has is not; the sweep pages by (app, session).
func TestCheckRowsOrphansFindsTheNotesOfSessionsTheKernelLacks(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0.Add(3 * time.Hour)}
	m := mem.New(memory.New(), c)
	noteOf(t, m, "support", "s1", t0)
	noteOf(t, m, "support", "s2", t0)
	noteOf(t, m, "rpg", "s3", t0)
	k := kernelHas{"s1": true}

	var found []domain.CheckFinding
	after := ""
	for i := 0; i < 10; i++ {
		p, err := m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1, After: after})
		require.NoError(t, err)
		found = append(found, p.Findings...)
		if p.Next == "" {
			break
		}
		after = p.Next
	}
	require.Len(t, found, 2)
	assert.Equal(t, "s3", found[0].Session, "rpg sorts before support")
	assert.Equal(t, "rpg", found[0].App)
	assert.Equal(t, "s2", found[1].Session)
	assert.Equal(t, "support", found[1].App)
	for _, f := range found {
		assert.Equal(t, "memory.orphan", f.What)
		assert.Equal(t, domain.CheckSeverityError, f.Severity)
	}

	_, err := m.CheckRows(ctx, k, domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10, After: "no-separator"})
	assert.True(t, domain.HasCode(err, "req.invalid.params"), "%v", err)
}

// A note written less than an hour ago with no kernel row is a session
// being opened: a warning.
func TestCheckRowsOrphansWarnsOfAYoungNote(t *testing.T) {
	ctx := context.Background()
	c := &clock{t: t0.Add(10 * time.Minute)}
	m := mem.New(memory.New(), c)
	noteOf(t, m, "support", "s9", t0)
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 10}
	page, err := m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, domain.CheckSeverityWarn, page.Findings[0].Severity)

	c.t = t0.Add(2 * time.Hour)
	page, err = m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Equal(t, domain.CheckSeverityError, page.Findings[0].Severity)
}

func TestCheckRowsResidueFindsWhatAPurgedSessionLeft(t *testing.T) {
	ctx := context.Background()
	m := mem.New(memory.New(), &clock{t: t0})
	noteOf(t, m, "support", "s1", t0)
	q := domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{App: "support", Sessions: []string{"s1", "gone"}}}
	page, err := m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "memory.residue", page.Findings[0].What)
	assert.Equal(t, "s1", page.Findings[0].Session)

	require.NoError(t, m.SessionDeleted(ctx, module.SessionRef{ID: "s1", App: "support"}))
	page, err = m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings, "a purge takes the module's rows")

	page, err = m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: domain.CheckRowsResidue, Residue: &domain.CheckResidueSet{Sessions: []string{"s1"}}})
	require.NoError(t, err)
	assert.Len(t, page.Skipped, 1, "the rows are the app's: with no app it says it did not look")

	_, err = m.CheckRows(ctx, kernelHas{}, domain.CheckRowsQuery{What: "nonsense", Budget: 1})
	assert.True(t, domain.HasCode(err, "req.invalid.params"))
}

// A call's Read is the rows it touched, not the sessions it judged: the
// notes the sweep read for each session it returned and the notes, history
// and calls of an orphan's follow-up read. A budget of one still advances.
func TestCheckRowsOrphansCountsTheRowsItTouched(t *testing.T) {
	ctx := context.Background()
	m := mem.New(memory.New(), &clock{t: t0.Add(3 * time.Hour)})
	for _, key := range []string{"a", "b", "c"} {
		_, err := m.Store().Put(ctx, mem.Write{Ref: mem.Ref{App: "support", Session: "s1", Among: mem.AmongAll, Key: key}, Text: "x",
			Call: mem.Call{App: "support", Session: "s1", By: "a1", ID: "c-" + key, At: t0}})
		require.NoError(t, err)
	}
	noteOf(t, m, "support", "s2", t0)
	q := domain.CheckRowsQuery{What: domain.CheckRowsOrphans, Budget: 1}

	page, err := m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, "s1", page.Findings[0].Session)
	assert.Equal(t, 3+(3+3+3), page.Read, "three notes swept, then three notes, three revisions and three calls")
	require.NotEmpty(t, page.Next)

	q.After = page.Next
	page, err = m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	require.Len(t, page.Findings, 1)
	assert.Equal(t, 1+(1+1+1), page.Read)

	q.After = page.Next
	page, err = m.CheckRows(ctx, kernelHas{}, q)
	require.NoError(t, err)
	assert.Empty(t, page.Findings)
	assert.Zero(t, page.Read, "nothing left to read")
	assert.Empty(t, page.Next)
}
