package domain_test

import (
	"encoding/json"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// PlanFork (domain/fork.go) is what the memory and the SQLite store copy a
// session by; this is its rule, read off the plan it returns for one
// origin whose positions are tens (10, 20 ... 160) so that the fork's own
// (1001 ...) cannot be mistaken for them.
//
// The origin: a root r with a child c (spawned at 40) and a child z (spawned
// at 160, past every fork point but the last), and
//
//	 10 message A to r            20 A consumed       30 r's step 1 (epoch 1, not final)
//	 40 r spawns c                50 message B to c   60 message C to r
//	 70 B consumed                80 c's step 1 (final)
//	 90 c's outbox row            100 message D to r, delivered by c:spawn from 90
//	105 message F to r, delivered by a binding the fork does not copy
//	110 r parked (a final park)   120 C consumed      125 r unparked
//	130 D consumed                140 r's step 2 (epoch 2, final)
//	150 message E to c (a terminate)                  160 r spawns z

var (
	forkT0  = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	forkNow = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
)

func fraw(s string) json.RawMessage { return json.RawMessage(s) }

type forkFixture struct {
	src domain.ForkSource
	cmd domain.ForkCmd
}

func newForkFixture() forkFixture {
	lease := forkT0.Add(time.Hour)
	spawnDef := "app:helper:1"
	root := domain.Agent{
		ID: "r", SessionID: "s0", DefinitionURN: "app:support:1", Name: "support", Path: "/r",
		Status: domain.AgentRunning, Epoch: 9, FinalEpoch: 9, LeaseHolder: "node-a", LeaseExpiresAt: &lease,
		TurnCount: 7, FailedTurns: 5, State: fraw(`{"kids":["c","z"],"me":"r"}`),
		Modules: map[string]json.RawMessage{"memory": fraw(`{"agent_id":"r","note":"c"}`)},
		Granted: []domain.Address{domain.OutsideOf("r"), "c", "z", "gone"},
		Meter:   domain.Meter{"steps": 99}, Subtree: domain.Meter{"steps": 99},
		Caps:      []domain.Cap{{Counter: "tokens", Scope: domain.CapActor}},
		CreatedAt: forkT0, MaxLifetimeAt: forkT0.Add(3 * time.Hour), LedgerHead: 77,
	}
	child := domain.Agent{
		ID: "c", SessionID: "s0", ParentID: "r", DefinitionURN: spawnDef, Name: "helper-1", Path: "/r/c",
		Status: domain.AgentRunning, Epoch: 5, TurnCount: 3, State: fraw(`{"parent":"r"}`),
		CreatedAt: forkT0, MaxLifetimeAt: forkT0.Add(time.Hour),
	}
	late := domain.Agent{
		ID: "z", SessionID: "s0", ParentID: "r", DefinitionURN: spawnDef, Name: "helper-2", Path: "/r/z",
		Status: domain.AgentRunning, Epoch: 1, CreatedAt: forkT0, MaxLifetimeAt: forkT0.Add(time.Hour),
	}
	t := func(min int) *time.Time { x := forkT0.Add(time.Duration(min) * time.Minute); return &x }
	msg := func(seq int64, to, from string, kind domain.MessageKind, payload string) domain.Message {
		return domain.Message{Seq: seq, ID: "m" + strconv.FormatInt(seq, 10), SessionID: "s0", ToAgent: to, FromAgent: from, Kind: kind, Payload: fraw(payload), CreatedAt: forkT0}
	}
	consumed := func(m domain.Message, pos, epoch int64) domain.Message {
		m.ProcessedAt, m.ProcessedPos, m.ProcessedEpoch = t(5), pos, epoch
		return m
	}
	a := consumed(msg(10, "r", "", domain.KindUserMsg, `{"text":"hi c"}`), 20, 1)
	b := consumed(msg(50, "c", "r", domain.KindBoot, `{"parent":"r"}`), 70, 1)
	c := consumed(msg(60, "r", "", domain.KindUserMsg, `{"text":"again"}`), 120, 2)
	d := consumed(msg(100, "r", "c", domain.KindChildReport, `{"from":"c"}`), 130, 2)
	d.ID = domain.DeliveryID("c:spawn", 90)
	d.Via = &domain.Delivery{Binding: "c:spawn", Made: domain.MadeBySpawn, Entry: domain.BoundOutbox, Pos: 90}
	f := msg(105, "r", "c", domain.KindChildReport, `{"from":"c"}`)
	f.ID = "m105"
	f.Via = &domain.Delivery{Binding: "elsewhere", Made: domain.MadeByBehavior, Entry: domain.BoundOutbox, Pos: 90}
	e := msg(150, "c", "r", domain.KindTerminate, `{}`)

	steps := []domain.TurnStep{
		{AgentID: "r", Epoch: 1, Step: 1, Pos: 30, Entries: fraw(`[{"to":"c"}]`), Processed: []int64{10}, Meter: domain.Meter{"steps": 1, "tokens": 10}},
		{AgentID: "c", Epoch: 1, Step: 1, Pos: 80, Entries: fraw(`[{"by":"c"}]`), Processed: []int64{50}, Meter: domain.Meter{"steps": 1, "tokens": 5}, Final: true},
		{AgentID: "r", Epoch: 2, Step: 1, Pos: 140, Entries: fraw(`[{"to":"z"}]`), Processed: []int64{60, 100}, Meter: domain.Meter{"steps": 1, "tokens": 20}, Final: true},
	}
	ev := func(pos int64, agent, kind, payload string) domain.ForkEventRow {
		return domain.ForkEventRow{Pos: pos, AgentID: agent, Kind: kind, Payload: fraw(payload), At: forkT0}
	}
	// deliberately in descending position order
	events := []domain.ForkEventRow{
		ev(160, "r", domain.LedgerEventSpawn, `{"child":"z"}`),
		ev(125, "r", domain.LedgerEventUnpark, `{"by":"operator"}`),
		ev(110, "r", domain.LedgerEventPark, `{"reason":"provider"}`),
		ev(40, "r", domain.LedgerEventSpawn, `{"child":"c"}`),
	}
	idx := func(agent string, index, pos int64, entry string) domain.ActorIndexRow {
		return domain.ActorIndexRow{AgentID: agent, Index: index, Pos: pos, Entry: entry}
	}
	index := []domain.ActorIndexRow{
		idx("c", 4, 90, "outbox"), idx("r", 7, 140, "step"), idx("r", 1, 10, "message"), idx("r", 2, 20, "processed"), idx("r", 3, 30, "step"),
		idx("r", 4, 40, "event"), idx("r", 5, 60, "message"), idx("r", 6, 120, "processed"),
		idx("c", 1, 50, "message"), idx("c", 2, 70, "processed"), idx("c", 3, 80, "step"), idx("z", 1, 160, "event"),
	}
	binds := []domain.Binding{
		{ID: "x1", Session: "s0", Made: domain.MadeByBehavior, Position: 999, StartNow: true, Types: []string{"report"},
			Source: domain.BindingSource{Kind: domain.BindForest, Actor: "r"}, Target: domain.BindingTarget{Actor: "c"}},
		{ID: "late:spawn", Session: "s0", Made: domain.MadeBySpawn, Position: 20,
			Source: domain.BindingSource{Kind: domain.BindActor, Actor: "z"}, Target: domain.BindingTarget{Actor: "r"}},
		{ID: "r:stream", Session: "s0", Made: domain.MadeByDefinition, Position: 130,
			Source: domain.BindingSource{Kind: domain.BindActor, Actor: "r", Descendants: true}, Target: domain.BindingTarget{Stream: "r"}},
		{ID: "c:spawn", Session: "s0", Made: domain.MadeBySpawn, Position: 90, Types: []string{"report"},
			Source: domain.BindingSource{Kind: domain.BindActor, Actor: "c"}, Target: domain.BindingTarget{Actor: "r"}},
		{ID: "fresh", Session: "s0", Made: domain.MadeByBehavior, Position: 0,
			Source: domain.BindingSource{Kind: domain.BindSession}, Target: domain.BindingTarget{Actor: "r"}},
	}
	ends := []int64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 105, 110, 120, 125, 130, 140, 150, 160}
	src := domain.ForkSource{
		Session: domain.Session{
			ID: "s0", EntryAgent: "r", Status: domain.SessionRunning, Kind: domain.SessionLive,
			Definition: domain.Definition{App: "app", Partition: "p", Params: fraw(`{"origin":true}`)},
			Grants: []domain.Grant{
				{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "customer"}, Actions: []domain.Action{domain.ActionPost}, AgentID: "c"},
			},
			Labels: map[string]string{"k": "v"},
			Meter:  domain.Meter{"steps": 500}, Caps: []domain.Cap{{Counter: "tokens", Scope: domain.CapSession}},
		},
		Agents:   []domain.Agent{late, child, root},
		Messages: []domain.Message{f, e, d, c, b, a},
		Steps:    []domain.TurnStep{steps[2], steps[0], steps[1]},
		Outbox: []domain.OutboxEvent{
			{AgentID: "c", Epoch: 1, Pos: 90, Kind: "report", Payload: fraw(`{"from":"c"}`), CreatedAt: forkT0},
		},
		Events: events, Bindings: binds, Index: index, WriteEnds: ends,
	}
	return forkFixture{
		src: src,
		cmd: domain.ForkCmd{
			From: "s0", At: 140, NewID: "s1", By: "op", AsOf: forkT0,
			AgentIDs:   map[string]string{"r": "R", "c": "C", "z": "Z"},
			BindingIDs: map[string]string{"x1": "X1", "fresh": "FRESH"},
		},
	}
}

