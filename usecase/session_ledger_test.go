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

// journalFixture is a session's whole ledger in writes, as the kernel
// writes them: the open, a customer's message, front's step that calls a
// tool, sends to its peer root and spawns a child, the peer's crash and
// park, the child's held call, and front's reply.
type journalFixture struct {
	now     time.Time
	session domain.Session
	agents  []domain.Agent
	rows    []domain.LedgerEntry
	asked   []usecase.ReadLedgerQuery
}

func newJournalFixture() *journalFixture {
	t0 := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	manifest := domain.Manifest{App: "desk", Roots: []string{"front", "archivist"}, Agents: map[string]domain.AgentDef{
		"front": {}, "archivist": {Kind: domain.DefinitionActor}, "scout": {}}, Session: domain.SessionDecl{Exposed: []domain.ExposedRoot{{Root: "front"}}}, Peers: []domain.PeerEdge{{From: "front", To: "archivist"}}}
	def, _ := json.Marshal(manifest)
	s := domain.Session{ID: "eu.s1", Definition: domain.Definition{App: "desk", Release: "1.2.0", Revision: 3, Manifest: def},
		Status: domain.SessionRunning, CreatedAt: t0, EntryAgent: "front-1", Labels: map[string]string{domain.LabelIngress: "latest"},
		Meter: domain.Meter{domain.CounterSteps: 4, domain.CounterCostMicros: 900}}
	held := domain.ProjectAgent(domain.WithHeld(nil, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, RequestedAt: t0.Add(4 * time.Minute)}}}))
	agents := []domain.Agent{
		{ID: "front-1", SessionID: s.ID, DefinitionURN: "desk:front:1", Status: domain.AgentRunning, Epoch: 2, CreatedAt: t0},
		{ID: "archivist-1", SessionID: s.ID, DefinitionURN: "desk:archivist:1", Status: domain.AgentParked, CreatedAt: t0},
		{ID: "scout-1", SessionID: s.ID, ParentID: "front-1", DefinitionURN: "desk:scout:1", Status: domain.AgentRunning, Epoch: 1, CreatedAt: t0.Add(2 * time.Minute), Projection: held},
	}
	items := func(xs ...domain.Item) json.RawMessage { b, _ := json.Marshal(xs); return b }
	step := func(pos int64, agent string, epoch int64, cost int64, entries json.RawMessage, final, fp bool) domain.LedgerEntry {
		return domain.LedgerEntry{Pos: pos, Entry: domain.EntryStep, FromAgent: agent, At: t0.Add(time.Duration(pos) * time.Minute), ForkPoint: fp,
			Step: &domain.TurnStep{AgentID: agent, Epoch: epoch, Step: 1, Pos: pos, Entries: entries, Final: final, Meter: domain.Meter{domain.CounterCostMicros: cost}}}
	}
	at := func(pos int64) time.Time { return t0.Add(time.Duration(pos) * time.Minute) }
	// the loop records a hold as the step's note; the client hears call_waiting
	requested := func(e domain.LedgerEntry) domain.LedgerEntry {
		e.Step.Notes = []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventCallRequested), Body: json.RawMessage(`{"call_id":"c1","tool":"refund","reason":"client"}`)}}
		return e
	}
	p1 := &domain.Speaker{Participant: "p1", Role: "customer"}
	f := &journalFixture{now: t0.Add(time.Hour), session: s, agents: agents}
	f.rows = []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "boot", ToAgent: "front-1", Seq: 1, At: at(1)},
		{Pos: 2, Entry: domain.EntryEvent, Kind: domain.LedgerEventParticipantJoined, At: at(2), ForkPoint: true},
		{Pos: 3, Entry: "message", Kind: "user_msg", ToAgent: "front-1", Seq: 3, At: at(3), Speaker: p1, ForkPoint: true},
		{Pos: 4, Entry: "processed", Kind: "user_msg", ToAgent: "front-1", Seq: 3, At: at(4), Speaker: p1},
		step(5, "front-1", 1, 300, items(domain.Item{Type: domain.ItemFunctionCall, CallID: "k1", Name: "lookup"}, domain.Item{Type: domain.ItemFunctionCallResult, CallID: "k1"}), false, false),
		{Pos: 6, Entry: "message", Kind: "peer_msg", FromAgent: "front-1", ToAgent: "archivist-1", Seq: 6, At: at(6)},
		{Pos: 7, Entry: domain.EntryEvent, Kind: domain.LedgerEventSpawn, FromAgent: "front-1", Payload: json.RawMessage(`{"child":"scout-1"}`), At: at(7), ForkPoint: true},
		{Pos: 8, Entry: "processed", Kind: "peer_msg", FromAgent: "front-1", ToAgent: "archivist-1", Seq: 6, At: at(8)},
		step(9, "archivist-1", 1, 0, nil, false, false),
		{Pos: 10, Entry: domain.EntryEvent, Kind: domain.LedgerEventTurnCrashed, FromAgent: "archivist-1", At: at(10)},
		{Pos: 11, Entry: domain.EntryEvent, Kind: domain.LedgerEventPark, FromAgent: "archivist-1", At: at(11), ForkPoint: true},
		requested(step(12, "scout-1", 1, 100, items(domain.Item{Type: domain.ItemFunctionCall, CallID: "c1", Name: "refund"}), false, false)),
		{Pos: 13, Entry: "outbox", Kind: domain.OutboxCallWaiting, FromAgent: "scout-1", Payload: json.RawMessage(`{"call_id":"c1","tool":"refund","reason":"client"}`), At: at(13), ForkPoint: true},
		step(14, "front-1", 2, 500, nil, true, false),
		{Pos: 15, Entry: "outbox", Kind: "reply", FromAgent: "front-1", At: at(15), ForkPoint: true},
	}
	return f
}

