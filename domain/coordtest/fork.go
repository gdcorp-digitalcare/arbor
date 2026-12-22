package coordtest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Fork and replay (model.md §20): ForkSession copies the origin's ledger up
// to a position into a new running session.

// forkFixture is a session with a tap, a turn that spawned a child (two
// steps: a spawn step with a cost and an event, a final step with a reply),
// then history past the fork point: another turn of the root and the
// child's boot.
type forkFixture struct {
	f       forest
	tap     domain.Binding   // two's binding over one and its descendants
	binds   []domain.Binding // every binding of the origin at the fork point
	child   domain.Agent
	first   int64 // the first user message's seq
	step1   int64 // the last position of the spawn step's commit (the turn not final)
	at      int64 // the last position of the first turn (the fork point)
	ledger  []domain.LedgerEntry
	epoch   int64 // the first turn's epoch
	session string
}

func buildForkFixture(t *testing.T, s forker, sessionID string) forkFixture {
	t.Helper()
	ctx := context.Background()
	tap := domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor, Descendants: true},
		Types: []string{"reply", string(domain.KindChildReport), domain.TypeHeard}, Made: domain.MadeByDefinition}
	f := tapForest(t, s, sessionID, tap)
	tap = bindingByID(t, s, sessionID, tap.ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	hi := userMsg(f, one, "hi", T0().Add(time.Minute))
	hi.Speaker = &domain.Speaker{Participant: "p1", Role: "user"}
	first, _, err := s.InsertMessage(ctx, hi, T0().Add(time.Minute))
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: sessionID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0().Add(time.Minute)}
	now := T0().Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"type":"function_call_output","output":"spawned ` + child.ID + `"}]`), Consumed: seqs(c.Due), State: raw(`{"children":{"` + child.ID + `":1}}`), Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: sessionID, ToAgent: child.ID, FromAgent: one.ID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: now, CreatedAt: now, Speaker: hi.Speaker}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{"tool":"send","to":"` + child.ID + `"}`)})}, Meter: domain.Meter{domain.CounterCostMicros: 100}}}, now))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[{"type":"message","text":"on it"}]`), Meter: domain.Meter{domain.CounterCostMicros: 50}, Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"on it"}`), Speaker: hi.Speaker})}, Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	ledger, err := s.LedgerSince(ctx, sessionID, 0, 0)
	require.NoError(t, err)
	spoken := 0
	for _, e := range ledger {
		if e.Speaker != nil {
			spoken++
		}
	}
	require.Equal(t, 4, spoken, "the ledger shows the speakers: the message, the boot, the reply and the tap's delivery of it")
	// a position is exact: the spawn step's commit ends at the row before
	// the next step's
	var step1 int64
	for i, e := range ledger {
		if e.Entry == domain.EntryStep && e.Step.AgentID == one.ID && e.Step.Epoch == c.Agent.Epoch && e.Step.Step == 2 {
			step1 = ledger[i-1].Pos
		}
	}
	require.NotZero(t, step1)
	at := ledger[len(ledger)-1].Pos
	binds, err := s.ListBindings(ctx, sessionID)
	require.NoError(t, err)

	// history past the fork point: another turn of the root, the child's boot
	later := T0().Add(2 * time.Minute)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "later", later), later)
	require.NoError(t, err)
	c2, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, later)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c2.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c2.Due), Meter: domain.Meter{domain.CounterCostMicros: 1000}, Done: true}}, later))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c2.Agent.Epoch))
	gotChild, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	bootAgent(t, s, gotChild, later)

	return forkFixture{f: f, tap: tap, binds: binds, child: gotChild, first: first, step1: step1, at: at, ledger: ledger, epoch: c.Agent.Epoch, session: sessionID}
}

// forkCmd builds a fork of fx at position at with fresh ids.
func (fx forkFixture) forkCmd(at int64) (domain.ForkCmd, map[string]string) {
	ids := map[string]string{fx.f.one.ID: id("fone"), fx.f.two.ID: id("ftwo"), fx.child.ID: id("fchild")}
	binds := map[string]string{}
	for _, b := range fx.binds {
		binds[b.ID] = id("fbind")
	}
	return domain.ForkCmd{From: fx.session, At: at, NewID: beside(fx.session, id("fork")), AgentIDs: ids,
		BindingIDs: binds, Params: raw(`{"greeting":true,"fork":{"tools":"recorded"}}`), By: "op-1"}, ids
}

// ledgerShape is a ledger entry with positions and ids taken out: what a
// fork must reproduce.
type ledgerShape struct {
	Entry, Kind, From, To string
	Payload               string
	Epoch                 int64
	StepNo                int
	Final                 bool
	Entries               string
	Processed             int
	Cost                  int64
	Speaker               string // participant/role, "" for none
}

func normJSON(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var v any
	require.NoError(t, json.Unmarshal(raw, &v))
	out, err := json.Marshal(v)
	require.NoError(t, err)
	return string(out)
}

func shapeOf(t *testing.T, e domain.LedgerEntry, ids map[string]string) ledgerShape {
	t.Helper()
	m := func(s string) string {
		if n, ok := ids[s]; ok {
			return n
		}
		return s
	}
	sh := ledgerShape{Entry: e.Entry, Kind: e.Kind, From: m(e.FromAgent), To: m(e.ToAgent), Epoch: e.Epoch,
		Payload: normJSON(t, domain.RekeyJSON(e.Payload, ids))}
	if e.Speaker != nil {
		sh.Speaker = e.Speaker.Participant + "/" + e.Speaker.Role
	}
	if e.Step != nil {
		sh.From = m(e.Step.AgentID)
		sh.StepNo, sh.Final, sh.Processed = e.Step.Step, e.Step.Final, len(e.Step.Processed)
		sh.Entries = normJSON(t, domain.RekeyJSON(e.Step.Entries, ids))
		sh.Cost = e.Step.Meter.Get(domain.CounterCostMicros)
	}
	return sh
}