func addEnds(fx *forkFixture, ends ...int64) {
	fx.src.WriteEnds = append(fx.src.WriteEnds, ends...)
	sort.Slice(fx.src.WriteEnds, func(i, j int) bool { return fx.src.WriteEnds[i] < fx.src.WriteEnds[j] })
}

func (fx forkFixture) plan(t *testing.T, at int64) domain.ForkPlan {
	t.Helper()
	fx.cmd.At = at
	next := int64(1000)
	p, err := domain.PlanFork(fx.src, fx.cmd, forkNow, func() int64 { next++; return next - 1 })
	require.NoError(t, err)
	return p
}

func forkAgentOf(t *testing.T, p domain.ForkPlan, id string) domain.Agent {
	t.Helper()
	for _, a := range p.Agents {
		if a.ID == id {
			return a
		}
	}
	require.Failf(t, "no such agent", "%s is not in the plan", id)
	return domain.Agent{}
}

func forkAgentIDsOf(p domain.ForkPlan) []string {
	var out []string
	for _, a := range p.Agents {
		out = append(out, a.ID)
	}
	return out
}

func TestAForkAtTheEndOfTheLastTurnPositionsEveryRowAfterTheForkedEvent(t *testing.T) {
	fx := newForkFixture()
	p := fx.plan(t, 140)
	// the forked event is the first position, the origin's rows follow in their
	// order (a consumed message's position is one of them), the fork event on the
	// origin is the last
	pos := map[int64]int64{}
	for i, o := range []int64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 105, 110, 120, 125, 130, 140} {
		pos[o] = 1001 + int64(i)
	}
	require.Equal(t, int64(1000), p.Events[0].Pos)
	assert.Equal(t, domain.LedgerEventForked, p.Events[0].Kind)
	assert.JSONEq(t, `{"from":"s0","at":140}`, string(p.Events[0].Payload))
	assert.Equal(t, int64(1017), p.OriginEvent.Pos)
	assert.Equal(t, domain.LedgerEventFork, p.OriginEvent.Kind)
	assert.JSONEq(t, `{"fork":"s1","at":140}`, string(p.OriginEvent.Payload))

	wantOrigin := map[int64]int64{}
	for o, n := range pos {
		wantOrigin[n] = o
	}
	assert.Equal(t, wantOrigin, p.OriginPos)
	var ends []int64
	for _, o := range []int64{10, 20, 30, 40, 50, 60, 70, 80, 90, 100, 105, 110, 120, 125, 130, 140} {
		ends = append(ends, pos[o])
	}
	assert.Equal(t, ends, p.WriteEnds, "every write end up to the fork point, at its fork position")
	assert.Equal(t, domain.ForkRekey{IDs: map[string]string{"r": "R", "c": "C"}, Through: 1016}, p.Rekey)

	// messages, in origin order, consumed where they were consumed by then
	require.Len(t, p.Messages, 5)
	var seqs []int64
	for _, m := range p.Messages {
		seqs = append(seqs, m.Seq)
		assert.Equal(t, "s1", m.SessionID)
	}
	assert.Equal(t, []int64{pos[10], pos[50], pos[60], pos[100], pos[105]}, seqs)
	a, b, c, d, f := p.Messages[0], p.Messages[1], p.Messages[2], p.Messages[3], p.Messages[4]
	assert.Equal(t, "R", a.ToAgent)
	assert.Equal(t, pos[20], a.ProcessedPos)
	require.NotNil(t, a.ProcessedAt)
	assert.EqualValues(t, 1, a.ProcessedEpoch, "the epoch it was consumed in is kept")
	assert.Equal(t, "C", b.ToAgent)
	assert.Equal(t, "R", b.FromAgent)
	assert.JSONEq(t, `{"parent":"R"}`, string(b.Payload), "ids inside a payload are the fork's")
	assert.Equal(t, pos[70], b.ProcessedPos)
	assert.Equal(t, pos[120], c.ProcessedPos)
	assert.Equal(t, pos[130], d.ProcessedPos)
	assert.Equal(t, "", a.FromAgent)

	// a message a binding delivered names the fork's binding and the fork's entry
	assert.Equal(t, domain.DeliveryID("c:spawn", 90), "bind:c:spawn:90")
	assert.Equal(t, "C:spawn", d.Via.Binding)
	assert.Equal(t, pos[90], d.Via.Pos)
	assert.Equal(t, domain.DeliveryID("C:spawn", pos[90]), d.ID)
	assert.Equal(t, domain.MadeBySpawn, d.Via.Made)
	// one whose binding the fork did not copy keeps an id that is unique per fork
	assert.Equal(t, "m105@s1", f.ID)
	assert.Equal(t, pos[90], f.Via.Pos)
	assert.Equal(t, "elsewhere", f.Via.Binding)
	assert.Nil(t, f.ProcessedAt)
	assert.Equal(t, "bind:c:spawn:90", fx.src.Messages[2].ID, "the origin's row is not touched")
	assert.Equal(t, int64(90), fx.src.Messages[2].Via.Pos)

	// steps: order, positions, what they consumed
	require.Len(t, p.Steps, 3)
	assert.Equal(t, []int64{pos[30], pos[80], pos[140]}, []int64{p.Steps[0].Pos, p.Steps[1].Pos, p.Steps[2].Pos})
	assert.Equal(t, "R", p.Steps[0].AgentID)
	assert.Equal(t, "C", p.Steps[1].AgentID)
	assert.Equal(t, []int64{pos[10]}, p.Steps[0].Processed)
	assert.Equal(t, []int64{pos[60], pos[100]}, p.Steps[2].Processed)
	assert.JSONEq(t, `[{"to":"z"}]`, string(p.Steps[2].Entries), "z is not copied: its id stays")
	assert.JSONEq(t, `[{"to":"C"}]`, string(p.Steps[0].Entries))
	assert.Equal(t, domain.Meter{"steps": 1, "tokens": 10}, p.Steps[0].Meter)
	p.Steps[0].Meter["tokens"] = 1
	assert.EqualValues(t, 10, fx.src.Steps[1].Meter["tokens"], "a step's meter is a copy")

	// the outbox row is history: pumped at the fork, nothing delivered again
	require.Len(t, p.Outbox, 1)
	assert.Equal(t, "C", p.Outbox[0].AgentID)
	assert.Equal(t, pos[90], p.Outbox[0].Pos)
	require.NotNil(t, p.Outbox[0].PumpedAt)
	assert.Equal(t, forkNow, *p.Outbox[0].PumpedAt)
	assert.JSONEq(t, `{"from":"C"}`, string(p.Outbox[0].Payload))
	assert.Nil(t, fx.src.Outbox[0].PumpedAt)

	// ledger events: the forked one first, then every copied one in order,
	// none of a later position
	require.Len(t, p.Events, 4)
	assert.Equal(t, []int64{1000, pos[40], pos[110], pos[125]}, []int64{p.Events[0].Pos, p.Events[1].Pos, p.Events[2].Pos, p.Events[3].Pos})
	assert.Equal(t, "R", p.Events[1].AgentID)
	assert.JSONEq(t, `{"child":"C"}`, string(p.Events[1].Payload))

	// every copied row's actor index, under the fork's ids and positions
	require.Len(t, p.Index, 11)
	assert.Equal(t, domain.ActorIndexRow{AgentID: "C", Index: 1, Pos: pos[50], Entry: "message"}, p.Index[0], "by actor, then index")
	assert.Equal(t, domain.ActorIndexRow{AgentID: "R", Index: 7, Pos: pos[140], Entry: "step"}, p.Index[len(p.Index)-1])
	assert.EqualValues(t, 7, forkAgentOf(t, p, "R").LedgerHead)
	assert.EqualValues(t, 4, forkAgentOf(t, p, "C").LedgerHead)
}

