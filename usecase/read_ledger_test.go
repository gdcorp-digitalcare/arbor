package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// raceStore wraps a CoordinationStore and, the first time ReadLedger.Do
// reads the session (SessionSnapshot, the one read it makes), fires commit
// once, in the middle of that read, before its result is handed back:
// through the store's hook between its reads (BetweenSnapshotReads) when it
// has one, after the read otherwise. This is the race that two CI flakes
// came from when the read was four store calls: a step commit (one event
// plus the agent's state, atomic in Postgres's commit_step proc) landing
// between the calls. The memory store's read holds its lock, so the commit
// lands after the read and before the result is returned.
type raceStore struct {
	domain.CoordinationStore
	mu     sync.Mutex
	fired  bool
	commit func() error
}

// start starts the commit once and returns a channel closed when it is done
// (nil once it has fired).
func (r *raceStore) start() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.fired {
		return nil
	}
	r.fired = true
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := r.commit(); err != nil {
			panic(err) // test setup failure, not the thing under test
		}
	}()
	return done
}

func (r *raceStore) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	var done <-chan struct{}
	if h, ok := r.CoordinationStore.(interface {
		BetweenSnapshotReads(func() <-chan struct{})
	}); ok {
		h.BetweenSnapshotReads(func() <-chan struct{} {
			if done == nil {
				done = r.start()
			}
			return done
		})
	}
	res, err := r.CoordinationStore.SessionSnapshot(ctx, q)
	if done == nil {
		done = r.start()
	}
	if done != nil {
		<-done
	}
	return res, err
}

// TestReadLedger_EntryNeverOutrunsItsAgent guards the CI flake on
// e2e scenario 08-guarded (a GitHub-runner Postgres run): once, the ledger
// read showed an approval_requested event while the front agent's own
// Approval was still null. ReadLedger.Do read agents and ledger entries
// with two separate store calls, with no shared snapshot; a step commit
// (which writes a ledger event and the agent's state atomically) landing
// between those two calls could make one call's answer older than the
// other's. It reads them in one snapshot now. The invariant this guards: anything a returned entry implies
// about an agent (here, that an approval_requested event implies
// state.approval is set) must be visible on the agent row the same read
// returns — an entry may lag the agent snapshot, never lead it.
func TestReadLedger_EntryNeverOutrunsItsAgent(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	ctx := context.Background()

	commit := func() error {
		c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
		if err != nil {
			return err
		}
		if !ok {
			t.Fatal("claim lost the race in test setup")
		}
		payload, err := json.Marshal(map[string]any{"call_id": "c1", "tool": "wipe"})
		if err != nil {
			return err
		}
		if err := coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), State: domain.WithApproval(json.RawMessage(`{}`), &domain.ApprovalState{CallID: "c1", Tool: "wipe", RequestedAt: e.clock.Now()}), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventApprovalRequested, Payload: payload})}, Done: true}}, e.clock.Now()); err != nil {
			return err
		}
		return e.coord.ReleaseLease(ctx, one, c.Agent.Epoch)
	}
	rs := &raceStore{CoordinationStore: e.coord, commit: commit}

	res, err := call(as(employee), rs, created.Session.ID, "", usecase.ReadLedger{Coord: rs}.Do, usecase.ReadLedgerQuery{})
	require.NoError(t, err)
	require.True(t, rs.fired, "the race must have fired during the read for this test to say anything")

	hasApprovalEvent := false
	for _, en := range res.Entries {
		if en.Entry == "event" && en.Kind == domain.LedgerEventApprovalRequested {
			hasApprovalEvent = true
		}
	}
	var agent domain.Agent
	found := false
	for _, a := range res.Agents {
		if a.ID == one {
			agent, found = a, true
		}
	}
	require.True(t, found, "the front agent is always in the agents list")
	_, agentHasApproval := domain.ApprovalOf(agent.State)

	if hasApprovalEvent {
		assert.True(t, agentHasApproval, "the ledger shows approval_requested but the agent's own state does not carry the approval yet")
	}
}

// TestReadLedger_StepNeverOutrunsItsEntries guards a second CI flake on e2e
// scenario 08-guarded (a GitHub-runner Postgres run, 2026-10-05): the read
// showed a step carrying its loop.approval_requested note while the outbox
// row and the event the same commit wrote were missing. Entries and steps
// were two store calls with no shared snapshot, and since the loop's notes
// ride on the step, a commit landing between the calls made the steps
// newer than the entries; they are one snapshot now. The invariant: a returned step is never ahead of
// the entries the same read returned; a step whose commit the entries read
// did not see comes with the next read, entries and all.
func TestReadLedger_StepNeverOutrunsItsEntries(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	ctx := context.Background()

	commit := func() error {
		e.clock.Advance(time.Second) // a later commit at a later time (steps are paged by position, whatever their times)
		c, ok, err := e.coord.ClaimAgent(ctx, one, "node-a", 30*time.Second, e.clock.Now())
		if err != nil {
			return err
		}
		if !ok {
			t.Fatal("claim lost the race in test setup")
		}
		if err := coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: one, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: "x.fact", Payload: json.RawMessage(`{}`)})}, Done: true}}, e.clock.Now()); err != nil {
			return err
		}
		return e.coord.ReleaseLease(ctx, one, c.Agent.Epoch)
	}
	rs := &raceStore{CoordinationStore: e.coord, commit: commit}

	first, err := call(as(employee), rs, created.Session.ID, "", usecase.ReadLedger{Coord: rs}.Do, usecase.ReadLedgerQuery{})
	require.NoError(t, err)
	require.True(t, rs.fired, "the race must have fired during the read for this test to say anything")
	for _, st := range first.Steps {
		assert.LessOrEqual(t, st.Pos, first.LastPos, "step %d/%d is ahead of the entries this read returned", st.Epoch, st.Step)
	}

	// the step the entries read missed arrives with the next read, with its entries
	next, err := call(as(employee), rs, created.Session.ID, "", usecase.ReadLedger{Coord: rs}.Do, usecase.ReadLedgerQuery{AfterPos: first.LastPos})
	require.NoError(t, err)
	var sawStep, sawFact bool
	for _, st := range next.Steps {
		if st.AgentID == one && st.Step == 1 {
			sawStep = true
		}
	}
	for _, en := range next.Entries {
		if en.Kind == "x.fact" {
			sawFact = true
		}
	}
	assert.True(t, sawStep, "the held-back step is returned by the next read")
	assert.True(t, sawFact, "with the entries its commit wrote")
}

