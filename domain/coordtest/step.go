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

// The step (docs/2026-10-04-design-kernel.md §3, §4): what one step commits, and the
// one list of sends that carries everything it sends, to an address it
// holds.

// stepScenarios are the step's contract scenarios, run by Run.
var stepScenarios = map[string]func(*testing.T, StepsStore){
	"StepSendsToEachKindOfAddressee":   testStepAddressees,
	"StepSendToAnAddressNotHeld":       testStepNotHeld,
	"StepGrantMakesALaterSendLegal":    testStepGrant,
	"StepSpawnBySend":                  testStepSpawn,
	"StepTerminateBySend":              testStepTerminate,
	"StepSelfTerminateIsOneTerminate":  testStepSelfTerminateIsOne,
	"StepTimerIsASelfSendLater":        testStepTimer,
	"StepLabelsUpsert":                 testStepLabels,
	"StepDoneEndsTheTurn":              testStepDone,
	"StepSendOrderIsTheIndexOrder":     testStepSendOrder,
	"StepRefusedOrStaleChangesNothing": testStepRefusedChangesNothing,
	"StepShapeIsCheckedFirst":          testStepShapeFirst,
	"StepConsumesOnlyWhatIsDue":        testStepConsumesOnlyWhatIsDue,
	"StepRefusalNamesTheFirstNamed":    testStepRefusalNamesTheFirstNamed,
	"StepKernelRowsFollowTheSends":     testStepKernelRowsFollowTheSends,
	"StepSendAheadOfItsSpawnIsRefused": testStepSendAheadOfItsSpawn,
	"StepGrantsKeepTheirOrder":         testStepGrantsKeepTheirOrder,
}

// testStepKernelRowsFollowTheSends: a step's own rows are contiguous in
// the session ledger, in the order of its sends; what the kernel does
// because of them (a terminate's close of the child's descendants) comes
// after the last of them (found by the stress test: the memory store wrote
// the grandchild's terminate between the step's sends).
func testStepKernelRowsFollowTheSends(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	grand := spawnChild(t, s, f, child, T0())
	c, _ := claimed(t, s, f, one, "close it", T0())
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{
			domain.TerminateSend(child.ID), {To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"closed it"}`)}}}}, T0()))
	all, err := s.LedgerSince(ctx, s1ID, before[len(before)-1].Pos, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range all {
		if e.Entry == "message" || e.Entry == "outbox" {
			got = append(got, e.Kind+">"+e.ToAgent)
		}
	}
	assert.Equal(t, []string{"terminate>" + child.ID, "reply>", "terminate>" + grand.ID}, got, "the step's sends, then the kernel's close")
}

// testStepSendAheadOfItsSpawn: an actor holds a child's address once it
// has spawned it, so within one commit a send to a child the commit spawns
// comes after the spawn. The other order refuses the whole commit
// (req.invalid.params, before the store reads anything) and writes
// nothing; in spawn order, a grant of one new child to another lands and
// a terminate closes it (found by the stress test: a fork between such a
// send and its later spawn left a gap in the sender's own ledger).
func testStepSendAheadOfItsSpawn(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "spawn them", T0())
	sa, sb := childSpawn(one, T0()), childSpawn(one, T0())
	a, b := sa.Spawn.Agent, sb.Spawn.Agent
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	for name, sends := range map[string][]domain.Send{
		"a message":   {{To: domain.Address(a.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`)}, sa},
		"a terminate": {sa, domain.TerminateSend(b.ID), sb},
	} {
		err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: sends}}, T0())
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s ahead of its spawn: %v", name, err)
		// the shape is checked first: the same answer at a stale epoch
		err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch - 1, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Send: sends}}, T0())
		assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%s, stale: %v", name, err)
	}
	after, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "nothing written")
	_, err = s.GetAgent(ctx, a.ID)
	assert.True(t, domain.HasCode(err, "not_found.agent"), "no child made")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{
			sa, sb,
			{To: domain.Address(a.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"meet b"}`), Grant: []domain.Address{domain.Address(b.ID)}},
			domain.TerminateSend(b.ID)}}}, T0()))
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{domain.Address(b.ID)}, got.Granted, "the grant landed")
	assert.Equal(t, domain.AgentInitializing, got.Status)
	got, err = s.GetAgent(ctx, b.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status, "the terminate closed it")
}

// testStepGrantsKeepTheirOrder: the addresses a send grants join the
// recipient's set in the order sent, each once (found by the stress test:
// Postgres sorted them).
func testStepGrantsKeepTheirOrder(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "spawn", T0())
	sx, sy, sz := childSpawn(one, T0()), childSpawn(one, T0()), childSpawn(one, T0())
	x, y, z := sx.Spawn.Agent, sy.Spawn.Agent, sz.Spawn.Agent
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Send: []domain.Send{sx, sy, sz}}}, T0()))
	first, second := domain.Address(y.ID), domain.Address(z.ID)
	if first < second {
		first, second = second, first // sent out of sorted order
	}
	grant := []domain.Address{first, second, first}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{{To: domain.Address(x.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`), Grant: grant}}}}, T0()))
	got, err := s.GetAgent(ctx, x.ID)
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{first, second}, got.Granted, "in the order sent, once each")
}