// testForkSession: the fork's ledger is the origin's up to the fork point,
// modulo ids and positions; the origin records the fork; the fork is an
// ordinary running session whose agents can be claimed and run.
func testForkSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	cmd, ids := fx.forkCmd(fx.at)
	forkAt := T0().Add(time.Hour)

	ses, err := s.ForkSession(ctx, cmd, forkAt)
	require.NoError(t, err)
	assert.Equal(t, cmd.NewID, ses.ID)
	got, err := s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	for _, x := range []domain.Session{ses, got} {
		require.NotNil(t, x.ForkedFrom)
		assert.Equal(t, domain.ForkOrigin{Session: s1ID, At: fx.at}, *x.ForkedFrom)
		assert.Equal(t, domain.SessionRunning, x.Status)
		assert.Equal(t, "care", x.App)
		assert.Equal(t, "1.0.0", x.Release)
		assert.Equal(t, "d1", x.Build, "a fork runs the same code")
		assert.JSONEq(t, `{"app":"care","roots":["one","two"], "session": {"exposed": ["one"]},"agents":{"one":{"modules":{}},"two":{"modules":{}}}}`, string(x.Manifest), "and the same tree")
		assert.JSONEq(t, string(cmd.Params), string(x.Params))
		assert.Equal(t, int64(150), x.Meter.Get(domain.CounterCostMicros), "the fork carries the sums of the history it carries, not what came after")
		assert.Equal(t, ids[fx.f.one.ID], x.EntryAgent)
		assert.Empty(t, x.ExternalID)
		assert.Equal(t, forkAt, x.CreatedAt.UTC())
		require.Len(t, x.Grants, 1)
		assert.Equal(t, domain.Principal{Kind: domain.PrincipalSubject, Value: "op-1"}, x.Grants[0].Principal, "the forking subject replaces the creator")
		assert.Equal(t, ids[fx.f.one.ID], x.Grants[0].AgentID)
		assert.Equal(t, map[string]string{"correlation_id": "abc"}, x.Labels)
	}
	origin, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Nil(t, origin.ForkedFrom)

	// the fork's ledger: forked first, then the origin's rows up to at
	fl, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	require.Len(t, fl, len(fx.ledger)+1)
	assert.Equal(t, domain.EntryEvent, fl[0].Entry)
	assert.Equal(t, domain.LedgerEventForked, fl[0].Kind)
	assert.JSONEq(t, `{"from":"`+s1ID+`","at":`+itoa(fx.at)+`}`, string(fl[0].Payload))
	assert.Zero(t, fl[0].OriginPos)
	for i, oe := range fx.ledger {
		fe := fl[i+1]
		assert.Equal(t, shapeOf(t, oe, ids), shapeOf(t, fe, nil), "row %d (%s %s)", i, oe.Entry, oe.Kind)
		assert.Equal(t, oe.Pos, fe.OriginPos, "row %d keeps its origin position", i)
		assert.Greater(t, fe.Pos, fl[i].Pos, "positions re-allocated in order")
	}
	// ids inside documents name the fork's agents
	for _, e := range fl {
		if e.Entry == domain.EntryStep && e.Step.Step == 1 && e.Step.AgentID == ids[fx.f.one.ID] && e.Step.Epoch == fx.epoch {
			assert.Contains(t, string(e.Step.Entries), ids[fx.child.ID])
			assert.NotContains(t, string(e.Step.Entries), fx.child.ID+`"`)
		}
		if e.Kind == domain.LedgerEventSpawn {
			assert.Equal(t, ids[fx.f.one.ID], e.FromAgent)
			assert.Contains(t, string(e.Payload), ids[fx.child.ID])
		}
	}

	// the origin gains the fork event, past everything it had
	ol, err := s.LedgerSince(ctx, s1ID, fx.at, 0)
	require.NoError(t, err)
	last := ol[len(ol)-1]
	assert.Equal(t, domain.LedgerEventFork, last.Kind)
	assert.JSONEq(t, `{"fork":"`+cmd.NewID+`","at":`+itoa(fx.at)+`}`, string(last.Payload))
	for _, e := range ol {
		assert.NotEqual(t, domain.LedgerEventForked, e.Kind)
	}

	// agents as of at, under their new ids
	agents, err := s.ListAgents(ctx, cmd.NewID)
	require.NoError(t, err)
	require.Len(t, agents, 3)
	byID := map[string]domain.Agent{}
	for _, a := range agents {
		byID[a.ID] = a
		assert.Equal(t, cmd.NewID, a.SessionID)
		assert.Empty(t, a.LeaseHolder, "leases cleared")
		assert.Nil(t, a.LeaseExpiresAt)
		assert.True(t, a.MaxLifetimeAt.After(forkAt), "the lifetime clock restarts at the fork")
	}
	fOne, fChild := byID[ids[fx.f.one.ID]], byID[ids[fx.child.ID]]
	assert.Equal(t, domain.AgentRunning, fOne.Status)
	assert.Equal(t, fx.epoch, fOne.Epoch, "the epoch of its last step at or before at")
	assert.Equal(t, int64(150), fOne.Meter.Get(domain.CounterCostMicros))
	assert.Equal(t, int64(150), fOne.Subtree.Get(domain.CounterCostMicros), "the subtree: the child had spent nothing")
	assert.Equal(t, fOne.Meter.Get(domain.CounterSteps)+fChild.Meter.Get(domain.CounterSteps), fOne.Subtree.Get(domain.CounterSteps), "the subtree sums what the fork carries")
	assert.Equal(t, "/"+fOne.ID, fOne.Path)
	assert.JSONEq(t, `{"children":{"`+fChild.ID+`":1}}`, string(fOne.State), "ids in state re-keyed")
	assert.Equal(t, fOne.ID, fChild.ParentID)
	assert.Equal(t, "/"+fOne.ID+"/"+fChild.ID, fChild.Path)
	assert.Equal(t, domain.AgentInitializing, fChild.Status, "the child had not run at the fork point")
	assert.Equal(t, int64(0), fChild.Epoch)
	assert.JSONEq(t, `{"source":"`+ids[fx.f.one.ID]+`"}`, string(byID[ids[fx.f.two.ID]].Modules["wiretap"]), "ids in modules re-keyed")

	// the origin is untouched
	oOne, err := s.GetAgent(ctx, fx.f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, s1ID, oOne.SessionID)
	assert.Equal(t, int64(1150), oOne.Meter.Get(domain.CounterCostMicros))

	// bindings re-keyed, positions inside the fork's ledger: the tap, the
	// exposed root's stream (two is internal: it has none) and the child's
	// binding to its parent
	fbinds, err := s.ListBindings(ctx, cmd.NewID)
	require.NoError(t, err)
	require.Len(t, fbinds, 3)
	ftap := bindingByID(t, s, cmd.NewID, cmd.BindingIDs[fx.tap.ID])
	assert.Equal(t, domain.BindingSource{Kind: domain.BindActor, Actor: ids[fx.f.one.ID], Descendants: true}, ftap.Source)
	assert.Equal(t, domain.BindingTarget{Actor: ids[fx.f.two.ID]}, ftap.Target)
	assert.Equal(t, fx.tap.Types, ftap.Types)
	assert.GreaterOrEqual(t, ftap.Position, fl[0].Pos)
	assert.LessOrEqual(t, ftap.Position, fl[len(fl)-1].Pos)
	fspawn := bindingByID(t, s, cmd.NewID, cmd.BindingIDs[domain.SpawnBindingID(fx.child.ID)])
	assert.Equal(t, domain.BindingTarget{Actor: fOne.ID}, fspawn.Target)
	// what the tap delivered names the fork's binding and entry
	var tapped []domain.LedgerEntry
	for _, e := range fl {
		if e.Entry == "message" && e.ToAgent == ids[fx.f.two.ID] && e.FromAgent != "" {
			tapped = append(tapped, e)
		}
	}
	require.NotEmpty(t, tapped, "the tap's deliveries are copied")
	twoDue, err := s.PeekDue(ctx, ids[fx.f.two.ID], forkAt.Add(time.Hour))
	require.NoError(t, err)
	for _, m := range twoDue {
		if m.Via == nil {
			continue
		}
		assert.Equal(t, ftap.ID, m.Via.Binding)
		assert.Equal(t, domain.DeliveryID(ftap.ID, m.Via.Pos), m.ID)
		var found bool
		for _, e := range fl {
			found = found || e.Pos == m.Via.Pos
		}
		assert.True(t, found, "the entry's position is the fork's")
	}

	// the copied outbox is history, not a delivery
	backlog, err := s.StreamBacklog(ctx, domain.StreamQuery{Session: cmd.NewID})
	require.NoError(t, err)
	assert.Empty(t, backlog, "a copied reply is not pumped again")

	// the fork is an ordinary session: its child boots, a new message runs
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, forkAt)
	require.NoError(t, err)
	var claimed []string
	for _, c := range claims {
		claimed = append(claimed, c.Agent.ID)
	}
	assert.Contains(t, claimed, fChild.ID, "the child's boot is due in the fork")
	assert.NotContains(t, claimed, fOne.ID, "nothing unprocessed for the root at the fork point")
	for _, c := range claims {
		require.NoError(t, s.ReleaseLease(ctx, c.Agent.ID, c.Agent.Epoch))
	}
	seq, _, err := s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: cmd.NewID, ToAgent: fOne.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"what if"}`), DeliverAt: forkAt, CreatedAt: forkAt}, forkAt)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, fOne.ID, nodeB, ttl, forkAt)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, fx.epoch+1, c.Agent.Epoch)
	assert.Empty(t, c.Resume, "the fork point ended a turn")
	require.Len(t, c.Due, 1)
	assert.Equal(t, seq, c.Due[0].Seq)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fOne.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Meter: domain.Meter{domain.CounterCostMicros: 7}, Done: true}}, forkAt))
	got, err = s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Equal(t, int64(157), got.Meter.Get(domain.CounterCostMicros))
	origin, err = s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, int64(1150), origin.Meter.Get(domain.CounterCostMicros), "the fork's spend is its own")

	// a fork of a fork is ordinary
	fl2, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	cmd2 := domain.ForkCmd{From: cmd.NewID, At: fl2[len(fl2)-1].Pos, NewID: beside(cmd.NewID, id("fork")),
		AgentIDs:   map[string]string{fOne.ID: id("ffone"), ids[fx.f.two.ID]: id("fftwo"), fChild.ID: id("ffchild")},
		BindingIDs: map[string]string{}, By: "op-2"}
	for _, b := range fbinds {
		cmd2.BindingIDs[b.ID] = id("ffbind")
	}
	ses2, err := s.ForkSession(ctx, cmd2, forkAt.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, domain.ForkOrigin{Session: cmd.NewID, At: cmd2.At}, *ses2.ForkedFrom)
	assert.JSONEq(t, string(cmd.Params), string(ses2.Params), "nil params keep the origin's")
}

// testForkMidTurn: a fork inside a turn resumes it like a crash; a message
// that arrived but was not consumed at the fork point is unprocessed in the
// fork (retry from here).
func testForkMidTurn(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)

	cmd, ids := fx.forkCmd(fx.step1)
	_, err := s.ForkSession(ctx, cmd, now)
	require.NoError(t, err)
	fOne := ids[fx.f.one.ID]
	c, ok, err := s.ClaimAgent(ctx, fOne, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c.Resume, 1, "the turn cut after its first step resumes")
	assert.Equal(t, 1, c.Resume[0].Step)
	assert.Empty(t, c.Due, "the message the first step consumed stays consumed")
	child, err := s.GetAgent(ctx, ids[fx.child.ID])
	require.NoError(t, err, "the step's spawn is in the fork")
	assert.Equal(t, domain.AgentInitializing, child.Status)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: fOne, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, now))

	// at the message's arrival: it is due again in the fork
	cmd, ids = fx.forkCmd(fx.first)
	_, err = s.ForkSession(ctx, cmd, now)
	require.NoError(t, err)
	agents, err := s.ListAgents(ctx, cmd.NewID)
	require.NoError(t, err)
	assert.Len(t, agents, 2, "the child was spawned after the fork point")
	due, err := s.PeekDue(ctx, ids[fx.f.one.ID], now)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindUserMsg, due[0].Kind)
	assert.JSONEq(t, `{"text":"hi"}`, string(due[0].Payload))
	c, ok, err = s.ClaimAgent(ctx, ids[fx.f.one.ID], nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, c.Resume)
	require.Len(t, c.Due, 1)
}

// testForkRefusals: a position that is no row of the origin, a missing
// origin, ids missing or taken.
func testForkRefusals(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)

	cmd, _ := fx.forkCmd(fx.ledger[len(fx.ledger)-1].Pos + 100000)
	_, err := s.ForkSession(ctx, cmd, now)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "the same code from every store: %v", err)
	cmd, _ = fx.forkCmd(0)
	_, err = s.ForkSession(ctx, cmd, now)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "the same code from every store: %v", err)

	cmd, _ = fx.forkCmd(fx.at)
	cmd.From = beside(cmd.NewID, "nope")
	_, err = s.ForkSession(ctx, cmd, now)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)

	// a fork is placed with its origin (domain.PlacedWith): its rows are
	// copied in one transaction beside the origin's
	cmd, _ = fx.forkCmd(fx.at)
	cmd.NewID = sid("elsewhere", id("fork"))
	_, err = s.ForkSession(ctx, cmd, now)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "a fork placed elsewhere: %v", err)
	_, err = s.GetSession(ctx, cmd.NewID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "and nothing written: %v", err)

	cmd, _ = fx.forkCmd(fx.at)
	delete(cmd.AgentIDs, fx.child.ID)
	_, err = s.ForkSession(ctx, cmd, now)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "the same code from every store: %v", err)

	cmd, _ = fx.forkCmd(fx.at)
	cmd.BindingIDs = nil
	_, err = s.ForkSession(ctx, cmd, now)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "the same code from every store: %v", err)

	cmd, _ = fx.forkCmd(fx.at)
	cmd.NewID = s1ID
	_, err = s.ForkSession(ctx, cmd, now)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)

	cmd, _ = fx.forkCmd(fx.at)
	cmd.AgentIDs[fx.f.two.ID] = fx.f.one.ID
	_, err = s.ForkSession(ctx, cmd, now)
	assert.True(t, domain.HasCode(err, domain.CodeDuplicate), "%v", err)

	// nothing was written by a refused fork
	ol, err := s.LedgerSince(ctx, s1ID, fx.at, 0)
	require.NoError(t, err)
	for _, e := range ol {
		assert.NotEqual(t, domain.LedgerEventFork, e.Kind)
	}
}

// testForkClosedSession: a closed session may be forked; the fork is a new
// session whose agents are as they were at the fork point: running where
// they were alive, closed where every one had closed.
func testForkClosedSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	beforeAt := before[len(before)-1].Pos
	_, err = s.TerminateSession(ctx, s1ID, T0())
	require.NoError(t, err)
	for _, a := range []domain.Agent{one, two} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, T0()))
	}
	origin, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, origin.Status)
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	end := all[len(all)-1].Pos

	now := T0().Add(time.Hour)
	ids := map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}
	ses, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: beforeAt, NewID: beside(s1ID, id("fork")), AgentIDs: ids, By: "op-1"}, now)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, ses.Status)
	for _, oldID := range []string{one.ID, two.ID} {
		a, err := s.GetAgent(ctx, ids[oldID])
		require.NoError(t, err)
		assert.Equal(t, domain.AgentRunning, a.Status, "alive at the fork point")
		assert.Nil(t, a.ClosedAt)
	}
	seq, _, err := s.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: ses.ID, ToAgent: ids[one.ID], Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"again"}`), DeliverAt: now, CreatedAt: now}, now)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, ids[one.ID], nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c.Due, 1)
	assert.Equal(t, seq, c.Due[0].Seq)

	// at the very end the agents are closed as they were, and so is the
	// session: a fork is born in the state its actors put it in
	ids2 := map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}
	ses, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: end, NewID: beside(s1ID, id("fork")), AgentIDs: ids2, By: "op-1"}, now)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, ses.Status)
	for _, oldID := range []string{one.ID, two.ID} {
		a, err := s.GetAgent(ctx, ids2[oldID])
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosed, a.Status)
	}
}