func (f *journalFixture) views() usecase.SessionViews {
	return usecase.SessionViews{
		Get: func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
			return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 15}, nil
		},
		ReadLedger: func(_ context.Context, _ domain.Caller, q usecase.ReadLedgerQuery) (usecase.ReadLedgerResult, error) {
			f.asked = append(f.asked, q)
			var out []domain.LedgerEntry
			for _, e := range f.rows {
				if e.Pos > q.AfterPos && len(out) < q.Limit {
					out = append(out, e)
				}
			}
			return usecase.ReadLedgerResult{Entries: out}, nil
		},
		Grades: func(_ context.Context, app, session string) ([]usecase.LedgerGrade, error) {
			v, th := 0.4, 0.7
			return []usecase.LedgerGrade{{Eval: "tone", Version: 2, FromPos: 3, ToPos: 15, Value: &v, Threshold: &th}}, nil
		},
		Clock: fixedClock{f.now},
	}
}

// view/ledger is the session's steps, one row a step numbered across the
// session, each with what it consumed (and the step that sent it), the
// calls it recorded and where they stand, what it sent (a peer send's
// address, a spawn, the outbox), its marks with whether they still wait
// on a human, its cost and its fork point; the actors as lanes with the
// step that spawned each; the grade windows in steps.
func TestSessionLedgerView_OneRowAStep(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	v, err := f.views().Ledger(context.Background(), ops, usecase.LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, []usecase.ReadLedgerQuery{{AfterPos: 0, Limit: 1000}}, f.asked, "the session read from its start, counting steps")
	assert.Equal(t, f.now, v.AsOf)
	assert.Equal(t, "eu.s1", v.Head.ID)
	assert.EqualValues(t, 4, v.Steps.Count)
	assert.Nil(t, v.Next, "the first page holds the whole ledger")

	require.Len(t, v.Rows, 4)
	front := v.Rows[0]
	assert.EqualValues(t, 1, front.SessionStep)
	assert.Equal(t, "front", front.Actor)
	assert.Equal(t, []usecase.LedgerConsumed{{Kind: "user_msg", Seq: 3, Speaker: &usecase.LedgerSpeaker{Speaker: domain.Speaker{Participant: "p1", Role: "customer"}}}}, front.Consumed)
	assert.Equal(t, []usecase.LedgerCall{{Tool: "lookup", CallID: "k1", State: "done"}}, front.Calls)
	assert.Equal(t, []usecase.LedgerSent{
		{Kind: "peer_msg", Pos: 6, ToAgent: "archivist-1", Via: "@root:archivist"},
		{Kind: domain.LedgerEventSpawn, Pos: 7, ToAgent: "scout-1", Spawn: true}}, front.Sent)
	assert.Equal(t, "spawned", front.Kind)
	assert.True(t, front.ForkPoint)
	assert.EqualValues(t, 7, front.ForkAt, "the write's end")
	assert.EqualValues(t, 300, front.CostMicros)

	arch := v.Rows[1]
	assert.Equal(t, []usecase.LedgerConsumed{{Kind: "peer_msg", Seq: 6, FromAgent: "front-1", FromStep: 1}}, arch.Consumed, "the step that sent it")
	assert.Equal(t, []usecase.LedgerMark{{Kind: "failed", Detail: domain.LedgerEventTurnCrashed, Open: true}, {Kind: "park", Detail: domain.LedgerEventPark, Open: true}}, arch.Marks)
	assert.Equal(t, "failed", arch.Kind)

	scout := v.Rows[2]
	assert.Equal(t, []usecase.LedgerCall{{Tool: "refund", CallID: "c1", State: "held", Open: true}}, scout.Calls)
	assert.Equal(t, []usecase.LedgerMark{{Kind: "held", Detail: domain.LedgerEventCallRequested, Open: true, CallID: "c1"}}, scout.Marks, "one mark: the row that called it staged the hold")
	assert.Equal(t, "held", scout.Kind)

	reply := v.Rows[3]
	assert.EqualValues(t, 4, reply.SessionStep)
	assert.Equal(t, []usecase.LedgerSent{{Kind: "reply", Pos: 15, Outbox: true}}, reply.Sent)
	assert.Equal(t, "replied", reply.Kind)
	assert.True(t, reply.Final)

	require.Len(t, v.Actors, 3)
	assert.Equal(t, []string{"front-1", "scout-1", "archivist-1"}, []string{v.Actors[0].ID, v.Actors[1].ID, v.Actors[2].ID})
	assert.EqualValues(t, 1, v.Actors[1].SpawnedStep, "spawned by front's first step")
	assert.Equal(t, "actor", v.Actors[2].Kind)

	require.Len(t, v.Grades, 1)
	assert.EqualValues(t, 0, v.Grades[0].FromStep, "no step at or before the slice's start")
	assert.EqualValues(t, 4, v.Grades[0].ToStep)
}

