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

// clockScenarios are the Sessions scenarios of a session's clock advanced
// (Sessions.AdvanceClock): the session's messages not yet due move
// earlier, so a timer fires as the session's time passes it and no due
// read changes.
var clockScenarios = map[string]func(*testing.T, SessionsStore){
	"AdvanceClockFiresWhatItPasses":  testAdvanceClockFiresWhatItPasses,
	"AdvanceClockAccumulates":        testAdvanceClockAccumulates,
	"AdvanceClockRefusals":           testAdvanceClockRefusals,
	"AdvanceClockCancelled":          testAdvanceClockCancelled,
	"AdvanceClockBesideAHeldClaim":   testAdvanceClockBesideAHeldClaim,
	"AdvanceClockLeavesWhatIsDueNow": testAdvanceClockLeavesWhatIsDueNow,
}

// timerAt inserts a wake one sets for itself, due at due, made at T0.
func timerAt(t *testing.T, s SessionsStore, f forest, one domain.Agent, kind string, due time.Time) int64 {
	t.Helper()
	seq, _, err := s.InsertMessage(context.Background(), domain.Message{ID: id("wake"), SessionID: f.session.ID, ToAgent: one.ID, FromAgent: one.ID,
		Kind: domain.KindWake, Payload: raw(`{"kind":"` + kind + `"}`), DeliverAt: due, CreatedAt: T0()}, T0())
	require.NoError(t, err)
	return seq
}

// clockFacts is the session's clock_advanced facts.
func clockFacts(t *testing.T, s SessionsStore, session string) []domain.ClockAdvancedPayload {
	t.Helper()
	evs, err := s.LedgerEvents(context.Background(), session, []string{domain.LedgerEventClockAdvanced}, 0, 0)
	require.NoError(t, err)
	var out []domain.ClockAdvancedPayload
	for _, e := range evs {
		assert.Empty(t, e.FromAgent+e.ToAgent, "session-wide")
		var p domain.ClockAdvancedPayload
		require.NoError(t, json.Unmarshal(e.Payload, &p))
		out = append(out, p)
	}
	return out
}

// messageRow is the session's ledger row of message seq.
func messageRow(t *testing.T, s SessionsStore, session string, seq int64) domain.LedgerEntry {
	t.Helper()
	snap, err := domain.SessionSnapshotOf(context.Background(), s, domain.SnapshotQuery{SessionIDs: []string{session}, Ledger: true})
	require.NoError(t, err)
	for _, e := range snap.Entries {
		if e.Entry == "message" && e.Seq == seq {
			return e
		}
	}
	require.Failf(t, "no row", "message %d", seq)
	return domain.LedgerEntry{}
}