func itoa(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// A fork is parked where the origin was parked at the fork point: a park is
// a final step that sets the status (model.md §7.2), so a fork at or after
// a park (and before any terminate) starts parked, and one before it, or
// at a retry park (a retry wake staged, the agent left running), does not.
func testForkKeepsParked(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	last := func() int64 {
		l, err := s.LedgerSince(ctx, s1ID, 0, 0)
		require.NoError(t, err)
		return l[len(l)-1].Pos
	}
	park := func(a domain.Agent, payload string, status domain.AgentStatus) {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: status, Done: true, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(payload)})}}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}
	beforePark := last()
	park(two, `{"error":"503","reason":"crash","step":1,"retry_attempt":1,"retry_at":"2026-09-13T12:01:00Z"}`, "")
	park(one, `{"error":"boom","reason":"crash","step":1}`, domain.AgentParked)
	afterPark := last()

	fork := func(at int64) map[string]domain.AgentStatus {
		ids := map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}
		_, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")), AgentIDs: ids, By: "op-1"}, T0().Add(time.Hour))
		require.NoError(t, err)
		out := map[string]domain.AgentStatus{}
		for old, n := range ids {
			a, err := s.GetAgent(ctx, n)
			require.NoError(t, err)
			out[old] = a.Status
		}
		return out
	}
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: domain.AgentRunning, two.ID: domain.AgentRunning}, fork(beforePark), "before the park")
	assert.Equal(t, map[string]domain.AgentStatus{one.ID: domain.AgentParked, two.ID: domain.AgentRunning}, fork(afterPark),
		"at the park: one parked, two between retry attempts")
}