func TestAnAgentOfAForkIsTheOriginsAsOfTheForkPoint(t *testing.T) {
	fx := newForkFixture()
	p := fx.plan(t, 140)
	assert.Equal(t, []string{"C", "R"}, forkAgentIDsOf(p), "z, spawned after the fork point, is not copied; the origin's order")

	r, c := forkAgentOf(t, p, "R"), forkAgentOf(t, p, "C")
	assert.Equal(t, "s1", r.SessionID)
	assert.Equal(t, "/R", r.Path)
	assert.Equal(t, "R", c.ParentID)
	assert.Equal(t, "/R/C", c.Path)
	assert.Equal(t, "", r.ParentID)

	// where it stood at 140: its newest step's epoch, the turns it finished
	assert.EqualValues(t, 2, r.Epoch)
	assert.EqualValues(t, 2, r.FinalEpoch)
	assert.Equal(t, 1, r.TurnCount, "step 1 of r did not end a turn")
	assert.Equal(t, 0, r.FailedTurns)
	assert.EqualValues(t, 1, c.Epoch)
	assert.EqualValues(t, 1, c.FinalEpoch)
	assert.Equal(t, 1, c.TurnCount)
	assert.Equal(t, domain.AgentRunning, r.Status, "its park was lifted at 125")
	assert.Equal(t, domain.AgentRunning, c.Status)

	// no lease; the clocks restart at the fork
	assert.Equal(t, "", r.LeaseHolder)
	assert.Nil(t, r.LeaseExpiresAt)
	require.NotNil(t, r.LastTurnAt)
	assert.Equal(t, forkNow, *r.LastTurnAt)
	assert.Equal(t, forkNow.Add(3*time.Hour), r.MaxLifetimeAt)
	assert.Equal(t, forkNow.Add(time.Hour), c.MaxLifetimeAt)
	assert.Nil(t, r.ClosedAt)
	assert.Zero(t, r.ClosedPos)

	// the sums of the steps it carries; the subtree adds the children copied
	assert.Equal(t, domain.Meter{"steps": 2, "tokens": 30}, r.Meter)
	assert.Equal(t, domain.Meter{"steps": 1, "tokens": 5}, c.Meter)
	assert.Equal(t, domain.Meter{"steps": 3, "tokens": 35}, r.Subtree)
	assert.Equal(t, domain.Meter{"steps": 1, "tokens": 5}, c.Subtree)
	assert.Equal(t, domain.Meter{"steps": 99}, fx.src.Agents[2].Meter)

	// what it holds: state and modules re-keyed, grants to the actors copied
	assert.JSONEq(t, `{"kids":["C","z"],"me":"R"}`, string(r.State), "z is not in the fork: its id stays")
	assert.JSONEq(t, `{"agent_id":"R","note":"C"}`, string(r.Modules["memory"]))
	assert.Equal(t, []domain.Address{domain.OutsideOf("r"), "C"}, r.Granted, "an actor not copied is dropped, an outside address kept, the origin's list untouched")
	assert.Equal(t, []domain.Address{domain.OutsideOf("r"), "c", "z", "gone"}, fx.src.Agents[2].Granted)
	assert.Equal(t, fx.src.Agents[2].Caps, r.Caps)
	assert.JSONEq(t, `{"agent_id":"r","note":"c"}`, string(fx.src.Agents[2].Modules["memory"]), "the origin's modules are not re-keyed in place")
	assert.Nil(t, c.Granted)
	assert.Nil(t, c.Modules)
	assert.JSONEq(t, `{"parent":"R"}`, string(c.State))
	assert.JSONEq(t, `{"kids":["c","z"],"me":"r"}`, string(fx.src.Agents[2].State))

	// what the session carries
	s := p.Session
	assert.Equal(t, "s1", s.ID)
	assert.Equal(t, "R", s.EntryAgent)
	assert.Equal(t, domain.SessionRunning, s.Status)
	assert.Equal(t, domain.SessionLive, s.Kind)
	assert.Equal(t, forkNow, s.CreatedAt)
	assert.Equal(t, &domain.ForkOrigin{Session: "s0", At: 140, AsOf: forkT0}, s.ForkedFrom)
	assert.Equal(t, domain.Meter{"steps": 3, "tokens": 35}, s.Meter, "the cost of the history it carries")
	assert.JSONEq(t, `{"origin":true}`, string(s.Params))
	assert.Equal(t, "app", s.App)
	assert.Equal(t, map[string]string{"k": "v"}, s.Labels)
	assert.Equal(t, fx.src.Session.Caps, s.Caps)
	assert.Equal(t, domain.Principal{Kind: domain.PrincipalSubject, Value: "op"}, s.Grants[0].Principal)
	assert.Equal(t, "C", s.Grants[0].AgentID)
	assert.Nil(t, s.Outcome)
	assert.Nil(t, s.ClosedAt)
}