// testAdvanceClockFiresWhatItPasses: a session's timers an hour and three
// out, another session's an hour out, and a timer the session took
// already. Advanced by an hour, the first is due at once (its actor's
// work notice raised, a peek and the next claim take it, a commit
// consumes it); the second is due two hours on and not before; the other
// session's and the processed timer are untouched. The session's offset
// is the hour, a clock_advanced fact records it, and the answer counts
// the one message that became due.
func testAdvanceClockFiresWhatItPasses(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	g := createForest(t, s, s2ID)
	other := bootAgent(t, s, g.one, T0())
	half := T0().Add(30 * time.Minute)
	took := timerAt(t, s, f, one, "took", half)
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, half)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []int64{took}, seqs(c.Due))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{took}, Done: true}}, half))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	soon := timerAt(t, s, f, one, "soon", T0().Add(time.Hour))
	later := timerAt(t, s, f, one, "later", T0().Add(3*time.Hour))
	theirs := timerAt(t, s, g, other, "theirs", T0().Add(time.Hour))

	now := half
	work := watchWork(t, s)
	adv, err := s.AdvanceClock(ctx, s1ID, time.Hour, now)
	require.NoError(t, err)
	assert.Equal(t, domain.ClockAdvance{Offset: time.Hour, Due: 1}, adv)
	awaitWork(t, work, one.ID)

	due, err := s.PeekDue(ctx, one.ID, now)
	require.NoError(t, err)
	assert.Equal(t, []int64{soon}, seqs(due), "the hour's timer is due at once")
	assert.True(t, due[0].DeliverAt.Equal(T0()), "its due an hour earlier: %v", due[0].DeliverAt)
	due, err = s.PeekDue(ctx, one.ID, T0().Add(2*time.Hour).Add(-time.Millisecond))
	require.NoError(t, err)
	assert.NotContains(t, seqs(due), later, "three hours out is two hours out now, and not before")
	due, err = s.PeekDue(ctx, one.ID, T0().Add(2*time.Hour))
	require.NoError(t, err)
	assert.Contains(t, seqs(due), later)
	row := messageRow(t, s, s1ID, later)
	require.NotNil(t, row.DeliverAt)
	assert.True(t, row.DeliverAt.Equal(T0().Add(2*time.Hour)), "the ledger's row reads the new due: %v", row.DeliverAt)
	row = messageRow(t, s, s1ID, took)
	require.NotNil(t, row.DeliverAt)
	assert.True(t, row.DeliverAt.Equal(half), "a processed timer is untouched: %v", row.DeliverAt)

	still, err := s.PeekDue(ctx, other.ID, T0().Add(time.Hour).Add(-time.Millisecond))
	require.NoError(t, err)
	assert.Empty(t, still, "another session's timer is not moved")
	still, err = s.PeekDue(ctx, other.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []int64{theirs}, seqs(still))

	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, time.Hour, ses.ClockOffset)
	ses, err = s.GetSession(ctx, s2ID)
	require.NoError(t, err)
	assert.Zero(t, ses.ClockOffset, "another session's clock is its own")
	assert.Equal(t, []domain.ClockAdvancedPayload{{ByMS: 3600000, OffsetMS: 3600000, Due: 1}}, clockFacts(t, s, s1ID))
	assert.Empty(t, clockFacts(t, s, s2ID))

	claims, err := s.ClaimDue(ctx, nodeB, ttl, 0, now)
	require.NoError(t, err)
	var mine *domain.Claim
	for i := range claims {
		assert.NotEqual(t, other.ID, claims[i].Agent.ID, "nothing of the other session is due")
		if claims[i].Agent.ID == one.ID {
			mine = &claims[i]
		}
	}
	require.NotNil(t, mine, "the next claim takes it: %+v", claims)
	assert.Equal(t, []int64{soon}, seqs(mine.Due))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: mine.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{soon}, Done: true}}, now))
}

// testAdvanceClockAccumulates: two advances of half an hour make an hour:
// the offset is their sum, each has its fact, a timer an hour out is due
// after the second and not the first, and an advance with nothing to move
// still moves the clock.
func testAdvanceClockAccumulates(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	timer := timerAt(t, s, f, one, "hour", T0().Add(time.Hour))

	adv, err := s.AdvanceClock(ctx, s1ID, 30*time.Minute, T0())
	require.NoError(t, err)
	assert.Equal(t, domain.ClockAdvance{Offset: 30 * time.Minute, Due: 0}, adv)
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Empty(t, due, "half an hour is not an hour")

	adv, err = s.AdvanceClock(ctx, s1ID, 30*time.Minute, T0())
	require.NoError(t, err)
	assert.Equal(t, domain.ClockAdvance{Offset: time.Hour, Due: 1}, adv)
	due, err = s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, []int64{timer}, seqs(due))

	adv, err = s.AdvanceClock(ctx, s1ID, 250*time.Millisecond, T0())
	require.NoError(t, err)
	assert.Equal(t, domain.ClockAdvance{Offset: time.Hour + 250*time.Millisecond, Due: 0}, adv, "nothing to move: the clock still moves")
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Equal(t, time.Hour+250*time.Millisecond, ses.ClockOffset)
	assert.Equal(t, []domain.ClockAdvancedPayload{
		{ByMS: 1800000, OffsetMS: 1800000, Due: 0},
		{ByMS: 1800000, OffsetMS: 3600000, Due: 1},
		{ByMS: 250, OffsetMS: 3600250, Due: 0},
	}, clockFacts(t, s, s1ID))
}