// testForkKeepsAClosedEntryClosed: the entry root closes (its own closing
// commit), then the other root; the session closes with them and the
// kernel writes its outcome in the entry root's name, in the other root's
// closing commit. A fork inside that commit (at its step, before the
// outcome) is refused, the commit's end offered; a fork at its end keeps
// the entry root closed: the outcome row in its name is the kernel's doing
// (found by the stress test: the fork had it closing, a terminate it had
// already consumed, so it never closed), and the fork, born closed, carries
// the origin's outcome.
func testForkKeepsAClosedEntryClosed(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	closeItself := func(a domain.Agent, now time.Time) {
		t.Helper()
		_, err := s.TerminateSubtree(ctx, a.ID, now)
		require.NoError(t, err)
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, now))
	}
	closeItself(one, T0().Add(time.Minute))
	closeItself(two, T0().Add(2*time.Minute))
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var at int64
	for _, e := range ledger {
		if e.Entry == domain.EntryStep && e.FromAgent == two.ID {
			at = e.Pos
		}
	}
	last := ledger[len(ledger)-1]
	require.Equal(t, domain.KindOutcome, last.Kind, "the session's close writes its outcome last")
	require.Equal(t, one.ID, last.FromAgent, "in the entry root's name")
	require.Greater(t, last.Pos, at)

	ids := map[string]string{one.ID: id("f-one"), two.ID: id("f-two")}
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	bids := map[string]string{}
	for _, b := range binds {
		bids[b.ID] = id("f-" + b.ID)
	}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: s1InsideID, AgentIDs: ids, BindingIDs: bids, By: "op-1"}, T0().Add(time.Hour))
	require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "inside the closing commit: %v", err)
	_, after := domain.ForkPointsOf(err)
	require.Equal(t, last.Pos, after, "the closing commit's end is offered")
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: after, NewID: s1ForkID, AgentIDs: ids, BindingIDs: bids, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	fOne, err := s.GetAgent(ctx, ids[one.ID])
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, fOne.Status, "the entry root had closed by the fork point")
	fTwo, err := s.GetAgent(ctx, ids[two.ID])
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, fTwo.Status)
	got, err := s.GetSession(ctx, fork.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, got.Status, "both had closed by the fork point: the fork is born closed")
	outcomes := outcomeRows(t, s, fork.ID)
	require.Len(t, outcomes, 1, "the origin's outcome, copied")
	assert.Equal(t, ids[one.ID], outcomes[0].FromAgent, "in the entry root's name")
	assert.Equal(t, last.Pos, outcomes[0].OriginPos, "a copy")
	assert.JSONEq(t, `{"status":"succeeded","end_reason":"terminated"}`, string(outcomes[0].Payload))
}