func TestAForkInTheMiddleOfAConversationLeavesWhatWasStillToBeConsumed(t *testing.T) {
	p := newForkFixture().plan(t, 80)
	r, c := forkAgentOf(t, p, "R"), forkAgentOf(t, p, "C")
	assert.EqualValues(t, 1, r.Epoch)
	assert.EqualValues(t, 0, r.FinalEpoch)
	assert.Equal(t, 0, r.TurnCount)
	assert.Equal(t, domain.AgentInitializing, r.Status, "a step of a turn that has not ended")
	assert.Equal(t, domain.AgentRunning, c.Status, "a turn finished")
	assert.Equal(t, domain.Meter{"steps": 1, "tokens": 10}, r.Meter)
	assert.Equal(t, domain.Meter{"steps": 2, "tokens": 15}, r.Subtree)
	assert.Equal(t, domain.Meter{"steps": 2, "tokens": 15}, p.Session.Meter)

	// C was written at 60 and consumed at 120: pending at 80, as if never consumed
	require.Len(t, p.Messages, 3)
	pend := p.Messages[2]
	assert.Equal(t, "m60", pend.ID)
	assert.Nil(t, pend.ProcessedAt)
	assert.EqualValues(t, 0, pend.ProcessedPos)
	assert.EqualValues(t, 0, pend.ProcessedEpoch)
	assert.False(t, pend.Withdrawn)
	// the rows after 80 are not copied and take no position: 8 rows and the 70
	// that 70 consumed at 70, 20 at 20 ... positions 10..80 are 8 slots
	assert.Equal(t, int64(1009), p.OriginEvent.Pos)
	assert.Equal(t, domain.ForkRekey{IDs: map[string]string{"r": "R", "c": "C"}, Through: 1008}, p.Rekey)
	assert.Len(t, p.Outbox, 0)
	assert.Len(t, p.Events, 2, "the forked event and r's spawn of c")
	assert.Len(t, p.Bindings, 4, "c:spawn, x1, r:stream and fresh, not late:spawn")
}

