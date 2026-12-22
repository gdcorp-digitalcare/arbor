package coordtest

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Deleting a session (docs/2026-10-04-design-catalog.md 5e): DeleteSession removes a
// closed session and every row it owns, and nothing of any other session.
// After it, every read of the session answers as for a session that never
// existed.

// richSession is a session in partition with a bit of everything a session
// owns: a creator and a second participant, a binding between its roots, a
// turn that spawned a child (a step, a kernel fact, an outbox entry, the
// spawn's binding) and the child's first turn, a timer not yet due, and a fact written outside any
// step. Its agents: the two roots and the child.
func richSession(t *testing.T, s SessionsStore, sessionID, partition string) (forest, []string) {
	t.Helper()
	ctx := context.Background()
	f := newForest(sessionID)
	f.session.Partition = partition
	f.session.Participants = []domain.Participant{{ID: "p1", Role: "customer", Subject: domain.SessionTokenSubject(sessionID),
		Audience: domain.AudienceAnonymous, JoinedAt: T0()}}
	tap := domain.Binding{ID: id("bind"), Session: sessionID, Source: domain.BindingSource{Kind: domain.BindActor, Actor: f.one.ID},
		Target: domain.BindingTarget{Actor: f.two.ID}, Types: []string{"reply"}, Made: domain.MadeByDefinition}
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, []domain.Binding{tap}))
	_, err := s.JoinParticipant(ctx, sessionID, staff("staff-"+sessionID, T0()), 0)
	require.NoError(t, err)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())

	now := T0().Add(time.Minute)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "hi", now), now)
	require.NoError(t, err)
	_, _, err = s.InsertMessage(ctx, userMsg(f, one, "later", T0().Add(48*time.Hour)), now) // a timer, never due before the close
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: sessionID, ParentID: one.ID, DefinitionURN: "care:researcher:1",
		Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: now.Add(time.Hour), CreatedAt: now}
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[{"type":"message","text":"on it"}]`), Consumed: seqs(c.Due), Meter: domain.Meter{domain.CounterCostMicros: 10},
		Send: []domain.Send{
			domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: sessionID, ToAgent: child.ID, FromAgent: one.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: now, CreatedAt: now}),
			domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventGuardrailWarn, Payload: raw(`{"tool":"x"}`)}),
			domain.OutboxSend(domain.OutboxEvent{AgentID: one.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"text":"on it"}`)}),
		}, Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	bootAgent(t, s, got, now)
	require.NoError(t, s.AppendEvents(ctx, sessionID, []domain.LedgerEvent{{Kind: domain.LedgerEventModuleFailed, Payload: raw(`{"module":"m","call":"session_closed","error":"x"}`)}}, now))
	return f, []string{f.one.ID, f.two.ID, child.ID}
}

// closeSession kills every root of the session at now, which closes it.
func closeSession(t *testing.T, s SessionsStore, sessionID string, now time.Time) {
	t.Helper()
	ctx := context.Background()
	agents, err := s.ListAgents(ctx, sessionID)
	require.NoError(t, err)
	for _, a := range agents {
		if a.ParentID == "" {
			_, err := s.KillSubtree(ctx, a.ID, now)
			require.NoError(t, err)
		}
	}
	ses, err := s.GetSession(ctx, sessionID)
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, ses.Status)
}

// sessionView is everything the kernel's reads say of one session and its
// agents.
type sessionView struct {
	Session  domain.Session
	Agents   []domain.Agent
	Ledger   []domain.LedgerEntry
	Events   []domain.LedgerEntry
	Steps    []domain.TurnStep
	Bindings []domain.Binding
	Outside  []domain.OutsideEntry
	Own      map[string][]domain.ActorEntry
}

func sessionViewOf(t *testing.T, s SessionsStore, sessionID string) sessionView {
	t.Helper()
	ctx := context.Background()
	var v sessionView
	var err error
	v.Session, err = s.GetSession(ctx, sessionID)
	require.NoError(t, err)
	v.Agents, err = s.ListAgents(ctx, sessionID)
	require.NoError(t, err)
	v.Ledger, err = s.LedgerSince(ctx, sessionID, 0, 0)
	require.NoError(t, err)
	v.Events, err = s.LedgerEvents(ctx, sessionID, nil, 0, 0)
	require.NoError(t, err)
	whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sessionID}, Steps: true})
	require.NoError(t, err)
	v.Steps = whole.Steps
	v.Bindings, err = s.ListBindings(ctx, sessionID)
	require.NoError(t, err)
	v.Outside, err = s.OutsideSince(ctx, sessionID, 0, 0)
	require.NoError(t, err)
	v.Own = map[string][]domain.ActorEntry{}
	for _, a := range v.Agents {
		v.Own[a.ID], err = s.ActorLedger(ctx, sessionID, a.ID, 0, 0, false)
		require.NoError(t, err)
	}
	return v
}

