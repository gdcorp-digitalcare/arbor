package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// viewFixture is a session the views read: a root with a child, a parked
// peer root whose retries are spent, a held call on the child, a tail of
// three steps and their messages, a peer edge and a wiretap.
type viewFixture struct {
	now      time.Time
	session  domain.Session
	get      usecase.GetSessionResult
	costs    usecase.ReadCostsResult
	tail     []domain.LedgerEntry
	bindings []domain.Binding
	asked    usecase.ReadLedgerQuery
}

func newViewFixture() *viewFixture {
	t0 := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	now := t0.Add(10 * time.Minute)
	manifest := domain.Manifest{App: "desk", Roots: []string{"front", "archivist"}, Agents: map[string]domain.AgentDef{
		"front": {}, "archivist": {Kind: domain.DefinitionActor}, "scout": {}}, Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}, Peers: []domain.PeerEdge{{From: "front", To: "archivist"}}}
	def, _ := json.Marshal(manifest)
	s := domain.Session{ID: "eu.s1", Definition: domain.Definition{App: "desk", Release: "1.2.0", Revision: 3, Manifest: def, Partition: "acme", PartitionMode: domain.PartitionMany},
		Status: domain.SessionRunning, CreatedAt: t0, EntryAgent: "front-1", Labels: map[string]string{domain.LabelIngress: "latest", "tier": "gold"},
		Meter:        domain.Meter{domain.CounterSteps: 12, domain.CounterCostMicros: 900},
		Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: "ana", Audience: domain.AudienceCustomer, JoinedAt: t0}}}
	lease := now.Add(time.Minute)
	held := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, Arguments: json.RawMessage(`{"amount":5}`), Prompt: "Refund 5?", RequestedAt: t0.Add(2 * time.Minute), ExpiresAt: t0.Add(time.Hour)}}}))
	agents := []domain.Agent{
		{ID: "front-1", SessionID: s.ID, DefinitionURN: "desk:front:1", Status: domain.AgentRunning, Epoch: 4, FinalEpoch: 3, LeaseHolder: "n1", LeaseExpiresAt: &lease, CreatedAt: t0,
			Projection: domain.ProjectAgent(domain.WithJoin(nil, &domain.JoinState{Children: []string{"scout-1"}, Deadline: now}))},
		{ID: "archivist-1", SessionID: s.ID, DefinitionURN: "desk:archivist:1", Status: domain.AgentParked, CreatedAt: t0},
		{ID: "scout-1", SessionID: s.ID, ParentID: "front-1", DefinitionURN: "desk:scout:1", Status: domain.AgentRunning, Epoch: 1, FinalEpoch: 1, CreatedAt: t0.Add(time.Minute), Projection: held},
	}
	step := func(pos int64, agent string, epoch int64, n int, cost int64, at time.Time) domain.LedgerEntry {
		return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, At: at, Step: &domain.TurnStep{AgentID: agent, Epoch: epoch, Step: n, Pos: pos, Meter: domain.Meter{domain.CounterCostMicros: cost}, Final: true, Processed: []int64{pos - 1}}}
	}
	f := &viewFixture{now: now, session: s}
	f.tail = []domain.LedgerEntry{
		{Pos: 40, Entry: "message", Kind: "user_msg", ToAgent: "front-1", At: t0.Add(time.Minute), Speaker: &domain.Speaker{Participant: "p1", Role: "customer"}},
		step(41, "front-1", 3, 1, 100, t0.Add(time.Minute)),
		{Pos: 42, Entry: "message", Kind: "peer_msg", FromAgent: "front-1", ToAgent: "archivist-1", At: t0.Add(2 * time.Minute)},
		{Pos: 43, Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, FromAgent: "archivist-1", At: t0.Add(3 * time.Minute)},
		heldStep(step(44, "scout-1", 1, 1, 50, t0.Add(4*time.Minute))),
		{Pos: 45, Entry: "outbox", Kind: domain.OutboxCallWaiting, FromAgent: "scout-1", At: t0.Add(4 * time.Minute), Payload: json.RawMessage(`{"call_id":"c1","tool":"refund","reason":"approval"}`)},
		step(46, "front-1", 4, 2, 200, t0.Add(5*time.Minute)),
	}
	f.get = usecase.GetSessionResult{Session: s, Agents: agents, Head: 46,
		Stuck: usecase.Stuck{Parks: map[string]domain.Park{"archivist-1": {Reason: "model_unavailable", Error: "429", Step: 1, At: t0.Add(3 * time.Minute), RetryAttempt: 6, RetryExhausted: true}}}}
	f.costs = usecase.ReadCostsResult{SessionID: s.ID, SpentMicros: 900, Mode: domain.BudgetNormal, OnExhausted: domain.OnExhaustedFinish, CapLines: []domain.CapLine{},
		Agents: []usecase.AgentCost{{AgentID: "front-1", Own: usecase.Spend{LLMMicros: 700}, Inclusive: usecase.Spend{LLMMicros: 850}, Meter: domain.Meter{domain.CounterModelCalls: 3, domain.CounterToolCalls: 1, domain.CounterTokensIn: 10, domain.CounterTokensOut: 4, domain.CounterSteps: 9}}}}
	f.bindings = []domain.Binding{
		{ID: "b1", Session: s.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: "front-1"}, Target: domain.BindingTarget{Actor: "scout-1"}, Made: domain.MadeBySpawn},
		{ID: "b2", Session: s.ID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: "front-1"}, Types: []string{"reply"}, Target: domain.BindingTarget{Actor: "archivist-1"}, Made: domain.MadeByDefinition},
	}
	return f
}

