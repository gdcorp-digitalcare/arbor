package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step's withdrawals (Step.Withdraw, the fifth thing a step commits): a
// pending message the actor sent itself, taken back in the commit, never
// delivered; its row stays in the record, read as withdrawn, not consumed.

var withdrawScenarios = map[string]func(*testing.T, StepsStore){
	"WithdrawAPendingTimer":                   testWithdrawPending,
	"WithdrawADueTimerBeforeItsClaim":         testWithdrawDue,
	"WithdrawWhatIsConsumedOrUnknown":         testWithdrawConsumedOrUnknown,
	"WithdrawAnotherActorsMessageIsRefused":   testWithdrawNotItsOwn,
	"WithdrawAndSendInOneCommit":              testWithdrawAndSend,
	"WithdrawInARefusedCommitLeavesItPending": testWithdrawRefusedCommit,
	"WithdrawRepeatedIsTheSame":               testWithdrawRepeated,
	"WithdrawRefusalNamesTheFirstNamed":       testWithdrawRefusalNamesTheFirstNamed,
	"WithdrawAndConsumeTouchOnlyTheirSession": testWithdrawAndConsumeTouchOnlyTheirSession,
	"WithdrawThroughAForkAndAnImport":         testWithdrawFork,
}

// setTimer commits step n of claim c of a: a self-send due at at, id wid.
func setTimer(t *testing.T, s StepsStore, a domain.Agent, c domain.Claim, n int, wid string, at, now time.Time, consumed ...int64) {
	t.Helper()
	require.NoError(t, s.CommitStep(context.Background(), domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: n, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: consumed, Send: []domain.Send{{To: domain.Address(a.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"call_timeout"}`), At: at, ID: wid}}}}, now))
}

// rowsOfEntry is the ledger entries of kind entry.
func rowsOfEntry(es []domain.LedgerEntry, entry string) []domain.LedgerEntry {
	var out []domain.LedgerEntry
	for _, e := range es {
		if e.Entry == entry {
			out = append(out, e)
		}
	}
	return out
}

// messageSeq is the seq of the message row of id wid in sessionID's ledger.
func messageSeq(t *testing.T, s StepsStore, sessionID, wid string, at time.Time) int64 {
	t.Helper()
	all, err := s.LedgerSince(context.Background(), sessionID, 0, 0)
	require.NoError(t, err)
	for _, e := range rowsOfEntry(all, "message") {
		if e.DeliverAt != nil && e.DeliverAt.Equal(at) {
			return e.Seq
		}
	}
	t.Fatalf("no message %s due at %s", wid, at)
	return 0
}

// testWithdrawPending: a timer withdrawn before its time is never
// delivered; its message row stays, a withdrawn row follows the step's own
// at a position of the commit, and the actor's own ledger indexes it as
// withdrawn, never as received.
func testWithdrawPending(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	at := T0().Add(10 * time.Minute)
	wid := id("wake")
	setTimer(t, s, one, c, 1, wid, at, T0(), seqs(c.Due)...)
	seq := messageSeq(t, s, s1ID, wid, at)
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid}, Done: true}}, T0().Add(time.Minute)))
	due, err := s.PeekDue(ctx, one.ID, at.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "never delivered")
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 0, at.Add(time.Hour))
	require.NoError(t, err)
	for _, cl := range claims {
		assert.NotEqual(t, one.ID, cl.Agent.ID, "no work left for it")
	}

	all, err := s.LedgerSince(ctx, s1ID, before[len(before)-1].Pos, 0)
	require.NoError(t, err)
	require.Len(t, all, 2, "the step, then its withdrawal")
	assert.Equal(t, domain.EntryStep, all[0].Entry)
	w := all[1]
	assert.Equal(t, domain.EntryWithdrawn, w.Entry)
	assert.Equal(t, seq, w.Seq, "the withdrawn message's seq")
	assert.Equal(t, string(domain.KindWake), w.Kind)
	assert.Equal(t, one.ID, w.FromAgent)
	assert.Equal(t, one.ID, w.ToAgent)
	assert.Equal(t, c.Agent.Epoch, w.Epoch)
	assert.True(t, w.At.Equal(T0().Add(time.Minute)), "when it was withdrawn: %s", w.At)
	assert.Greater(t, w.Pos, all[0].Pos)
	assert.Empty(t, rowsOfEntry(all, "processed"), "withdrawn is not consumed")
	whole, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var row int
	for _, e := range rowsOfEntry(whole, "message") {
		if e.Seq == seq {
			row++
		}
	}
	assert.Equal(t, 1, row, "its message row stays in the record")
	steps, err := s.LoadSteps(ctx, one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Empty(t, steps[1].Processed, "the step consumed nothing")

	own, err := s.ActorLedger(ctx, s1ID, one.ID, 0, 0, false)
	require.NoError(t, err)
	var withdrawn []domain.ActorEntry
	for _, e := range own {
		if e.Kind == domain.ActorWithdrawn {
			withdrawn = append(withdrawn, e)
		}
		if e.Kind == domain.ActorReceived {
			assert.NotEqual(t, seq, e.Seq, "never received")
		}
	}
	require.Len(t, withdrawn, 1)
	x := withdrawn[0]
	assert.Equal(t, domain.EntryWithdrawn, x.Entry)
	assert.Equal(t, w.Pos, x.Pos)
	assert.Equal(t, seq, x.Seq)
	assert.Equal(t, string(domain.KindWake), x.Type)
	assert.Equal(t, c.Agent.Epoch, x.Epoch)
	assert.Equal(t, 2, x.Step, "the withdrawing step's")
	assert.Equal(t, one.ID, x.From)
	assert.Equal(t, one.ID, x.To)
	assert.Equal(t, own[len(own)-1].Index, x.Index, "after the step's own row")
	assert.Equal(t, domain.ActorRecorded, own[len(own)-2].Kind)
}

// testWithdrawDue: a timer already due, not yet claimed, is withdrawn by a
// step of a turn another message woke: it is never handed out.
func testWithdrawDue(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	at := T0().Add(time.Minute)
	wid := id("wake")
	setTimer(t, s, one, c, 1, wid, at, T0(), seqs(c.Due)...)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	later := at.Add(time.Minute)
	ans, _, err := s.InsertMessage(ctx, userMsg(f, one, "the answer", later), later)
	require.NoError(t, err)
	c2, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, later)
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, c2.Due, 2, "the timer is due beside the answer")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{ans}, Withdraw: []string{wid}}}, later))
	due, err := s.PeekDue(ctx, one.ID, later.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "the due timer is gone with the answer's step")
	timer := messageSeq(t, s, s1ID, wid, at)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c2.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{timer}, Done: true}}, later)
	assert.True(t, domain.HasCode(err, domain.CodeNotConsumable), "a withdrawn message is not consumable: %v", err)
}

// testWithdrawConsumedOrUnknown: a message consumed already, or an id the
// session does not know (another session's among them), is no error and
// changes nothing: no withdrawn row.
func testWithdrawConsumedOrUnknown(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	g := createForest(t, s, s2ID)
	one := bootAgent(t, s, f.one, T0())
	other := bootAgent(t, s, g.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	at := T0().Add(time.Minute)
	wid := id("wake")
	setTimer(t, s, one, c, 1, wid, at, T0(), seqs(c.Due)...)
	timer := messageSeq(t, s, s1ID, wid, at)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{timer}}}, at))
	// another session's message of the same actor shape
	oc, _ := claimed(t, s, g, other, "elsewhere", T0())
	elsewhere := id("wake")
	setTimer(t, s, other, oc, 1, elsewhere, at.Add(time.Hour), T0(), seqs(oc.Due)...)

	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 3, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid, id("never-sent"), elsewhere}, Done: true}}, at))
	after, err := s.LedgerSince(ctx, s1ID, before[len(before)-1].Pos, 0)
	require.NoError(t, err)
	require.Len(t, after, 1, "the step alone")
	assert.Equal(t, domain.EntryStep, after[0].Entry)
	due, err := s.PeekDue(ctx, other.ID, at.Add(time.Hour))
	require.NoError(t, err)
	assert.Len(t, due, 1, "another session's message is not reached by an id")
}

// testWithdrawNotItsOwn: a message another actor sent (to it or anyone),
// and one it sent to another actor, are not its to withdraw: the commit is
// refused (conflict.not_withdrawable) and changes nothing.
func testWithdrawNotItsOwn(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	sp := childSpawn(one, T0())
	child := sp.Spawn.Agent
	c, _ := claimed(t, s, f, one, "hold", T0())
	later := T0().Add(time.Hour)
	toChild := id("later")
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Send: []domain.Send{sp,
			{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"text":"later"}`), At: later, ID: toChild}}}}, T0()))
	posted := userMsg(f, one, "from outside, later", later)
	_, _, err := s.InsertMessage(ctx, posted, T0())
	require.NoError(t, err)
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	for name, wid := range map[string]string{"addressed to another actor": toChild, "sent by someone else": posted.ID} {
		err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid}, State: raw(`{"x":1}`), Done: true}}, T0())
		assert.True(t, domain.HasCode(err, domain.CodeNotWithdrawable), "%s: %v", name, err)
		assert.False(t, domain.IsRetryable(err), name)
	}
	after, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, len(before), len(after), "nothing written")
	due, err := s.PeekDue(ctx, child.ID, later)
	require.NoError(t, err)
	assert.Len(t, due, 2, "the child's boot and its later message, both still there")
	due, err = s.PeekDue(ctx, one.ID, later)
	require.NoError(t, err)
	assert.Len(t, due, 1, "the post waits for its time")
}