// testStepConsumesOnlyWhatIsDue: a step consumes messages of its own inbox
// that are due and not yet consumed; naming anything else (a timer not yet
// due, a message already consumed, another agent's, no message) refuses
// the whole commit (conflict.not_consumable) and changes nothing (found by
// the stress test: the stores consumed a timer early and skipped the rest
// in silence, so a parked actor's holder could take a timer its park held).
func testStepConsumesOnlyWhatIsDue(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	c, hi := claimed(t, s, f, one, "hi", T0())
	timer, _, err := s.InsertMessage(ctx, domain.Message{ID: id("wake"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake,
		Payload: raw(`{}`), DeliverAt: T0().Add(time.Minute), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	theirs, _, err := s.InsertMessage(ctx, userMsg(f, two, "not yours", T0()), T0())
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{hi, hi}}}, T0()), "a seq named twice is consumed once")
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	for name, seq := range map[string]int64{"not yet due": timer, "already consumed": hi, "another agent's": theirs, "no message": 999999} {
		err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, State: raw(`{"x":1}`), Done: true}}, T0())
		assert.True(t, domain.HasCode(err, domain.CodeNotConsumable), "%s: %v", name, err)
		assert.False(t, domain.IsRetryable(err), name)
	}
	after, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "nothing written")
	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, []int64{timer}, seqs(due), "the timer waits for its time")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{timer}, Done: true}}, T0().Add(time.Minute)), "and is consumed once it is due")
}

// testStepShapeFirst: a commit no store could apply (a send without a
// type, a binding without an id) is req.invalid whatever else is wrong
// with it, before the store reads anything: the same answer from every
// store for a malformed commit to an agent that does not exist, at a stale
// epoch, or out of order (found by the stress test: Postgres checked the
// shape first, the others the agent and the fence).
func testStepShapeFirst(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	noType := domain.Step{Recorded: raw(`[]`), Send: []domain.Send{{To: domain.ToOutside}}}
	noID := domain.Step{Recorded: raw(`[]`), Subscribe: []domain.Binding{{Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.two.ID}, Target: domain.BindingTarget{Actor: one.ID}}}}
	for name, commit := range map[string]domain.StepCommit{
		"no such agent": {AgentID: "nobody", Epoch: 1, Step: 1, Out: noType},
		"stale epoch":   {AgentID: one.ID, Epoch: c.Agent.Epoch - 1, Step: 1, Out: noType},
		"out of order":  {AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 3, Out: noType},
		"a binding":     {AgentID: one.ID, Epoch: c.Agent.Epoch - 1, Step: 1, Out: noID},
	} {
		err := s.CommitStep(ctx, commit, T0())
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps, "nothing committed")
}

// claimed claims a running agent with a user message due, returning the
// claim and the message's seq.
func claimed(t *testing.T, s turner, f forest, a domain.Agent, text string, at time.Time) (domain.Claim, int64) {
	t.Helper()
	ctx := context.Background()
	seq, _, err := s.InsertMessage(ctx, userMsg(f, a, text, at), at)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, at)
	require.NoError(t, err)
	require.True(t, ok)
	return c, seq
}

