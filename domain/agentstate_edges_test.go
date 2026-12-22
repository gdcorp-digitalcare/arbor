package domain_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The agent state's edges (docs/2026-11-15-report-mutation-triage-kernel-a.md,
// domain/agentstate.go): what makes a state empty, what a damaged state
// reads as, what a projection keeps of a join, and the turn a claim
// resumes when the ledger it reads is long or fails.

// Every field of the state makes it not empty, each alone: a state that
// looks empty is dropped from the actor's state at the next write.
func TestEveryFieldAloneMakesAnAgentStateNotEmpty(t *testing.T) {
	require.True(t, domain.AgentState{}.IsZero())
	for name, s := range map[string]domain.AgentState{
		"phase":    {Phase: "p"},
		"summary":  {Summary: "s"},
		"status":   {Status: &domain.TaskStatus{Text: "t"}},
		"skills":   {Skills: &domain.SkillsState{}},
		"tools":    {Tools: &domain.ToolsState{}},
		"held":     {Held: &domain.HoldState{}},
		"join":     {Join: &domain.JoinState{}},
		"children": {Children: &domain.ChildrenState{}},
		"inbox":    {Inbox: &domain.InboxState{}},
		"calls":    {Calls: &domain.CallsState{}},
		"shown":    {Shown: map[string]json.RawMessage{"k": json.RawMessage(`1`)}},
		"timers":   {Timers: []string{"t1"}},
	} {
		assert.False(t, s.IsZero(), name)
	}
}

// A state under the agent's key that does not read as an AgentState reads as
// none, not as what could be read of it before the error.
func TestADamagedAgentStateReadsAsNone(t *testing.T) {
	damaged := json.RawMessage(`{"arbor":{"phase":"p","calls":"not an object"}}`)
	assert.Equal(t, domain.AgentState{}, domain.AgentStateOf(damaged))
	assert.Equal(t, domain.AgentState{}, domain.AgentStateOf(json.RawMessage(`{"arbor":5}`)))
	assert.Equal(t, domain.AgentState{}, domain.AgentStateOf(json.RawMessage(`{}`)))
}

// A state that cannot be written (a shown value that is not JSON) leaves the
// actor's state as it was.
func TestAnAgentStateThatCannotBeMarshalledLeavesTheStateAsItWas(t *testing.T) {
	state := json.RawMessage(`{"bundle":{"a":1},"arbor":{"phase":"p"}}`)
	got := domain.WithAgentState(state, domain.AgentState{Shown: map[string]json.RawMessage{"k": json.RawMessage(`{bad`)}})
	assert.JSONEq(t, string(state), string(got))
}

// A projection carries the join only while it waits on a child.
func TestAProjectionCarriesAJoinOnlyWhileItWaitsOnAChild(t *testing.T) {
	deadline := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	project := func(j *domain.JoinState) domain.AgentProjection {
		state := domain.WithAgentState(nil, domain.AgentState{Phase: "p", Join: j})
		return domain.AgentProjectionOf(domain.ProjectAgent(state))
	}
	assert.Nil(t, project(&domain.JoinState{Deadline: deadline}).Join, "a join on no child is not shown")
	assert.Nil(t, project(&domain.JoinState{Children: []string{}, Deadline: deadline}).Join)
	one := project(&domain.JoinState{ID: "j", Children: []string{"c1"}, Deadline: deadline, Wake: "w"})
	require.NotNil(t, one.Join, "a join on one child is")
	assert.Equal(t, []string{"c1"}, one.Join.Children)
	assert.Equal(t, "j", one.Join.ID)
	two := project(&domain.JoinState{Children: []string{"c1", "c2"}, Deadline: deadline})
	require.NotNil(t, two.Join)
	assert.Equal(t, []string{"c1", "c2"}, two.Join.Children)
}

// A projection that does not read as one reads as none.
func TestADamagedProjectionReadsAsNone(t *testing.T) {
	assert.Equal(t, domain.AgentProjection{}, domain.AgentProjectionOf(json.RawMessage(`{"summary":"s","status":5}`)),
		"nothing of it is kept once it fails to read")
	assert.Equal(t, domain.AgentProjection{}, domain.AgentProjectionOf(nil))
	assert.Equal(t, "s", domain.AgentProjectionOf(json.RawMessage(`{"summary":"s"}`)).Summary)
}