// outcome is a read's answer reduced to what a deleted session and one that
// never existed must share: how many rows, and the error code.
type outcome struct {
	Rows int
	Code string
}

func outcomeOf(n int, err error) outcome {
	if err != nil {
		return outcome{Code: domain.As(err).Code}
	}
	return outcome{Rows: n}
}

// readsOf is every read of a session and its agents as outcomes.
func readsOf(t *testing.T, s SessionsStore, sessionID string, agents []string) map[string]outcome {
	t.Helper()
	ctx := context.Background()
	out := map[string]outcome{}
	_, err := s.GetSession(ctx, sessionID)
	out["GetSession"] = outcomeOf(0, err)
	as, err := s.ListAgents(ctx, sessionID)
	out["ListAgents"] = outcomeOf(len(as), err)
	l, err := s.LedgerSince(ctx, sessionID, 0, 0)
	out["LedgerSince"] = outcomeOf(len(l), err)
	ev, err := s.LedgerEvents(ctx, sessionID, nil, 0, 0)
	out["LedgerEvents"] = outcomeOf(len(ev), err)
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sessionID}, Steps: true})
	out["SessionSnapshot"] = outcomeOf(len(snap.Steps), err)
	bs, err := s.ListBindings(ctx, sessionID)
	out["ListBindings"] = outcomeOf(len(bs), err)
	os, err := s.OutsideSince(ctx, sessionID, 0, 0)
	out["OutsideSince"] = outcomeOf(len(os), err)
	for i, a := range agents {
		key := func(op string) string { return op + "/" + string(rune('a'+i)) }
		_, err := s.GetAgent(ctx, a)
		out[key("GetAgent")] = outcomeOf(0, err)
		due, err := s.PeekDue(ctx, a, T0().Add(100*time.Hour))
		out[key("PeekDue")] = outcomeOf(len(due), err)
		for epoch := int64(1); epoch <= 3; epoch++ {
			steps, err := s.LoadSteps(ctx, a, epoch)
			out[key("LoadSteps")+string(rune('0'+epoch))] = outcomeOf(len(steps), err)
		}
		own, err := s.ActorLedger(ctx, sessionID, a, 0, 0, false)
		out[key("ActorLedger")] = outcomeOf(len(own), err)
	}
	return out
}

func sessionIDs(ss []domain.Session) []string {
	out := make([]string, 0, len(ss))
	for _, x := range ss {
		out = append(out, x.ID)
	}
	return out
}

// A closed session's delete removes every row it owns: every read answers
// as for a session (and agents) that never existed, it leaves the
// listings and its partition's count, and another session of the same
// partition is exactly as it was.
func testDeleteSession(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	_, gone := richSession(t, s, s1ID, "ashfall")
	richSession(t, s, s2ID, "ashfall")
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	other := sessionViewOf(t, s, s2ID)
	require.NotEmpty(t, sessionViewOf(t, s, s1ID).Own[gone[2]], "the child has a ledger of its own")

	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	assert.True(t, deleted)

	never := readsOf(t, s, "never", []string{"never-a", "never-b", "never-c"})
	assert.Equal(t, never, readsOf(t, s, s1ID, gone), "every read answers as for a session that never existed")
	_, err = s.GetSession(ctx, s1ID)
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)

	found, err := s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, []string{s2ID}, sessionIDs(found))
	found, err = s.FindSessions(ctx, domain.SessionFilter{Participant: domain.SessionTokenSubject(s1ID)})
	require.NoError(t, err)
	assert.Empty(t, found, "its participants went with it")
	found, err = s.FindSessions(ctx, domain.SessionFilter{Participant: "staff-s1"})
	require.NoError(t, err)
	assert.Empty(t, found)
	parts, err := s.ListPartitions(ctx, "care")
	require.NoError(t, err)
	require.Len(t, parts, 1)
	assert.Equal(t, 1, parts[0].Sessions, "the partition counts the session that is left")

	assert.Equal(t, other, sessionViewOf(t, s, s2ID), "the other session of the partition is untouched")
}

