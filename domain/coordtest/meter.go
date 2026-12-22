package coordtest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The meter and caps (docs/2026-10-04-design-kernel.md §7): named counters a step adds
// to, summed exactly in the commit on the actor's row, its ancestors'
// subtree sums and the session's row, and held to caps the commit
// evaluates.

// meterScenarios are the meter's contract scenarios, run by Run.
var meterScenarios = map[string]func(*testing.T, StepsStore){
	"MeterSumsOnActorAncestorsAndSession":  testMeterSums,
	"MeterSiblingsCommitConcurrently":      testMeterConcurrent,
	"MeterRefusedOrStaleAddsNothing":       testMeterRefused,
	"CapNotifyAtEachScope":                 testCapNotify,
	"CapSoftThenHard":                      testCapSoftThenHard,
	"CapRefuse":                            testCapRefuse,
	"CapStopHoldsUntilRaised":              testCapStop,
	"CapStopRefusesTheCutEpochsNextCommit": testCapStopRefusesTheNextCommit,
	"StepsCapTellsTheEntryRoot":            testStepsCapTellsTheEntryRoot,
	"CapOnOneScopeAloneStillActs":          testCapOnOneScopeAloneStillActs,
}

// meterStep claims a and commits one final step adding m (plus whatever
// was due), then releases it.
func meterStep(t *testing.T, s turner, agentID string, at time.Time, m domain.Meter) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, agentID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Meter: m, Done: true}}, at))
	require.NoError(t, s.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// spawnCapped spawns a running child of parent carrying caps.
func spawnCapped(t *testing.T, s turner, f forest, parent domain.Agent, at time.Time, caps ...domain.Cap) domain.Agent {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, parent.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: f.session.ID, ParentID: parent.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at, Caps: caps}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: parent.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`),
		Consumed: seqs(c.Due), Done: true, Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID,
			FromAgent: parent.ID, Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: at, CreatedAt: at})}}}, at))
	require.NoError(t, s.ReleaseLease(ctx, parent.ID, c.Agent.Epoch))
	return bootAgent(t, s, child, at)
}

func agentRow(t *testing.T, s domain.Actors, id string) domain.Agent {
	t.Helper()
	a, err := s.GetAgent(context.Background(), id)
	require.NoError(t, err)
	return a
}

func sessionRow(t *testing.T, s domain.Sessions, id string) domain.Session {
	t.Helper()
	ses, err := s.GetSession(context.Background(), id)
	require.NoError(t, err)
	return ses
}

// viewOf is the meter view a claim of id would get, read from the rows.
func viewOf(t *testing.T, s turner, id string) *domain.MeterView {
	t.Helper()
	a := agentRow(t, s, id)
	var anc []domain.Agent
	for _, x := range domain.AncestorIDs(a) {
		anc = append(anc, agentRow(t, s, x))
	}
	return domain.NewMeterView(a, anc, sessionRow(t, s, a.SessionID))
}

// capsReached is the cap_reached entries due to an agent (delivered by a
// binding), decoded, in order.
func capsReached(t *testing.T, s domain.Inbox, to string, at time.Time) []domain.CapReached {
	t.Helper()
	due, err := s.PeekDue(context.Background(), to, at)
	require.NoError(t, err)
	var out []domain.CapReached
	for _, m := range due {
		if string(m.Kind) == domain.TypeCapReached {
			r, ok := domain.CapReachedOf(m.Payload)
			require.True(t, ok, string(m.Payload))
			out = append(out, r)
		}
	}
	return out
}

// testMeterSums: a step's counters land on the step row and are added to
// the actor's own sums, every ancestor's subtree sums (itself included)
// and the session's, with the kernel's steps counter beside them; the
// session's sums equal the sum over every step row.
func testMeterSums(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	mid := spawnCapped(t, s, f, one, T0())
	leaf := spawnCapped(t, s, f, mid, T0())

	meterStep(t, s, leaf.ID, T0(), domain.Meter{"cost_micros": 100, "tokens_in": 7})
	meterStep(t, s, mid.ID, T0(), domain.Meter{"cost_micros": 10})
	meterStep(t, s, one.ID, T0(), domain.Meter{"cost_micros": 1})
	meterStep(t, s, two.ID, T0(), domain.Meter{"cost_micros": 1000})

	l, m, o := agentRow(t, s, leaf.ID), agentRow(t, s, mid.ID), agentRow(t, s, one.ID)
	assert.EqualValues(t, 100, l.Meter.Get("cost_micros"), "the actor's own")
	assert.EqualValues(t, 7, l.Meter.Get("tokens_in"))
	assert.EqualValues(t, 100, l.Subtree.Get("cost_micros"), "a leaf's subtree is itself")
	assert.EqualValues(t, 10, m.Meter.Get("cost_micros"))
	assert.EqualValues(t, 110, m.Subtree.Get("cost_micros"), "the parent's subtree: itself and its child")
	assert.EqualValues(t, 1, o.Meter.Get("cost_micros"))
	assert.EqualValues(t, 111, o.Subtree.Get("cost_micros"), "the root's subtree: the whole tree")
	assert.EqualValues(t, 7, o.Subtree.Get("tokens_in"))
	assert.EqualValues(t, 2, l.Meter.Get(domain.CounterSteps), "the kernel counts every step: the boot and the metered one")
	assert.EqualValues(t, 3+3+2, o.Subtree.Get(domain.CounterSteps), "a parent's spawn turns are steps too")

	ses := sessionRow(t, s, s1ID)
	assert.EqualValues(t, 1111, ses.Meter.Get("cost_micros"), "the session: both trees")
	var sum domain.Meter
	for _, id := range []string{one.ID, two.ID, mid.ID, leaf.ID} {
		ag := agentRow(t, s, id)
		var own domain.Meter
		for epoch := ag.Epoch; epoch >= 1; epoch-- {
			steps, err := s.LoadSteps(ctx, id, epoch)
			require.NoError(t, err)
			for _, st := range steps {
				assert.EqualValues(t, 1, st.Meter.Get(domain.CounterSteps), "each step row carries what it added")
				own = own.Plus(st.Meter)
			}
		}
		assert.Equal(t, ag.Meter, own, "an actor's sums are its step rows'")
		sum = sum.Plus(own)
	}
	assert.Equal(t, sum, ses.Meter, "the session's sums are every step row's")
}

// testMeterConcurrent: siblings committing at once each add exactly once,
// to themselves, their parent's subtree and the session.
func testMeterConcurrent(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	const kids, steps = 4, 5
	var children []domain.Agent
	for range kids {
		children = append(children, spawnCapped(t, s, f, one, T0()))
	}
	before := sessionRow(t, s, s1ID).Meter
	parentBefore := agentRow(t, s, one.ID).Subtree
	claims := make([]domain.Claim, kids)
	for i, c := range children {
		cl, ok, err := s.ClaimAgent(ctx, c.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		claims[i] = cl
	}
	var wg sync.WaitGroup
	errs := make(chan error, kids*steps)
	for i, c := range children {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 1; n <= steps; n++ {
				errs <- s.CommitStep(ctx, domain.StepCommit{AgentID: c.ID, Epoch: claims[i].Agent.Epoch, Step: n, Node: nodeA,
					Out: domain.Step{Recorded: raw(`[]`), Meter: domain.Meter{"cost_micros": int64(i + 1)}, Done: n == steps}}, T0())
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var want int64
	for i, c := range children {
		row := agentRow(t, s, c.ID)
		assert.EqualValues(t, steps*(i+1), row.Meter.Get("cost_micros"))
		want += int64(steps * (i + 1))
	}
	assert.EqualValues(t, want, agentRow(t, s, one.ID).Subtree.Get("cost_micros")-parentBefore.Get("cost_micros"), "the parent's subtree, exactly")
	after := sessionRow(t, s, s1ID).Meter
	assert.EqualValues(t, want, after.Get("cost_micros")-before.Get("cost_micros"), "the session, exactly")
	assert.EqualValues(t, kids*steps, after.Get(domain.CounterSteps)-before.Get(domain.CounterSteps))
}

// testMeterRefused: a stale, out-of-order, refused or failed commit adds
// nothing anywhere.
func testMeterRefused(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnCapped(t, s, f, one, T0())
	c, _ := claimed(t, s, f, child, "hi", T0())
	m := domain.Meter{"cost_micros": 500}
	step := func(n int, epoch int64, sends ...domain.Send) domain.StepCommit {
		return domain.StepCommit{AgentID: child.ID, Epoch: epoch, Step: n, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Meter: m, Send: sends}}
	}
	rows := func() (domain.Meter, domain.Meter, domain.Meter) {
		return agentRow(t, s, child.ID).Meter, agentRow(t, s, one.ID).Subtree, sessionRow(t, s, s1ID).Meter
	}
	a0, p0, s0 := rows()
	assert.True(t, domain.HasCode(s.CommitStep(ctx, step(1, c.Agent.Epoch-1), T0()), domain.CodeStaleEpoch))
	assert.True(t, domain.HasCode(s.CommitStep(ctx, step(2, c.Agent.Epoch), T0()), domain.CodeStepOrder))
	assert.True(t, domain.HasCode(s.CommitStep(ctx, step(1, c.Agent.Epoch, domain.Send{To: domain.Address(f.two.ID), Type: "x"}), T0()), domain.CodeNotAddressable))
	if ff, ok := s.(interface{ FailNextCommit(error) }); ok {
		ff.FailNextCommit(domain.Unavailable("injected", nil))
		require.Error(t, s.CommitStep(ctx, step(1, c.Agent.Epoch), T0()))
	}
	a1, p1, s1 := rows()
	assert.Equal(t, a0, a1, "the actor's sums")
	assert.Equal(t, p0, p1, "the parent's subtree")
	assert.Equal(t, s0, s1, "the session's")
	require.NoError(t, s.CommitStep(ctx, step(1, c.Agent.Epoch), T0()))
	a2, _, s2 := rows()
	assert.EqualValues(t, 500, a2.Get("cost_micros")-a0.Get("cost_micros"))
	assert.EqualValues(t, 500, s2.Get("cost_micros")-s0.Get("cost_micros"))
}

// testCapNotify: a child's spend trips its own actor cap, its parent's
// subtree cap and the session's cap in one commit: each threshold reached
// is one cap_reached entry on the child's outbox, to no member, delivered
// to the parent through the spawn binding; the crossing step is committed
// and nothing is refused or held.
func testCapNotify(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.session.Caps = []domain.Cap{{Counter: "cost_micros", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 300, Action: domain.CapNotify}}}}
	f.one.Caps = []domain.Cap{{Counter: "cost_micros", Scope: domain.CapSubtree, Thresholds: []domain.Threshold{{At: 200, Action: domain.CapNotify}}}}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	ses := sessionRow(t, s, s1ID)
	assert.Equal(t, f.session.Caps, ses.Caps, "the session's caps are stored")
	one := bootAgent(t, s, f.one, T0())
	assert.Equal(t, f.one.Caps, one.Caps, "a root's caps are stored")
	child := spawnCapped(t, s, f, one, T0(), domain.Cap{Counter: "cost_micros", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 100, Action: domain.CapNotify}}})
	require.Len(t, child.Caps, 1, "a child's caps come with its spawn")

	meterStep(t, s, child.ID, T0(), domain.Meter{"cost_micros": 50})
	assert.Empty(t, capsReached(t, s, one.ID, T0()), "nothing reached yet")
	meterStep(t, s, child.ID, T0(), domain.Meter{"cost_micros": 300})
	got := capsReached(t, s, one.ID, T0())
	assert.Equal(t, []domain.CapReached{
		{Counter: "cost_micros", Scope: domain.CapActor, Actor: child.ID, At: 100, Spent: 350, Action: domain.CapNotify},
		{Counter: "cost_micros", Scope: domain.CapSubtree, Actor: one.ID, At: 200, Spent: 350, Action: domain.CapNotify},
		{Counter: "cost_micros", Scope: domain.CapSession, At: 300, Spent: 350, Action: domain.CapNotify},
	}, got, "the parent hears every threshold through its binding, in scope order")
	assert.EqualValues(t, 350, agentRow(t, s, child.ID).Meter.Get("cost_micros"), "the crossing step is committed")
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, child.ID).Status, "notify holds nothing")
	assert.NoError(t, viewOf(t, s, child.ID).Allows("cost_micros"), "notify refuses nothing")
	assert.Len(t, viewOf(t, s, child.ID).Reached(), 3, "the view shows what was reached")

	// the entry is the child's own, addressed to no member
	entries, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	n, delivered := 0, 0
	for _, e := range entries {
		switch {
		case e.Kind == domain.TypeCapReached && e.Entry == domain.EntryEvent:
			n++
			assert.Equal(t, child.ID, e.FromAgent, "to no member: a published fact of the child's")
		case e.Kind == domain.TypeCapReached:
			delivered++
			assert.Equal(t, one.ID, e.ToAgent, "delivered to the parent")
		}
	}
	assert.Equal(t, 3, n)
	assert.Equal(t, 3, delivered)
	meterStep(t, s, child.ID, T0(), domain.Meter{"cost_micros": 1000})
	assert.Len(t, capsReached(t, s, one.ID, T0()), 3, "a threshold is reached once")
}

// testCapSoftThenHard: two thresholds on one cap, notify then stop: the
// soft one is reached first and refuses nothing; the hard one holds.
func testCapSoftThenHard(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnCapped(t, s, f, one, T0(), domain.Cap{Counter: "tokens", Scope: domain.CapActor,
		Thresholds: []domain.Threshold{{At: 100, Action: domain.CapNotify}, {At: 200, Action: domain.CapStop}}})
	meterStep(t, s, child.ID, T0(), domain.Meter{"tokens": 150})
	got := capsReached(t, s, one.ID, T0())
	require.Len(t, got, 1)
	assert.Equal(t, domain.CapNotify, got[0].Action)
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, child.ID).Status)
	assert.NoError(t, viewOf(t, s, child.ID).Allows("tokens"))
	meterStep(t, s, child.ID, T0(), domain.Meter{"tokens": 60})
	got = capsReached(t, s, one.ID, T0())
	require.Len(t, got, 2)
	assert.Equal(t, domain.CapReached{Counter: "tokens", Scope: domain.CapActor, Actor: child.ID, At: 200, Spent: 210, Action: domain.CapStop}, got[1])
	assert.Equal(t, domain.AgentParked, agentRow(t, s, child.ID).Status, "the hard line holds the actor")
	assert.True(t, domain.HasCode(viewOf(t, s, child.ID).Allows("tokens"), domain.CodeCapRefused))
}

// testCapRefuse: the crossing step is committed; from then on the view
// refuses a recorded call that declares the counter, and a step that adds
// nothing to it still commits.
func testCapRefuse(t *testing.T, s StepsStore) {
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnCapped(t, s, f, one, T0(), domain.AllowanceCap(1000))
	assert.NoError(t, viewOf(t, s, child.ID).Allows(domain.ModelCounters()...))
	meterStep(t, s, child.ID, T0(), domain.Meter{domain.CounterCostMicros: 1200})
	assert.EqualValues(t, 1200, agentRow(t, s, child.ID).Meter.Get(domain.CounterCostMicros), "the crossing step is committed: its spend happened")
	err := viewOf(t, s, child.ID).Allows(domain.ModelCounters()...)
	assert.True(t, domain.HasCode(err, domain.CodeCapRefused), "a call declaring the counter is refused: %v", err)
	assert.NoError(t, viewOf(t, s, child.ID).Allows(domain.CounterSteps), "an unmetered call is not")
	meterStep(t, s, child.ID, T0(), nil) // an unmetered step goes on
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, child.ID).Status, "refuse holds nothing")
	got := capsReached(t, s, one.ID, T0())
	require.Len(t, got, 1)
	assert.Equal(t, domain.CapRefuse, got[0].Action)
	// a grandchild's spend counts against it too
	assert.True(t, domain.HasCode(viewOf(t, s, spawnCapped(t, s, f, child, T0()).ID).Allows(domain.CounterCostMicros), domain.CodeCapRefused),
		"a child spends within its parent's allowance")
}

// testCapStop: the stop's crossing step is committed and holds the actor
// (parked, with a park entry whose reason is cap_reached), and the parent
// hears cap_reached through its binding. Raising the cap leaves the sums
// as they are; an unpark (what raising it leaves) returns the actor to
// service. A held actor stays held: an unpark without a raise is held
// again by the next commit that adds to the counter.
func testCapStop(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	stop := func(at int64) domain.Cap {
		return domain.Cap{Counter: domain.CounterCostMicros, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}
	}
	child := spawnCapped(t, s, f, one, T0(), stop(100))
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"n":1}]`), Meter: domain.Meter{domain.CounterCostMicros: 150}}}, T0()))
	held := agentRow(t, s, child.ID)
	assert.Equal(t, domain.AgentParked, held.Status, "the crossing commit holds the actor")
	assert.EqualValues(t, 150, held.Meter.Get(domain.CounterCostMicros), "and is committed")
	parks, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventPark}, 0, 100)
	require.NoError(t, err)
	require.NotEmpty(t, parks)
	ev := parks[len(parks)-1]
	assert.Equal(t, child.ID, ev.FromAgent)
	p, ok := domain.ParkFromEvent(ev)
	require.True(t, ok)
	assert.Equal(t, domain.ParkReasonCapReached, p.Reason, "a typed reason")
	got := capsReached(t, s, one.ID, T0())
	require.Len(t, got, 1, "the parent hears")
	assert.Equal(t, domain.CapStop, got[0].Action)
	// the crossing commit is the cut: nothing more is written, the node lets
	// go, and the turn stays unfinished until an unpark resumes it
	require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
	assert.Equal(t, domain.AgentParked, agentRow(t, s, child.ID).Status, "letting go does not release it")
	_, _, err = s.InsertMessage(ctx, userMsg(f, child, "more", T0()), T0())
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeA, ttl, 10, T0())
	require.NoError(t, err)
	for _, cl := range claims {
		assert.NotEqual(t, child.ID, cl.Agent.ID, "held: nothing claims it")
		require.NoError(t, s.ReleaseLease(ctx, cl.Agent.ID, cl.Agent.Epoch))
	}

	// raising the cap changes the caps, not the sums; the unpark it leaves
	// returns the actor to service
	require.NoError(t, s.SetCaps(ctx, s1ID, child.ID, []domain.Cap{stop(1000)}))
	raised := agentRow(t, s, child.ID)
	assert.Equal(t, []domain.Cap{stop(1000)}, raised.Caps)
	assert.EqualValues(t, 150, raised.Meter.Get(domain.CounterCostMicros))
	assert.NoError(t, viewOf(t, s, child.ID).Allows(domain.CounterCostMicros), "under the raised cap")
	unpark := func() {
		_, _, err := s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindUnpark,
			Payload: raw(`{"by":"cap"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
		require.NoError(t, err)
		c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok, "an unpark claims a held actor")
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(onlyKind(c.Due, domain.KindUnpark)), Status: domain.AgentRunning, Done: true}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
	}
	unpark()
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, child.ID).Status, "released")

	// an operator's unpark without a raise: the next spend is held again
	require.NoError(t, s.SetCaps(ctx, s1ID, child.ID, []domain.Cap{stop(100)}))
	unpark()
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, child.ID).Status, "an unpark adds no spend")
	meterStep(t, s, child.ID, T0(), domain.Meter{domain.CounterCostMicros: 1})
	assert.Equal(t, domain.AgentParked, agentRow(t, s, child.ID).Status, "spending past a stop holds it again")
	got = capsReached(t, s, one.ID, T0())
	assert.Len(t, got, 2, "and the parent hears again")
}

// testCapStopRefusesTheNextCommit: the commit that crosses a stop is the
// turn's last (docs/model.md §2.7), and the store holds to that itself
// (domain.CheckNotCut): a later commit of the same epoch on the actor the
// stop parked is refused, adding nothing, whatever its caller knew. The
// crossing commit itself commits, and the unpark's claim, a new epoch,
// commits as before: its first step carries the unpark, and its steps after
// it go on.
func testCapStopRefusesTheNextCommit(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	stop := func(at int64) domain.Cap {
		return domain.Cap{Counter: domain.CounterCostMicros, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}
	}
	child := spawnCapped(t, s, f, one, T0(), stop(100))
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"n":1}]`), Meter: domain.Meter{domain.CounterCostMicros: 150}}}, T0()))
	require.Equal(t, domain.AgentParked, agentRow(t, s, child.ID).Status, "the crossing commit holds the actor")

	for _, out := range []domain.Step{
		{Recorded: raw(`[{"n":2}]`), Meter: domain.Meter{domain.CounterCostMicros: 150}, Done: true},
		{Recorded: raw(`[{"n":2}]`)},
		{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventTurnCrashed, Payload: raw(`{"reason":"crash"}`)})}},
	} {
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: out}, T0())
		require.Error(t, err, "nothing more of the cut epoch is written")
		assert.True(t, domain.HasCode(err, domain.CodeCapStopped), "%v", err)
		assert.False(t, domain.IsRetryable(err), "the same commit meets the same refusal")
	}
	after := agentRow(t, s, child.ID)
	assert.Equal(t, domain.AgentParked, after.Status)
	assert.EqualValues(t, 150, after.Meter.Get(domain.CounterCostMicros), "nothing is spent past the stop")
	st, err := s.LoadSteps(ctx, child.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, st, 1, "the crossing commit is the epoch's last")
	assert.False(t, st[0].Final)

	// the unpark's claim is a new epoch: its first commit carries the
	// unpark, and the turn goes on after it
	require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
	require.NoError(t, s.SetCaps(ctx, s1ID, child.ID, []domain.Cap{stop(1000)}))
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"cap"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	c, ok, err = s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok, "an unpark claims a held actor")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"n":3}]`), Consumed: seqs(onlyKind(c.Due, domain.KindUnpark)), Status: domain.AgentRunning}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"n":4}]`), Meter: domain.Meter{domain.CounterCostMicros: 10}, Done: true}}, T0()))
	back := agentRow(t, s, child.ID)
	assert.Equal(t, domain.AgentRunning, back.Status)
	assert.EqualValues(t, 160, back.Meter.Get(domain.CounterCostMicros))
}

