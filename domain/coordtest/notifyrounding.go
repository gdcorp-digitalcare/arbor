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

// A message due at the instant of the call is due at it, and its actor's
// node is told, whatever the nanoseconds of that instant (a clock with
// nanoseconds: Linux's). Postgres keeps a time at the microsecond: an
// instant that reached it by two roads (a column of a JSON row, a call's
// parameter) met itself rounded up on one and cut down on the other, so a
// message due now was not due. Each scenario below makes the write at an
// instant with each sub-microsecond part of subMicros and says the
// message is due at it: its notice arrives, a peek at the same instant
// hands it, and a claim hands it and a commit at that instant consumes it.
var notifyRoundingScenarios = map[string]func(*testing.T, InboxStore){
	"AMessageDueNowRaisesANoticeWhateverItsNanoseconds":     testAMessageDueNowRaisesANoticeWhateverItsNanoseconds,
	"ASendDueNowIsDueAndRaisesANoticeWhateverItsNanosecond": testASendDueNowIsDue,
	"ASpawnsBootDueNowIsDueWhateverItsNanoseconds":          testASpawnsBootDueNowIsDue,
	"ASessionsBootsDueNowAreDueWhateverTheirNanoseconds":    testASessionsBootsDueNowAreDue,
	"AnInstancesBootDueNowIsDueWhateverItsNanoseconds":      testAnInstancesBootDueNowIsDue,
	"AClockAdvancedToNowFiresWhateverItsNanoseconds":        testAClockAdvancedToNowFires,
	"ATerminateWrittenNowIsDueWhateverItsNanoseconds":       testATerminateWrittenNowIsDue,
	"AMessageDueAfterNowIsNotDueAndRaisesNoNotice":          testAMessageDueAfterNowIsNotDue,
}

// subMicros are the sub-microsecond parts of an instant the scenarios try:
// none, below the half of a microsecond, at it, above it, the last.
var subMicros = []time.Duration{0, 400, 500, 600, 999}

// instantWith is the scenarios' instant a second past T0 with ns nanoseconds.
func instantWith(ns time.Duration) time.Time { return T0().Add(time.Second + ns) }

// dueAt says the message seq of agentID is handed by a peek at now.
func dueAt(t *testing.T, s domain.Inbox, agentID string, now time.Time, seq int64, why string) {
	t.Helper()
	due, err := s.PeekDue(context.Background(), agentID, now)
	require.NoError(t, err)
	assert.Contains(t, seqs(due), seq, why)
}

// testAMessageDueNowRaisesANoticeWhateverItsNanoseconds: a message due at
// the instant it is inserted raises a work notice, a peek and a claim at
// that instant hand it, and a commit at it consumes it.
func testAMessageDueNowRaisesANoticeWhateverItsNanoseconds(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		f := createForest(t, s, id("ses"))
		one := bootAgent(t, s, f.one, T0())
		work := watchWork(t, s)
		now := instantWith(ns)
		m := userMsg(f, one, "x", now)
		m.ID = id("m")
		m.CreatedAt, m.DeliverAt = now, now
		seq, _, err := s.InsertMessage(ctx, m, now)
		require.NoError(t, err)
		got := awaitWork(t, work, one.ID)
		require.Len(t, got, 1, "a notice for the message due at +%dns", ns)
		dueAt(t, s, one.ID, now, seq, fmt.Sprintf("a peek at +%dns hands it", ns))
		c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
		require.NoError(t, err)
		require.True(t, ok)
		assert.Contains(t, seqs(c.Due), seq, "a claim at +%dns hands it", ns)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{seq}, Done: true}}, now), "a commit at +%dns consumes it", ns)
		require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
	})
}

