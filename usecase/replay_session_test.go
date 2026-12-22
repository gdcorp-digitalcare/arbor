package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// consume runs a turn of agent that consumes what is due and commits a
// final step.
func consume(t *testing.T, coord *memory.CoordinationStore, agent string) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := coord.ClaimAgent(ctx, agent, "n", time.Minute, T0)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agent, Epoch: c.Agent.Epoch, Step: 1, Node: "n",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Done: true}}, T0))
	require.NoError(t, coord.ReleaseLease(ctx, agent, c.Agent.Epoch))
}

// A replay fork is fed its origin's inputs after the fork point one at a
// time, each once the fork is at rest, to the actor standing where the
// origin's did; then it is done.
func TestFeedReplay_PostsTheOriginsInputsOneAtATime(t *testing.T) {
	ctx := as(employee)
	coord := memory.NewCoordinationStore()
	a := newCompareSession(t, coord, "a")
	a.turn("front", "hi", "hello", "hello", "")
	at := a.end()
	a.turn("front", "and?", "and so", "and so", "")
	a.turn("back", "note", "noted", "noted", "")
	_, err := coord.ForkSession(context.Background(), domain.ForkCmd{From: "a", At: at, NewID: "f", AgentIDs: map[string]string{"a-front": "f-front", "a-back": "f-back"},
		By: "emp-1", Params: json.RawMessage(`{"fork":{"from":"a","at":` + itoaUC(at) + `,"model":"recorded","replay":true}}`)}, T0)
	require.NoError(t, err)
	feed := usecase.FeedReplay{Coord: coord, Clock: memory.NewClock(T0), IDs: memory.NewIDGen("feed")}

	res, err := call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed, "at rest: the first input after the fork point")
	assert.JSONEq(t, `{"text":"and?"}`, string(res.Fed.Payload))
	assert.Equal(t, 1, res.Left)
	assert.False(t, res.Done)
	led, err := coord.LedgerSince(context.Background(), "f", 0, 0)
	require.NoError(t, err)
	last := led[len(led)-1]
	assert.Equal(t, "f-front", last.ToAgent, "to the fork's front")
	assert.Equal(t, string(domain.KindUserMsg), last.Kind)

	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed, "not at rest: the input is not consumed yet")
	assert.False(t, res.AtRest)
	assert.Equal(t, 1, res.Left)

	consume(t, coord, "f-front")
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	require.NotNil(t, res.Fed)
	assert.JSONEq(t, `{"text":"note"}`, string(res.Fed.Payload))
	assert.Equal(t, 0, res.Left)

	consume(t, coord, "f-back")
	res, err = call0(ctx, coord, "f", feed.Do)
	require.NoError(t, err)
	assert.Nil(t, res.Fed)
	assert.True(t, res.Done, "nothing left, at rest")

	_, err = call0(ctx, coord, "a", feed.Do)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "the origin is no fork: %v", err)
	_, err = call0(as(customer), coord, "f", feed.Do)
	assert.True(t, domain.HasCode(err, "auth"), "an operator's: %v", err)
}

// A replay fork's session view carries its branch point as
// params.fork.branch, read from its replay_branched fact.
func TestGetSession_AReplayForkShowsItsBranch(t *testing.T) {
	ctx := context.Background()
	coord := memory.NewCoordinationStore()
	a := newCompareSession(t, coord, "a")
	a.turn("front", "hi", "hello", "hello", "")
	at := a.end()
	_, err := coord.ForkSession(ctx, domain.ForkCmd{From: "a", At: at, NewID: "f", AgentIDs: map[string]string{"a-front": "f-front", "a-back": "f-back"},
		By: "emp-1", Params: json.RawMessage(`{"fork":{"from":"a","at":` + itoaUC(at) + `},"intercepts":[{"cutpoint":"model","mode":"recorded"}]}`)}, T0)
	require.NoError(t, err)
	get := usecase.GetSession{Coord: coord}
	res, err := call0(as(employee), coord, "f", get.Do)
	require.NoError(t, err)
	mark, _ := domain.ForkOf(res.Session.Params)
	assert.Nil(t, mark.Branch, "no branch yet")

	branch, err := json.Marshal(domain.ReplayBranch{Agent: "f-front", Definition: "front", Epoch: 2, Call: 1, Exchange: "art_x", Diff: []string{domain.ReplayPartItems}, Item: 3})
	require.NoError(t, err)
	require.NoError(t, coord.AppendEvents(ctx, "f", []domain.LedgerEvent{{AgentID: "f-front", Kind: domain.LedgerEventReplayBranched, Payload: branch}}, T0))
	res, err = call0(as(employee), coord, "f", get.Do)
	require.NoError(t, err)
	mark, _ = domain.ForkOf(res.Session.Params)
	require.NotNil(t, mark.Branch)
	assert.Equal(t, "art_x", mark.Branch.Exchange)
	assert.Equal(t, 3, mark.Branch.Item)
	assert.Positive(t, mark.Branch.Pos)
}
