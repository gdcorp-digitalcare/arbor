package coordtest

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a session's close, its owed calls and its listings hold that the
// mutation triage of store/memory/coordination.go (2026-11-15) found no case
// asserting: which owed row a successor acknowledges, which sessions hold a
// partition, which root an outcome is written for and which terminate it
// names, what a filter and a page cut.

var lifecycleRowScenarios = map[string]func(*testing.T, SessionsStore){
	"AnAcknowledgedSuccessorLeavesEveryOtherOwedCall":            testAnAcknowledgedSuccessorLeavesEveryOtherOwedCall,
	"APurgedSessionKeepsTheSuccessorItOwes":                      testAPurgedSessionKeepsTheSuccessorItOwes,
	"APartitionIsHeldByASuccessorsOpenAndNotByAModulesCall":      testAPartitionIsHeldByASuccessorsOpenAndNotByAModulesCall,
	"AReplyThatLooksLikeAnOutcomeOwesNoSuccessor":                testAReplyThatLooksLikeAnOutcomeOwesNoSuccessor,
	"ACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason": testACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason,
	"FindSessionsKeepsWhatItIsNotAskedToFilter":                  testFindSessionsKeepsWhatItIsNotAskedToFilter,
	"ListPartitionsNamesTheNewestRunningSession":                 testListPartitionsNamesTheNewestRunningSession,
}

var ledgerRuleScenarios = map[string]func(*testing.T, LedgerStore){
	"LedgerReadsKeepToTheirLimits": testLedgerReadsKeepToTheirLimits,
}

// endingUsing is a forest in partition of app care, whose app uses two
// modules, whose root one may end the session; created and booted.
func endingUsing(t *testing.T, s SessionsStore, prefix, partition string, mode domain.PartitionMode, at time.Time) forest {
	t.Helper()
	f := partitionForest(id(prefix), partition, mode, at)
	f.session.Params = raw(usesParams)
	f.one.Granted = domain.RootGrants(f.one, domain.AgentDef{EndsSession: true})
	require.NoError(t, createIn(context.Background(), s, f))
	f.one = bootAgent(t, s, f.one, at)
	f.two = bootAgent(t, s, f.two, at)
	return f
}

// testAnAcknowledgedSuccessorLeavesEveryOtherOwedCall: the successor's create
// acknowledges the one owed row of its predecessor: another session's owed
// successor, and the module calls of the predecessor itself, stay; every owed
// call has an id of its own.
func testAnAcknowledgedSuccessorLeavesEveryOtherOwedCall(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	p1 := endingUsing(t, s, "su", "acme", domain.PartitionOne, T0())
	p2 := endingUsing(t, s, "su", "globex", domain.PartitionOne, T0())
	endWithSuccessor(t, s, p1, successorSpec, T0().Add(time.Minute))
	endWithSuccessor(t, s, p2, successorSpec, T0().Add(time.Minute))

	seen := map[int64]bool{}
	for _, c := range owedCalls(t, s, "") {
		assert.NotZero(t, c.ID, "the store gives every owed call an id: %+v", c)
		assert.False(t, seen[c.ID], "id %d belongs to one call", c.ID)
		seen[c.ID] = true
	}
	require.Len(t, owedCalls(t, s, p1.session.ID), 3, "the close's call for each module, and the successor's open")
	require.Len(t, successorCalls(t, s, p1.session.ID), 1)
	require.Len(t, successorCalls(t, s, p2.session.ID), 1)

	require.NoError(t, createIn(ctx, s, successorOf(p1, "sus", domain.PartitionOne, T0().Add(2*time.Minute))))
	assert.Empty(t, successorCalls(t, s, p1.session.ID), "the predecessor's open is acknowledged")
	assert.Len(t, successorCalls(t, s, p2.session.ID), 1, "another session's open is not")
	assert.Len(t, owedCalls(t, s, p1.session.ID), 2, "the predecessor's calls to the modules stay")
	assert.Len(t, owedCalls(t, s, p2.session.ID), 3)
}