// testSetCaps: caps are validated per row; SetCaps on another session's
// agent or a missing one is not found; a done context changes nothing.
func testSetCaps(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	other := createForest(t, s, s2ID)
	session := []domain.Cap{{Counter: "x", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapNotify}}}}
	require.NoError(t, s.SetCaps(ctx, s1ID, "", session))
	assert.Equal(t, session, sessionRow(t, s, s1ID).Caps)
	assert.True(t, domain.HasCode(s.SetCaps(ctx, s1ID, "", []domain.Cap{domain.AllowanceCap(5)}), "req.invalid"), "a subtree cap is not the session's")
	assert.True(t, domain.HasCode(s.SetCaps(ctx, s1ID, f.one.ID, session), "req.invalid"), "a session cap is not an actor's")
	assert.True(t, domain.HasCode(s.SetCaps(ctx, s1ID, other.one.ID, nil), "not_found.agent"))
	assert.True(t, domain.HasCode(s.SetCaps(ctx, "nope", "", nil), "not_found.session"))
	require.NoError(t, s.SetCaps(ctx, s1ID, f.one.ID, []domain.Cap{domain.AllowanceCap(5)}))
	require.NoError(t, s.SetCaps(ctx, s1ID, f.one.ID, nil), "caps may be cleared")
	assert.Empty(t, agentRow(t, s, f.one.ID).Caps)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	err := s.SetCaps(dead, s1ID, f.one.ID, []domain.Cap{domain.AllowanceCap(5)})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.Empty(t, agentRow(t, s, f.one.ID).Caps, "a done context changes nothing")
}

