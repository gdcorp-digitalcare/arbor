package domain_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The agent's own state is one typed value under one key of the actor's
// state; the bundle's keys beside it are left alone.
func TestAgentState_OneKeyBesideTheBundles(t *testing.T) {
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	st := json.RawMessage(`{"n":1}`)
	st = domain.WithSkills(st, &domain.SkillsState{Loaded: []string{"combat"}})
	st = domain.WithTools(st, &domain.ToolsState{Loaded: []domain.LoadedTool{{Name: "dig", LastUsed: 2}}})
	st = domain.WithJoin(st, &domain.JoinState{ID: "j", Children: []string{"c"}, Deadline: at})
	st = domain.WithChildren(st, &domain.ChildrenState{Reported: map[string]int64{"c": 3}})
	st = domain.WithHeld(st, &domain.HoldState{Calls: []domain.HeldCall{{CallID: "k", Tool: "roll", Reason: domain.HoldClient, RequestedAt: at, ExpiresAt: at}}})
	st = domain.UpdateAgentState(st, func(s *domain.AgentState) {
		s.Phase, s.Summary = "chatting", "the front door"
		s.Status = &domain.TaskStatus{Text: "reading", At: at, By: domain.TaskStatusByAgent}
	})
	var obj map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(st, &obj))
	assert.Len(t, obj, 2, "the bundle's key and the agent's own")
	assert.JSONEq(t, `1`, string(obj["n"]))
	assert.JSONEq(t, `{"phase":"chatting","summary":"the front door","status":{"text":"reading","at":"2026-10-04T12:00:00Z","by":"agent"},
		"skills":{"loaded":["combat"]},"tools":{"loaded":[{"name":"dig","last_used":2}]},
		"held":{"calls":[{"call_id":"k","tool":"roll","reason":"client","requested_at":"2026-10-04T12:00:00Z","expires_at":"2026-10-04T12:00:00Z"}]},
		"join":{"id":"j","children":["c"],"deadline":"2026-10-04T12:00:00Z"},"children":{"reported":{"c":3}}}`, string(obj[domain.StateKeyAgent]))

	j, ok := domain.JoinOf(st)
	require.True(t, ok)
	assert.Equal(t, []string{"c"}, j.Children)
	sk, ok := domain.SkillsOf(st)
	require.True(t, ok)
	assert.Equal(t, []string{"combat"}, sk.Loaded)

	cleared := domain.WithAgentState(st, domain.AgentState{})
	assert.JSONEq(t, `{"n":1}`, string(cleared), "nothing kept: the key goes")
	assert.Equal(t, domain.AgentState{}, domain.AgentStateOf(json.RawMessage(`[1]`)), "a state that is not an object keeps nothing")
}

// A read shows the agent's projection, never its state, with the
// lifecycle's parked and closed over its status (docs/2026-10-04-design-agent.md
// decision 2).
func TestShown_TheProjectionWithTheLifecycleOverIt(t *testing.T) {
	at := time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)
	kept := domain.UpdateAgentState(nil, func(s *domain.AgentState) {
		s.Status = &domain.TaskStatus{Text: "reading", At: at, By: domain.TaskStatusByAgent}
		s.Summary, s.Phase = "dig the north field", "digging"
		s.Held = &domain.HoldState{Calls: []domain.HeldCall{{CallID: "c1", Tool: "roll", Reason: domain.HoldClient, TokenHash: "secret"}}}
	})
	a := domain.Agent{Status: domain.AgentRunning, State: kept}
	assert.True(t, domain.Shown(a).StatusShown().IsZero(), "the state is not read")
	a.Projection = domain.ProjectAgent(kept)
	shown := domain.Shown(a)
	assert.Equal(t, "reading", shown.StatusShown().Text)
	assert.Equal(t, "dig the north field", shown.Summary)
	assert.Equal(t, "digging", shown.Phase)
	require.Len(t, shown.Held, 1)
	assert.Empty(t, shown.Held[0].TokenHash, "a token's hash stays in the state")
	a.Status = domain.AgentParked
	assert.Equal(t, domain.TaskStatus{Text: domain.TaskStatusParked, By: domain.TaskStatusByPlatform}, domain.Shown(a).StatusShown())
	closed := at.Add(time.Minute)
	a.Status, a.ClosedAt = domain.AgentClosed, &closed
	assert.Equal(t, domain.TaskStatus{Text: domain.TaskStatusClosed, At: closed, By: domain.TaskStatusByPlatform}, domain.Shown(a).StatusShown())
	assert.True(t, domain.Shown(domain.Agent{Status: domain.AgentRunning}).StatusShown().IsZero())
	assert.JSONEq(t, `{}`, string(domain.ProjectAgent(nil)), "an agent that shows nothing replaces what it showed")

	lease := at.Add(time.Minute)
	a.LeaseHolder, a.LeaseExpiresAt, a.Epoch = "node-a", &lease, 2
	assert.True(t, domain.Receiving(a, at), "receiving: the claim is live and its turn open")
	assert.False(t, domain.Receiving(a, lease.Add(time.Second)), "the lease lapsed")
	a.FinalEpoch = 2
	assert.False(t, domain.Receiving(a, at), "its turn's final step committed: between turns, the lease live")
}