// testAPurgedSessionKeepsTheSuccessorItOwes: the rows of a purged session go
// with it; the open of its successor, still owed, does not (its opener finds
// the session gone and gives up).
func testAPurgedSessionKeepsTheSuccessorItOwes(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	p := endingUsing(t, s, "sp", "acme", domain.PartitionOne, T0())
	endWithSuccessor(t, s, p, successorSpec, T0().Add(time.Minute))
	require.Len(t, owedCalls(t, s, p.session.ID), 3)
	deleted, err := s.DeleteSession(ctx, p.session.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	left := owedCalls(t, s, p.session.ID)
	var calls []string
	for _, c := range left {
		calls = append(calls, c.Call)
	}
	assert.Contains(t, calls, domain.KernelSessionSuccessor, "the successor's open outlives the rows")
	assert.NotContains(t, calls, domain.ModuleSessionClosed, "what the purge supersedes goes")
	assert.Contains(t, calls, domain.ModuleSessionDeleted)
}

// testAPartitionIsHeldByASuccessorsOpenAndNotByAModulesCall: a closed session
// still owes its modules a call and holds nothing: under one the next opens,
// under once the refusal is that the partition is closed, not that it is
// continued; only the open of a successor holds it.
func testAPartitionIsHeldByASuccessorsOpenAndNotByAModulesCall(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	p := endingUsing(t, s, "ph", "acme", domain.PartitionOne, T0())
	endWithSuccessor(t, s, p, "", T0().Add(time.Minute))
	require.NotEmpty(t, owedCalls(t, s, p.session.ID))
	require.Empty(t, successorCalls(t, s, p.session.ID))
	require.NoError(t, createIn(ctx, s, partitionForest(id("ph"), "acme", domain.PartitionOne, T0().Add(2*time.Minute))), "the closed session holds nothing")

	o := endingUsing(t, s, "po", "order-9", domain.PartitionOnce, T0())
	endWithSuccessor(t, s, o, "", T0().Add(time.Minute))
	require.NotEmpty(t, owedCalls(t, s, o.session.ID))
	refusedFor(t, createIn(ctx, s, partitionForest(id("po"), "order-9", domain.PartitionOnce, T0().Add(2*time.Minute))), domain.CodePartitionClosed, o.session.ID)
}

// endWithRows is endWithSuccessor with the rows its root writes beside the
// outcome: the root commits sends, then the final turns run.
func endWithRows(t *testing.T, s SessionsStore, f forest, now time.Time, sends ...domain.Send) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	all := append(append([]domain.Send(nil), sends...), domain.TerminateSend(f.two.ID),
		domain.MessageSend(domain.Message{ID: id("t"), SessionID: f.session.ID, ToAgent: f.one.ID, FromAgent: f.one.ID, Kind: domain.KindTerminate,
			Payload: raw(`{"reason":"resolved"}`), DeliverAt: now, CreatedAt: now}))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
		Status: domain.AgentClosing, Done: true, Send: all}}, now))
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	for _, a := range []domain.Agent{f.two, f.one} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
			Status: domain.AgentClosed, Done: true}}, now))
	}
	require.Equal(t, domain.SessionClosed, sessionRow(t, s, f.session.ID).Status)
}