// testAdvanceClockRefusals: an advance of nothing, back, or a part of a
// millisecond is req.invalid on the field by; a session that does not
// exist is not_found.session. Each changes nothing, writes no fact and
// raises no notice, and none is retryable.
func testAdvanceClockRefusals(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	timer := timerAt(t, s, f, one, "hour", T0().Add(time.Hour))
	work := watchWork(t, s)
	refused := func(what, code string, err error) {
		t.Helper()
		assert.True(t, domain.HasCode(err, code), "%s: want %s, got %v", what, code, err)
		assert.False(t, domain.IsRetryable(err), "%s: not retryable", what)
	}
	for _, by := range []time.Duration{0, -time.Hour, 1500 * time.Microsecond} {
		_, err := s.AdvanceClock(ctx, s1ID, by, T0())
		refused(by.String(), "req.invalid", err)
		if e := domain.As(err); e != nil {
			require.NotEmpty(t, e.Details)
			assert.Equal(t, "by", e.Details[0].Field)
		}
	}
	_, err := s.AdvanceClock(ctx, id("nosuch"), time.Hour, T0())
	refused("no such session", "not_found.session", err)
	assertQuiet(t, s, work)

	due, err := s.PeekDue(ctx, one.ID, T0().Add(time.Hour).Add(-time.Millisecond))
	require.NoError(t, err)
	assert.Empty(t, due, "nothing moved")
	due, err = s.PeekDue(ctx, one.ID, T0().Add(time.Hour))
	require.NoError(t, err)
	assert.Equal(t, []int64{timer}, seqs(due))
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Zero(t, ses.ClockOffset)
	assert.Empty(t, clockFacts(t, s, s1ID))
}

// testAdvanceClockCancelled: under a done context the store refuses the
// advance as unavailable, retryably, changing nothing and raising no
// notice; the same call under a live context lands.
func testAdvanceClockCancelled(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	timer := timerAt(t, s, f, one, "hour", T0().Add(time.Hour))
	work := watchWork(t, s)
	dead, cancel := context.WithCancel(ctx)
	cancel()
	_, err := s.AdvanceClock(dead, s1ID, time.Hour, T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	assert.True(t, domain.IsRetryable(err))
	assertQuiet(t, s, work)
	due, err := s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Empty(t, due, "the timer is not due")
	ses, err := s.GetSession(ctx, s1ID)
	require.NoError(t, err)
	assert.Zero(t, ses.ClockOffset)

	adv, err := s.AdvanceClock(ctx, s1ID, time.Hour, T0())
	require.NoError(t, err)
	assert.Equal(t, 1, adv.Due)
	due, err = s.PeekDue(ctx, one.ID, T0())
	require.NoError(t, err)
	assert.Equal(t, []int64{timer}, seqs(due))
}

// testAdvanceClockBesideAHeldClaim: an advance while the actor's claim is
// held: the claim's commit of what it was handed lands, and the timer the
// advance made due is the next claim's, consumed once.
func testAdvanceClockBesideAHeldClaim(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	posted, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	timer := timerAt(t, s, f, one, "hour", T0().Add(time.Hour))
	c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, []int64{posted}, seqs(c.Due))

	adv, err := s.AdvanceClock(ctx, s1ID, time.Hour, T0())
	require.NoError(t, err)
	assert.Equal(t, 1, adv.Due)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{posted}, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))

	c, ok, err = s.ClaimAgent(ctx, one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, []int64{timer}, seqs(c.Due))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{timer}, Done: true}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	due, err := s.PeekDue(ctx, one.ID, T0().Add(24*time.Hour))
	require.NoError(t, err)
	assert.Empty(t, due, "consumed once")
}

// testAdvanceClockLeavesWhatIsDueNow: a message due at now already (a
// post, a timer whose time has come) keeps its due: only what is due
// later moves, and only it counts.
func testAdvanceClockLeavesWhatIsDueNow(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	now := T0().Add(10 * time.Minute)
	posted, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)
	come := timerAt(t, s, f, one, "come", now)
	timer := timerAt(t, s, f, one, "hour", T0().Add(time.Hour))

	adv, err := s.AdvanceClock(ctx, s1ID, time.Hour, now)
	require.NoError(t, err)
	assert.Equal(t, 1, adv.Due, "only the timer due later counts")
	due, err := s.PeekDue(ctx, one.ID, now)
	require.NoError(t, err)
	assert.Equal(t, []int64{posted, come, timer}, seqs(due))
	for _, m := range due {
		switch m.Seq {
		case posted:
			assert.True(t, m.DeliverAt.Equal(T0()), "the post keeps its due: %v", m.DeliverAt)
		case come:
			assert.True(t, m.DeliverAt.Equal(now), "a timer due now keeps its due: %v", m.DeliverAt)
		case timer:
			assert.True(t, m.DeliverAt.Equal(T0()), "the hour's timer an hour earlier: %v", m.DeliverAt)
		}
	}
}
