package loop_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// serverItem is a block the provider ran itself, kept whole as an item of
// its own type.
func serverItem(kind, id string) domain.Item {
	return domain.Item{Type: domain.ItemType(kind), ID: id,
		ProviderData: json.RawMessage(`{"provider":"anthropic","raw":{"type":"` + kind + `","id":"` + id + `"}}`)}
}

func paused(text string, items ...domain.Item) reply {
	return reply{text: text, calls: items, finish: model.FinishPause, detail: "pause_turn"}
}

// A response the provider paused is not the answer: the loop calls again
// over the conversation as it is with that response appended (its server
// blocks among the items, in order) and no new user message, and the reply
// is the continuation's. Each call is a model step of its own.
func TestAPausedTurnIsContinuedWithItsOwnResponseAppended(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{
		paused("Searching. ", serverItem("server_tool_use", "srv_1")),
		{text: "Found it."},
	}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"look it up"}`)})))
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Equal(t, "Found it.", res.Reply)

	reqs := h.gw.requests()
	require.Len(t, reqs, 2)
	first, second := reqs[0].Items, reqs[1].Items
	require.Greater(t, len(second), len(first))
	added := second[len(first):]
	require.Len(t, added, 2, "the paused response's items and nothing else: no new user item")
	assert.Equal(t, domain.ItemMessage, added[0].Kind())
	assert.Equal(t, domain.RoleAssistant, added[0].Role)
	assert.Equal(t, "Searching. ", added[0].Text())
	assert.Equal(t, domain.ItemType("server_tool_use"), added[1].Kind())
	assert.Equal(t, "srv_1", added[1].ID)
	assert.Len(t, audits(t, res, "loop.pause_continue"), 1)
}

// A turn the provider keeps pausing stops after model.MaxPauseContinues
// continuations: the last paused response is the stop.
func TestPausedTurnsStopAtTheBound(t *testing.T) {
	h := newHarness(t)
	var plan []reply
	for i := 0; i < model.MaxPauseContinues+3; i++ {
		plan = append(plan, paused("more. "))
	}
	h.gw.plan = plan
	res := h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"look it up"}`)})))
	assert.Equal(t, domain.ExitCompleted, res.Exit)
	assert.Len(t, h.gw.requests(), 1+model.MaxPauseContinues, "the call and its five continuations, no more")
	assert.Equal(t, "more. ", res.Reply, "the last response stands as the stop")
	assert.Len(t, audits(t, res, "loop.pause_continue"), model.MaxPauseContinues)
	assert.Len(t, audits(t, res, "loop.pause_exhausted"), 1)
}

// The bound counts a run of pauses: a response that is not paused ends it, so
// a long turn may pause again after a tool's round.
func TestThePauseCountRestartsAfterAResponseThatIsNotPaused(t *testing.T) {
	h, _ := countedHarness(t)
	var plan []reply
	for i := 0; i < model.MaxPauseContinues; i++ {
		plan = append(plan, paused("a. "))
	}
	plan = append(plan, calls(call("c1", "x.get", `{"key":"ana"}`)))
	for i := 0; i < model.MaxPauseContinues; i++ {
		plan = append(plan, paused("b. "))
	}
	plan = append(plan, reply{text: "done"})
	res := h.countedRun(plan...)
	assert.Equal(t, "done", res.Reply)
	assert.Len(t, h.gw.requests(), 2*model.MaxPauseContinues+2)
	assert.Empty(t, audits(t, res, "loop.pause_exhausted"))
}