// The ledger is not a participant's (docs/2026-10-04-design-access.md §4 "Decided"
// 1), in process as over HTTP: a participant is refused it,
// with whatever instance they hold; an operator (sessions:read_all) reads
// every row of every instance. What a participant reads, the outbox, keeps
// another player's instance out (TestReadOutboxHidesAnotherInstance).
func TestReadLedgerIsNotAParticipants(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent
	post := func(who domain.Identity, agentID, text string) {
		t.Helper()
		_, err := call(as(who), r.post.Coord, r.sid, "", r.post.Do, usecase.PostMessageCmd{AgentID: agentID, Payload: json.RawMessage(`{"text":"` + text + `"}`)})
		require.NoError(t, err)
	}
	post(customer, mine.ID, "mine")
	post(stranger, theirs.ID, "theirs")

	for _, who := range []domain.Identity{customer, stranger} {
		_, err := call(as(who), r.coord, r.sid, "", usecase.ReadLedger{Coord: r.coord}.Do, usecase.ReadLedgerQuery{})
		assert.True(t, domain.HasCode(err, "auth.forbidden"), "%s: %v", who.Subject, err)
	}

	op, err := call(as(employee), r.coord, r.sid, "", usecase.ReadLedger{Coord: r.coord}.Do, usecase.ReadLedgerQuery{})
	require.NoError(t, err)
	var sawMine, sawTheirs bool
	for _, e := range op.Entries {
		sawMine = sawMine || e.ToAgent == mine.ID
		sawTheirs = sawTheirs || e.ToAgent == theirs.ID
	}
	assert.True(t, sawMine && sawTheirs, "an operator (sessions:read_all) reads every instance")
	var opHasTheirs bool
	for _, a := range op.Agents {
		opHasTheirs = opHasTheirs || a.ID == theirs.ID
	}
	assert.True(t, opHasTheirs)
	raw, err := r.coord.LedgerSince(context.Background(), r.sid, 0, 200)
	require.NoError(t, err)
	assert.Equal(t, len(raw), op.Fetched, "Fetched counts the rows LedgerSince returned")
	assert.Equal(t, raw[len(raw)-1].Pos, op.LastPos, "LastPos is the fetch's own last position")
}

// The outbox read keeps another player's instance out (model.md §4 "Route
// modes"): ana reads her whisper's posts and the shared table's, never
// bo's whisper; ?agent= narrows to one actor she reaches and refuses one
// she does not; an operator reads every instance's.
func TestReadOutboxHidesAnotherInstance(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent
	table := r.res.Roots["table"]
	post := func(who domain.Identity, agentID, text string) {
		t.Helper()
		_, err := call(as(who), r.post.Coord, r.sid, "", r.post.Do, usecase.PostMessageCmd{AgentID: agentID, Payload: json.RawMessage(`{"text":"` + text + `"}`)})
		require.NoError(t, err)
	}
	post(customer, mine.ID, "mine")
	post(stranger, theirs.ID, "theirs")
	post(customer, table, "at the table")
	read := usecase.ReadOutbox{Coord: r.coord}

	res, err := call(as(customer), read.Coord, r.sid, "", read.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	var agents []string
	for _, e := range res.Entries {
		if e.Entry == domain.OutsidePosted {
			agents = append(agents, e.Agent)
		}
	}
	assert.Equal(t, []string{mine.ID, table}, agents, "her whisper and the table; never another player's instance")

	one, err := call(as(customer), read.Coord, r.sid, "", read.Do, usecase.ReadOutboxQuery{Agent: mine.ID})
	require.NoError(t, err)
	for _, e := range one.Entries {
		if e.Entry != domain.OutsideFact {
			assert.Equal(t, mine.ID, e.Agent, "one actor's line")
		}
	}
	_, err = call(as(customer), read.Coord, r.sid, "", read.Do, usecase.ReadOutboxQuery{Agent: theirs.ID})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	_, err = call(as(customer), read.Coord, r.sid, "", read.Do, usecase.ReadOutboxQuery{Limit: 5000})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	op, err := call(as(employee), read.Coord, r.sid, "", read.Do, usecase.ReadOutboxQuery{})
	require.NoError(t, err)
	var sawTheirs bool
	for _, e := range op.Entries {
		sawTheirs = sawTheirs || e.Agent == theirs.ID
	}
	assert.True(t, sawTheirs, "an operator reads every instance")
}