func TestAForkBeforeAChildWasSpawnedCopiesNothingOfIt(t *testing.T) {
	fx := newForkFixture()
	p := fx.plan(t, 30)
	assert.Equal(t, []string{"R"}, forkAgentIDsOf(p))
	assert.Equal(t, domain.AgentInitializing, forkAgentOf(t, p, "R").Status)
	assert.Len(t, p.Messages, 1)
	assert.Equal(t, int64(1004), p.OriginEvent.Pos)
	assert.Equal(t, domain.ForkRekey{IDs: map[string]string{"r": "R"}, Through: 1003}, p.Rekey, "one id is an id to re-key")
	assert.JSONEq(t, `{"kids":["c","z"],"me":"R"}`, string(forkAgentOf(t, p, "R").State), "an id that was never copied stays as it is")
	var ids []string
	for _, b := range p.Bindings {
		ids = append(ids, b.ID)
	}
	assert.ElementsMatch(t, []string{"R:stream", "FRESH"}, ids, "only the bindings whose target and actor source are copied")
}

func TestAParkedActorIsParkedOnlyByAParkWithNoRetryWake(t *testing.T) {
	fx := newForkFixture()
	assert.Equal(t, domain.AgentParked, forkAgentOf(t, fx.plan(t, 110), "R").Status, "parked at 110, with a step of a turn that did not end")
	assert.Equal(t, domain.AgentParked, forkAgentOf(t, fx.plan(t, 120), "R").Status)
	assert.Equal(t, domain.AgentInitializing, forkAgentOf(t, fx.plan(t, 125), "R").Status, "unparked")

	// a park that staged a retry wake is not a park
	for i, e := range fx.src.Events {
		if e.Kind == domain.LedgerEventPark {
			fx.src.Events[i].Payload = fraw(`{"reason":"provider","retry_at":"2026-12-01T00:00:00Z"}`)
		}
	}
	assert.Equal(t, domain.AgentInitializing, forkAgentOf(t, fx.plan(t, 110), "R").Status)

	// the newest of a park and an unpark wins whatever the order the rows come in:
	// the fixture lists them newest first, here oldest first
	fx = newForkFixture()
	fx.src.Events = []domain.ForkEventRow{fx.src.Events[3], fx.src.Events[2], fx.src.Events[1], fx.src.Events[0]}
	assert.Equal(t, domain.AgentInitializing, forkAgentOf(t, fx.plan(t, 125), "R").Status)
	assert.Equal(t, domain.AgentParked, forkAgentOf(t, fx.plan(t, 110), "R").Status)
}

func TestWhatAForkDoesWithClosedAndClosingActors(t *testing.T) {
	closedAt := forkT0.Add(2 * time.Hour)
	withC := func(mutate func(c *domain.Agent)) forkFixture {
		fx := newForkFixture()
		for i := range fx.src.Agents {
			if fx.src.Agents[i].ID == "c" {
				mutate(&fx.src.Agents[i])
			}
		}
		return fx
	}
	// closed before the fork point: closed, at the fork's position of its close
	fx := withC(func(c *domain.Agent) { c.Status, c.ClosedPos, c.ClosedAt = domain.AgentClosed, 145, &closedAt })
	c := forkAgentOf(t, fx.plan(t, 150), "C")
	assert.Equal(t, domain.AgentClosed, c.Status)
	assert.EqualValues(t, 1017, c.ClosedPos, "the 17th position copied: 145 is one of them")
	require.NotNil(t, c.ClosedAt)
	assert.Equal(t, closedAt, *c.ClosedAt)
	assert.NotSame(t, &closedAt, c.ClosedAt, "a copy")
	// closed at the fork point itself
	fx = withC(func(c *domain.Agent) { c.Status, c.ClosedPos, c.ClosedAt = domain.AgentClosed, 150, nil })
	c = forkAgentOf(t, fx.plan(t, 150), "C")
	assert.Equal(t, domain.AgentClosed, c.Status)
	assert.Nil(t, c.ClosedAt)
	// closed after it: still what it was (a turn finished: running); the terminate
	// that closed it is at 150, so a fork at 140 does not know of it
	fx = withC(func(c *domain.Agent) { c.Status, c.ClosedPos, c.ClosedAt = domain.AgentClosed, 155, &closedAt })
	c = forkAgentOf(t, fx.plan(t, 140), "C")
	assert.Equal(t, domain.AgentRunning, c.Status)
	assert.Zero(t, c.ClosedPos)
	assert.Nil(t, c.ClosedAt)
	// a terminate at or before the fork point of an actor that is closing (or
	// closed) by the end of the origin: closing; at the very fork point too
	fx = withC(func(c *domain.Agent) { c.Status, c.ClosedPos = domain.AgentClosed, 155 })
	assert.Equal(t, domain.AgentClosing, forkAgentOf(t, fx.plan(t, 150), "C").Status)
	fx = withC(func(c *domain.Agent) { c.Status = domain.AgentClosing })
	assert.Equal(t, domain.AgentClosing, forkAgentOf(t, fx.plan(t, 150), "C").Status)
	// closing now, but no terminate by the fork point: it is not closing yet
	fx = withC(func(c *domain.Agent) { c.Status = domain.AgentClosing })
	assert.Equal(t, domain.AgentRunning, forkAgentOf(t, fx.plan(t, 140), "C").Status)
	// a terminate it was sent while it was still running is not a close: it
	// closes only if it is closing by the end of the origin
	fx = withC(func(c *domain.Agent) { c.Status = domain.AgentRunning })
	assert.Equal(t, domain.AgentRunning, forkAgentOf(t, fx.plan(t, 150), "C").Status)
	// a terminate to some other actor closes no one
	fx = withC(func(c *domain.Agent) { c.Status = domain.AgentClosing })
	fx.src.Messages[1].ToAgent = "r"
	assert.Equal(t, domain.AgentRunning, forkAgentOf(t, fx.plan(t, 150), "C").Status)
	// a terminate that is not the first message of the origin still counts
	fx = withC(func(c *domain.Agent) { c.Status = domain.AgentClosing })
	assert.Equal(t, domain.AgentClosing, forkAgentOf(t, fx.plan(t, 150), "C").Status)
}