// childSpawn is a spawn send of a fresh child of parent.
func childSpawn(parent domain.Agent, at time.Time, grant ...domain.Address) domain.Send {
	ch := domain.Agent{ID: id("child"), DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing, State: raw(`{}`),
		MaxLifetimeAt: at.Add(time.Hour), CreatedAt: at}
	sp := domain.SpawnSend(ch, domain.Message{ID: id("boot"), Kind: domain.KindBoot, Payload: raw(`{"task":"x"}`), DeliverAt: at})
	sp.Grant = grant
	return sp
}

// testStepAddressees: one step sends to an actor (its parent), to its own
// outbox, to no one, and to a new child; each lands where its address
// says, and Consumed marks exactly the messages it names.
func testStepAddressees(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	sp := childSpawn(one, T0())
	child := sp.Spawn.Agent
	c, _ := claimed(t, s, f, one, "spawn one", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sp}}}, T0()))
	cc, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, cc.Due, 1)
	assert.Equal(t, domain.KindBoot, cc.Due[0].Kind)

	// the child consumes its boot and one of two other messages
	keep, _, err := s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindPeerMsg, Payload: raw(`{"text":"later"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	took, _, err := s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindPeerMsg, Payload: raw(`{"text":"now"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cc.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[{"role":"assistant","text":"done"}]`), Consumed: []int64{cc.Due[0].Seq, took}, Status: domain.AgentRunning, Done: true,
		Send: []domain.Send{
			{To: domain.Address(one.ID), Type: string(domain.KindChildReport), Body: raw(`{"text":"done"}`)},
			{To: domain.ToOutside, Type: "progress", Body: raw(`{"pct":100}`)},
			{To: domain.ToNoOne, Type: domain.LedgerEventGuardrailWarn, Body: raw(`{"tool":"x"}`)},
		}}}, T0())
	require.NoError(t, err)

	due, err := s.PeekDue(ctx, child.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 1, "Consumed marks exactly the messages it names")
	assert.Equal(t, keep, due[0].Seq)
	parentDue, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	var report *domain.Message
	for i := range parentDue {
		if parentDue[i].Kind == domain.KindChildReport {
			report = &parentDue[i]
		}
	}
	require.NotNil(t, report, "an actor's address is its inbox")
	assert.Equal(t, child.ID, report.FromAgent, "from the sender")
	assert.Equal(t, domain.SendID(child.ID, cc.Agent.Epoch, 1, 0), report.ID, "a send without an id takes the commit's")
	assert.JSONEq(t, `{"text":"done"}`, string(report.Payload))

	all, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	var outbox, event *domain.LedgerEntry
	for i, e := range all {
		switch {
		case e.Entry == "outbox" && e.Kind == "progress":
			outbox = &all[i]
		case e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventGuardrailWarn:
			event = &all[i]
		}
	}
	require.NotNil(t, outbox, "ToOutside is the sender's own outbox")
	assert.Equal(t, child.ID, outbox.FromAgent)
	require.NotNil(t, event, "ToNoOne is a published fact")
	assert.Equal(t, child.ID, event.FromAgent)
	es := actorLedger(t, s, s1ID, child.ID)
	gapFree(t, es)
	assert.Equal(t, []string{"received:boot", "received:peer_msg", "recorded:step", "sent:child_report", "sent:progress", "sent:guardrail_warn"}, shapes(es))
}

// testStepNotHeld: a send to an address the agent does not hold (another
// root, a stranger's child, an id nobody has) is refused with
// conflict.not_addressable and the whole commit with it: nothing
// allocated, no index taken.
func testStepNotHeld(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	c, _ := claimed(t, s, f, one, "hi", T0())
	before := head(t, s, s1ID, one.ID)
	pos, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	for _, to := range []domain.Address{domain.Address(two.ID), domain.Address(id("nobody"))} {
		err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
			Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{
				{To: domain.ToOutside, Type: "reply", Body: raw(`{}`)},
				{To: to, Type: string(domain.KindPeerMsg), Body: raw(`{"text":"psst"}`)},
			}}}, T0())
		require.Error(t, err, "to %s", to)
		assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
		assert.False(t, domain.IsRetryable(err), "a bundle sending to strangers is a bug, not a retry")
	}
	// another agent's outbox, for anyone but the supervisor
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Send: []domain.Send{{To: domain.OutsideOf(two.ID), Type: "reply", Body: raw(`{}`)}}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
	// a grant of an address it does not hold
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Send: []domain.Send{{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{}`), Grant: []domain.Address{domain.Address(two.ID)}}}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
	// a send no store could apply
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Send: []domain.Send{{To: domain.ToNoOne, Type: "x", Body: raw(`{}`), Grant: []domain.Address{domain.Address(one.ID)}}}}}, T0())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	assert.Equal(t, before, head(t, s, s1ID, one.ID), "no index taken")
	after, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	assert.Equal(t, len(pos), len(after), "nothing written")
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Len(t, due, 1, "nothing consumed")
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	assert.Empty(t, steps)
}

