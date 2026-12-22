package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Task status (model.md §7.3a): the agent's own state (domain.AgentState,
// docs/2026-10-04-design-agent.md 3b), which the runtime commits like any state, and a
// `status` entry it emits; a read shows the lifecycle's parked over it
// (its projection, domain.Shown). The runtime sets no status of its own.

func (h *harness) statusEvents(sessionID string) []domain.TaskStatusPayload {
	h.t.Helper()
	all, err := h.coord.LedgerSince(context.Background(), sessionID, 0, 1000)
	require.NoError(h.t, err)
	var out []domain.TaskStatusPayload
	for _, e := range all {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventStatus {
			var p domain.TaskStatusPayload
			require.NoError(h.t, json.Unmarshal(e.Payload, &p))
			out = append(out, p)
		}
	}
	return out
}

// A checkpoint carrying the agent's state forces its commit (as a module's
// state change does), with the `status` entry it emits.
func TestACheckpointsStatusCommitsWithIt(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.CommitPolicy = CommitEveryModelCall })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	st := domain.TaskStatus{Text: "reading RFC 2308", At: h.clock.Now(), By: domain.TaskStatusByAgent}
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			// not a model response: only the state forces the commit
			state := domain.UpdateAgentState(tc.Agent.State, func(s *domain.AgentState) { s.Status = &st })
			return tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"tool","id":"a"}]`), State: state, Projection: domain.ProjectAgent(state),
				Send: []domain.Send{domain.StatusSend(tc.Agent.ID, st)}})
		}
	})
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Done: true})
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	require.Len(t, h.steps(f.root.ID, 2), 2, "the status's checkpoint committed on its own")
	got := domain.Shown(h.agent(f.root.ID)).StatusShown()
	assert.Equal(t, "reading RFC 2308", got.Text)
	assert.Equal(t, domain.TaskStatusByAgent, got.By)
	assert.Equal(t, []domain.TaskStatusPayload{{AgentID: f.root.ID, Text: "reading RFC 2308", By: domain.TaskStatusByAgent}}, h.statusEvents(f.session.ID))
}

// A park for good says "parked"; a provider park between retry attempts
// does not.
func TestAParkSetsParkedOnlyForGood(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(parked())
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "turn end").Outcome)
	got := domain.Shown(h.agent(f.root.ID)).StatusShown()
	assert.Equal(t, domain.TaskStatus{Text: domain.TaskStatusParked, At: h.clock.Now(), By: domain.TaskStatusByPlatform}, got)
	assert.Empty(t, h.statusEvents(f.session.ID), "the lifecycle says it; the runtime emits no status")

	h2 := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"park","retry_wakes":1}`)
	f2 := h2.createForest(mods)
	h2.bootDirect(f2)
	h2.start()
	h2.beh.set(func(b *fakeBehavior) {
		b.fail = domain.Unavailable("model gateway", errors.New("no candidate served the call"))
	})
	h2.post(f2, "hi", h2.clock.Now())
	recv(t, h2.beh.started, "Receive")
	recv(t, h2.beh.steps, "step")
	assert.Equal(t, exitParked, recv(t, h2.turnEnds, "park").Outcome)
	assert.True(t, domain.Shown(h2.agent(f2.root.ID)).StatusShown().IsZero(), "retrying, not parked")
}
