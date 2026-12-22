package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// resumeScenarios are the Claims scenarios of resuming a turn (docs/model.md
// §2.3): a turn is every step since the actor's last final step, across
// however many epochs it took, and a parked actor is claimed only for a due
// unpark or terminate, never because its turn is unfinished.
var resumeScenarios = map[string]func(*testing.T, ClaimsStore){
	"ResumeIsEveryStepSinceTheLastFinal":  testResumeSpansEpochs,
	"AStopsCrossingCommitIsTheCut":        testStopCutHolds,
	"AParkedActorIsClaimedOnlyToComeBack": testParkedClaimAgent,
}

// claimsOf is the claims of agent among cs.
func claimsOf(cs []domain.Claim, agent string) []domain.Claim {
	var out []domain.Claim
	for _, c := range cs {
		if c.Agent.ID == agent {
			out = append(out, c)
		}
	}
	return out
}

// stepsAt is where each step is: its epoch and step.
func stepsAt(st []domain.TurnStep) [][2]int64 {
	var out [][2]int64
	for _, s := range st {
		out = append(out, [2]int64{s.Epoch, int64(s.Step)})
	}
	return out
}

// A turn that crashed after two steps (epoch A), was resumed and crashed
// again after one more (B), and was then claimed by a node that died before
// committing anything (C), is still one turn: the next claim (D, by
// ClaimDue: the turn is due work by itself, though C committed nothing)
// resumes every step of A and B, oldest first, the first carrying the
// batch the turn began with. Each resumed claim counts one failure. A
// finished turn is resumed by nothing.
func testResumeSpansEpochs(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	seq, _, err := s.InsertMessage(ctx, userMsg(f, one, "hi", T0()), T0())
	require.NoError(t, err)

	now := T0()
	cA, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, cA.Resume)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"call":"one"}]`), Consumed: []int64{seq}}}, now))
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cA.Agent.Epoch, Step: 2, Out: domain.Step{Recorded: raw(`[{"crash":"A"}]`)}}, now))

	now = now.Add(ttl)
	cB, ok, err := s.ClaimAgent(ctx, one.ID, nodeB, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, [][2]int64{{cA.Agent.Epoch, 1}, {cA.Agent.Epoch, 2}}, stepsAt(cB.Resume))
	assert.Equal(t, 1, cB.Agent.FailedTurns)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cB.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"call":"two"}]`)}}, now))

	now = now.Add(ttl)
	cC, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, [][2]int64{{cA.Agent.Epoch, 1}, {cA.Agent.Epoch, 2}, {cB.Agent.Epoch, 1}}, stepsAt(cC.Resume), "the second resume is handed the whole turn")
	assert.Equal(t, 2, cC.Agent.FailedTurns)
	// C dies before it commits anything

	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, now.Add(ttl/2))
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, one.ID), "C's lease is still live")
	now = now.Add(ttl)
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, now)
	require.NoError(t, err)
	require.Len(t, claimsOf(claims, one.ID), 1, "an unfinished turn is due work though the last claim committed nothing")
	cD := claimsOf(claims, one.ID)[0]
	assert.Equal(t, one.ID, cD.Agent.ID)
	assert.Empty(t, cD.Due, "the batch was consumed by the turn's first step")
	require.Len(t, cD.Resume, 3, "one journal for the turn")
	assert.Equal(t, [][2]int64{{cA.Agent.Epoch, 1}, {cA.Agent.Epoch, 2}, {cB.Agent.Epoch, 1}}, stepsAt(cD.Resume))
	assert.Equal(t, []int64{seq}, cD.Resume[0].Processed, "with the batch the turn began with")
	assert.JSONEq(t, `[{"call":"one"}]`, string(cD.Resume[0].Entries))
	assert.JSONEq(t, `[{"call":"two"}]`, string(cD.Resume[2].Entries))
	assert.Equal(t, 3, cD.Agent.FailedTurns, "every resumed claim counts")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: cD.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: raw(`[{"call":"three"}]`), Done: true}}, now))
	require.NoError(t, s.ReleaseLease(ctx, one.ID, cD.Agent.Epoch))
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, now.Add(2*ttl))
	require.NoError(t, err)
	assert.Empty(t, claimsOf(claims, one.ID), "a finished turn is not due work")
	cE, ok, err := s.ClaimAgent(ctx, one.ID, nodeA, ttl, now.Add(2*ttl))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, cE.Resume, "a finished turn is resumed by nothing")
	assert.Zero(t, cE.Agent.FailedTurns)
}

// stopAt is a cap whose one threshold stops the actor at at units.
func stopAt(at int64) domain.Cap {
	return domain.Cap{Counter: "units", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}
}