// testStepGrant: an address handed on with a send (Grant) is held from
// then on: the recipient may send to it in a later commit, and the grant
// is on its row.
func testStepGrant(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	c, _ := claimed(t, s, f, one, "spawn two", T0())
	sa, sb := childSpawn(one, T0()), childSpawn(one, T0())
	a, b := sa.Spawn.Agent, sb.Spawn.Agent
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sa, sb}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	// a cannot reach b, its sibling: nothing granted
	ca, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: ca.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Send: []domain.Send{{To: domain.Address(b.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`)}}}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)

	// the parent hands a b's address with a message; a now holds it
	c2, _ := claimed(t, s, f, one, "introduce them", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(c2.Due), Done: true,
		Send: []domain.Send{{To: domain.Address(a.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"talk to b"}`), Grant: []domain.Address{domain.Address(b.ID)}}}}}, T0()))
	got, err := s.GetAgent(ctx, a.ID)
	require.NoError(t, err)
	assert.Equal(t, []domain.Address{domain.Address(b.ID)}, got.Granted)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: ca.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(ca.Due), Status: domain.AgentRunning, Done: true,
		Send: []domain.Send{{To: domain.Address(b.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"hello b"}`)}}}}, T0()), "a grant makes the send legal")
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: b.ID, FromAgent: a.ID, Kind: domain.KindPeerMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err, "outside a step too")
	// it cannot hand on what it was not given
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: s1ID, ToAgent: two.ID, FromAgent: a.ID, Kind: domain.KindPeerMsg, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotAddressable), "%v", err)
}

// testStepSpawn: a spawn is a send that creates its addressee: the child's
// row (its parent, session and path the store's), its boot as the
// message, a work notice; the parent holds its address at once, in the
// same commit.
func testStepSpawn(t *testing.T, s StepsStore) {
	ctx := context.Background()
	work, err := s.WatchWork(ctx)
	require.NoError(t, err)
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "spawn", T0())
	sp := childSpawn(one, T0())
	sp.Spawn.Agent.ParentID, sp.Spawn.Agent.SessionID = "", "" // the store's to set
	child := sp.Spawn.Agent
	follow := domain.Send{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"and this"}`)}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sp, follow}}}, T0()))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, one.ID, got.ParentID)
	assert.Equal(t, s1ID, got.SessionID)
	assert.Equal(t, one.Path+"/"+child.ID, got.Path)
	assert.Equal(t, domain.AgentInitializing, got.Status)
	assert.True(t, domain.Holds(one, got), "the parent holds its child's address")
	due, err := s.PeekDue(ctx, child.ID, T0())
	require.NoError(t, err)
	require.Len(t, due, 2)
	assert.Equal(t, domain.KindBoot, due[0].Kind, "the spawn send is the boot")
	assert.Equal(t, one.ID, due[0].FromAgent)
	assert.JSONEq(t, `{"task":"x"}`, string(due[0].Payload))
	assert.Equal(t, sp.ID, due[0].ID, "the sender's id is kept")
	assert.Equal(t, domain.KindPeerMsg, due[1].Kind, "held in the same commit")
	// the child exists only after this commit, so its notice is this commit's
	// whatever earlier notices (the boots, the claim) arrive first
	notices := awaitWork(t, work, child.ID)
	assert.Equal(t, child.ID, notices[0].AgentID)
	assert.Equal(t, nodeA, notices[0].NodeHint)
	es := actorLedger(t, s, s1ID, one.ID)
	n := len(es)
	require.GreaterOrEqual(t, n, 3)
	assert.Equal(t, []string{"sent:spawn", "sent:boot", "sent:peer_msg"}, shapes(es[n-3:]), "a spawn is two rows: its event, then the boot")
}