// The pages run from now backwards counted in steps, each a whole write
// so a step keeps what it consumed and sent, every page numbering its
// steps across the session; the cursor names the step to continue
// before, and the page that holds the first step is the last.
func TestSessionLedgerView_PagesBackwardsFromNow(t *testing.T) {
	f := newJournalFixture()
	ops := domain.SessionCaller(employee, f.session)
	views := f.views()
	var got []int64
	var nexts []usecase.LedgerNext
	q := usecase.LedgerViewQuery{Limit: 1}
	for i := 0; i < 10; i++ {
		v, err := views.Ledger(context.Background(), ops, q)
		require.NoError(t, err)
		require.Len(t, v.Rows, 1, "a page of one step")
		var page []int64
		for _, r := range v.Rows {
			page = append(page, r.SessionStep)
			assert.NotEmpty(t, r.Agent)
		}
		got = append(page, got...)
		if v.Next == nil {
			break
		}
		nexts = append(nexts, *v.Next)
		q = usecase.LedgerViewQuery{BeforeStep: v.Next.BeforeStep, Limit: 1}
	}
	assert.Equal(t, []int64{1, 2, 3, 4}, got, "every step once, numbered across the session")
	assert.Equal(t, []usecase.LedgerNext{{BeforeStep: 4}, {BeforeStep: 3}, {BeforeStep: 2}}, nexts)

	v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{BeforeStep: 3, Limit: 2})
	require.NoError(t, err)
	require.Len(t, v.Rows, 2)
	assert.EqualValues(t, 1, v.Rows[0].SessionStep)
	assert.EqualValues(t, 2, v.Rows[1].SessionStep)
	assert.Equal(t, "failed", v.Rows[1].Kind, "a whole write: the peer's crash and park are on its row")
	assert.Nil(t, v.Next, "the page holding the first step is the last")

	_, err = views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 1001})
	assert.True(t, domain.HasCode(err, "req.invalid"))
}