func TestAClosedActorsDrainedInboxStaysDrained(t *testing.T) {
	closedAt := forkT0.Add(2 * time.Hour)
	fx := newForkFixture()
	// c closed at 145, its inbox drained by the close: a message with a
	// consumed mark and no consuming step (position 0), withdrawn or not
	fx.src.Agents[1].Status, fx.src.Agents[1].ClosedPos, fx.src.Agents[1].ClosedAt = domain.AgentClosed, 145, &closedAt
	drained := domain.Message{Seq: 147, ID: "drained", SessionID: "s0", ToAgent: "c", FromAgent: "r", Kind: domain.KindPeerMsg, Payload: fraw(`{}`), CreatedAt: forkT0}
	when := forkT0.Add(time.Minute)
	drained.ProcessedAt, drained.Withdrawn = &when, true
	// pending for an agent that is still alive at 150: a message not yet consumed
	waiting := domain.Message{Seq: 148, ID: "waiting", SessionID: "s0", ToAgent: "r", FromAgent: "c", Kind: domain.KindPeerMsg, Payload: fraw(`{}`), CreatedAt: forkT0}
	// consumed by the agent's own step, but past the fork point
	late := domain.Message{Seq: 149, ID: "late", SessionID: "s0", ToAgent: "c", FromAgent: "r", Kind: domain.KindPeerMsg, Payload: fraw(`{}`), CreatedAt: forkT0}
	late.ProcessedAt, late.ProcessedPos, late.ProcessedEpoch = &when, 170, 4
	// consumed with no position, by an agent that is not closed as of the fork
	live := domain.Message{Seq: 145, ID: "live", SessionID: "s0", ToAgent: "r", FromAgent: "c", Kind: domain.KindPeerMsg, Payload: fraw(`{}`), CreatedAt: forkT0}
	live.ProcessedAt = &when
	// a position with no consumed mark: nothing was consumed
	marked := domain.Message{Seq: 146, ID: "marked", SessionID: "s0", ToAgent: "r", FromAgent: "c", Kind: domain.KindPeerMsg, Payload: fraw(`{}`), CreatedAt: forkT0, ProcessedPos: 20}
	fx.src.Messages = append(fx.src.Messages, drained, waiting, late, live, marked)
	addEnds(&fx, 145, 146, 147, 148, 149)
	p := fx.plan(t, 150)
	by := map[string]domain.Message{}
	for _, m := range p.Messages {
		by[m.ID] = m
	}
	require.Contains(t, by, "drained")
	require.NotNil(t, by["drained"].ProcessedAt)
	assert.Equal(t, when, *by["drained"].ProcessedAt)
	assert.EqualValues(t, 0, by["drained"].ProcessedPos)
	assert.False(t, by["drained"].Withdrawn, "drained is not withdrawn")
	assert.Nil(t, by["waiting"].ProcessedAt, "an agent that is not closed has its message pending, whichever way")
	assert.Nil(t, by["late"].ProcessedAt, "a closed agent's message consumed after the fork point is pending")
	assert.EqualValues(t, 0, by["late"].ProcessedPos)
	assert.EqualValues(t, 0, by["late"].ProcessedEpoch)
	assert.Nil(t, by["live"].ProcessedAt, "consumed with no step, for an agent that is alive at the fork point")
	assert.Nil(t, by["marked"].ProcessedAt, "a position alone is not a consumption")
	assert.EqualValues(t, 0, by["marked"].ProcessedPos)
}

func TestARowOfAnActorThatIsNotCopiedIsNotCopied(t *testing.T) {
	fx := newForkFixture()
	// z is spawned at 160; rows of its own at positions among the copied ones
	fx.src.Messages = append(fx.src.Messages,
		domain.Message{Seq: 5, ID: "zm", SessionID: "s0", ToAgent: "z", Kind: domain.KindBoot, Payload: fraw(`{}`), CreatedAt: forkT0},
		domain.Message{Seq: 6, ID: "zt", SessionID: "s0", ToAgent: "z", Kind: domain.KindTerminate, Payload: fraw(`{}`), CreatedAt: forkT0})
	fx.src.Steps = append(fx.src.Steps, domain.TurnStep{AgentID: "z", Epoch: 7, Step: 1, Pos: 7, Entries: fraw(`[]`), Meter: domain.Meter{"steps": 1, "tokens": 1000}, Final: true})
	fx.src.Outbox = append(fx.src.Outbox, domain.OutboxEvent{AgentID: "z", Pos: 8, Kind: "report", Payload: fraw(`{}`), CreatedAt: forkT0})
	fx.src.Events = append(fx.src.Events, domain.ForkEventRow{Pos: 9, AgentID: "z", Kind: "note", Payload: fraw(`{}`), At: forkT0})
	fx.src.Index = append(fx.src.Index, domain.ActorIndexRow{AgentID: "z", Index: 1, Pos: 9, Entry: "event"})
	addEnds(&fx, 5, 6, 7, 8, 9)
	p := fx.plan(t, 140)

	for _, m := range p.Messages {
		assert.NotEqual(t, "z", m.ToAgent)
		assert.NotEqual(t, "zm", m.ID)
		assert.NotEqual(t, "zt", m.ID)
	}
	assert.Len(t, p.Messages, 5)
	assert.Len(t, p.Steps, 3)
	assert.Len(t, p.Outbox, 1)
	assert.Len(t, p.Events, 5, "an event is copied whoever it is of: the forked one, z's note and the three of the copied ones")
	assert.Len(t, p.Index, 11)
	assert.Equal(t, domain.Meter{"steps": 3, "tokens": 35}, p.Session.Meter, "z's step is not the fork's cost")
	assert.Equal(t, domain.Meter{"steps": 3, "tokens": 35}, forkAgentOf(t, p, "R").Subtree)
	assert.Equal(t, []string{"C", "R"}, forkAgentIDsOf(p))
}