// testWithdrawAndSend: a step withdraws its timer and sets a fresh one in
// the same commit (a debounce): the old one is gone, the new one comes due;
// the withdrawal's row lies between the step's and the new message's.
func testWithdrawAndSend(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	first, second := T0().Add(time.Minute), T0().Add(2*time.Minute)
	old, fresh := id("wake"), id("wake")
	setTimer(t, s, one, c, 1, old, first, T0(), seqs(c.Due)...)
	before, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{old}, Done: true,
			Send: []domain.Send{{To: domain.Address(one.ID), Type: string(domain.KindWake), Body: raw(`{"n":2}`), At: second, ID: fresh}}}}, T0()))
	after, err := s.LedgerSince(ctx, s1ID, before[len(before)-1].Pos, 0)
	require.NoError(t, err)
	var got []string
	for _, e := range after {
		got = append(got, e.Entry)
	}
	assert.Equal(t, []string{domain.EntryStep, domain.EntryWithdrawn, "message"}, got)
	due, err := s.PeekDue(ctx, one.ID, first)
	require.NoError(t, err)
	assert.Empty(t, due, "the old timer is gone")
	due, err = s.PeekDue(ctx, one.ID, second)
	require.NoError(t, err)
	require.Len(t, due, 1)
	assert.Equal(t, fresh, due[0].ID, "the fresh one comes due")
	own, err := s.ActorLedger(ctx, s1ID, one.ID, 0, 0, false)
	require.NoError(t, err)
	n := len(own)
	assert.Equal(t, []domain.ActorEntryKind{domain.ActorRecorded, domain.ActorWithdrawn, domain.ActorSent},
		[]domain.ActorEntryKind{own[n-3].Kind, own[n-2].Kind, own[n-1].Kind}, "recorded, withdrawn, sent")
}