// A node's ledger positions are one sequence across its sessions, so a
// session's are sparse: a page counted in steps holds its limit of steps
// however far apart their positions are.
func TestSessionLedgerView_APageHoldsItsStepsHoweverSparseThePositions(t *testing.T) {
	f := newJournalFixture()
	for i := range f.rows {
		f.rows[i].Pos *= 100
		if f.rows[i].Step != nil {
			f.rows[i].Step.Pos = f.rows[i].Pos
		}
	}
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 1500}, nil
	}
	v, err := views.Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{Limit: 3})
	require.NoError(t, err)
	require.Len(t, v.Rows, 3)
	assert.Equal(t, []int64{2, 3, 4}, []int64{v.Rows[0].SessionStep, v.Rows[1].SessionStep, v.Rows[2].SessionStep})
	assert.Equal(t, &usecase.LedgerNext{BeforeStep: 2}, v.Next)
}

// The journal is a ledger reader's: a participant without ledger.read is
// refused, as the ledger read refuses them.
func TestSessionLedgerView_IsALedgerReaders(t *testing.T) {
	f := newJournalFixture()
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	_, err := f.views().Ledger(context.Background(), ana, usecase.LedgerViewQuery{})
	assert.True(t, domain.HasCode(err, "auth"), "%v", err)
	assert.Empty(t, f.asked, "no ledger read for a refused caller")
}

// A session's view/quality: the app resolved from the session, the
// module's reading beside the head; a ledger reader's.
func TestSessionQualityView_TheModulesReadingBesideTheHead(t *testing.T) {
	f := newJournalFixture()
	views := f.views()
	var asked [2]string
	var marks map[string]string
	views.QualityOf = func(_ context.Context, app, session string, labels map[string]string) (json.RawMessage, error) {
		asked, marks = [2]string{app, session}, labels
		return json.RawMessage(`{"grades":[]}`), nil
	}
	v, err := views.Quality(context.Background(), domain.SessionCaller(employee, f.session))
	require.NoError(t, err)
	assert.Equal(t, [2]string{"desk", "eu.s1"}, asked, "the app from the session read")
	assert.Equal(t, f.session.Labels, marks, "the session's labels: a replay's marks name its run, case and arm")
	assert.Equal(t, "eu.s1", v.Head.ID)
	assert.EqualValues(t, 4, v.Steps.Count)
	assert.JSONEq(t, `{"grades":[]}`, string(v.Quality))
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	_, err = views.Quality(context.Background(), ana)
	assert.True(t, domain.HasCode(err, "auth"))
	views.QualityOf = nil
	_, err = views.Quality(context.Background(), domain.SessionCaller(employee, f.session))
	assert.True(t, domain.HasCode(err, "unavailable"))
}