// testForkKeepsAClosedChildClosed: a child reports and closes; later its
// parent subscribes to it with history, and the binder delivers the
// child's old entries. Those deliveries name the child as their sender,
// but they are the binder's, not the child's doing: a fork made after the
// child closed and before the deliveries keeps it closed (found by the
// stress test: the fork had it closing again).
func testForkKeepsAClosedChildClosed(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	cc, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(cc.Due), Status: domain.AgentRunning, Send: []domain.Send{{To: domain.ToOutside, Type: "note", Body: raw(`{"n":1}`)}}}}, T0()))
	_, err = s.TerminateSubtree(ctx, child.ID, T0())
	require.NoError(t, err)
	due, err := s.PeekDue(ctx, child.ID, T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(due), Status: domain.AgentClosed, Done: true}}, T0()))
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	at := ledger[len(ledger)-1].Pos

	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0().Add(time.Minute))
	require.NoError(t, err)
	require.True(t, ok)
	sub := domain.Binding{ID: id("sub"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: child.ID}, Types: []string{"note"},
		Target: domain.BindingTarget{Actor: one.ID}, Made: domain.MadeByBehavior}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Subscribe: []domain.Binding{sub}}}, T0().Add(time.Minute)))
	inbox, err := s.PeekDue(ctx, one.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	var heard bool
	for _, m := range inbox {
		heard = heard || (m.Via != nil && m.Via.Binding == sub.ID && m.FromAgent == child.ID)
	}
	require.True(t, heard, "the subscription delivered the closed child's history, in its name")

	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	ids := map[string]string{}
	for _, a := range agents {
		ids[a.ID] = id("f-" + a.ID)
	}
	binds, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	bids := map[string]string{}
	for _, b := range binds {
		bids[b.ID] = id("f-" + b.ID)
	}
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: s1ForkID, AgentIDs: ids, BindingIDs: bids, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	got, err := s.GetAgent(ctx, ids[child.ID])
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, got.Status, "the child had closed by the fork point")
}

// testForkReadsTheCloseAtItsPosition: a fork reads an actor closed as of
// its position exactly when the actor's close position is at or before it
// (domain.Agent.ClosedPos), whatever else is written in its name after:
// a root killed, then a participant's join, then two facts appended in the
// killed root's name (a message posted to it is refused); a fork at the join has
// it closed (found by the stress test: the later rows in its name read as
// life, and the fork had it initializing again), its close mapped to a
// fork position before the join's copy. Conversely the other root, killed
// after the fork point, writes no row of its own there, and a fork before
// its kill has it alive.
func testForkReadsTheCloseAtItsPosition(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	_, err := s.KillSubtree(ctx, two.ID, T0())
	require.NoError(t, err)
	_, err = s.JoinParticipant(ctx, s1ID, domain.Participant{Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, JoinedAt: T0()}, 0)
	require.NoError(t, err)
	joined, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventParticipantJoined}, 0, 0)
	require.NoError(t, err)
	require.Len(t, joined, 1)
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{{AgentID: two.ID, Kind: domain.LedgerEventModuleFailed, Payload: raw(`{}`)}}, T0()))
	// a message for it is refused now that it is closed (testInsertForAClosedActor):
	// a second fact in its name stands in for the late row
	_, _, err = s.InsertMessage(ctx, userMsg(f, two, "too late", T0()), T0())
	require.True(t, domain.HasCode(err, domain.CodeAgentClosed), "%v", err)
	require.NoError(t, s.AppendEvents(ctx, s1ID, []domain.LedgerEvent{{AgentID: two.ID, Kind: domain.LedgerEventModuleFailed, Payload: raw(`{}`)}}, T0()))
	late := lastPos(t, s, s1ID)
	_, err = s.KillSubtree(ctx, one.ID, T0().Add(time.Second))
	require.NoError(t, err)
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	end := all[len(all)-1].Pos

	fork := func(at int64) (string, domain.Agent, domain.Agent) {
		t.Helper()
		ids := map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}
		ses, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")), AgentIDs: ids, By: "op-1"}, T0().Add(time.Hour))
		require.NoError(t, err)
		a, err := s.GetAgent(ctx, ids[one.ID])
		require.NoError(t, err)
		b, err := s.GetAgent(ctx, ids[two.ID])
		require.NoError(t, err)
		return ses.ID, a, b
	}
	for name, at := range map[string]int64{"at the join": joined[0].Pos, "at the late fact": late} {
		sid, fone, ftwo := fork(at)
		assert.Equal(t, domain.AgentRunning, fone.Status, "%s: one was alive", name)
		assert.Zero(t, fone.ClosedPos, name)
		assert.Equal(t, domain.AgentClosed, ftwo.Status, "%s: two had closed", name)
		fl, err := s.LedgerSince(ctx, sid, 0, 0)
		require.NoError(t, err)
		var fjoin int64
		for _, e := range fl {
			if e.Kind == domain.LedgerEventParticipantJoined {
				fjoin = e.Pos
			}
		}
		require.NotZero(t, fjoin)
		assert.Greater(t, ftwo.ClosedPos, fl[0].Pos, "%s: two's close maps to a position of the fork", name)
		assert.Less(t, ftwo.ClosedPos, fjoin, "%s: before the join, as in the origin", name)
	}
	_, fone, ftwo := fork(end)
	assert.Equal(t, domain.AgentClosed, fone.Status, "at the end both had closed")
	assert.Equal(t, domain.AgentClosed, ftwo.Status)
	assert.Less(t, ftwo.ClosedPos, fone.ClosedPos, "in the order they closed")
}

