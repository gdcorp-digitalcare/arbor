package routed_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/routed"
)

// two is a router over two memory stores: app care's placement on one,
// every other placement (rpg, sales, imported, elsewhere, the default "")
// on the other, so the suite's sessions land on both.
func two() (*routed.Store, *memory.CoordinationStore, *memory.CoordinationStore) {
	def, care := memory.NewCoordinationStore(), memory.NewCoordinationStore()
	return routed.New(def, map[string]domain.CoordinationStore{"care": care}), def, care
}

// The honesty test (docs/2026-11-07-design-placement.md §4): the whole contract suite
// on a store that routes by placement.
func TestContractOverTwoHandles(t *testing.T) {
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		r, _, _ := two()
		return r
	})
}

// A router whose handles are down answers every call unavailable: it
// passes each handle's error through unchanged, scattered calls and the
// merged watches included.
func TestCoordinationStore_Down(t *testing.T) {
	coordtest.RunDown(t, func(*testing.T) (domain.CoordinationStore, func()) {
		r, def, care := two()
		return r, func() { def.Unavailable(true); care.Unavailable(true) }
	})
}

// The suite's sessions land on both handles: of the scenarios that write a
// session, many write one on each (a scenario's sessions of app care on
// one, of rpg, sales, the imports and the unplaced on the other).
func TestTheSuiteSpreadsOverBothHandles(t *testing.T) {
	var onBoth, onCare, onDefault int
	ctx := context.Background()
	coordtest.Run(t, func(t *testing.T) domain.CoordinationStore {
		r, def, care := two()
		t.Cleanup(func() {
			a, _ := def.FindSessions(ctx, domain.SessionFilter{Limit: 1000})
			b, _ := care.FindSessions(ctx, domain.SessionFilter{Limit: 1000})
			for _, s := range b {
				assert.Equal(t, "care", s.Placement, "only care's sessions on care's handle")
			}
			for _, s := range a {
				assert.NotEqual(t, "care", s.Placement, "no care session on the default handle")
			}
			switch {
			case len(a) > 0 && len(b) > 0:
				onBoth++
			case len(b) > 0:
				onCare++
			case len(a) > 0:
				onDefault++
			}
		})
		return r
	})
	t.Logf("scenarios on both handles %d, on care's only %d, on the default only %d", onBoth, onCare, onDefault)
	assert.GreaterOrEqual(t, onBoth, 10, "the suite's apps spread")
	assert.Greater(t, onCare, 0)
	assert.Greater(t, onDefault, 0)
}

var t0 = time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)

