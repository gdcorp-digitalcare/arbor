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

// opaqueScenarios pin that an actor's state and a step's recorded entries
// are the behavior's bytes, opaque to the kernel (docs/model.md §2.4): what
// a write gives is what every read returns, byte for byte, not a JSON
// equivalent of it (a duplicate key, the key order, a number's spelling and
// the whitespace all survive). JSONEq could not tell; these compare bytes.
var opaqueScenarios = map[string]func(*testing.T, StepsStore){
	"StateAndRecordedAreKeptByteForByte": testOpaqueBytes,
}

// odd is JSON a normalizing store would rewrite: a duplicate key, keys out
// of order, a trailing zero, a spelled exponent, whitespace.
const odd = `{"b": 1, "a": 2.50, "a": 3,  "e": 1E2 }`

func testOpaqueBytes(t *testing.T, s StepsStore) {
	ctx := context.Background()
	f := newForest(s1ID)
	f.one.State = raw(`{"z": 1, "y" : [ 1.0 ]}`)
	require.NoError(t, s.CreateSession(ctx, f.session, []domain.Agent{f.one, f.two},
		[]domain.Message{boot(f, f.one), boot(f, f.two)}, nil))
	a, err := s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, `{"z": 1, "y" : [ 1.0 ]}`, string(a.State), "a root's state as created")

	c, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	child := domain.Agent{ID: id("child"), SessionID: s1ID, ParentID: f.one.ID, DefinitionURN: "care:r:1",
		Status: domain.AgentInitializing, State: raw(`{"q":"x",  "q":"y"}`), MaxLifetimeAt: T0().Add(time.Hour), CreatedAt: T0()}
	recorded := `[{"type":"message", "text":"hi"}, ` + odd + `]`
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(recorded), Consumed: seqs(c.Due), State: raw(odd), Status: domain.AgentRunning, Done: true,
			Send: []domain.Send{domain.SpawnSend(child, domain.Message{ID: id("boot"), SessionID: s1ID, ToAgent: child.ID, FromAgent: f.one.ID,
				Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: T0(), CreatedAt: T0()})}}}, T0()))

	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, odd, string(a.State), "the committed state")
	got, err := s.GetAgent(ctx, child.ID)
	require.NoError(t, err)
	assert.Equal(t, `{"q":"x",  "q":"y"}`, string(got.State), "a spawned child's state")
	agents, err := s.ListAgents(ctx, s1ID)
	require.NoError(t, err)
	for _, x := range agents {
		if x.ID == f.one.ID {
			assert.Equal(t, odd, string(x.State), "the state as listed")
		}
	}

	steps, err := s.LoadSteps(ctx, f.one.ID, c.Agent.Epoch)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	assert.Equal(t, recorded, string(steps[0].Entries), "the step's entries as loaded")
	ledger, err := s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	var seen bool
	for _, e := range ledger {
		if e.Entry == domain.EntryStep && e.Step.AgentID == f.one.ID {
			assert.Equal(t, recorded, string(e.Step.Entries), "the step's entries on the session ledger")
			seen = true
		}
	}
	assert.True(t, seen, "the step is on the ledger")
	own, err := s.ActorLedger(ctx, s1ID, f.one.ID, 0, 0, false)
	require.NoError(t, err)
	seen = false
	for _, e := range own {
		if e.Entry == domain.EntryStep {
			assert.Equal(t, recorded, string(e.Body), "the step's entries on the actor's own ledger")
			seen = true
		}
	}
	assert.True(t, seen, "the step is on the actor's own ledger")

	// a non-final step's entries come back to the claim that resumes it
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, c.Agent.Epoch))
	_, _, err = s.InsertMessage(ctx, userMsg(f, f.one, "again", T0()), T0())
	require.NoError(t, err)
	c2, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeA, ttl, T0())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: c2.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(odd), Consumed: seqs(c2.Due)}}, T0()))
	resumed, ok, err := s.ClaimAgent(ctx, f.one.ID, nodeB, ttl, T0().Add(ttl))
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, resumed.Resume, 1)
	assert.Equal(t, odd, string(resumed.Resume[0].Entries), "the unfinished turn's entries as resumed")

	// an empty State is no state: the step leaves the state as it was
	require.NoError(t, s.CommitStep(ctx, domain.StepCommit{AgentID: f.one.ID, Epoch: resumed.Agent.Epoch, Step: 1, Node: nodeB,
		Out: domain.Step{Recorded: raw(`[]`), State: raw(``), Done: true}}, T0().Add(ttl)))
	a, err = s.GetAgent(ctx, f.one.ID)
	require.NoError(t, err)
	assert.Equal(t, odd, string(a.State), "an empty State changes nothing")
	require.NoError(t, s.ReleaseLease(ctx, f.one.ID, resumed.Agent.Epoch))

	// a fork copies the bytes (re-keyed, which changes none of these), and
	// starts an actor from a state it is given as given
	ledger, err = s.LedgerSince(ctx, s1ID, 0, 0)
	require.NoError(t, err)
	ids := map[string]string{f.one.ID: id("fone"), f.two.ID: id("ftwo"), child.ID: id("fchild")}
	cmd := domain.ForkCmd{From: s1ID, At: ledger[len(ledger)-1].Pos, NewID: beside(s1ID, id("fork")), AgentIDs: ids,
		BindingIDs: map[string]string{}, States: map[string]json.RawMessage{f.two.ID: raw(`{"given" : true, "given": 0}`)}, By: "op-1"}
	_, err = s.ForkSession(ctx, cmd, T0().Add(time.Hour))
	require.NoError(t, err)
	forked, err := s.GetAgent(ctx, ids[f.one.ID])
	require.NoError(t, err)
	assert.Equal(t, odd, string(forked.State), "the fork's copy of the state")
	forked, err = s.GetAgent(ctx, ids[f.two.ID])
	require.NoError(t, err)
	assert.Equal(t, `{"given" : true, "given": 0}`, string(forked.State), "a fork actor's given state")
	forked, err = s.GetAgent(ctx, ids[child.ID])
	require.NoError(t, err)
	assert.Equal(t, `{"q":"x",  "q":"y"}`, string(forked.State), "the fork's copy of the child's state")
	ledger, err = s.LedgerSince(ctx, cmd.NewID, 0, 0)
	require.NoError(t, err)
	var copied []string
	for _, e := range ledger {
		if e.Entry == domain.EntryStep && e.Step.AgentID == ids[f.one.ID] {
			copied = append(copied, string(e.Step.Entries))
		}
	}
	assert.Contains(t, copied, recorded, "the fork's copy of the step's entries")
}
