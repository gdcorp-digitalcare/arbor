package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// One read of a session (Ledger.SessionSnapshot): every part a read asks
// for comes from one snapshot, so a commit is in it whole or not at all.
// Before it, a read made one call per part (ReadLedger made four), and a
// commit landing between two calls showed in one answer and not the other:
// a step without the entries it wrote, an event the agent's row did not
// reflect yet.

var snapshotScenarios = map[string]func(*testing.T, LedgerStore){
	"SessionSnapshotReadsEveryPart": testSessionSnapshotParts,
	"SessionSnapshotIsOneRead":      testSessionSnapshotIsOneRead,
	"SessionSnapshotOfManySessions": testSessionSnapshotOfMany,
}

// snapshotWriter is a store a test can land a write inside a
// SessionSnapshot with: f runs between its read of the ledger and its
// reads of the rest, and returns a channel closed once the write it
// started is done. A store whose read holds writers off (one lock) does
// not wait for it (the write lands after the read); one that does not
// (Postgres: a repeatable-read snapshot) waits, so the write lands inside
// the read.
type snapshotWriter interface {
	BetweenSnapshotReads(f func() <-chan struct{})
}

// everything is a query for every part, whole.
func everything(sessionID string, kinds ...string) domain.SnapshotQuery {
	return domain.SnapshotQuery{SessionIDs: []string{sessionID}, Ledger: true, Steps: true, EventKinds: kinds, Wakes: true, Outside: true, Bindings: true}
}

// Each part is what its own read returns, when nothing writes between them;
// the head is the ledger's last position; a session that does not exist
// is not found; a caller that gave up is refused as unavailable.
func testSessionSnapshotParts(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	bootAgent(t, s, f.two, T0())
	now := T0().Add(time.Minute)
	_, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", now), now)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	due := now.Add(time.Minute)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
		Recorded: raw(`[]`), Done: true, Send: []domain.Send{
			{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"soon"}`)},
			domain.MessageSend(domain.Message{ID: id("retry"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake,
				Payload: raw(`{"kind":"retry","attempt":1,"reason":"crash","error":"503"}`), DeliverAt: due, CreatedAt: now}),
			domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"503","reason":"crash","step":1,"retry_attempt":1,"retry_at":"` + due.Format(time.RFC3339) + `"}`)}),
		}}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	snap, err := domain.SessionSnapshotOf(ctx, s, everything(s1ID, domain.LedgerEventPark))
	require.NoError(t, err)
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, ses, snap.Session)
	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, agents, snap.Agents)
	entries, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, entries, snap.Entries)
	assert.Equal(t, entries[len(entries)-1].Pos, snap.Head, "the head is the last position")
	// the steps of the ledger's step rows are the snapshot's own read of
	// every step (no ledger read, no window)
	whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Steps: true})
	require.NoError(t, err)
	steps := whole.Steps
	require.NotEmpty(t, steps)
	assert.Equal(t, steps, snap.Steps)
	parks, err := s.LedgerEvents(ctx, s1ID, []string{domain.LedgerEventPark}, 0, 0)
	require.NoError(t, err)
	require.Len(t, parks, 1)
	assert.Equal(t, parks, snap.Events)
	outside, err := s.OutsideSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, outside, snap.Outside)
	bindings, err := s.ListBindings(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, bindings, snap.Bindings)
	pr, ok := domain.PendingRetryOf(snap.Wakes)
	require.True(t, ok, "the pending retry is among the wakes: %+v", snap.Wakes)
	assert.Equal(t, domain.PendingRetry{Attempt: 1, Reason: "crash", Error: "503", DueAt: due}, pr)

	// a page: past a position, at most a limit, as LedgerSince pages
	page, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s1ID}, Ledger: true, AfterPos: entries[1].Pos, Limit: 2,
		Steps: true, Outside: true, OutsideAfter: entries[0].Pos, OutsideLimit: 1})
	require.NoError(t, err)
	assert.Equal(t, entries[2:4], page.Entries)
	var want []domain.TurnStep // the steps of the rows read: those in (entries[1], entries[3]]
	for _, st := range steps {
		if st.Pos > entries[1].Pos && st.Pos <= entries[3].Pos {
			want = append(want, st)
		}
	}
	assert.Equal(t, want, page.Steps)
	wantOut, err := s.OutsideSince(ctx, s1ID, entries[0].Pos, 1)
	require.NoError(t, err)
	assert.Equal(t, wantOut, page.Outside)
	assert.Nil(t, page.Events, "a part not asked for is not read")
	assert.Nil(t, page.Wakes)
	assert.Nil(t, page.Bindings)
	assert.Equal(t, snap.Head, page.Head, "the head is the session's, whatever page was read")

	_, err = domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{"nope"}, Ledger: true})
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err = domain.SessionSnapshotOf(dead, s, everything(s1ID))
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)

	// a killed root's close takes a position with no row of its own: the
	// head counts it
	g := createForest(t, s, s2ID)
	_, err = s.KillSubtree(ctx, g.one.ID, now)
	require.NoError(t, err)
	_, err = s.KillSubtree(ctx, g.two.ID, now)
	require.NoError(t, err)
	killed, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{s2ID}})
	require.NoError(t, err)
	var closed int64
	for _, a := range killed.Agents {
		closed = max(closed, a.ClosedPos)
	}
	require.NotZero(t, closed)
	assert.GreaterOrEqual(t, killed.Head, closed)
}