// heldStep is a step that staged an approval hold of c1 as the loop
// writes one: the loop's approval_requested note on the step (the
// call_waiting outbox row follows it in the write).
func heldStep(e domain.LedgerEntry) domain.LedgerEntry {
	e.Step.Notes = append(e.Step.Notes, domain.Note{Type: domain.LoopNoteType(domain.LedgerEventApprovalRequested), Body: json.RawMessage(`{"call_id":"c1","tool":"refund"}`)})
	return e
}

func (f *viewFixture) views() usecase.SessionViews {
	return usecase.SessionViews{
		Get:   func(context.Context, domain.Caller) (usecase.GetSessionResult, error) { return f.get, nil },
		Costs: func(context.Context, domain.Caller) (usecase.ReadCostsResult, error) { return f.costs, nil },
		ReadLedger: func(_ context.Context, _ domain.Caller, q usecase.ReadLedgerQuery) (usecase.ReadLedgerResult, error) {
			f.asked = q
			return usecase.ReadLedgerResult{Entries: f.tail}, nil
		},
		Bindings: func(context.Context, string) ([]domain.Binding, error) { return f.bindings, nil },
		Clock:    fixedClock{f.now},
	}
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

// view/overview composes the session read, the costs and the ledger's
// tail into the page (docs/2026-11-08-design-console-views.md §5): the head with its facts
// and state, the spend with its series ending at what it spent, the steps
// numbered across the session, needs me (a held call with its answer
// route, a park whose retries are spent as failed), the errors in the
// tail, the participants with their last message, the actors in tree
// order and the activity newest first.
func TestSessionOverview_ComposesTheReads(t *testing.T) {
	f := newViewFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := f.views().Overview(context.Background(), ops)
	require.NoError(t, err)
	assert.Equal(t, usecase.ReadLedgerQuery{AfterPos: 0, Limit: usecase.SessionViewTail}, f.asked, "the tail from the head back")

	h := v.Head
	assert.Equal(t, "eu", h.Placement)
	assert.Equal(t, "latest", h.Ingress)
	assert.Equal(t, &usecase.SessionPartition{Name: "acme", Mode: domain.PartitionMany}, h.Partition)
	assert.Equal(t, "parked", h.State, "a root is parked")
	assert.Equal(t, int64(10*time.Minute/time.Millisecond), h.ElapsedMS)
	assert.Equal(t, f.now.Add(-5*time.Minute), *h.LastActivity)
	assert.Equal(t, []usecase.SessionLabel{{Key: domain.LabelIngress, Value: "latest"}, {Key: "tier", Value: "gold"}}, v.Labels)

	require.NotNil(t, v.Spend)
	assert.Equal(t, []int64{650, 700, 900}, v.Spend.Series, "the spend after each of the tail's steps, ending at what it spent")
	assert.Equal(t, domain.OnExhaustedFinish, v.Spend.OnExhausted)
	require.NotNil(t, v.Steps)
	assert.EqualValues(t, 12, v.Steps.Count)
	assert.Equal(t, &usecase.SessionTurn{Agent: "front-1", Actor: "front", Epoch: 4, Step: 2, SessionStep: 12, Receiving: true}, v.Steps.Turn)

	require.Len(t, v.NeedsMe, 2)
	assert.Equal(t, "held", v.NeedsMe[0].Kind)
	assert.Equal(t, "refund", v.NeedsMe[0].Tool)
	assert.Equal(t, "Refund 5?", v.NeedsMe[0].Prompt)
	assert.True(t, v.NeedsMe[0].MayAnswer)
	assert.Equal(t, map[string]string{"answer": "call.answer"}, v.NeedsMe[0].Routes)
	assert.Equal(t, "failed", v.NeedsMe[1].Kind, "a park whose retries are spent")
	assert.Equal(t, 6, v.NeedsMe[1].RetryAttempt)
	assert.Equal(t, map[string]string{"unpark": "agent.unpark", "caps": "caps.set"}, v.NeedsMe[1].Routes)

	assert.Equal(t, 1, v.Errors.Count, "the crashed turn")
	require.Len(t, v.Participants, 1)
	assert.Equal(t, f.now.Add(-9*time.Minute), *v.Participants[0].LastActiveAt)

	require.Len(t, v.Actors, 3)
	assert.Equal(t, []string{"front-1", "scout-1", "archivist-1"}, []string{v.Actors[0].ID, v.Actors[1].ID, v.Actors[2].ID}, "each child after its parent")
	front := v.Actors[0]
	assert.Equal(t, &usecase.ActorSpend{OwnMicros: 700, InclusiveMicros: 850, Calls: 4, TokensIn: 10, TokensOut: 4, Steps: 9}, front.Spend)
	assert.Equal(t, []string{"scout-1"}, front.Says.WaitingOn)
	assert.Equal(t, &usecase.ActorLast{SessionStep: 12, At: f.now.Add(-5 * time.Minute)}, front.Last)
	assert.Equal(t, "held", v.Actors[1].Needs)
	assert.Equal(t, &usecase.ActorRetry{Attempt: 6, Of: 5, Exhausted: true, Reason: "model_unavailable"}, v.Actors[2].Retry)
	assert.Equal(t, "actor", v.Actors[2].Kind)

	require.Len(t, v.Activity, 7)
	assert.EqualValues(t, 46, v.Activity[0].Pos, "newest first")
	assert.EqualValues(t, 12, v.Activity[0].SessionStep)
	assert.EqualValues(t, 11, v.Activity[2].SessionStep)
	assert.Equal(t, "held", v.Activity[1].Mark, "the call_waiting signal")
	assert.Equal(t, "held", v.Activity[2].Mark, "the step that staged the hold")
	assert.Equal(t, "failed", v.Activity[3].Mark)
}

// view/topology draws the tree with its edges: the bundle's peer edges
// between rows (@root:<def>), the subscriptions bindings make (a spawn's
// is the tree's), the entry and the tail's flows; each actor its newest
// steps.
func TestSessionTopology_TheTreeAndItsEdges(t *testing.T) {
	f := newViewFixture()
	v, err := f.views().Topology(context.Background(), domain.SessionCaller(employee, f.session))
	require.NoError(t, err)
	assert.Equal(t, []usecase.TopologyEdge{
		{Kind: "peer", From: "front-1", To: "archivist-1", Via: "@root:archivist"},
		{Kind: "subscription", From: "archivist-1", To: "front-1", Via: "reply"},
	}, v.Edges)
	assert.Equal(t, &usecase.TopologyEntry{Agent: "front-1", Ingress: "latest"}, v.Entry)
	assert.Equal(t, []usecase.TopologyFlow{
		{From: "", To: "front-1", Count: 1, PerMinute: 1.0 / 9, Kinds: map[string]int{"user_msg": 1}},
		{From: "front-1", To: "archivist-1", Count: 1, PerMinute: 1.0 / 9, Kinds: map[string]int{"peer_msg": 1}},
	}, v.Flows)
	require.Len(t, v.Actors[0].Steps, 2)
	assert.EqualValues(t, 12, v.Actors[0].Steps[0].SessionStep, "newest first")
	assert.EqualValues(t, 200, v.Actors[0].Steps[0].CostMicros)
	assert.Equal(t, &usecase.ActorTraffic{Sent: 1, Received: 1}, v.Actors[0].Flow)
}

// A session reader who reads no ledger reads the views without the
// ledger reader's parts: no spend, steps, errors, activity or flows, and
// the reads behind them are not made.
func TestSessionViews_AParticipantReadsNoLedgerParts(t *testing.T) {
	f := newViewFixture()
	views := f.views()
	views.Costs = func(context.Context, domain.Caller) (usecase.ReadCostsResult, error) {
		t.Fatal("a participant's view reads no costs")
		return usecase.ReadCostsResult{}, nil
	}
	views.ReadLedger = func(context.Context, domain.Caller, usecase.ReadLedgerQuery) (usecase.ReadLedgerResult, error) {
		t.Fatal("a participant's view reads no ledger")
		return usecase.ReadLedgerResult{}, nil
	}
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	v, err := views.Overview(context.Background(), ana)
	require.NoError(t, err)
	assert.Nil(t, v.Spend)
	assert.Nil(t, v.Steps)
	assert.Nil(t, v.Errors)
	assert.Empty(t, v.Activity)
	assert.Nil(t, v.Actors[0].Spend)
	assert.Nil(t, v.Actors[0].Says, "the join is a ledger reader's")
	assert.True(t, v.Participants[0].You)
	topo, err := views.Topology(context.Background(), ana)
	require.NoError(t, err)
	assert.Empty(t, topo.Flows)
	assert.Equal(t, []usecase.TopologyEdge{{Kind: "peer", From: "front-1", To: "archivist-1", Via: "@root:archivist"}}, topo.Edges, "the bundle's edges, not the bindings")
}

// A held call on view/overview names the step whose write requested it.
func TestSessionOverview_AHeldCallsStep(t *testing.T) {
	f := newViewFixture()
	v, err := f.views().Overview(context.Background(), domain.SessionCaller(employee, f.session))
	require.NoError(t, err)
	require.Equal(t, "held", v.NeedsMe[0].Kind)
	assert.EqualValues(t, 11, v.NeedsMe[0].SessionStep, "the scout's step at 44, the session's eleventh")
}