type entries []domain.ActorEntry

func (es entries) Head(context.Context) (int64, error) { return int64(len(es)), nil }
func (es entries) From(_ context.Context, i int64) domain.LedgerIterator {
	return &iter{es: es, i: max(int(i), 1) - 1, step: 1}
}
func (es entries) Back(_ context.Context, i int64) domain.LedgerIterator {
	if i <= 0 {
		i = int64(len(es))
	}
	return &iter{es: es, i: int(i) - 1, step: -1}
}

type iter struct {
	es      entries
	i, step int
}

func (it *iter) Next(context.Context) (domain.ActorEntry, bool, error) {
	if it.i < 0 || it.i >= len(it.es) {
		return domain.ActorEntry{}, false, nil
	}
	e := it.es[it.i]
	it.i += it.step
	return e, true, nil
}

// A behavior reads the turn the previous claims left unfinished from its own
// ledger: every step since the actor's last final step, across however many
// epochs it took (a resumed turn that crashed again), oldest first, with the
// whole batch they consumed.
func TestUnfinishedTurn_FromTheLedger(t *testing.T) {
	ctx := context.Background()
	rec := func(idx, epoch int64, step int, final bool, body string) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorRecorded, Epoch: epoch, Step: step, Body: json.RawMessage(body),
			Recorded: &domain.TurnStep{Epoch: epoch, Step: step, Final: final, Entries: json.RawMessage(body)}}
	}
	recv := func(idx, epoch int64, step int, seq int64) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorReceived, Epoch: epoch, Step: step, Seq: seq}
	}
	ledger := entries{recv(1, 1, 1, 7), rec(2, 1, 1, true, `[1]`), recv(3, 2, 1, 8), rec(4, 2, 1, false, `[2]`), rec(5, 2, 2, false, `[3]`)}

	steps, err := domain.UnfinishedTurn(ctx, ledger, "a", 3)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, 1, steps[0].Step)
	assert.JSONEq(t, `[2]`, string(steps[0].Entries))
	assert.Equal(t, 2, steps[1].Step)
	assert.Equal(t, "a", steps[0].AgentID)

	none, err := domain.UnfinishedTurn(ctx, ledger[:2], "a", 2)
	require.NoError(t, err)
	assert.Empty(t, none, "the last step was final")
	// the turn resumed in epoch 3 crashed again after a step, and epoch 4
	// was claimed and ended with no commit: a claim at 4 or 5 resumes the
	// whole turn, epochs 2 and 3, with the batch epoch 2 consumed
	again := append(ledger[:5:5], rec(6, 3, 1, false, `[4]`))
	for _, epoch := range []int64{4, 5} {
		steps, err = domain.UnfinishedTurn(ctx, again, "a", epoch)
		require.NoError(t, err)
		require.Len(t, steps, 3, "epoch %d", epoch)
		var at [][2]int64
		for _, s := range steps {
			at = append(at, [2]int64{s.Epoch, int64(s.Step)})
		}
		assert.Equal(t, [][2]int64{{2, 1}, {2, 2}, {3, 1}}, at, "one journal, oldest first")
		assert.Equal(t, []int64{8}, steps[0].Processed, "the batch the turn began with")
		assert.JSONEq(t, `[4]`, string(steps[2].Entries))
	}
	// what the activation's own epoch committed is not the previous claims'
	steps, err = domain.UnfinishedTurn(ctx, append(again[:6:6], rec(7, 5, 1, false, `[5]`)), "a", 5)
	require.NoError(t, err)
	require.Len(t, steps, 3)
	none, err = domain.UnfinishedTurn(ctx, append(again[:6:6], rec(7, 4, 1, true, `[]`)), "a", 5)
	require.NoError(t, err)
	assert.Empty(t, none, "a final step ends the turn, whichever epoch committed it")

	none, err = domain.UnfinishedTurn(ctx, nil, "a", 3)
	require.NoError(t, err)
	assert.Empty(t, none, "no reader, nothing to resume")

	// a reader that carries no whole rows: the consumed seqs come from the
	// received entries of the same epoch and step
	bare := entries{recv(1, 1, 1, 7), {Index: 2, Kind: domain.ActorRecorded, Epoch: 1, Step: 1, Body: json.RawMessage(`[]`)},
		recv(3, 2, 1, 9), {Index: 4, Kind: domain.ActorRecorded, Epoch: 2, Step: 1, Body: json.RawMessage(`[]`)}}
	steps, err = domain.UnfinishedTurn(ctx, bare, "a", 3)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, []int64{7}, steps[0].Processed)
	assert.Equal(t, []int64{9}, steps[1].Processed)
}
