package runtime

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// noteTypes is the types of a step's notes, in order.
func noteTypes(ns []domain.Note) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.Type)
	}
	return out
}

// A step's notes say what it did and nothing it did not (commit): one state
// note for a step that wrote the state, one bound note for a step that
// bound even a single address, one labels note for a step that set even a
// single label; a step that did none of these carries none of them. And a
// step that leaves the state alone does not make the actor's state unknown:
// the next step that writes it still names the state it replaces.
func TestAStepsNotesSayExactlyWhatItDid(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ClaimDelayBase = time.Hour })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	child := domain.Agent{
		ID: id("child"), SessionID: f.session.ID, ParentID: f.root.ID, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0,
	}
	boot := domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: f.root.ID, Kind: domain.KindBoot, Payload: raw(`{}`)}
	h.beh.script(f.root.ID,
		// one of each: a state, one binding (the spawn's), one label
		domain.Step{Recorded: raw(`[]`), State: raw(`{"n":1}`), Send: []domain.Send{domain.SpawnSend(child, boot)}, Labels: map[string]string{"review": "needed"}},
		domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning}, // none of them (a status is no state)
		domain.Step{Recorded: raw(`[]`), State: raw(`{"n":2}`), Done: true},
	)
	h.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "go", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	require.Equal(t, exitFinal, h.turnEndOf(f.root.ID, "the root's turn").Outcome)

	st := h.steps(f.root.ID, tc.Agent.Epoch)
	require.Len(t, st, 3)
	assert.ElementsMatch(t, []string{domain.NoteState, domain.NoteBound, domain.NoteLabels, domain.NoteActivity}, noteTypes(st[0].Notes), "one note of each, and the step's activity")
	assert.Equal(t, map[string]string{"review": "needed"}, domain.LabelsOf(st[0].Notes))
	assert.Len(t, domain.BoundOf(st[0].Notes), 1)
	assert.Equal(t, []string{domain.NoteActivity}, noteTypes(st[1].Notes), "a step that wrote no state, bound nothing and set no label carries its activity's note alone")
	c1, ok := domain.StateChangeOf(st[0].Notes)
	require.True(t, ok)
	c3, ok := domain.StateChangeOf(st[2].Notes)
	require.True(t, ok)
	assert.Equal(t, c1.SHA256, c3.Before, "the state step 1 wrote is what step 3 replaced, a stateless step between")
}