// view/ledger/{step}: the step's row as view/ledger gives it, what it
// consumed (with the step that sent it, though the page of the scan that
// found it does not hold that step) and sent with their payloads, its
// calls with their arguments and results; a step past the session's is
// not found, a step 0 invalid, and the journal is a ledger reader's.
func TestSessionStepView_OneStepWhole(t *testing.T) {
	f := newJournalFixture()
	f.rows[5].Payload = json.RawMessage(`{"q":"where"}`)
	items, _ := json.Marshal([]domain.Item{{Type: domain.ItemFunctionCall, CallID: "k1", Name: "lookup", Arguments: `{"q":"x"}`}, {Type: domain.ItemFunctionCallResult, CallID: "k1", Output: json.RawMessage(`"found"`)}})
	f.rows[4].Step.Entries = items
	ops := domain.SessionCaller(employee, f.session)
	views := f.views()

	front, err := views.Step(context.Background(), ops, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, front.Row.SessionStep)
	assert.EqualValues(t, 5, front.Row.Pos)
	require.Len(t, front.Calls, 1)
	assert.Equal(t, usecase.StepCall{Tool: "lookup", CallID: "k1", State: "done", Arguments: json.RawMessage(`{"q":"x"}`), Result: json.RawMessage(`"found"`), ResultStep: 1}, front.Calls[0])
	require.Len(t, front.Sent, 2)
	assert.JSONEq(t, `{"q":"where"}`, string(front.Sent[0].Payload), "what it sent, whole")
	require.Len(t, front.Consumed, 1)
	assert.Equal(t, "user_msg", front.Consumed[0].Kind)

	arch, err := views.Step(context.Background(), ops, 2)
	require.NoError(t, err)
	require.Len(t, arch.Consumed, 1)
	assert.EqualValues(t, 1, arch.Consumed[0].FromStep, "the step that sent it")
	assert.Equal(t, "failed", arch.Row.Kind)

	scout, err := views.Step(context.Background(), ops, 3)
	require.NoError(t, err)
	require.Len(t, scout.Calls, 1)
	assert.Equal(t, "held", scout.Calls[0].State)
	assert.True(t, scout.Calls[0].Open)
	assert.Empty(t, scout.Calls[0].Result)

	_, err = views.Step(context.Background(), ops, 5)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	_, err = views.Step(context.Background(), ops, 0)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	_, err = views.Step(context.Background(), ana, 1)
	assert.True(t, domain.HasCode(err, "auth"))
}

// A session longer than one read: the page is found however many reads
// the count takes, and numbered as the step read numbers it.
func TestSessionLedgerView_ALongSessionPagesAcrossReads(t *testing.T) {
	f := newJournalFixture()
	f.rows = nil
	for i := int64(1); i <= 2500; i++ {
		f.rows = append(f.rows, domain.LedgerEntry{Pos: i * 3, Entry: domain.EntryStep, FromAgent: "front-1", ForkPoint: true,
			Step: &domain.TurnStep{AgentID: "front-1", Epoch: i, Step: 1, Pos: i * 3}})
	}
	f.session.Meter = domain.Meter{domain.CounterSteps: 2500}
	views := f.views()
	views.Get = func(context.Context, domain.Caller) (usecase.GetSessionResult, error) {
		return usecase.GetSessionResult{Session: f.session, Agents: f.agents, Head: 7500}, nil
	}
	ops := domain.SessionCaller(employee, f.session)
	v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{BeforeStep: 1200, Limit: 3})
	require.NoError(t, err)
	require.Len(t, v.Rows, 3)
	assert.Equal(t, []int64{1197, 1198, 1199}, []int64{v.Rows[0].SessionStep, v.Rows[1].SessionStep, v.Rows[2].SessionStep})
	assert.EqualValues(t, 1197*3, v.Rows[0].Pos)
	assert.Equal(t, &usecase.LedgerNext{BeforeStep: 1197}, v.Next)

	v, err = views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{Limit: 2})
	require.NoError(t, err)
	require.Len(t, v.Rows, 2)
	assert.EqualValues(t, 2500, v.Rows[1].SessionStep, "the newest page ends at the head")
	sv, err := views.Step(context.Background(), ops, 1198)
	require.NoError(t, err)
	assert.EqualValues(t, 1198*3, sv.Row.Pos, "the step read numbers the same step the same")
}