// open writes a one-root session of app placed by app, its root due.
func open(t *testing.T, s domain.Sessions, app, raw string, at time.Time) (domain.Session, domain.Agent) {
	t.Helper()
	id, err := domain.PlacedID(domain.PlaceByApp(app, ""), raw)
	require.NoError(t, err)

	rootID, err := domain.PlacedID(domain.PlacementOf(id), "root-"+raw)
	require.NoError(t, err)
	root := domain.Agent{ID: rootID, SessionID: id, DefinitionURN: app + ":root:1", Status: domain.AgentInitializing, Modules: map[string]json.RawMessage{domain.ModuleHTTP: json.RawMessage(`{}`)},
		State: json.RawMessage(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	ses := domain.Session{ID: id, Definition: domain.Definition{App: app, Release: "1.0.0", Partition: "p", Params: json.RawMessage(`{"uses":{"memory":{}}}`)},
		Status: domain.SessionRunning, EntryAgent: root.ID, CreatedAt: at}
	boot := domain.Message{ID: "boot-" + raw, SessionID: id, ToAgent: root.ID, Kind: domain.KindBoot, Payload: json.RawMessage(`{}`), DeliverAt: at, CreatedAt: at}
	require.NoError(t, s.CreateSession(context.Background(), ses, []domain.Agent{root}, []domain.Message{boot}, nil))
	return ses, root
}

// The loops are every handle's, merged: the listing newest first across
// handles, the partitions per app, the due claims of both, the sweep's
// sum, and the notices of both on one channel that closes with its
// context.
func TestTheLoopsAreEveryHandles(t *testing.T) {
	ctx := context.Background()
	r, def, care := two()
	wctx, cancel := context.WithCancel(ctx)
	work, err := r.WatchWork(wctx)
	require.NoError(t, err)
	a, ra := open(t, r, "care", "a", t0)
	b, rb := open(t, r, "rpg", "b", t0.Add(time.Minute))
	c, _ := open(t, r, "care", "c", t0.Add(2*time.Minute))

	got, err := care.GetSession(ctx, a.ID)
	require.NoError(t, err, "care's on care's handle")
	assert.Equal(t, "care", got.Placement)
	_, err = def.GetSession(ctx, a.ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "and not on the other")
	_, err = def.GetSession(ctx, b.ID)
	require.NoError(t, err, "rpg's on the default handle")

	seen := map[string]bool{}
	for len(seen) < 3 {
		select {
		case n := <-work:
			seen[n.AgentID] = true
		case <-time.After(10 * time.Second):
			t.Fatalf("notices: %v", seen)
		}
	}

	all, err := r.FindSessions(ctx, domain.SessionFilter{})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, []string{c.ID, b.ID, a.ID}, []string{all[0].ID, all[1].ID, all[2].ID}, "newest first across handles")
	page, err := r.FindSessions(ctx, domain.SessionFilter{Limit: 2})
	require.NoError(t, err)
	assert.Len(t, page, 2, "the limit holds over the merge")

	parts, err := r.ListPartitions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, parts, 1)
	assert.Equal(t, 2, parts[0].Sessions)

	claims, err := r.ClaimDue(ctx, "n1", time.Minute, 0, t0.Add(3*time.Minute))
	require.NoError(t, err)
	assert.Len(t, claims, 3, "every handle's due work")
	renewed, err := r.RenewLeases(ctx, "n1", []string{rb.ID, ra.ID}, time.Minute, t0.Add(3*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []string{rb.ID, ra.ID}, renewed, "each on its handle, in the order asked")
	for _, cl := range claims {
		require.NoError(t, r.ReleaseLease(ctx, cl.Agent.ID, cl.Agent.Epoch))
	}
	limited, err := r.ClaimDue(ctx, "n1", time.Minute, 2, t0.Add(3*time.Minute))
	require.NoError(t, err)
	assert.Len(t, limited, 2, "the limit split over the handles")

	swept, err := r.Sweep(ctx, t0.Add(3*time.Hour))
	require.NoError(t, err)
	assert.Equal(t, 3, swept.Terminated, "the sweep's sum")

	cancel()
	for range work {
	}
}

// Every id the kernel mints for a session carries its placement, so a
// router with no state of its own sends a call naming an actor, a
// binding or a lifecycle call to the right handle: a router built after
// the writes finds them all.
func TestAnIDRoutesItsCall(t *testing.T) {
	ctx := context.Background()
	r, def, care := two()
	_, ra := open(t, r, "care", "a", t0)
	b, rb := open(t, r, "rpg", "b", t0)

	fresh := routed.New(def, map[string]domain.CoordinationStore{"care": care})
	got, err := fresh.GetAgent(ctx, ra.ID)
	require.NoError(t, err, "care's actor, by its id")
	assert.Equal(t, ra.ID, got.ID)
	_, err = def.GetAgent(ctx, ra.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "and on care's handle only")
	_, err = fresh.GetAgent(ctx, "care.nobody")
	assert.True(t, domain.HasCode(err, "not_found.agent"), "an unknown actor is its handle's not found: %v", err)
	care.FailNext("ClaimAgent", nil)
	_, _, err = fresh.ClaimAgent(ctx, ra.ID, "n1", time.Minute, t0)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the handle's failure is the call's: %v", err)
	_, ok, err := fresh.ClaimAgent(ctx, rb.ID, "n1", time.Minute, t0)
	require.NoError(t, err)
	assert.True(t, ok, "rpg's actor claimed on its handle")
	require.NoError(t, fresh.MarkDelivered(ctx, domain.StreamBindingID(rb.ID), 1, t0), "a binding, by its id")
	require.Error(t, care.MarkDelivered(ctx, domain.StreamBindingID(rb.ID), 1, t0), "not care's")

	for _, a := range []domain.Agent{ra, rb} {
		_, err := fresh.KillSubtree(ctx, a.ID, t0.Add(time.Minute))
		require.NoError(t, err)
	}
	owed, err := fresh.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	require.Len(t, owed, 2, "a close owed on each handle")
	for _, c := range owed {
		require.NoError(t, fresh.DeferLifecycleCall(ctx, c.Session, c.ID, t0.Add(2*time.Minute)))
		require.NoError(t, fresh.AckLifecycleCall(ctx, c.Session, c.ID))
	}
	left, err := fresh.OwedLifecycleCalls(ctx, "", 0)
	require.NoError(t, err)
	assert.Empty(t, left, "acknowledged on their sessions' handles")
	_ = b
}

// say commits a turn of root (due on its boot) sending n outbox entries.
func say(t *testing.T, s domain.CoordinationStore, root domain.Agent, n int, at time.Time) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, root.ID, "n1", time.Minute, at)
	require.NoError(t, err)
	require.True(t, ok)
	var sends []domain.Send
	for i := 0; i < n; i++ {
		sends = append(sends, domain.OutboxSend(domain.OutboxEvent{AgentID: root.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: json.RawMessage(`{"text":"x"}`)}))
	}
	consumed := make([]int64, 0, len(c.Due))
	for _, m := range c.Due {
		consumed = append(consumed, m.Seq)
	}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: "n1",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: consumed, Status: domain.AgentRunning, Done: true, Send: sends}}, at))
}