func onlyKind(ms []domain.Message, k domain.MessageKind) []domain.Message {
	var out []domain.Message
	for _, m := range ms {
		if m.Kind == k {
			out = append(out, m)
		}
	}
	return out
}

// testStepsCapTellsTheEntryRoot: the steps cap (docs/model.md §2.7) is a
// session cap on the kernel's steps counter, a tell at the cap and a stop
// past the grace. The commit that reaches the tell writes the cap_reached
// fact and sends the same body to the session's entry root, whoever
// committed; nothing is refused. Past the grace every committing actor is
// held, as any stop holds.
func testStepsCapTellsTheEntryRoot(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(id("steps"))
	f.session.Caps = domain.StepsConfig{Cap: 3, Grace: 2}.Caps()
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0()) // steps 1
	two := bootAgent(t, s, f.two, T0()) // steps 2
	assert.Empty(t, capsReached(t, s, one.ID, T0()))

	meterStep(t, s, two.ID, T0(), nil) // steps 3: the cap
	told := capsReached(t, s, one.ID, T0())
	require.Len(t, told, 1, "the entry root is told, though another root committed")
	assert.Equal(t, domain.CapReached{Counter: domain.CounterSteps, Scope: domain.CapSession, At: 3, Spent: 3, Action: domain.CapTell}, told[0])
	facts, err := s.LedgerEvents(ctx, f.session.ID, []string{domain.TypeCapReached}, 0, 100)
	require.NoError(t, err)
	require.Len(t, facts, 1, "and the fact is written, as for every crossing")
	assert.Equal(t, two.ID, facts[0].FromAgent)
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, two.ID).Status, "told, not refused")

	meterStep(t, s, two.ID, T0(), nil) // steps 4
	assert.Equal(t, domain.AgentRunning, agentRow(t, s, two.ID).Status, "within the grace")
	assert.Len(t, capsReached(t, s, one.ID, T0()), 1, "told once")

	c, ok, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due)}}, T0())) // steps 5: past the grace
	assert.Equal(t, domain.AgentParked, agentRow(t, s, two.ID).Status, "past the grace the session's actors are held")
	assert.EqualValues(t, 5, sessionRow(t, s, f.session.ID).Meter.Get(domain.CounterSteps))
	require.NoError(t, s.ReleaseLease(ctx, two.ID, c.Agent.Epoch))
}