// testStepTerminate: a terminate is a send to a child (§7.6): the message
// is the parent's own row and takes its index; the kernel closes the
// child and, on its own, the child's descendants, whose terminates take no
// index. A terminate to oneself, or one a child sends its parent, is an
// ordinary message.
func testStepTerminate(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnChild(t, s, f, one, T0())
	grand := spawnChild(t, s, f, child, T0())
	c, _ := claimed(t, s, f, one, "close it", T0())
	h := head(t, s, s1ID, one.ID)
	gh := head(t, s, s1ID, grand.ID)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{domain.TerminateSend(child.ID)}}}, T0()))
	for _, a := range []domain.Agent{child, grand} {
		got, err := s.GetAgent(ctx, a.ID)
		require.NoError(t, err)
		assert.Equal(t, domain.AgentClosing, got.Status, "%s closes with its subtree", a.ID)
	}
	due, err := s.PeekDue(ctx, child.ID, T0())
	require.NoError(t, err)
	var terms []domain.Message
	for _, m := range due {
		if m.Kind == domain.KindTerminate {
			terms = append(terms, m)
		}
	}
	require.Len(t, terms, 1, "the parent's terminate is the child's, not one more")
	assert.Equal(t, one.ID, terms[0].FromAgent)
	assert.JSONEq(t, `{"reason":"terminated"}`, string(terms[0].Payload))
	es := actorLedger(t, s, s1ID, one.ID)
	assert.Equal(t, h+3, head(t, s, s1ID, one.ID), "received, recorded, sent")
	assert.Equal(t, "sent:terminate", shapes(es)[len(es)-1], "the terminate is the parent's own row")
	gdue, err := s.PeekDue(ctx, grand.ID, T0())
	require.NoError(t, err)
	require.NotEmpty(t, gdue)
	assert.Equal(t, domain.KindTerminate, gdue[len(gdue)-1].Kind, "the kernel closes the grandchild")
	assert.Equal(t, gh, head(t, s, s1ID, grand.ID), "with a row of its own, which nobody's step wrote")

	// a terminate a child sends its parent is a message, not a close
	two := bootAgent(t, s, f.two, T0())
	kid := spawnChild(t, s, f, two, T0())
	ck, ok, err := s.ClaimAgent(ctx, kid.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: kid.ID, Epoch: ck.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(ck.Due), Status: domain.AgentRunning, Done: true,
			Send: []domain.Send{{To: domain.Address(two.ID), Type: string(domain.KindTerminate), Body: raw(`{"reason":"please"}`)}}}}, T0()))
	got, err := s.GetAgent(ctx, two.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, got.Status, "a child does not close its parent")
}

// testStepTimer: a send to oneself with a later At is a timer: not due
// before then, due at it.
func testStepTimer(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "remind me", T0())
	at := T0().Add(10 * time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
			Send: []domain.Send{{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"why":"later"}`), At: at}}}}, T0()))
	due, err := s.PeekDue(ctx, one.ID, at.Add(-time.Second))
	require.NoError(t, err)
	assert.Empty(t, due, "not due before its time")
	due, err = s.PeekDue(ctx, one.ID, at)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, domain.KindWake, due[0].Kind)
	assert.True(t, due[0].DeliverAt.Equal(at))
}

// testStepLabels: labels upsert on the session: new keys added, existing
// ones replaced, the rest kept.
func testStepLabels(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.session.Labels = map[string]string{"tier": "free", "region": "eu"}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "upgrade", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Labels: map[string]string{"tier": "pro", "topic": "dns"}}}, T0()))
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"tier": "pro", "region": "eu", "topic": "dns"}, ses.Labels)
}

// testStepDone: a step that is Done ends the turn as Final did: the turn
// counts, nothing more commits at that epoch, and the agent is not due
// work by itself (the next claim starts a fresh turn).
func testStepDone(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	before, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	c, _ := claimed(t, s, f, one, "hi", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due)}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 3, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`)}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeTurnFinal), "%v", err)
	got, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, before.TurnCount+1, got.TurnCount)
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, T0().Add(time.Minute))
	require.NoError(t, err)
	for _, cl := range claims {
		assert.NotEqual(t, one.ID, cl.Agent.ID, "a done turn leaves nothing to resume")
	}
}