func TestBindingsAreCopiedWithTheirCursorsMappedToTheForksPositions(t *testing.T) {
	fx := newForkFixture()
	p := fx.plan(t, 140)
	by := map[string]domain.Binding{}
	var order []string
	for _, b := range p.Bindings {
		by[b.ID] = b
		order = append(order, b.ID)
		assert.Equal(t, "s1", b.Session)
	}
	assert.Equal(t, []string{"C:spawn", "FRESH", "R:stream", "X1"}, order, "by the origin's binding id, copied ones only")
	assert.NotContains(t, by, "late:spawn", "z is not copied")

	pos := map[int64]int64{10: 1001, 20: 1002, 30: 1003, 40: 1004, 50: 1005, 60: 1006, 70: 1007, 80: 1008, 90: 1009, 100: 1010, 105: 1011, 110: 1012, 120: 1013, 125: 1014, 130: 1015, 140: 1016}
	// the kernel's own bindings: ids follow from the fork's agent ids
	assert.Equal(t, "R:stream", by["R:stream"].ID)
	assert.Equal(t, "R", by["R:stream"].Target.Stream)
	assert.Equal(t, "R", by["R:stream"].Source.Actor)
	assert.Equal(t, pos[130], by["R:stream"].Position)
	assert.Equal(t, "C", by["C:spawn"].Source.Actor)
	assert.Equal(t, "R", by["C:spawn"].Target.Actor)
	assert.Equal(t, pos[90], by["C:spawn"].Position)
	assert.Equal(t, []string{"report"}, by["C:spawn"].Types)
	// the others by the caller's map
	assert.Equal(t, "R", by["X1"].Source.Actor)
	assert.Equal(t, "C", by["X1"].Target.Actor)
	assert.Equal(t, pos[140], by["X1"].Position, "a cursor beyond the fork point stands at its last position")
	assert.False(t, by["X1"].StartNow)
	assert.Equal(t, int64(1000), by["FRESH"].Position, "a cursor at nothing stands before every copied row")
	assert.Equal(t, domain.BindSession, by["FRESH"].Source.Kind)
	assert.True(t, fx.src.Bindings[0].StartNow, "the origin's binding is not touched")
	by["X1"].Types[0] = "changed"
	assert.Equal(t, "report", fx.src.Bindings[0].Types[0], "its types are a copy")

	// a cursor between two copied rows stands at the one before
	fx.src.Bindings[3].Position = 95
	p = fx.plan(t, 140)
	for _, b := range p.Bindings {
		if b.ID == "C:spawn" {
			assert.Equal(t, pos[90], b.Position)
		}
	}
	fx.src.Bindings[3].Position = 100
	p = fx.plan(t, 140)
	for _, b := range p.Bindings {
		if b.ID == "C:spawn" {
			assert.Equal(t, pos[100], b.Position, "through a row at the cursor")
		}
	}
}

func TestAForkWithoutAnIDForWhatItCopiesIsRefusedByName(t *testing.T) {
	plan := func(fx forkFixture) error {
		_, err := domain.PlanFork(fx.src, fx.cmd, forkNow, func() int64 { return 1 })
		return err
	}
	fx := newForkFixture()
	fx.cmd.At = 140
	require.NoError(t, plan(fx))

	// one agent without an id, and one with an empty one
	for name, ids := range map[string]map[string]string{
		"none":    {"r": "R"},
		"empty":   {"r": "R", "c": ""},
		"neither": {"z": "Z"},
	} {
		fx := newForkFixture()
		fx.cmd.At, fx.cmd.AgentIDs = 140, ids
		err := plan(fx)
		require.Error(t, err, name)
		assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), name)
		d := domain.As(err).Details
		require.Len(t, d, 1, name)
		assert.Equal(t, "agent_ids", d[0].Field, name)
	}
	fx = newForkFixture()
	fx.cmd.At, fx.cmd.AgentIDs = 140, map[string]string{"r": "R", "c": "C", "z": "Z"}
	fx.cmd.AgentIDs = map[string]string{"z": "Z"}
	err := plan(fx)
	assert.Equal(t, "no new id for c, r", domain.As(err).Details[0].Message, "every one named, those not copied left out, in the origin's order")
	assert.Equal(t, "an id for every copied agent is required", domain.As(err).Reason)

	// bindings: one the fork copies and has no id for
	fx = newForkFixture()
	fx.cmd.At, fx.cmd.BindingIDs = 140, map[string]string{"fresh": "FRESH"}
	err = plan(fx)
	require.Error(t, err)
	d := domain.As(err).Details
	require.Len(t, d, 1)
	assert.Equal(t, "binding_ids", d[0].Field)
	assert.Equal(t, "no new id for x1", d[0].Message, "late:spawn is not copied; the kernel's own need none")

	fx = newForkFixture()
	fx.cmd.At, fx.cmd.BindingIDs = 140, nil
	// a binding of the uncopied z that nobody gave an id: not asked for
	fx.src.Bindings = append([]domain.Binding{{ID: "ghost", Made: domain.MadeByBehavior, Source: domain.BindingSource{Kind: domain.BindActor, Actor: "z"}, Target: domain.BindingTarget{Actor: "r"}}}, fx.src.Bindings...)
	err = plan(fx)
	assert.Equal(t, "no new id for x1, fresh", domain.As(err).Details[0].Message)

	// the kernel's own ids are only the ones with the kernel's own shape: a
	// spawn-made binding or a stream binding of another name needs one, and
	// so does a behavior-made binding that bears a spawn binding's name
	fx = newForkFixture()
	fx.cmd.At = 140
	fx.src.Bindings[3].ID = "odd"
	err = plan(fx)
	require.Error(t, err)
	assert.Equal(t, "no new id for odd", domain.As(err).Details[0].Message)
	fx = newForkFixture()
	fx.cmd.At = 140
	fx.src.Bindings[3].Made = domain.MadeByBehavior
	err = plan(fx)
	require.Error(t, err)
	assert.Equal(t, "no new id for c:spawn", domain.As(err).Details[0].Message)
	fx = newForkFixture()
	fx.cmd.At = 140
	fx.src.Bindings[2].ID = "odd-stream"
	err = plan(fx)
	assert.Equal(t, "no new id for odd-stream", domain.As(err).Details[0].Message)
}