// testASendDueNowIsDue: an actor's send to its child, made in a commit at
// an instant, is due at that instant: the child's notice, a peek at it.
func testASendDueNowIsDue(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		f := createForest(t, s, id("ses"))
		one := bootAgent(t, s, f.one, T0())
		child := spawnChild(t, s, f, one, T0())
		c, _ := claimed(t, s, f, one, "go", T0().Add(time.Second))
		work := watchWork(t, s)
		now := instantWith(ns)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true,
				Send: []domain.Send{{To: domain.Address(child.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`)}}}}, now))
		awaitWork(t, work, child.ID)
		due, err := s.PeekDue(ctx, child.ID, now)
		require.NoError(t, err)
		var kinds []domain.MessageKind
		for _, m := range due {
			kinds = append(kinds, m.Kind)
		}
		assert.Contains(t, kinds, domain.KindPeerMsg, "a peek at +%dns hands the send", ns)
	})
}

// testASpawnsBootDueNowIsDue: the boot of a child a commit spawns at an
// instant is due at it.
func testASpawnsBootDueNowIsDue(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		f := createForest(t, s, id("ses"))
		one := bootAgent(t, s, f.one, T0())
		c, _ := claimed(t, s, f, one, "go", T0().Add(time.Second))
		work := watchWork(t, s)
		now := instantWith(ns)
		sp := childSpawn(one, now)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Done: true, Send: []domain.Send{sp}}}, now))
		awaitWork(t, work, sp.Spawn.Agent.ID)
		due, err := s.PeekDue(ctx, sp.Spawn.Agent.ID, now)
		require.NoError(t, err)
		assert.Len(t, due, 1, "a peek at +%dns hands the child's boot", ns)
	})
}

// testASessionsBootsDueNowAreDue: a session created with boots due at an
// instant has them due at it (a claim made then hands them).
func testASessionsBootsDueNowAreDue(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		now := instantWith(ns)
		f := newForest(id("ses"))
		b1, b2 := boot(f, f.one), boot(f, f.two)
		b1.DeliverAt, b1.CreatedAt, b2.DeliverAt, b2.CreatedAt = now, now, now, now
		work := watchWork(t, s)
		require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two}, []domain.Message{b1, b2}, nil))
		awaitWork(t, work, f.one.ID, f.two.ID)
		for _, a := range []domain.Agent{f.one, f.two} {
			c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, now)
			require.NoError(t, err)
			require.True(t, ok)
			assert.Len(t, c.Due, 1, "a claim at +%dns hands %s its boot", ns, a.ID)
		}
	})
}

// testAnInstancesBootDueNowIsDue: the boot of a root instance opened at an
// instant is due at it.
func testAnInstancesBootDueNowIsDue(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		now := instantWith(ns)
		f := createForest(t, s, id("ses"))
		inst := instance(f, "assist", "k")
		inst.Boot.DeliverAt, inst.Boot.CreatedAt = now, now
		work := watchWork(t, s)
		a, created, err := s.EnsureRootInstance(ctx, inst, now)
		require.NoError(t, err)
		require.True(t, created)
		awaitWork(t, work, a.ID)
		due, err := s.PeekDue(ctx, a.ID, now)
		require.NoError(t, err)
		assert.Len(t, due, 1, "a peek at +%dns hands the instance's boot", ns)
	})
}

// testAClockAdvancedToNowFires: a timer an hour out, a session's clock
// advanced by an hour at the instant the timer comes to (an hour past the
// instant it was set at) is due: counted, noticed, handed by a peek.
func testAClockAdvancedToNowFires(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		now := instantWith(ns)
		f := createForest(t, s, id("ses"))
		one := bootAgent(t, s, f.one, T0())
		seq, _, err := s.InsertMessage(ctx, domain.Message{ID: id("wake"), SessionID: f.session.ID, ToAgent: one.ID, FromAgent: one.ID,
			Kind: domain.KindWake, Payload: raw(`{"kind":"x"}`), DeliverAt: now.Add(time.Hour), CreatedAt: now}, now)
		require.NoError(t, err)
		work := watchWork(t, s)
		adv, err := s.AdvanceClock(ctx, f.session.ID, time.Hour, now)
		require.NoError(t, err)
		assert.Equal(t, 1, adv.Due, "the timer is due at +%dns", ns)
		awaitWork(t, work, one.ID)
		dueAt(t, s, one.ID, now, seq, fmt.Sprintf("a peek at +%dns hands the timer", ns))
	})
}

// testATerminateWrittenNowIsDue: the terminate a close writes at an instant
// is due at it (the instant reaches the store as a parameter alone).
func testATerminateWrittenNowIsDue(t *testing.T, s InboxStore) {
	ctx := context.Background()
	eachPart(t, func(t *testing.T, ns time.Duration) {
		now := instantWith(ns)
		f := createForest(t, s, id("ses"))
		one := bootAgent(t, s, f.one, T0())
		child := spawnChild(t, s, f, one, T0())
		c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Status: domain.AgentRunning, Done: true}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, child.ID, c.Agent.Epoch))
		work := watchWork(t, s)
		n, err := s.TerminateSubtree(ctx, child.ID, now)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		awaitWork(t, work, child.ID)
		due, err := s.PeekDue(ctx, child.ID, now)
		require.NoError(t, err)
		require.Len(t, due, 1, "a peek at +%dns hands the terminate", ns)
		assert.Equal(t, domain.KindTerminate, due[0].Kind)
	})
}

// testAMessageDueAfterNowIsNotDue: the other direction, which no cure may
// bend: a message due a microsecond (a millisecond) after the instant of
// the call raises no notice, is not handed by a peek or a claim at that
// instant, and is handed once the instant reaches it. (The older case,
// InsertMessageAndPeekDue, pins it for a timer half an hour out.)
func testAMessageDueAfterNowIsNotDue(t *testing.T, s InboxStore) {
	ctx := context.Background()
	for _, after := range []time.Duration{time.Microsecond, time.Millisecond} {
		eachPart(t, func(t *testing.T, ns time.Duration) {
			f := createForest(t, s, id("ses"))
			one := bootAgent(t, s, f.one, T0())
			now := instantWith(ns)
			due := now.Add(after)
			work := watchWork(t, s)
			m := userMsg(f, one, "later", due)
			m.CreatedAt = now
			seq, _, err := s.InsertMessage(ctx, m, now)
			require.NoError(t, err)
			assertQuiet(t, s, work)
			got, err := s.PeekDue(ctx, one.ID, now)
			require.NoError(t, err)
			assert.NotContains(t, seqs(got), seq, "not due %v after +%dns", after, ns)
			c, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
			require.NoError(t, err)
			if ok {
				assert.NotContains(t, seqs(c.Due), seq, "a claim does not hand it %v early", after)
				require.NoError(t, s.ReleaseLease(ctx, one.ID, c.Agent.Epoch))
			}
			dueAt(t, s, one.ID, due, seq, "due at its instant")
		})
	}
}

// eachPart runs fn once for each of subMicros, a subtest of its own, so a
// failure names the nanoseconds it failed at.
func eachPart(t *testing.T, fn func(t *testing.T, ns time.Duration)) {
	t.Helper()
	for _, ns := range subMicros {
		t.Run(fmt.Sprintf("plus%dns", ns), func(t *testing.T) { fn(t, ns) })
	}
}
