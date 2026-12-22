package coding_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/store/memory"
)

type fixture struct {
	store *codingmem.Store
	clock *memory.Clock
	m     *coding.Module
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: codingmem.New(), clock: memory.NewClock(storetest.T0)}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	f.m = m
	return f
}

func (f *fixture) ids() domain.IDGen { return memory.NewIDGen("id") }

func TestModulePassesTheHarness(t *testing.T) {
	f := newFixture(t)
	moduletest.Run(t, f.m, moduletest.Spec{})
}

func TestNewRefusesMissingDeps(t *testing.T) {
	_, err := coding.New(coding.Deps{})
	assert.Error(t, err)
}

// A bundle declares uses.coding with nothing: the policy is the
// environment's.
func TestDeclare(t *testing.T) {
	f := newFixture(t)
	for _, ok := range []string{``, `null`, `{}`} {
		d, err := f.m.Declare(json.RawMessage(ok))
		require.NoError(t, err, ok)
		assert.JSONEq(t, `{}`, string(d))
	}
	_, err := f.m.Declare(json.RawMessage(`{"repo":"x"}`))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = f.m.Declare(json.RawMessage(`[1]`))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

func TestActionsAreTheModules(t *testing.T) {
	f := newFixture(t)
	var names []string
	for _, a := range f.m.Actions() {
		names = append(names, a.Name)
		assert.True(t, domain.ValidModuleAction(a.Name), a.Name)
	}
	assert.Equal(t, []string{"coding.read", "coding.write", "coding.run"}, names)
}

func TestHome(t *testing.T) {
	assert.Equal(t, "coding~fix%20er~outputs", coding.Home("fix er"))
}

// A session's close ends its open workspaces; a closed one keeps its
// first close.
func TestSessionClosedClosesOpenWorkspaces(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, err := f.store.Create(ctx, storetest.Sample("s1.a", "s1"))
	require.NoError(t, err)
	_, _, err = f.store.Create(ctx, storetest.Sample("s1.b", "s1"))
	require.NoError(t, err)
	require.NoError(t, f.store.Close(ctx, "s1.b", storetest.T0.Add(-time.Hour)))
	_, _, err = f.store.Create(ctx, storetest.Sample("s2.a", "s2"))
	require.NoError(t, err)

	f.clock.Advance(time.Minute)
	require.NoError(t, f.m.SessionClosed(ctx, module.SessionRef{ID: "s1", App: "fixer"}))
	a, _ := f.store.Get(ctx, "s1.a")
	assert.Equal(t, coding.StateClosed, a.State)
	assert.Equal(t, storetest.T0.Add(time.Minute), a.ClosedAt)
	b, _ := f.store.Get(ctx, "s1.b")
	assert.Equal(t, storetest.T0.Add(-time.Hour), b.ClosedAt, "the first close stands")
	other, _ := f.store.Get(ctx, "s2.a")
	assert.Equal(t, coding.StateOpen, other.State, "another session's stays open")
}

// A fork gives each renamed workspace actor a forked row: its origin, the
// origin's mirror and head, no clone. One opened after the fork's position
// is not copied; a repeat changes nothing.
func TestSessionForkedAsCopiesTheRenamedWorkspaces(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	a := storetest.Sample("s1.a", "s1")
	a.Head = "2222"
	_, _, err := f.store.Create(ctx, a)
	require.NoError(t, err)
	late := storetest.Sample("s1.late", "s1")
	late.OpenedAt = storetest.T0.Add(time.Hour)
	_, _, err = f.store.Create(ctx, late)
	require.NoError(t, err)
	_, _, err = f.store.Create(ctx, storetest.Sample("s1.unnamed", "s1"))
	require.NoError(t, err)

	from, to := module.SessionRef{ID: "s1", App: "fixer", Partition: "acme"}, module.SessionRef{ID: "s2", App: "fixer", Partition: "acme"}
	actors := map[string]string{"s1.a": "s2.a", "s1.late": "s2.late"}
	require.NoError(t, f.m.SessionForkedAs(ctx, from, to, 7, storetest.T0.Add(time.Minute), actors))
	require.NoError(t, f.m.SessionForkedAs(ctx, from, to, 7, storetest.T0.Add(time.Minute), actors), "a repeat")

	ws, err := f.store.List(ctx, "s2")
	require.NoError(t, err)
	require.Len(t, ws, 1, "the late one opened after the fork's position; the unnamed one is not the fork's")
	w := ws[0]
	assert.Equal(t, "s2.a", w.Actor)
	assert.Equal(t, coding.StateForked, w.State)
	assert.Equal(t, "s1.a", w.Origin)
	assert.Equal(t, a.Mirror, w.Mirror)
	assert.Equal(t, "2222", w.Head)
	assert.Empty(t, w.Clone, "the clone is made at its first operation")
	assert.Equal(t, a.Policy, w.Policy)
	assert.Equal(t, "acme", w.Partition, "the fork's session's partition")

	require.NoError(t, f.m.SessionForked(ctx, from, module.SessionRef{ID: "s3", App: "fixer"}, 7, time.Time{}))
	none, _ := f.store.List(ctx, "s3")
	assert.Empty(t, none, "without the fork's actor ids nothing is copied")
}

func TestSessionExportShowsNoPaths(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	_, _, err := f.store.Create(ctx, storetest.Sample("s1.a", "s1"))
	require.NoError(t, err)
	raw, err := f.m.SessionExport(ctx, module.SessionRef{ID: "s1", App: "fixer"})
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "/home/", "the node's paths stay on the node")
	assert.Contains(t, string(raw), `"branch":"arbor/s1/repo"`)
	require.NoError(t, f.m.SessionDeleted(ctx, module.SessionRef{ID: "s1", App: "fixer"}))
	raw, err = f.m.SessionExport(ctx, module.SessionRef{ID: "s1", App: "fixer"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"workspaces":[]}`, string(raw))
}

// A store failure reaches the lifecycle call, which the kernel makes again.
func TestLifecycleCarriesStoreFailures(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.store.FailNext(codingmem.OpList, 1)
	err := f.m.SessionClosed(ctx, module.SessionRef{ID: "s1", App: "fixer"})
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	require.NoError(t, f.m.SessionClosed(ctx, module.SessionRef{ID: "s1", App: "fixer"}))
}