// A cap's stop is cut by its crossing commit, and nothing else is written
// (docs/model.md §2.7): the node that committed it dies right after it (no
// final step, no release). The actor is parked with an unfinished turn, and
// that is not work: past its lease neither ClaimDue nor a message due to it
// claims it. Raising the cap and an unpark claim it, the claim resumes the
// cut turn (the crossing step) and counts no failure (a stop is the
// kernel's hold, not a crash), and the commit that finishes the turn
// consumes the unpark and returns the actor to running, the meter as the
// crossing left it.
func testStopCutHolds(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	child := spawnCapped(t, s, f, one, T0(), stopAt(1))
	seq, _, err := s.InsertMessage(ctx, userMsg(f, child, "work", T0()), T0())
	require.NoError(t, err)
	c, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[{"call":"unit"}]`), Consumed: []int64{seq}, Meter: domain.Meter{"units": 1}}}, T0()))
	held := agentRow(t, s, child.ID)
	require.Equal(t, domain.AgentParked, held.Status, "the crossing commit holds the actor")
	// the node dies here

	later := T0().Add(3 * ttl)
	_, _, err = s.InsertMessage(ctx, userMsg(f, child, "more", later), later)
	require.NoError(t, err)
	claims, err := s.ClaimDue(ctx, nodeB, ttl, 10, later)
	require.NoError(t, err)
	for _, cl := range claims {
		assert.NotEqual(t, child.ID, cl.Agent.ID, "a parked actor's unfinished turn is not work")
	}
	_, ok, err = s.ClaimAgent(ctx, child.ID, nodeB, ttl, later)
	require.NoError(t, err)
	assert.False(t, ok, "nor does a claim by id take it")
	still := agentRow(t, s, child.ID)
	assert.Equal(t, held.Epoch, still.Epoch, "unclaimed")
	assert.Equal(t, domain.AgentParked, still.Status)

	require.NoError(t, s.SetCaps(ctx, s1ID, child.ID, []domain.Cap{stopAt(100)}))
	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("unpark"), SessionID: s1ID, ToAgent: child.ID, Kind: domain.KindUnpark,
		Payload: raw(`{"by":"cap","reason":"cap_reached"}`), DeliverAt: later, CreatedAt: later}, later)
	require.NoError(t, err)
	claims, err = s.ClaimDue(ctx, nodeB, ttl, 10, later)
	require.NoError(t, err)
	var cl domain.Claim
	for _, x := range claims {
		if x.Agent.ID == child.ID {
			cl = x
		}
	}
	require.Equal(t, child.ID, cl.Agent.ID, "a due unpark claims it")
	assert.Equal(t, domain.AgentParked, cl.Agent.Status, "parked until the resumed turn commits")
	assert.Equal(t, [][2]int64{{c.Agent.Epoch, 1}}, stepsAt(cl.Resume), "the claim resumes the cut turn")
	assert.Equal(t, []int64{seq}, cl.Resume[0].Processed)
	assert.Equal(t, held.FailedTurns, cl.Agent.FailedTurns, "a cut is not a failure")
	require.Len(t, cl.Due, 2, "the unpark and what waited behind the park")

	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: child.ID, Epoch: cl.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(cl.Due), Status: domain.AgentRunning, Done: true}}, later))
	back := agentRow(t, s, child.ID)
	assert.Equal(t, domain.AgentRunning, back.Status)
	assert.EqualValues(t, 1, back.Meter.Get("units"), "the crossing is counted once")
	require.NoError(t, s.ReleaseLease(ctx, child.ID, cl.Agent.Epoch))
	next, ok, err := s.ClaimAgent(ctx, child.ID, nodeA, ttl, later.Add(time.Second))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Empty(t, next.Resume, "the turn is finished")
}

// ClaimAgent holds a parked actor as ClaimDue does (domain.ParkHolds): it
// wins only when an unpark or a terminate is due to it, whatever else is
// due and whether or not its turn is unfinished.
func testParkedClaimAgent(t *testing.T, s ClaimsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	a := bootAgent(t, s, f.one, T0())
	c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Status: domain.AgentParked, Done: true,
		Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: raw(`{"error":"boom","reason":"crash","step":1}`)})}}}, T0()))
	require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))

	_, _, err = s.InsertMessage(ctx, userMsg(f, a, "hi", T0()), T0())
	require.NoError(t, err)
	_, ok, err = s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	assert.False(t, ok, "a message alone does not claim a parked actor")
	assert.Equal(t, c.Agent.Epoch, agentRow(t, s, a.ID).Epoch)

	_, _, err = s.InsertMessage(ctx, domain.Message{ID: id("t"), SessionID: s1ID, ToAgent: a.ID, FromAgent: a.ID,
		Kind: domain.KindTerminate, Payload: raw(`{"reason":"resolved"}`), DeliverAt: T0(), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	got, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok, "a due terminate claims it")
	assert.Equal(t, domain.AgentParked, got.Agent.Status)
}