// testStepSendOrder: the 1a order holds with one list of sends: what the
// step consumed, then the step, then each send in the order given (a
// spawn as its event and its boot), whatever their kinds; positions follow.
func testStepSendOrder(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "go", T0())
	h := head(t, s, s1ID, one.ID)
	sp := childSpawn(one, T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{
			{To: domain.ToNoOne, Type: domain.LedgerEventGuardrailWarn, Body: raw(`{}`)},
			{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"a"}`)},
			sp,
			{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{}`), At: T0().Add(time.Hour)},
			{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"b"}`)},
			domain.StatusSend(one.ID, domain.TaskStatus{Text: "busy", By: domain.TaskStatusByAgent, At: T0()}),
		}}}, T0()))
	es := actorLedger(t, s, s1ID, one.ID)
	gapFree(t, es)
	assert.Equal(t, []string{"received:user_msg", "recorded:step", "sent:guardrail_warn", "sent:reply", "sent:spawn", "sent:boot", "sent:wake", "sent:reply", "sent:status"},
		shapes(es[h:]), "received, recorded, then the sends in order, the status event last")
	var bodies []json.RawMessage
	for _, e := range es[h:] {
		if e.Type == "reply" {
			bodies = append(bodies, e.Body)
		}
	}
	require.Len(t, bodies, 2)
	assert.JSONEq(t, `{"text":"a"}`, string(bodies[0]))
	assert.JSONEq(t, `{"text":"b"}`, string(bodies[1]))
}

// testStepRefusedChangesNothing: a stale epoch, a step out of order, a
// failed commit: none of them writes anything, sends included.
func testStepRefusedChangesNothing(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hi", T0())
	sp := childSpawn(one, T0())
	step := func(n int, epoch int64) domain.StepCommit {
		return domain.StepCommit{AgentID: one.ID, Epoch: epoch, Step: n, Node: nodeA, Out: domain.Step{
			Recorded: raw(`[]`), Consumed: seqs(c.Due), Labels: map[string]string{"k": "v"},
			Send: []domain.Send{sp, {To: domain.ToOutside, Type: "reply", Body: raw(`{}`)}, {To: domain.ToNoOne, Type: "x.y", Body: raw(`{}`)}}}}
	}
	before, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	h := head(t, s, s1ID, one.ID)
	assert.True(t, domain.HasCode(s.CommitStep(ctx, step(1, c.Agent.Epoch-1), T0()), domain.CodeStaleEpoch))
	assert.True(t, domain.HasCode(s.CommitStep(ctx, step(2, c.Agent.Epoch), T0()), domain.CodeStepOrder))
	if ff, ok := s.(interface{ FailNextCommit(error) }); ok {
		ff.FailNextCommit(domain.Unavailable("injected", nil))
		require.Error(t, s.CommitStep(ctx, step(1, c.Agent.Epoch), T0()))
	}
	after, err := s.LedgerSince(ctx, s1ID, 0, 1000)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "nothing written")
	assert.Equal(t, h, head(t, s, s1ID, one.ID))
	_, err = s.GetAgent(ctx, sp.Spawn.Agent.ID)
	assert.True(t, domain.HasCode(err, "not_found"), "no child: %v", err)
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Empty(t, ses.Labels["k"])
	require.NoError(t, s.CommitStep(ctx, step(1, c.Agent.Epoch), T0()), "the same step commits once the fence allows")
}

// testStepSelfTerminateIsOne: an actor that ends itself commits closing
// with a terminate it sends itself (its reason, resolved, the one its
// final turn and the session's outcome read); the commit's transition to
// closing adds no second terminate of the kernel's, so the actor's ledger
// holds one.
func testStepSelfTerminateIsOne(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "quit", T0())
	self := domain.MessageSend(domain.Message{ID: id("t"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindTerminate,
		Payload: raw(`{"reason":"resolved"}`), DeliverAt: T0(), CreatedAt: T0()})
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentClosing, Done: true, Send: []domain.Send{self}}}, T0()))
	got, err := s.GetAgent(ctx, one.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, got.Status)
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var terms []string
	for _, e := range all {
		if e.Entry == "message" && e.ToAgent == one.ID && e.Kind == string(domain.KindTerminate) {
			var p struct {
				Reason string `json:"reason"`
			}
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			terms = append(terms, p.Reason)
		}
	}
	assert.Equal(t, []string{domain.EndReasonResolved}, terms, "one terminate, its own")
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Len(t, onlyKind(due, domain.KindTerminate), 1, "due for its final turn")
}