// A commit landing inside the read (the shape of the CI flakes on e2e
// scenario 08-guarded: an event the agent's row did not carry yet; a step
// without the entries its commit wrote) is in the snapshot whole or not at
// all: the agent's state, the consumption, the step, the outbox entry, the
// fact and the head move together. The next snapshot has all of it.
func testSessionSnapshotIsOneRead(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	now := T0().Add(time.Minute)
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", now), now)
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	commit := func() error {
		return s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{
			Recorded: raw(`[]`), Consumed: []int64{seq}, State: raw(`{"answered":true}`), Done: true,
			Send: []domain.Send{
				{To: domain.ToOutside, Type: "reply", Body: raw(`{"text":"hello"}`)},
				domain.EventSend(domain.LedgerEventInput{Kind: "x.fact", Payload: raw(`{}`)}),
			}}}, now)
	}

	var landed chan error
	if w, ok := s.(snapshotWriter); ok {
		w.BetweenSnapshotReads(func() <-chan struct{} {
			if landed != nil {
				return nil
			}
			landed = make(chan error, 1)
			done := make(chan struct{})
			go func() {
				landed <- commit()
				close(done)
			}()
			return done
		})
	}
	before, err := domain.SessionSnapshotOf(ctx, s, everything(s1ID, "x.fact"))
	require.NoError(t, err)
	if landed == nil { // a store without the hook: the commit lands after the read
		landed = make(chan error, 1)
		landed <- commit()
	}
	require.NoError(t, <-landed)

	after, err := domain.SessionSnapshotOf(ctx, s, everything(s1ID, "x.fact"))
	require.NoError(t, err)
	shows := func(snap domain.SessionSnapshot) (state, processed, step, reply, fact, wholeStep bool) {
		for _, a := range snap.Agents {
			if a.ID == one.ID {
				state = string(a.State) != `{}`
			}
		}
		for _, e := range snap.Entries {
			switch {
			case e.Entry == "processed" && e.Seq == seq:
				processed = true
			case e.Entry == domain.EntryStep && e.Step.AgentID == one.ID && e.Step.Epoch == c.Agent.Epoch:
				step = true
			case e.Entry == "outbox" && e.Kind == "reply":
				reply = true
			}
		}
		for _, st := range snap.Steps {
			if st.AgentID == one.ID && st.Epoch == c.Agent.Epoch {
				wholeStep = true
			}
		}
		for _, e := range snap.Events {
			fact = fact || e.Kind == "x.fact"
		}
		return
	}
	state, processed, step, reply, fact, wholeStep := shows(before)
	assert.False(t, state || processed || step || reply || fact || wholeStep,
		"the commit landed inside the read: none of it shows (state %v, consumption %v, step %v, reply %v, fact %v, steps %v)", state, processed, step, reply, fact, wholeStep)
	state, processed, step, reply, fact, wholeStep = shows(after)
	assert.True(t, state && processed && step && reply && fact && wholeStep,
		"the next read shows all of it (state %v, consumption %v, step %v, reply %v, fact %v, steps %v)", state, processed, step, reply, fact, wholeStep)
	assert.Greater(t, after.Head, before.Head, "the commit moved the head")
	for _, e := range before.Entries {
		assert.LessOrEqual(t, e.Pos, before.Head, "nothing past the head")
	}
	var outsideReply bool
	for _, o := range after.Outside {
		outsideReply = outsideReply || o.Kind == "reply"
	}
	assert.True(t, outsideReply, "the reply reaches the outside read")
	for _, o := range before.Outside {
		assert.NotEqual(t, "reply", o.Kind, "the reply is not in the read the commit landed inside")
	}
}