// A session that is not closed is refused (running, or closing while its
// agents run their final turns), and nothing is removed.
func testDeleteSessionRefusedWhileOpen(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	richSession(t, s, s1ID, "")
	before := sessionViewOf(t, s, s1ID)
	deleted, err := s.DeleteSession(ctx, s1ID)
	assert.True(t, domain.HasCode(err, domain.CodeSessionOpen), "running: %v", err)
	assert.False(t, deleted)
	assert.Equal(t, before, sessionViewOf(t, s, s1ID), "nothing removed")

	_, err = s.TerminateSession(ctx, s1ID, T0().Add(time.Hour))
	require.NoError(t, err)
	closing := sessionViewOf(t, s, s1ID)
	require.Equal(t, domain.SessionClosing, closing.Session.Status)
	_, err = s.DeleteSession(ctx, s1ID)
	assert.True(t, domain.HasCode(err, domain.CodeSessionOpen), "closing: %v", err)
	assert.Contains(t, domain.As(err).Reason, "terminate it first")
	assert.Equal(t, closing, sessionViewOf(t, s, s1ID), "nothing removed")
}

// A second delete, and a delete of a session that never existed, are
// no-ops: deleted is false and there is no error.
func testDeleteSessionIdempotent(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	richSession(t, s, s1ID, "")
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	assert.True(t, deleted)
	deleted, err = s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	assert.False(t, deleted, "a second call deletes nothing")
	deleted, err = s.DeleteSession(ctx, "never")
	require.NoError(t, err)
	assert.False(t, deleted)
}

// A cancelled call is refused as unavailable (retryable) and removes
// nothing; the same call under a live context deletes.
func testDeleteSessionCancelled(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	richSession(t, s, s1ID, "")
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	before := sessionViewOf(t, s, s1ID)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.DeleteSession(dead, s1ID)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assert.Equal(t, before, sessionViewOf(t, s, s1ID), "nothing removed")
	deleted, err := s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	assert.True(t, deleted)
}

// A fork and its origin are separate sessions: deleting a fork leaves the
// origin whole (its fork fact too), and deleting the origin leaves a fork
// whole, its rows' origin positions and its ForkedFrom as they were; the
// origin ForkedFrom names reads not_found.
func testDeleteSessionForks(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	fx := buildForkFixture(t, s, s1ID)
	cmd, _ := fx.forkCmd(fx.at)
	kept, err := s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	cmd2, _ := fx.forkCmd(fx.at)
	dropped, err := s.ForkSession(ctx, cmd2, T0().Add(time.Hour))
	require.NoError(t, err)

	origin := sessionViewOf(t, s, s1ID)
	fork := sessionViewOf(t, s, kept.ID)
	hasOrigin := false
	for _, e := range fork.Ledger {
		hasOrigin = hasOrigin || e.OriginPos != 0
	}
	require.True(t, hasOrigin, "the fork's rows carry their origin positions")

	closeSession(t, s, dropped.ID, T0().Add(2*time.Hour))
	deleted, err := s.DeleteSession(ctx, dropped.ID)
	require.NoError(t, err)
	require.True(t, deleted)
	assert.Equal(t, origin, sessionViewOf(t, s, s1ID), "deleting a fork leaves its origin whole, fork facts and all")
	assert.Equal(t, fork, sessionViewOf(t, s, kept.ID), "and its sibling")

	closeSession(t, s, s1ID, T0().Add(3*time.Hour))
	deleted, err = s.DeleteSession(ctx, s1ID)
	require.NoError(t, err)
	require.True(t, deleted)
	after := sessionViewOf(t, s, kept.ID)
	assert.Equal(t, fork, after, "deleting the origin leaves the fork whole, its origin positions too")
	require.NotNil(t, after.Session.ForkedFrom)
	assert.Equal(t, s1ID, after.Session.ForkedFrom.Session, "a fork keeps the record of where it came from")
	_, err = s.GetSession(ctx, after.Session.ForkedFrom.Session)
	assert.True(t, domain.HasCode(err, "not_found.session"), "the origin it names is gone: %v", err)
}

// FindSessions with ClosedBefore keeps the sessions closed before it (the
// retention sweep's question); a session not closed never matches.
func testFindSessionsClosedBefore(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	createForest(t, s, s1ID)
	createForest(t, s, s2ID)
	createForest(t, s, s3ID)
	closeSession(t, s, s1ID, T0().Add(time.Hour))
	closeSession(t, s, s2ID, T0().Add(3*time.Hour))
	got, err := s.FindSessions(ctx, domain.SessionFilter{ClosedBefore: T0().Add(2 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, []string{s1ID}, sessionIDs(got))
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "care", ClosedBefore: T0().Add(3 * time.Hour)})
	require.NoError(t, err)
	assert.Equal(t, []string{s1ID}, sessionIDs(got), "before, not at")
	got, err = s.FindSessions(ctx, domain.SessionFilter{ClosedBefore: T0().Add(4 * time.Hour)})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{s1ID, s2ID}, sessionIDs(got), "s3 runs: never")
	got, err = s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	assert.Len(t, got, 3, "zero: any")
}

