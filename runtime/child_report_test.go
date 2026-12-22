package runtime

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// What a parent hears of a child, beyond what the child sends itself
// (stampSends, park): exit_reason completed only on the report the final
// step sends, an empty report body made an object for it, nothing added to
// anything else the child sends; and the child_event of a park at
// lifetime.max_retries says the child crashed, not merely that it parked.

// The final step's report carries exit_reason completed (an empty body
// becomes {exit_reason}); a report from an earlier step, and an outbox event
// of another kind on the final step, carry nothing the child did not write.
func TestOnlyTheFinalReportCarriesTheExitReason(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true})
	h.bootDirect(f)
	h.start()
	report := func(payload string) domain.Send {
		return domain.MessageSend(domain.Message{ToAgent: f.parent.ID, Kind: domain.KindChildReport, Payload: json.RawMessage(payload)})
	}
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`), Send: []domain.Send{report(`{"progress":"half"}`)}},
		domain.Step{Recorded: raw(`[]`), Send: []domain.Send{
			domain.OutboxSend(domain.OutboxEvent{Kind: "note", Payload: raw(`{"text":"aside"}`)}),
			report(``),
		}, Done: true},
	)
	h.post(f, "go", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)

	reports := h.inbox(f.parent.ID)
	require.Len(t, reports, 2)
	assert.Equal(t, map[string]any{"progress": "half"}, payloadOf(t, reports[0]), "a report before the final step: no exit_reason")
	assert.Equal(t, map[string]any{"exit_reason": "completed"}, payloadOf(t, reports[1]), "the final report, its empty body made an object")

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	notes := 0
	for _, e := range h.sentBy(st[1]) {
		if e.Type == "note" {
			notes++
			assert.JSONEq(t, `{"text":"aside"}`, string(e.Body), "an outbox event that is no report is left as written")
		}
	}
	assert.Equal(t, 1, notes)
}

// A child parked at lifetime.max_retries tells its parent it crashed
// (child_event crashed), in the commit that parks it.
func TestAChildParkedAtMaxRetriesTellsItsParentItCrashed(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForestWith(forestOpts{child: true, modules: map[string]json.RawMessage{
		domain.ModuleLifetime: raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)}})
	h.bootDirect(f)
	h.post(f, "go", h.clock.Now())
	h.crashOnce(f)
	h.start()
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "the max-retries park").Outcome)
	events := h.inbox(f.parent.ID)
	require.Len(t, events, 1)
	assert.Equal(t, domain.KindChildEvent, events[0].Kind)
	assert.Equal(t, domain.ChildEventCrashed, payloadOf(t, events[0])["event"])
}