// The re-pump's backlog (StreamBacklog with no session) is every handle's
// as the router's other loops are: a handle whose backlog alone fills the
// limit leaves the other handles their share, and a handle that fails
// leaves the others' entries standing; its error is the call's only when
// no handle answered with anything.
func TestTheBacklogIsEveryHandlesFairlyAndTolerantly(t *testing.T) {
	ctx := context.Background()
	r, def, care := two()
	_, ra := open(t, r, "care", "a", t0)
	_, rb := open(t, r, "rpg", "b", t0)
	say(t, r, rb, 4, t0) // the default handle, the first of the router's
	say(t, r, ra, 2, t0)
	q := domain.StreamQuery{OlderThan: t0.Add(time.Hour), Limit: 4}
	from := func(es []domain.StreamEntry) map[string]int {
		out := map[string]int{}
		for _, e := range es {
			out[e.Stream]++
		}
		return out
	}

	for i := 0; i < 2; i++ { // wherever the call starts
		got, err := r.StreamBacklog(ctx, q)
		require.NoError(t, err)
		require.Len(t, got, 4, "the limit holds over the merge")
		assert.Equal(t, map[string]int{ra.ID: 2, rb.ID: 2}, from(got), "each handle its share of the limit")
	}
	all, err := r.StreamBacklog(ctx, domain.StreamQuery{OlderThan: t0.Add(time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{rb.ID: 4, ra.ID: 2}, from(all), "no limit: everything")
	short, err := r.StreamBacklog(ctx, domain.StreamQuery{OlderThan: t0.Add(time.Hour), Limit: 5})
	require.NoError(t, err)
	assert.Equal(t, map[string]int{rb.ID: 3, ra.ID: 2}, from(short), "a share another handle leaves unused goes to the rest")

	def.FailNext("StreamBacklog", nil)
	got, err := r.StreamBacklog(ctx, q)
	require.NoError(t, err, "one handle down is not the call's failure")
	assert.Equal(t, map[string]int{ra.ID: 2}, from(got), "the other handle's backlog still re-pumps")

	care.FailNext("StreamBacklog", nil)
	def.FailNext("StreamBacklog", nil)
	_, err = r.StreamBacklog(ctx, q)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "every handle down: %v", err)
}