// testWithdrawRefusedCommit: a commit refused for any reason (here a seq
// it may not consume, and a stale epoch) withdraws nothing.
func testWithdrawRefusedCommit(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	at := T0().Add(time.Minute)
	wid := id("wake")
	setTimer(t, s, one, c, 1, wid, at, T0(), seqs(c.Due)...)
	err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{999999}, Withdraw: []string{wid}, Done: true}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeNotConsumable), "%v", err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch - 1, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid}, Done: true}}, T0())
	assert.True(t, domain.HasCode(err, domain.CodeStaleEpoch), "%v", err)
	err = s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{""}, Done: true}}, T0())
	assert.True(t, domain.HasCode(err, "req.invalid"), "an empty id is a malformed commit: %v", err)
	due, err := s.PeekDue(ctx, one.ID, at)
	require.NoError(t, err)
	require.Len(t, due, 1, "still pending")
	assert.Equal(t, wid, due[0].ID)
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, rowsOfEntry(all, domain.EntryWithdrawn))
}

// testWithdrawRepeated: an id named twice in one commit is withdrawn once,
// and a later step that repeats the withdrawal (a retried step) changes
// nothing.
func testWithdrawRepeated(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	at := T0().Add(time.Minute)
	wid := id("wake")
	setTimer(t, s, one, c, 1, wid, at, T0(), seqs(c.Due)...)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid, wid}}}, T0()))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 3, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid}, Done: true}}, T0()))
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Len(t, rowsOfEntry(all, domain.EntryWithdrawn), 1, "withdrawn once")
	own, err := s.ActorLedger(ctx, s1ID, one.ID, 0, 0, false)
	require.NoError(t, err)
	n := 0
	for _, e := range own {
		if e.Kind == domain.ActorWithdrawn {
			n++
		}
	}
	assert.Equal(t, 1, n)
}