// One call reads many sessions (the page of a list hydrated at once): a
// snapshot for every id that names a session, in the ids' order and once
// each, whichever placement it is in; an id that names none is absent; no
// session at all is not found, no ids at all is invalid; and each snapshot is
// what the same session reads alone.
func testSessionSnapshotOfMany(t *testing.T, s LedgerStore) {
	ctx := context.Background()
	made := func(app string) forest {
		f := inApp(newForest(id("many-"+app)), app)
		require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
		bootAgent(t, s, f.one, T0())
		return f
	}
	care, rpg, sales := made("care"), made("rpg"), made("sales")
	require.NotEqual(t, domain.PlacementOf(care.session.ID), domain.PlacementOf(rpg.session.ID), "ids in different placements")
	ids := []string{care.session.ID, rpg.session.ID, sales.session.ID}
	q := func(ids ...string) domain.SnapshotQuery {
		return domain.SnapshotQuery{SessionIDs: ids, Ledger: true, Steps: true, Wakes: true, Outside: true, Bindings: true,
			EventKinds: []string{domain.LedgerEventPark}}
	}
	alone := map[string]domain.SessionSnapshot{}
	for _, sid := range ids {
		snap, err := domain.SessionSnapshotOf(ctx, s, q(sid))
		require.NoError(t, err)
		alone[sid] = snap
	}
	order := func(snaps []domain.SessionSnapshot) []string {
		var got []string
		for _, snap := range snaps {
			got = append(got, snap.Session.ID)
		}
		return got
	}

	// one id: a result of one, the snapshot read alone
	one, err := s.SessionSnapshot(ctx, q(rpg.session.ID))
	require.NoError(t, err)
	assert.Equal(t, []domain.SessionSnapshot{alone[rpg.session.ID]}, one)

	// many ids: each its own, in the ids' order, none carrying another's rows
	many, err := s.SessionSnapshot(ctx, q(ids...))
	require.NoError(t, err)
	assert.Equal(t, ids, order(many))
	for _, snap := range many {
		assert.Equal(t, alone[snap.Session.ID], snap)
		require.Len(t, snap.Agents, 2)
		for _, a := range snap.Agents {
			assert.Equal(t, snap.Session.ID, a.SessionID)
		}
	}

	// the order is the ids', a repeated id once
	back, err := s.SessionSnapshot(ctx, q(sales.session.ID, care.session.ID, sales.session.ID))
	require.NoError(t, err)
	assert.Equal(t, []string{sales.session.ID, care.session.ID}, order(back))

	// a missing id among present ones is absent, not an error, in either
	// placement
	for _, missing := range []string{rawID("gone"), sid("care", "gone"), sid("rpg", "gone")} {
		got, err := s.SessionSnapshot(ctx, q(care.session.ID, missing, rpg.session.ID))
		require.NoError(t, err, missing)
		assert.Equal(t, []string{care.session.ID, rpg.session.ID}, order(got), missing)
	}

	// none present: not found, naming the first; no ids: invalid
	_, err = s.SessionSnapshot(ctx, q(rawID("gone-a"), sid("rpg", "gone-b")))
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, err = s.SessionSnapshot(ctx, q())
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)

	// a reader of one session is told a missing one as before
	_, err = domain.SessionSnapshotOf(ctx, s, q(rawID("gone-c")))
	assert.True(t, domain.HasCode(err, "not_found.session"), "%v", err)
	_, err = domain.SessionSnapshotOf(ctx, s, q(ids...))
	assert.True(t, domain.HasCode(err, "req.invalid"), "one session, not three: %v", err)
}