// testAReplyThatLooksLikeAnOutcomeOwesNoSuccessor: the open a close owes is
// read from the session's outcome row alone, not from any row of the roots'
// outboxes that carries a successor in its body; and a session owes one open
// whatever the outcome rows it holds.
func testAReplyThatLooksLikeAnOutcomeOwesNoSuccessor(t *testing.T, s SessionsStore) {
	p := endingUsing(t, s, "sl", "acme", domain.PartitionOne, T0())
	endWithRows(t, s, p, T0().Add(time.Minute),
		out("reply", `{"successor":{"labels":{"chapter":"9"}}}`),
		domain.OutboxSend(domain.OutboxEvent{AgentID: p.one.ID, Kind: domain.KindOutcome, Payload: raw(`{"status":"succeeded","end_reason":"resolved"}`)}))
	assert.Empty(t, successorCalls(t, s, p.session.ID), "a reply that names a successor is no outcome")

	q := endingUsing(t, s, "sq", "globex", domain.PartitionOne, T0())
	endWithRows(t, s, q, T0().Add(time.Minute),
		domain.OutboxSend(domain.OutboxEvent{AgentID: q.one.ID, Kind: domain.KindOutcome, Payload: raw(`{"status":"succeeded","end_reason":"resolved","successor":{"labels":{"chapter":"1"}}}`)}),
		domain.OutboxSend(domain.OutboxEvent{AgentID: q.one.ID, Kind: domain.KindOutcome, Payload: raw(`{"status":"succeeded","end_reason":"resolved","successor":{"labels":{"chapter":"2"}}}`)}))
	owed := successorCalls(t, s, q.session.ID)
	assert.Len(t, owed, 1, "one open for the one session")
}

// testACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason: a session
// that names no entry root is ended in the name of its first root, by
// creation, of its own (neither another session's nor a child's, whenever
// they were created), and the reason it ended is the first terminate that
// root heard.
func testACloseWithoutAnEntryRootNamesTheFirstRootAndTheFirstReason(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	other := createForest(t, s, id("ses")) // its actors were created first
	a := newForest(id("ses"))
	a.session.EntryAgent = ""
	a.session.Grants = nil
	a.one.CreatedAt, a.two.CreatedAt = T0().Add(5*time.Minute), T0().Add(6*time.Minute)
	require.NoError(t, createBare(s, a))
	two := bootAgent(t, s, a.two, T0())
	one := bootAgent(t, s, a.one, T0())
	_ = other

	// a child of the second root, created before either root
	c, ok, err := s.ClaimAgent(ctx, two.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: a.session.ID, ParentID: two.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0().Add(time.Minute)}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: two.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
		Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: a.session.ID, ToAgent: child.ID, FromAgent: two.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, two.ID, c.Agent.Epoch))

	// the first terminate the first root hears, then the session's own
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("t"), SessionID: a.session.ID, ToAgent: one.ID, Kind: domain.KindTerminate,
		Payload: raw(`{"reason":"max_lifetime"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	_, err = s.TerminateSession(ctx, a.session.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	for _, id := range []string{child.ID, two.ID, one.ID} {
		c, ok, err := s.ClaimAgent(ctx, id, nodeA, ttl, T0().Add(time.Hour))
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: id, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due),
			Status: domain.AgentClosed, Done: true}}, T0().Add(time.Hour)))
	}
	got := sessionRow(t, s, a.session.ID)
	require.Equal(t, domain.SessionClosed, got.Status)
	require.NotNil(t, got.Outcome, "the close writes an outcome")
	assert.Equal(t, domain.EndReasonMaxLifetime, got.Outcome.EndReason, "the first terminate the first root heard")
	rows, err := s.LedgerSince(ctx, a.session.ID, 0, 0)
	require.NoError(t, err)
	var outcomes []domain.LedgerEntry
	for _, e := range rowsOfEntry(rows, "outbox") {
		if e.Kind == domain.KindOutcome {
			outcomes = append(outcomes, e)
		}
	}
	require.Len(t, outcomes, 1)
	assert.Equal(t, one.ID, outcomes[0].FromAgent, "written in the first root's name")
}

// testFindSessionsKeepsWhatItIsNotAskedToFilter: a listing that names an app
// alone keeps the sessions that carry an external id; one that names the id
// finds that session alone.
func testFindSessionsKeepsWhatItIsNotAskedToFilter(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	a := newForest(id("ses"))
	a.session.ExternalID = "ext-1"
	b := newForest(id("ses"))
	require.NoError(t, createBare(s, a))
	require.NoError(t, createBare(s, b))
	all, err := s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Len(t, all, 2, "a session with an external id is listed by its app")
	one, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", ExternalID: "ext-1"})
	require.NoError(t, err)
	require.Len(t, one, 1)
	assert.Equal(t, a.session.ID, one[0].ID)
	none, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", ExternalID: "ext-2"})
	require.NoError(t, err)
	assert.Empty(t, none)
}

// testListPartitionsNamesTheNewestRunningSession: the running session a
// partition names is the newest by creation, then by id, of the sessions that
// are neither a fork nor a replay.
func testListPartitionsNamesTheNewestRunningSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	old := partitionForest(id("lp"), "acme", domain.PartitionMany, T0().Add(-time.Minute))
	require.NoError(t, createIn(ctx, s, old))
	want := ""
	for i := 0; i < 8; i++ { // created at one instant: the greater id is the newest
		tie := partitionForest(fmt.Sprintf("lp-tie-%d", (i*5)%8), "acme", domain.PartitionMany, T0())
		require.NoError(t, createIn(ctx, s, tie))
		want = max(want, tie.session.ID)
	}
	at := lastPos(t, s, old.session.ID)
	fork, err := s.ForkSession(ctx, domain.ForkCmd{From: old.session.ID, At: at, NewID: beside(old.session.ID, id("fork")),
		AgentIDs: map[string]string{old.one.ID: beside(old.session.ID, rawID("f1")), old.two.ID: beside(old.session.ID, rawID("f2"))}, By: "op-1"}, T0().Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, domain.SessionRunning, fork.Status)
	replay := partitionForest(id("lp"), "acme", domain.PartitionMany, T0().Add(2*time.Hour))
	replay.session.Kind = domain.SessionReplay
	require.NoError(t, createIn(ctx, s, replay))

	parts, err := s.ListPartitions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, parts, 1)
	assert.Equal(t, 11, parts[0].Sessions)
	assert.Equal(t, 11, parts[0].Running)
	assert.Equal(t, want, parts[0].RunningSession, "the newest of the live ones that are not copies; a tie is the greater id")
}

// testLedgerReadsKeepToTheirLimits: a limit of one is a page of one, an
// actor's ledger too, forward and back; a position before the first reads
// what the first does.
func testLedgerReadsKeepToTheirLimits(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, id("ses"))
	one := bootAgent(t, s, f.one, T0())
	emit(t, s, one, T0(), out("reply", `{"n":1}`), fact("x.y", `{}`), fact("x.z", `{}`))
	emit(t, s, one, T0(), out("reply", `{"n":2}`))

	all, err := s.LedgerSince(ctx, f.session.ID, 0, 0)
	require.NoError(t, err)
	require.Greater(t, len(all), 4)
	page, err := s.LedgerSince(ctx, f.session.ID, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, all[:1], page, "a page of one")
	whole, err := s.LedgerSince(ctx, f.session.ID, 0, len(all))
	require.NoError(t, err)
	assert.Equal(t, all, whole, "a page that is the ledger")
	before, err := s.LedgerSince(ctx, f.session.ID, -1, 0)
	require.NoError(t, err)
	assert.Equal(t, all, before, "a position before the first is the first")

	events, err := s.LedgerEvents(ctx, f.session.ID, nil, 0, 0)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(events), 2)
	onePage, err := s.LedgerEvents(ctx, f.session.ID, nil, 0, 1)
	require.NoError(t, err)
	assert.Equal(t, events[:1], onePage, "a page of one event")

	own, err := s.ActorLedger(ctx, f.session.ID, one.ID, 0, 0, false)
	require.NoError(t, err)
	require.Greater(t, len(own), 2)
	fwd, err := s.ActorLedger(ctx, f.session.ID, one.ID, 0, 1, false)
	require.NoError(t, err)
	require.Len(t, fwd, 1, "forward, a page of one")
	assert.Equal(t, own[0].Index, fwd[0].Index)
	back, err := s.ActorLedger(ctx, f.session.ID, one.ID, 0, 1, true)
	require.NoError(t, err)
	require.Len(t, back, 1, "back, a page of one")
	assert.Equal(t, own[len(own)-1].Index, back[0].Index)
}