// testCapOnOneScopeAloneStillActs: a cap held by one scope only, every other
// scope of the commit capless, is evaluated as any: the actor's own, an
// ancestor's subtree three levels above the committing actor, the
// session's. Its notify threshold is reached once and refuses nothing; its
// stop holds the committing actor, parked, and the actor's parent hears
// both. A store that skips the evaluation where no scope holds a cap
// (K-60 item 7) must still find the one that does.
func testCapOnOneScopeAloneStillActs(t *testing.T, s StepsStore) {
	thresholds := []domain.Threshold{{At: 100, Action: domain.CapNotify}, {At: 200, Action: domain.CapStop}}
	for _, scope := range []domain.CapScope{domain.CapActor, domain.CapSubtree, domain.CapSession} {
		t.Run(string(scope), func(t *testing.T) {
			ctx := context.Background()
			sid := id("ses")
			f := newForest(sid)
			capped := domain.Cap{Counter: domain.CounterCostMicros, Scope: scope, Thresholds: thresholds}
			switch scope {
			case domain.CapSession:
				f.session.Caps = []domain.Cap{capped}
			case domain.CapSubtree:
				f.one.Caps = []domain.Cap{capped}
			}
			require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
			one := bootAgent(t, s, f.one, T0())
			mid := spawnCapped(t, s, f, one, T0())
			low := spawnCapped(t, s, f, mid, T0())
			var own []domain.Cap
			if scope == domain.CapActor {
				own = []domain.Cap{capped}
			}
			leaf := spawnCapped(t, s, f, low, T0(), own...)
			require.Len(t, domain.AncestorIDs(agentRow(t, s, leaf.ID)), 3, "the root is three levels above the leaf")

			want := func(at int64, spent int64, action domain.CapAction) domain.CapReached {
				r := domain.CapReached{Counter: domain.CounterCostMicros, Scope: scope, At: at, Spent: spent, Action: action}
				switch scope {
				case domain.CapActor:
					r.Actor = leaf.ID
				case domain.CapSubtree:
					r.Actor = one.ID
				}
				return r
			}
			meterStep(t, s, leaf.ID, T0(), domain.Meter{domain.CounterCostMicros: 50})
			assert.Empty(t, capsReached(t, s, low.ID, T0()), "nothing reached yet")
			meterStep(t, s, leaf.ID, T0(), domain.Meter{domain.CounterCostMicros: 100})
			assert.Equal(t, []domain.CapReached{want(100, 150, domain.CapNotify)}, capsReached(t, s, low.ID, T0()), "the notify, heard by the parent")
			assert.Equal(t, domain.AgentRunning, agentRow(t, s, leaf.ID).Status, "notify holds nothing")
			meterStep(t, s, leaf.ID, T0(), domain.Meter{domain.CounterCostMicros: 60})
			assert.Equal(t, []domain.CapReached{want(100, 150, domain.CapNotify), want(200, 210, domain.CapStop)}, capsReached(t, s, low.ID, T0()),
				"the stop, heard by the parent")
			assert.Equal(t, domain.AgentParked, agentRow(t, s, leaf.ID).Status, "the stop holds the committing actor")
			assert.EqualValues(t, 210, agentRow(t, s, leaf.ID).Meter.Get(domain.CounterCostMicros), "every crossing step is committed")
		})
	}
}