// ClosedRichSession makes a closed session that owns a row in every kernel
// table (two forks of it too, so a fork's origin positions and write ends
// are recorded: one at its last row, one at the end of the write before its
// last consumption, so the fork has the message unconsumed)
// and returns their ids: for a store's own test that, after deleting them
// all, no row is left behind in a table the interface cannot see into.
func ClosedRichSession(t *testing.T, s domain.CoordinationStore) []string {
	t.Helper()
	ctx := context.Background()
	rich := sid("care", "rich")
	_, _ = richSession(t, s, rich, "ashfall")
	all, err := s.LedgerSince(ctx, rich, 0, 0)
	require.NoError(t, err)
	agents, err := s.ListAgents(ctx, rich)
	require.NoError(t, err)
	binds, err := s.ListBindings(ctx, rich)
	require.NoError(t, err)
	fork := func(newID string, at int64) string {
		ids := map[string]string{}
		for _, a := range agents {
			ids[a.ID] = id("f" + a.ID)
		}
		bids := map[string]string{}
		for _, b := range binds {
			bids[b.ID] = id("f" + b.ID)
		}
		f, err := s.ForkSession(ctx, domain.ForkCmd{From: rich, At: at, NewID: newID, AgentIDs: ids, BindingIDs: bids, By: "op-1"}, T0().Add(time.Hour))
		require.NoError(t, err)
		return f.ID
	}
	var consumed, before int64
	for _, e := range all {
		if e.Entry == "processed" {
			consumed = e.Pos
		}
	}
	require.NotZero(t, consumed, "the fixture consumes a message")
	for _, e := range all {
		if e.ForkPoint && e.Pos < consumed {
			before = e.Pos // the end of the last write before the consuming commit
		}
	}
	require.NotZero(t, before)
	forks := []string{fork(beside(rich, "rich-fork"), all[len(all)-1].Pos), fork(beside(rich, "rich-mid"), before)}
	closeSession(t, s, rich, T0().Add(2*time.Hour))
	for _, f := range forks {
		closeSession(t, s, f, T0().Add(2*time.Hour))
	}
	return append([]string{rich}, forks...)
}

// The listing's cursor is a keyset on (created_at, id), the order the
// listing reads in (newest first, then by id, descending): paged one at a
// time, three sessions created at the same instant and one after come back
// each once, in that order, and a page past the last is empty. A session
// created after the first page was read does not shift the pages after it.
func testFindSessionsPagesByKeyset(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	for _, sid := range []string{s1ID, s2ID, s3ID} {
		createForest(t, s, sid)
	}
	later := newForest(s4ID)
	later.session.CreatedAt = T0().Add(time.Minute)
	require.NoError(t, s.CreateSession(ctx, later.session, []domain.Agent{later.one, later.two},
		[]domain.Message{boot(later, later.one), boot(later, later.two)}, nil))
	all, err := s.FindSessions(ctx, domain.SessionFilter{App: "care"})
	require.NoError(t, err)
	require.Len(t, all, 4)
	want := sessionIDs(all)
	same := []string{s1ID, s2ID, s3ID}
	sort.Sort(sort.Reverse(sort.StringSlice(same)))
	assert.Equal(t, append([]string{s4ID}, same...), want, "newest first, then by id, descending")

	var got []string
	var after *domain.SessionCursor
	for i := 0; i < 6; i++ {
		page, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Limit: 1, After: after})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		require.Len(t, page, 1)
		got = append(got, page[0].ID)
		c := domain.CursorOf(page[0])
		after = &c
		if i == 0 {
			// a session created after the first page: newer than the
			// cursor, never on a later page
			newer := newForest(s5ID)
			newer.session.CreatedAt = T0().Add(time.Hour)
			require.NoError(t, s.CreateSession(ctx, newer.session, []domain.Agent{newer.one, newer.two},
				[]domain.Message{boot(newer, newer.one), boot(newer, newer.two)}, nil))
		}
	}
	assert.Equal(t, want, got, "every session once, in the listing's order")
	page, err := s.FindSessions(ctx, domain.SessionFilter{App: "care", Limit: 2, After: &domain.SessionCursor{CreatedAt: T0(), ID: same[0]}})
	require.NoError(t, err)
	assert.Equal(t, same[1:], sessionIDs(page), "a cursor at one of the instant's sessions continues with the ones after it by id")
}
