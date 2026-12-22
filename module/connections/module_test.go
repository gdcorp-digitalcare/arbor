package connections_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/connections"
	connmem "github.com/loaapp/arbor/module/connections/store/memory"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/secrets"
	secmem "github.com/loaapp/arbor/secrets/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// t0 is the fixtures' clock.
var t0 = time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC)

// counter is deterministic entropy that never repeats a draw: each read
// begins with a count of the reads before it, then bytes one more than
// the last.
type counter struct {
	n     byte
	reads uint64
}

func (c *counter) Read(p []byte) (int, error) {
	c.reads++
	for i := range p {
		c.n++
		p[i] = c.n
	}
	for i := 0; i < 8 && i < len(p); i++ {
		p[i] = byte(c.reads >> (8 * i))
	}
	return len(p), nil
}

type fixture struct {
	m       *connections.Module
	store   *connmem.Store
	plane   *secrets.Plane
	recipes *catmem.Store
	clock   *memory.Clock
}

func newFixture(t *testing.T, edit ...func(*connections.Deps)) *fixture {
	t.Helper()
	clock := memory.NewClock(t0)
	f := &fixture{store: connmem.New(), recipes: catmem.New(), clock: clock}
	f.plane = &secrets.Plane{Store: secmem.New(), Clock: clock}
	d := connections.Deps{Store: f.store, Clock: clock, Secrets: f.plane, Recipes: f.recipes, Entropy: &counter{},
		PublicURL: "https://node.example/", Node: "n1"}
	for _, e := range edit {
		e(&d)
	}
	m, err := connections.New(d)
	require.NoError(t, err)
	f.m = m
	return f
}

// The module's faces (docs/2026-10-04-design-resource.md §1): the harness's checks.
func TestTheModulePassesTheHarness(t *testing.T) {
	moduletest.Run(t, newFixture(t).m, moduletest.Spec{})
}

func TestNewNeedsItsDeps(t *testing.T) {
	_, err := connections.New(connections.Deps{})
	assert.Error(t, err)
}

// Declare takes uses.connections and answers it with every holder list
// written out; a declaration ParseConnections refuses is refused.
func TestDeclare(t *testing.T) {
	m := newFixture(t).m
	got, err := m.Declare(json.RawMessage(`{"jira":{"provider":"atlassian","scopes":["read:jira-work"]},"gh":{"provider":"github","as":"app"}}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"jira":{"provider":"atlassian","scopes":["read:jira-work"],"as":["participant"]},"gh":{"provider":"github","as":["app"]}}`, string(got))
	none, err := m.Declare(nil)
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(none))
	_, err = m.Declare(json.RawMessage(`{"jira":{}}`))
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// An erase removes the holder's statuses: a person's, by subject; a
// partition's, by key; nobody else's.
func TestErasesRemoveTheHoldersStatuses(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice := connections.ParticipantHolder("support", "okta|alice")
	bob := connections.ParticipantHolder("support", "okta|bob")
	acme := connections.PartitionHolder("support", "acme")
	for _, h := range []connections.Holder{alice, bob, acme} {
		require.NoError(t, f.store.PutStatus(ctx, connections.Status{Holder: h, Name: "jira", UpdatedAt: t0}))
	}
	require.NoError(t, f.m.DeleteParticipant(ctx, "support", "okta|alice"))
	require.NoError(t, f.m.DeleteParticipant(ctx, "support", "okta|alice"), "idempotent")
	require.NoError(t, f.m.DeletePartition(ctx, "support", "acme"))
	for h, want := range map[connections.Holder]int{alice: 0, bob: 1, acme: 0} {
		got, err := f.store.ListStatus(ctx, h)
		require.NoError(t, err)
		assert.Len(t, got, want, "%v", h)
	}
}

// A purged session takes its flows and held calls with it, however often
// the purge is told.
func TestAPurgedSessionTakesItsFlowsAndHeldCalls(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	alice := connections.ParticipantHolder("support", "okta|alice")
	require.NoError(t, f.store.PutState(ctx, connections.State{ID: "st1", Holder: alice, Name: "jira", Session: "s9", CreatedAt: t0, ExpiresAt: t0.Add(time.Minute)}))
	require.NoError(t, f.store.PutWait(ctx, connections.Wait{Holder: alice, Name: "jira", Session: "s9", Agent: "a", CallID: "c1", CreatedAt: t0, ExpiresAt: t0.Add(time.Minute)}))
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s9", App: "support"}))
	require.NoError(t, f.m.SessionPurged(ctx, module.SessionRef{ID: "s9", App: "support"}), "idempotent")
	_, err := f.store.TakeState(ctx, "st1", t0)
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "%v", err)
	waits, err := f.store.TakeWaits(ctx, alice, "jira", t0)
	require.NoError(t, err)
	assert.Empty(t, waits)
}

// The sweep removes the states that expired, on its timer.
func TestRunSweepsExpiredStates(t *testing.T) {
	tick := make(chan time.Time)
	f := newFixture(t, func(d *connections.Deps) { d.After = func(time.Duration) <-chan time.Time { return tick } })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, f.store.PutState(ctx, connections.State{ID: "old", Holder: connections.AppHolder("support"), Name: "gh", CreatedAt: t0, ExpiresAt: t0.Add(time.Minute)}))
	require.NoError(t, f.store.PutState(ctx, connections.State{ID: "new", Holder: connections.AppHolder("support"), Name: "gh", CreatedAt: t0, ExpiresAt: t0.Add(time.Hour)}))
	done := make(chan struct{})
	go func() { defer close(done); f.m.Run(ctx) }()
	f.clock.Advance(2 * time.Minute)
	tick <- t0
	tick <- t0 // the first pass is done once the second tick is taken
	_, err := f.store.TakeState(ctx, "new", f.clock.Now())
	require.NoError(t, err, "a state still live is kept")
	cancel()
	<-done
	_, err = f.store.TakeState(context.Background(), "old", t0)
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "swept: %v", err)
}