// failingLedger is a ledger whose reading fails after the entries it has.
type failingLedger struct {
	entries
	err error
}

func (l failingLedger) Back(ctx context.Context, i int64) domain.LedgerIterator {
	return &failingIter{inner: l.entries.Back(ctx, i), err: l.err}
}

type failingIter struct {
	inner domain.LedgerIterator
	err   error
	n     int
}

func (it *failingIter) Next(ctx context.Context) (domain.ActorEntry, bool, error) {
	if it.n >= 1 {
		return domain.ActorEntry{}, false, it.err
	}
	it.n++
	return it.inner.Next(ctx)
}

// The ledger's own failure is the claim's: a turn is never resumed from half
// of what was read.
func TestAFailedLedgerReadFailsTheResume(t *testing.T) {
	boom := errors.New("ledger down")
	rec := func(idx, epoch int64, step int) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorRecorded, Epoch: epoch, Step: step,
			Recorded: &domain.TurnStep{Epoch: epoch, Step: step, Entries: json.RawMessage(`[]`)}}
	}
	l := failingLedger{entries: entries{rec(1, 2, 1), rec(2, 2, 2), rec(3, 2, 3)}, err: boom}
	steps, err := domain.UnfinishedTurn(context.Background(), l, "a", 3)
	require.ErrorIs(t, err, boom)
	assert.Nil(t, steps)
}

// A turn that took four steps is read oldest first, whole.
func TestAResumedTurnOfFourStepsIsReadOldestFirst(t *testing.T) {
	rec := func(idx, epoch int64, step int) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorRecorded, Epoch: epoch, Step: step,
			Recorded: &domain.TurnStep{Epoch: epoch, Step: step, Entries: json.RawMessage(`[]`)}}
	}
	ledger := entries{rec(1, 2, 1), rec(2, 2, 2), rec(3, 2, 3), rec(4, 2, 4)}
	steps, err := domain.UnfinishedTurn(context.Background(), ledger, "a", 3)
	require.NoError(t, err)
	var order []int
	for _, s := range steps {
		order = append(order, s.Step)
	}
	assert.Equal(t, []int{1, 2, 3, 4}, order)
	ledger = append(ledger, rec(5, 3, 1))
	steps, err = domain.UnfinishedTurn(context.Background(), ledger, "a", 4)
	require.NoError(t, err)
	order = nil
	for _, s := range steps {
		order = append(order, s.Step)
	}
	assert.Equal(t, []int{1, 2, 3, 4, 1}, order, "five steps over two epochs")
}

// A reader that carries no whole rows gives each step the seqs its own
// received entries name, whichever step carries a whole row, and a received
// entry with no seq names nothing.
func TestAStepReadWithoutItsRowTakesItsSeqsFromTheReceivedEntries(t *testing.T) {
	recv := func(idx, epoch int64, step int, seq int64) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorReceived, Epoch: epoch, Step: step, Seq: seq}
	}
	bare := func(idx, epoch int64, step int) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorRecorded, Epoch: epoch, Step: step, Body: json.RawMessage(`[]`)}
	}
	whole := domain.ActorEntry{Index: 2, Kind: domain.ActorRecorded, Epoch: 2, Step: 1, Body: json.RawMessage(`[]`),
		Recorded: &domain.TurnStep{Epoch: 2, Step: 1, Processed: []int64{4}, Entries: json.RawMessage(`[]`)}}
	ledger := entries{
		recv(1, 2, 1, 4), whole,
		recv(3, 2, 2, 1), recv(4, 2, 2, 0), bare(5, 2, 2),
	}
	steps, err := domain.UnfinishedTurn(context.Background(), ledger, "a", 3)
	require.NoError(t, err)
	require.Len(t, steps, 2)
	assert.Equal(t, []int64{4}, steps[0].Processed, "the whole row's own")
	assert.Equal(t, []int64{1}, steps[1].Processed, "seq 1 is a seq, seq 0 is none, and the step after a whole one is filled too")
}