// testWithdrawFork: a fork taken before the withdrawal holds the timer, as
// the origin did then; a fork taken after it, and an import of the
// session's archive, read the withdrawal and hold no timer.
func testWithdrawFork(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	c, _ := claimed(t, s, f, one, "hold", T0())
	at := T0().Add(10 * time.Minute)
	wid := id("wake")
	setTimer(t, s, one, c, 1, wid, at, T0(), seqs(c.Due)...)
	set, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	beforeAt := set[len(set)-1].Pos
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Withdraw: []string{wid}, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	all, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	afterAt := all[len(all)-1].Pos

	fork := func(pos int64) (string, string) {
		binds, err := s.ListBindings(ctx, s1ID)
		require.NoError(t, err)
		bids := map[string]string{}
		for _, b := range binds {
			bids[b.ID] = id("fbind")
		}
		ids := map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo")}
		cmd := domain.ForkCmd{From: s1ID, At: pos, NewID: beside(s1ID, id("fork")), AgentIDs: ids, BindingIDs: bids, Params: raw(`{}`), By: "op-1"}
		_, err = s.ForkSession(ctx, cmd, T0().Add(time.Minute))
		require.NoError(t, err)
		return cmd.NewID, ids[f.one.ID]
	}
	early, earlyOne := fork(beforeAt)
	due, err := s.PeekDue(ctx, earlyOne, at)
	require.NoError(t, err)
	require.Len(t, due, 1, "a fork before the withdrawal still holds the timer")
	assert.Equal(t, domain.KindWake, due[0].Kind)
	el, err := s.LedgerSince(ctx, early, 0, 0)
	require.NoError(t, err)
	assert.Empty(t, rowsOfEntry(el, domain.EntryWithdrawn))

	late, lateOne := fork(afterAt)
	due, err = s.PeekDue(ctx, lateOne, at.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "a fork after it holds none")
	ll, err := s.LedgerSince(ctx, late, 0, 0)
	require.NoError(t, err)
	ws := rowsOfEntry(ll, domain.EntryWithdrawn)
	require.Len(t, ws, 1, "and reads the withdrawal")
	assert.Equal(t, lateOne, ws[0].ToAgent)
	own, err := s.ActorLedger(ctx, late, lateOne, 0, 0, false)
	require.NoError(t, err)
	kinds := map[domain.ActorEntryKind]int{}
	for _, e := range own {
		kinds[e.Kind]++
	}
	assert.Equal(t, 1, kinds[domain.ActorWithdrawn], "its own ledger indexes it")

	// the archive carries it, and an import keeps it withdrawn
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, Outside: true, Bindings: true})
	require.NoError(t, err)
	a := domain.Archive{Session: snap.Session, Head: snap.Head, Actors: snap.Agents, Bindings: snap.Bindings, Entries: snap.Entries, Outside: snap.Outside}
	for _, ag := range snap.Agents {
		own, err := s.ActorLedger(ctx, s1ID, ag.ID, 0, 0, false)
		require.NoError(t, err)
		a.Index = append(a.Index, domain.IndexRowsOf(ag.ID, own)...)
	}
	assert.Len(t, rowsOfEntry(a.Entries, domain.EntryWithdrawn), 1, "the archive's ledger holds the withdrawal")
	cmd := domain.ImportCmd{Archive: a, NewID: sid("imported", id("imp")), AgentIDs: map[string]string{}, BindingIDs: map[string]string{}, By: "op-1"}
	for _, ag := range a.Actors {
		cmd.AgentIDs[ag.ID] = beside(cmd.NewID, rawID("iag"))
	}
	for _, b := range a.Bindings {
		cmd.BindingIDs[b.ID] = beside(cmd.NewID, rawID("ibind"))
	}
	_, err = s.ImportSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	due, err = s.PeekDue(ctx, cmd.AgentIDs[f.one.ID], at.Add(time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "the import holds no timer")
	il, err := s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	require.Len(t, rowsOfEntry(il, domain.EntryWithdrawn), 1, "and reads the withdrawal")
	io, err := s.ActorLedger(ctx, cmd.NewID, cmd.AgentIDs[f.one.ID], 0, 0, false)
	require.NoError(t, err)
	n := 0
	for _, e := range io {
		if e.Kind == domain.ActorWithdrawn {
			n++
		}
	}
	assert.Equal(t, 1, n, "the import's own ledger indexes it")
}
