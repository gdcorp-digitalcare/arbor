package coordtest

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// testStepRefusalNamesTheFirstNamed: a commit naming several messages it
// may not consume is refused naming the first of them in the order the
// step names them, whatever their seqs (2026-11-14: on Postgres the name
// was the plan's, the lowest seq under a hash or merge join).
func testStepRefusalNamesTheFirstNamed(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	one := bootAgent(t, s, f.one, T0())
	two := bootAgent(t, s, f.two, T0())
	c, _ := claimed(t, s, f, one, "hi", T0())
	timer, _, err := s.InsertMessage(ctx, domain.Message{ID: id("wake"), SessionID: s1ID, ToAgent: one.ID, FromAgent: one.ID, Kind: domain.KindWake,
		Payload: raw(`{}`), DeliverAt: T0().Add(time.Minute), CreatedAt: T0()}, T0())
	require.NoError(t, err)
	theirs, _, err := s.InsertMessage(ctx, userMsg(f, two, "not yours", T0()), T0())
	require.NoError(t, err)
	require.Less(t, timer, theirs, "the timer's seq is the lower")
	for _, named := range [][]int64{{theirs, timer}, {timer, theirs}, {999999, theirs}, {theirs, 999999}} {
		err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: named, Done: true}}, T0())
		require.True(t, domain.HasCode(err, domain.CodeNotConsumable), "%v: %v", named, err)
		assert.True(t, strings.Contains(err.Error(), fmt.Sprintf("message %d:", named[0])), "%v: the first named is the one refused: %v", named, err)
	}
}

// testWithdrawRefusalNamesTheFirstNamed: a commit withdrawing several ids
// it may not withdraw is refused naming the first id in the order the step
// names them, whatever its messages' seqs.
func testWithdrawRefusalNamesTheFirstNamed(t *testing.T, s StepsStore) {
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
	for _, named := range [][]string{{posted.ID, toChild}, {toChild, posted.ID}} {
		err := s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 2, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Withdraw: named, Done: true}}, T0())
		require.True(t, domain.HasCode(err, domain.CodeNotWithdrawable), "%v: %v", named, err)
		assert.True(t, strings.Contains(err.Error(), "message "+named[0]+":"), "%v: the first named is the one refused: %v", named, err)
	}
}

// testWithdrawAndConsumeTouchOnlyTheirSession: a commit that consumes its
// messages and withdraws its timers changes no message of another session,
// whose messages carry the same ids (an id is the session's: the
// withdrawal's key is (session, id)), and none whose seq the step does not
// name.
func testWithdrawAndConsumeTouchOnlyTheirSession(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := createForest(t, s, s1ID)
	g := createForest(t, s, s2ID)
	one := bootAgent(t, s, f.one, T0())
	other := bootAgent(t, s, g.one, T0())
	later := T0().Add(time.Hour)
	wids := []string{"timer-a", "timer-b"}
	// the other session first: the same ids on timers of its own, and a post
	for _, a := range []domain.Agent{other, one} {
		c, ok, err := s.ClaimAgent(ctx, a.ID, nodeA, ttl, T0())
		require.NoError(t, err)
		require.True(t, ok)
		var sends []domain.Send
		for _, wid := range wids {
			sends = append(sends, domain.Send{To: domain.Address(a.ID), Type: string(domain.KindWake), Body: raw(`{}`), At: later, ID: wid})
		}
		require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: a.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
			Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs(c.Due), Send: sends, Done: true}}, T0()))
		require.NoError(t, s.ReleaseLease(ctx, a.ID, c.Agent.Epoch))
	}
	theirs, _, err := s.InsertMessage(ctx, userMsg(g, other, "theirs", T0()), T0())
	require.NoError(t, err)
	before, err := s.LedgerSince(ctx, s2ID, 0, 0)
	require.NoError(t, err)
	c, hi := claimed(t, s, f, one, "hi", T0())
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{hi}, Withdraw: wids, Done: true}}, T0()))
	mine, err := s.PeekDue(ctx, one.ID, later)
	require.NoError(t, err)
	assert.Empty(t, mine, "its own timers withdrawn and its message consumed")
	after, err := s.LedgerSince(ctx, s2ID, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, before, after, "the other session's ledger is as it was")
	due, err := s.PeekDue(ctx, other.ID, later)
	require.NoError(t, err)
	assert.ElementsMatch(t, append([]int64{theirs}, timerSeqs(t, before, other.ID)...), seqs(due), "the other session's timers of the same ids and its post, still pending")
}

// timerSeqs is the seqs of the messages agent sent itself in es.
func timerSeqs(t *testing.T, es []domain.LedgerEntry, agent string) []int64 {
	t.Helper()
	var out []int64
	for _, e := range es {
		if e.Entry == "message" && e.FromAgent == agent && e.ToAgent == agent {
			out = append(out, e.Seq)
		}
	}
	require.Len(t, out, 2, "its two timers")
	return out
}