func TestAForkIsRefusedWhereTheCommandIsInvalidOrNoWriteEnds(t *testing.T) {
	fx := newForkFixture()
	call := func(cmd domain.ForkCmd) error {
		_, err := domain.PlanFork(fx.src, cmd, forkNow, func() int64 { return 1 })
		return err
	}
	cmd := fx.cmd
	cmd.At = 0
	err := call(cmd)
	require.Error(t, err)
	assert.Equal(t, "invalid fork", domain.As(err).Reason, "the command's shape first")
	assert.Equal(t, map[string]string{"at": "range.min"}, forkDetailCodes(err))

	cmd.At = 135
	err = call(cmd)
	require.Error(t, err)
	b, a := domain.ForkPointsOf(err)
	assert.Equal(t, [2]int64{130, 140}, [2]int64{b, a})
}

func TestAReplayForkAndAForkOntoADefinitionAndWithCaps(t *testing.T) {
	fx := newForkFixture()
	fx.cmd.Kind = domain.SessionReplay
	fx.cmd.Params = fraw(`{"replay":1}`)
	fx.cmd.Definition = &domain.Definition{App: "other", Partition: "x", Release: "9", Revision: 4, Build: "b9"}
	added := domain.Cap{Counter: "steps", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 5, Action: domain.CapStop}}}
	fx.cmd.Caps = []domain.Cap{added}
	p := fx.plan(t, 140)
	assert.Equal(t, domain.SessionReplay, p.Session.Kind)
	assert.JSONEq(t, `{"replay":1}`, string(p.Session.Params))
	assert.Equal(t, "app", p.Session.App, "the app and the partition stay the origin's")
	assert.Equal(t, "p", p.Session.Partition)
	assert.Equal(t, "9", p.Session.Release)
	assert.Equal(t, 4, p.Session.Revision)
	assert.Equal(t, []domain.Cap{{Counter: "tokens", Scope: domain.CapSession}, added}, p.Session.Caps)

	// a live fork of a replay is a replay; no caps, and no labels, stay none
	fx = newForkFixture()
	fx.src.Session.Kind = domain.SessionReplay
	fx.src.Session.Labels = nil
	fx.src.Session.Caps = nil
	p = fx.plan(t, 140)
	assert.Equal(t, domain.SessionReplay, p.Session.Kind)
	assert.Nil(t, p.Session.Labels)
	assert.Nil(t, p.Session.Caps)
	assert.JSONEq(t, `{"origin":true}`, string(p.Session.Params))

	// the state a caller names replaces the origin's, in the origin's terms
	fx = newForkFixture()
	fx.cmd.States = map[string]json.RawMessage{"r": fraw(`{"only":"c"}`)}
	p = fx.plan(t, 140)
	assert.JSONEq(t, `{"only":"C"}`, string(forkAgentOf(t, p, "R").State))
	assert.JSONEq(t, `{"parent":"R"}`, string(forkAgentOf(t, p, "C").State))
}

func TestAForkOfAnOriginThatIsItselfAForkComposesTheRekeys(t *testing.T) {
	fx := newForkFixture()
	fx.src.Rekey = domain.ForkRekey{IDs: map[string]string{"o-1": "r", "o-2": "gone"}, Through: 9}
	p := fx.plan(t, 140)
	assert.Equal(t, map[string]string{"r": "R", "c": "C", "o-1": "R", "o-2": "gone"}, p.Rekey.IDs)
	assert.EqualValues(t, 1016, p.Rekey.Through)
}

func TestAForkOfNoActorsReadsNothingRekeyed(t *testing.T) {
	fx := newForkFixture()
	fx.src = domain.ForkSource{Session: fx.src.Session, WriteEnds: []int64{5},
		Events: []domain.ForkEventRow{{Pos: 5, Kind: "note", Payload: fraw(`{}`), At: forkT0}}}
	fx.cmd.AgentIDs = nil
	p := fx.plan(t, 5)
	assert.Zero(t, p.Rekey, "no id to re-key: the zero rekey")
	assert.Empty(t, p.Agents)
	assert.Equal(t, domain.SessionRunning, p.Session.Status, "born running: it has had no actor to close")
	assert.Equal(t, int64(1002), p.OriginEvent.Pos)
}

func TestAForkWhoseActorsAreAllClosedIsBornClosedWithTheCopiedOutcome(t *testing.T) {
	closedAt := forkT0.Add(time.Hour)
	fx := newForkFixture()
	for i := range fx.src.Agents {
		fx.src.Agents[i].Status, fx.src.Agents[i].ClosedAt = domain.AgentClosed, &closedAt
	}
	fx.src.Agents[2].ClosedPos, fx.src.Agents[1].ClosedPos, fx.src.Agents[0].ClosedPos = 150, 150, 150
	fx.src.Outbox = append(fx.src.Outbox,
		domain.OutboxEvent{AgentID: "r", Pos: 145, Kind: domain.KindOutcome, Payload: fraw(`{"status":"failed","end_reason":"crashed"}`), CreatedAt: forkT0},
		domain.OutboxEvent{AgentID: "r", Pos: 146, Kind: domain.KindOutcome, Payload: fraw(`{"status":"succeeded","end_reason":"resolved"}`), CreatedAt: forkT0})
	addEnds(&fx, 145, 146)
	p := fx.plan(t, 150)
	assert.Equal(t, domain.SessionClosed, p.Session.Status)
	require.NotNil(t, p.Session.ClosedAt)
	assert.Equal(t, forkNow, *p.Session.ClosedAt)
	require.NotNil(t, p.Session.Outcome)
	assert.Equal(t, "succeeded", p.Session.Outcome.Status, "the newest outcome row")

	// one actor still open and it is not
	fx.src.Agents[2].ClosedPos = 160
	p = fx.plan(t, 150)
	assert.Equal(t, domain.SessionRunning, p.Session.Status)
	assert.Nil(t, p.Session.ClosedAt)
	assert.Nil(t, p.Session.Outcome)
}