// testForkInsideASpawningCommit: a commit spawns a child and then sends to
// it (a send to a child follows its spawn, domain.CheckCommitShape). A fork
// at any position inside that commit is refused, the write ends on either
// side offered (the commit's own end after); a fork at its end keeps the
// copy's own ledger unbroken, 1..head. (Before forks were taken only at a
// write's end, a fork inside the commit had to keep it unbroken too; the
// stress test found a gap when a send could precede its spawn.)
func testForkInsideASpawningCommit(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	c, _ := claimed(t, s, f, one, "spawn and brief", T0())
	sp := childSpawn(one, T0())
	kid := sp.Spawn.Agent
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{
			{To: domain.ToOutside, Type: "note", Body: raw(`{"n":1}`)},
			sp,
			{To: domain.Address(kid.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"brief":1}`)},
			{To: domain.ToOutside, Type: "note", Body: raw(`{"n":2}`)},
			{To: domain.ToNoOne, Type: "status", Body: raw(`{"n":3}`)},
		}}}, T0()))
	own, err := s.ActorLedger(ctx, s1ID, one.ID, 0, 0, false)
	require.NoError(t, err)
	var points []int64
	for _, e := range own {
		if e.Epoch == c.Agent.Epoch {
			points = append(points, e.Pos)
		}
	}
	require.GreaterOrEqual(t, len(points), 7, "the commit's rows: consumed, step, note, spawn, boot, brief, note, status")
	end := lastPos(t, s, s1ID)
	require.Equal(t, points[len(points)-1], end, "the commit's last row is the ledger's last")
	fork := func(at int64) (domain.Session, map[string]string, error) {
		ids := map[string]string{one.ID: id("fone"), f.two.ID: id("ftwo"), kid.ID: id("fkid")}
		ses, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")), AgentIDs: ids, By: "op-1"}, T0().Add(time.Hour))
		return ses, ids, err
	}
	for _, at := range points[:len(points)-1] {
		_, _, err := fork(at)
		require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "fork at %d, inside the commit: %v", at, err)
		before, after := domain.ForkPointsOf(err)
		assert.Equal(t, end, after, "fork at %d: the commit's end is offered", at)
		assert.Less(t, before, points[0], "fork at %d: and the end of the write before it", at)
		assert.NotZero(t, before, "fork at %d", at)
	}
	ses, ids, err := fork(end)
	require.NoError(t, err, "fork at the commit's end")
	fone, err := s.GetAgent(ctx, ids[one.ID])
	require.NoError(t, err)
	fown, err := s.ActorLedger(ctx, ses.ID, fone.ID, 0, 0, false)
	require.NoError(t, err)
	assert.Equal(t, int64(len(fown)), fone.LedgerHead, "the head counts the copy's own rows")
	for i, e := range fown {
		assert.Equal(t, int64(i+1), e.Index, "the copy's own ledger is unbroken")
	}
}

// closeByTerminate terminates a and runs its closing turn: claimed, the
// terminate consumed, closed by its own final commit.
func closeByTerminate(t *testing.T, s turner, a domain.Agent, now time.Time) {
	t.Helper()
	ctx := context.Background()
	_, err := s.TerminateSubtree(ctx, a.ID, now)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosed, Done: true}}, now))
}

// testForkIsBornInTheStateItsActorsPutIt: a fork is born in the state its
// actors put it in. Taken where every actor it copies is closed (a fork of
// a finished session at its end), it is born closed in the same write: its
// closed_at the fork's time, one outcome (here the copied one: the fork
// point is past the origin's), and the calls a close owes after the
// fork's own (session_forked, then session_closed). Nothing is left to
// end it, so it is deletable and archivable at once. Taken where an actor
// was still alive, it is born running, as before. (Before, every fork was
// born running: one of closed actors stayed running for good, with no one
// alive to close it, and was never archived.)
func testForkIsBornInTheStateItsActorsPutIt(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := usingForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	closeByTerminate(t, s, one, T0())
	alive := lastPos(t, s, s1ID) // two is still alive here
	closeByTerminate(t, s, two, T0().Add(time.Minute))
	origin, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, origin.Status)
	head := lastPos(t, s, s1ID)
	originOutcome := outcomeRows(t, s, s1ID)
	require.Len(t, originOutcome, 1)
	require.Equal(t, head, originOutcome[0].Pos, "the origin's head is its outcome")

	forkAt := T0().Add(time.Hour)
	asOf := T0().Add(30 * time.Minute) // the time of the origin's entry at the position, as the use case read it
	fork := func(newID string, at int64) (domain.Session, map[string]string) {
		t.Helper()
		ids := map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}
		ses, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: newID, AgentIDs: ids, By: "op-1", AsOf: asOf}, forkAt)
		require.NoError(t, err)
		return ses, ids
	}

	// at the head: every copied actor is closed, so the fork is born closed
	ses, ids := fork(f1ID, head)
	assert.Equal(t, domain.SessionClosed, ses.Status, "the fork's own answer says closed")
	got, err := s.GetSession(ctx, f1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionClosed, got.Status, "born closed")
	require.NotNil(t, got.ForkedFrom)
	assert.True(t, asOf.Equal(got.ForkedFrom.AsOf), "the fork's origin carries the position's time: %v", got.ForkedFrom.AsOf)
	require.NotNil(t, got.ClosedAt)
	assert.Equal(t, forkAt, got.ClosedAt.UTC(), "closed at the fork's time")
	outcomes := outcomeRows(t, s, f1ID)
	require.Len(t, outcomes, 1, "one outcome")
	assert.Equal(t, ids[one.ID], outcomes[0].FromAgent, "in the entry root's name")
	assert.JSONEq(t, string(originOutcome[0].Payload), string(outcomes[0].Payload), "the copied one")
	assert.Equal(t, head, outcomes[0].OriginPos, "copied from the origin's")
	assert.Equal(t, requireRowOutcome(t, s, s1ID), requireRowOutcome(t, s, f1ID), "born closed with the origin's outcome on its row")
	forked := owedFor(f1ID, domain.ModuleSessionForked)
	for i := range forked {
		forked[i].From, forked[i].At, forked[i].Actors, forked[i].AsOf = s1ID, head, ids, asOf
	}
	assert.Equal(t, append(forked, owedFor(f1ID, domain.ModuleSessionClosed)...), withoutIDs(t, owedCalls(t, s, f1ID)),
		"the fork's call, then the close's, written with the fork")
	for _, a := range []string{ids[one.ID], ids[two.ID]} {
		due, err := s.PeekDue(ctx, a, forkAt.Add(time.Hour))
		require.NoError(t, err)
		assert.Empty(t, due, "%s: nothing is due in a closed fork", a)
	}
	// archivable at once
	require.NoError(t, s.ArchiveSession(ctx, f1ID, archiveOf(t, s, f1ID, "art_f1", forkAt.Add(time.Minute))))
	got, err = s.GetSession(ctx, f1ID)
	require.NoError(t, err)
	assert.Equal(t, domain.SessionArchived, got.Status)
	// and deletable at once
	fork(sid("care", "f2"), head)
	deleted, err := s.DeleteSession(ctx, sid("care", "f2"))
	require.NoError(t, err)
	assert.True(t, deleted, "a fork born closed is deleted at once")

	// where an actor was still alive: born running, as before
	ses, ids = fork(sid("care", "f3"), alive)
	assert.Equal(t, domain.SessionRunning, ses.Status)
	got, err = s.GetSession(ctx, sid("care", "f3"))
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, got.Status, "two was alive at the fork point")
	assert.Nil(t, got.ClosedAt)
	assert.Empty(t, outcomeRows(t, s, sid("care", "f3")), "no outcome: nothing has ended")
	ftwo, err := s.GetAgent(ctx, ids[two.ID])
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, ftwo.Status)
	calls := withoutIDs(t, owedCalls(t, s, sid("care", "f3")))
	require.Len(t, calls, 2)
	for _, c := range calls {
		assert.Equal(t, domain.ModuleSessionForked, c.Call, "a running fork owes its fork's call only")
	}
	_, err = s.DeleteSession(ctx, sid("care", "f3"))
	assert.True(t, domain.HasCode(err, domain.CodeSessionOpen), "a running fork is not deleted: %v", err)
}

// testForkOfNoActorRowIsBornRunning: a session of instanced roots none of
// which has opened has no actor row. Its origin is running (a session
// closes with its last actor, and it has had none), so a fork of it, which
// copies no actor, is born running too: "every actor closed" needs at
// least one. An instance opens in the fork as in its origin.
func testForkOfNoActorRowIsBornRunning(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := newForest(instID)
	require.NoError(t, s.CreateSession(ctx, f.session, nil, nil, nil))
	_, err := s.JoinParticipant(ctx, instID, domain.Participant{Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, JoinedAt: T0()}, 0)
	require.NoError(t, err)
	at := lastPos(t, s, instID)
	origin, err := s.GetSession(ctx, instID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionRunning, origin.Status, "the origin, with no actor row, runs")

	ses, err := s.ForkSession(ctx, domain.ForkCmd{From: instID, At: at, NewID: instForkID, AgentIDs: map[string]string{}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, domain.SessionRunning, ses.Status, "no actor is not every actor closed")
	agents, err := s.ListAgents(ctx, instForkID)
	require.NoError(t, err)
	assert.Empty(t, agents)
	assert.Empty(t, outcomeRows(t, s, instForkID))
	fk := newForest(instForkID)
	a, created, err := s.EnsureRootInstance(ctx, instance(fk, "assist", "p1"), T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.True(t, created, "an instance opens in the fork as in its origin")
	assert.Equal(t, instForkID, a.SessionID)
}

// testTerminateAForkOfClosedActors: a fork made where every actor had
// closed is born closed (testForkIsBornInTheStateItsActorsPutIt), with its
// outcome: the copied one, since the commit that closed the last actor
// wrote it and a fork is taken only at a write's end (a point before the
// outcome is inside that commit, and refused). Terminating it is a no-op:
// nothing to terminate, and its close and its outcome stand as the fork
// wrote them.
func testTerminateAForkOfClosedActors(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	for _, a := range []domain.Agent{one, two} {
		closeByTerminate(t, s, a, T0())
	}
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	last := ledger[len(ledger)-1]
	require.Equal(t, domain.KindOutcome, last.Kind)
	beforeOutcome := ledger[len(ledger)-2].Pos
	_, err = s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: beforeOutcome, NewID: beside(s1ID, id("fork")), AgentIDs: map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}, By: "op-1"}, T0().Add(time.Hour))
	require.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err), "before the outcome is inside the closing commit: %v", err)

	for name, at := range map[string]int64{"at the outcome": last.Pos} {
		ids := map[string]string{one.ID: id("fone"), two.ID: id("ftwo")}
		forkAt := T0().Add(time.Hour)
		ses, err := s.ForkSession(ctx, domain.ForkCmd{From: s1ID, At: at, NewID: beside(s1ID, id("fork")), AgentIDs: ids, By: "op-1"}, forkAt)
		require.NoError(t, err)
		require.Equal(t, domain.SessionClosed, ses.Status, "%s: born closed", name)
		n, err := s.TerminateSession(ctx, ses.ID, T0().Add(2*time.Hour))
		require.NoError(t, err)
		assert.Zero(t, n, "%s: no live actor to terminate", name)
		got, err := s.GetSession(ctx, ses.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.SessionClosed, got.Status, name)
		require.NotNil(t, got.ClosedAt, name)
		assert.Equal(t, forkAt, got.ClosedAt.UTC(), "%s: closed when it was forked, not when terminated", name)
		outcomes := outcomeRows(t, s, ses.ID)
		require.Len(t, outcomes, 1, "%s: one outcome", name)
		assert.Equal(t, ids[one.ID], outcomes[0].FromAgent, "%s: in the entry root's name", name)
		assert.JSONEq(t, `{"status":"succeeded","end_reason":"terminated"}`, string(outcomes[0].Payload), name)
	}
}

// A fork onto another definition (ForkCmd.Definition, model.md §2.12
// "Fork onto a revision") runs that release, revision, build and manifest
// with its own params; the app and the partition stay the origin's, and so
// do its labels.
func testForkOntoADefinition(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	cmd, _ := fx.forkCmd(fx.at)
	cmd.Definition = &domain.Definition{App: "other", Release: "1.1.0", Revision: 7, Partition: "elsewhere", Build: "d2",
		Manifest: raw(`{"app":"care","roots":["one","two"], "session": {"exposed": ["one"]},"agents":{"one":{"modules":{}},"two":{"modules":{}},"three":{"modules":{}}}}`)}
	ses, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	got, err := s.GetSession(ctx, cmd.NewID)
	require.NoError(t, err)
	for _, x := range []domain.Session{ses, got} {
		assert.Equal(t, "care", x.App, "the app stays the origin's")
		assert.Empty(t, x.Partition, "and so does the partition")
		assert.Equal(t, "1.1.0", x.Release)
		assert.Equal(t, 7, x.Revision)
		assert.Equal(t, "d2", x.Build)
		assert.Contains(t, string(x.Manifest), `"three"`)
		assert.JSONEq(t, string(cmd.Params), string(x.Params))
		assert.Equal(t, map[string]string{"correlation_id": "abc"}, x.Labels)
	}
	origin, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, "d1", origin.Build, "the origin keeps its own")
	assert.Equal(t, map[string]string{"correlation_id": "abc"}, origin.Labels)
}

// testForkAddsCaps: the caps a fork adds (ForkCmd.Caps, an until's stop,
// model.md §2.12 "An until") are written in the fork's transaction after
// the origin's own session caps, which the fork keeps; the origin's are
// untouched. A stop at the fork's carried steps plus one holds the first
// actor that commits a step in the fork, parked cap_reached.
func testForkAddsCaps(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	origin := domain.StepsConfig{Cap: 1000, Grace: 10}.Caps()
	require.NoError(t, s.SetCaps(ctx, s1ID, "", origin))
	cmd, ids := fx.forkCmd(fx.at)

	// the steps the fork carries are the origin's committed through at
	var carried int64
	for _, e := range fx.ledger {
		if e.Entry == domain.EntryStep {
			carried += e.Step.Meter.Get(domain.CounterSteps)
		}
	}
	require.Positive(t, carried)
	until := domain.Cap{Counter: domain.CounterSteps, Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: carried + 1, Action: domain.CapStop}}}
	cmd.Caps = []domain.Cap{until}

	ses, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	want := append(domain.CloneCaps(origin), until)
	got := sessionRow(t, s, cmd.NewID)
	for _, x := range []domain.Session{ses, got} {
		assert.Equal(t, want, x.Caps, "the origin's caps, then the fork's")
		assert.Equal(t, carried, x.Meter.Get(domain.CounterSteps), "the fork's meter carries the steps through at")
		assert.Equal(t, domain.StepsConfig{Cap: 1000, Grace: 10}, domain.StepsOf(x), "the steps cap reads past the until")
	}
	assert.Equal(t, origin, sessionRow(t, s, s1ID).Caps, "the origin keeps its own")

	one := ids[fx.f.one.ID]
	f := fx.f
	f.session.ID = cmd.NewID
	_, _, err = s.InsertMessage(ctx, userMsg(f, domain.Agent{ID: one}, "again", T0().Add(time.Hour)), T0().Add(time.Hour))
	require.NoError(t, err)
	meterStep(t, s, one, T0().Add(time.Hour), nil)
	assert.Equal(t, domain.AgentParked, agentRow(t, s, one).Status, "the first step past the point reaches the until: held")
	assert.Equal(t, carried+1, sessionRow(t, s, cmd.NewID).Meter.Get(domain.CounterSteps))

	// a malformed cap is refused before anything is written
	bad, _ := fx.forkCmd(fx.at)
	bad.Caps = []domain.Cap{{Counter: domain.CounterSteps, Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 1, Action: domain.CapStop}}}}
	_, err = s.ForkSession(ctx, bad, T0().Add(time.Hour))
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "a fork's caps are session caps: %v", err)
	_, err = s.GetSession(ctx, bad.NewID)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// testForkCountsTheStepsItCopied: a fork's steps counter is the steps it
// copied, at a write end and mid-turn, and a step committed in the fork
// counts on from there: the session-step ordinal a commit would stamp from
// the counter (docs/2026-11-23-plan-store-branch-2.md, item 4 (a)) numbers a
// fork's steps on from its copied ones.
func testForkCountsTheStepsItCopied(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	now := T0().Add(time.Hour)
	for _, at := range []int64{fx.at, fx.step1} {
		cmd, ids := fx.forkCmd(at)
		_, err := s.ForkSession(ctx, cmd, now)
		require.NoError(t, err)
		rows, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
		require.NoError(t, err)
		var copied int64
		for _, e := range rows {
			if e.Entry == domain.EntryStep && e.Step != nil {
				copied++
			}
		}
		require.NotZero(t, copied)
		ses, err := s.GetSession(ctx, cmd.NewID)
		require.NoError(t, err)
		assert.Equal(t, copied, ses.Meter.Get(domain.CounterSteps), "the fork at %d counts the %d steps it copied", at, copied)

		one := ids[fx.f.one.ID]
		c, ok, err := s.ClaimAgent(ctx, one, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok)
		st := domain.Step{Recorded: raw(`[]`), Done: true}
		for _, m := range c.Due {
			st.Consumed = append(st.Consumed, m.Seq)
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Out: st}, now))
		ses, err = s.GetSession(ctx, cmd.NewID)
		require.NoError(t, err)
		assert.Equal(t, copied+1, ses.Meter.Get(domain.CounterSteps), "a step in the fork counts on from the copied ones")
	}
}
