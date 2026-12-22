package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A child's lifecycle event when the child owes no report (D8, 3). Found by
// the fixer and extender stories (docs/2026-11-10-design-activity.md §5, 3): minutes
// after the task's reply, the workspace closed idle, its `closed`
// child_event woke the agent, the agent's turn called the model, and the
// model told the person again that it had finished. A workspace never
// reports, so its events answer nothing the agent waits for: the event is
// recorded for the agent's next real turn (a line in its context) and
// starts no model call by itself.

func childEvent(h *harness, seq int64, from, urn, event string) domain.Message {
	m := h.msg(seq, domain.KindChildEvent, string(domain.ChildEventPayload(domain.Agent{ID: from, DefinitionURN: urn, Status: domain.AgentClosed}, domain.ChildEvent{Event: event})))
	m.FromAgent = from
	return m
}

func TestAWorkspaceClosingStartsNoModelCall(t *testing.T) {
	h := workspaceHarness(t)
	h.gw.plan = []reply{{text: "Thank you for the information. I've already completed the task."}}
	res := h.run(h.request(h.turn([]domain.Message{childEvent(h, 1, "w1", "care:workspace:1", domain.ChildEventClosed)})))
	assert.Empty(t, h.gw.requests(), "no model call")
	assert.Empty(t, res.Reply, "and no reply")
	assert.True(t, res.Passed, "the turn passes: nothing said, afterTurn skipped")
	var heard []string
	for _, it := range h.journaled() {
		if it.Arbor != nil && it.Arbor.Kind == string(domain.KindChildEvent) {
			heard = append(heard, it.Arbor.From)
		}
	}
	assert.Equal(t, []string{"w1"}, heard, "the event is recorded")
}

func TestTheNextRealTurnReadsTheWorkspacesClose(t *testing.T) {
	h := workspaceHarness(t)
	res := h.run(h.request(h.turn([]domain.Message{childEvent(h, 1, "w1", "care:workspace:1", domain.ChildEventClosed)})))
	require.Empty(t, h.gw.requests())
	h.settle(res)

	h.gw.plan = []reply{{text: "The workspace closed; I will open a new one."}}
	res = h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"run the tests again"}`)})))
	require.Len(t, h.gw.requests(), 1)
	sent, err := json.Marshal(h.gw.requests()[0].Items)
	require.NoError(t, err)
	assert.Contains(t, string(sent), "[event from child w1] closed", "the next real turn's context carries the event")
	assert.Equal(t, "The workspace closed; I will open a new one.", res.Reply)
}

// A child still owed a report is another matter: its close or failure
// means the report will never come, and the agent hears it at once.
func TestAResearcherClosingBeforeItReportedStillRunsTheModel(t *testing.T) {
	h := workspaceHarness(t)
	h.gw.plan = []reply{{text: "alpha closed without an answer."}}
	res := h.run(h.request(h.turn([]domain.Message{childEvent(h, 1, "k1", "care:researcher:1", domain.ChildEventClosed)})))
	assert.Len(t, h.gw.requests(), 1)
	assert.Equal(t, "alpha closed without an answer.", res.Reply)
}

// The workspace's event beside a message that wakes the model is read in
// that turn, as any item is.
func TestAWorkspaceEventBesideAUserMessageIsReadWithIt(t *testing.T) {
	h := workspaceHarness(t)
	h.gw.plan = []reply{{text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{childEvent(h, 1, "w1", "care:workspace:1", domain.ChildEventClosed), h.msg(2, domain.KindUserMsg, `{"text":"status?"}`)})))
	require.Len(t, h.gw.requests(), 1)
	sent, err := json.Marshal(h.gw.requests()[0].Items)
	require.NoError(t, err)
	assert.Contains(t, string(sent), "[event from child w1] closed")
}
