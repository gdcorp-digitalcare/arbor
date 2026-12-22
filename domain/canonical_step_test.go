package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A canonical form (Canonical.Form) is what the rendering writes, as a value: dropped keys
// gone, ids numbered as the rendering numbers them, times replaced, and a
// string holding a JSON document decoded in its place.
func TestCanonicalFormIsTheRenderingAsAValue(t *testing.T) {
	c := domain.NewCanonical([]string{"at"}, []string{"call_id"})
	doc := json.RawMessage(`{"call_id":"c-77","at":"2026-10-21T10:00:00Z","args":"{\"order\":\"0b0e9d1e-1111-4222-8333-444455556666\",\"when\":\"2026-10-21T10:00:00Z\"}","n":2}`)
	r := c.JSON(doc)
	assert.Equal(t, `{"args":json:{"order":"\u003cid2\u003e","when":"\u003cts\u003e"},"call_id":"\u003cid1\u003e","n":2}`, r)
	assert.Equal(t, map[string]any{"call_id": "<id1>", "n": float64(2), "args": map[string]any{"order": "<id2>", "when": "<ts>"}}, c.JSONForm(doc))
	assert.Nil(t, c.JSONForm(nil))
	assert.Equal(t, "not json", c.JSONForm(json.RawMessage("not json")))
}

// The canonical reading of a session's steps: each step's consumed
// messages (kind, sender, payload), its recorded calls, results and
// replies, the rows its write added (an outbox entry's audience from the
// outside's rows), the state's hash and its meter; the rows a point
// leaves out are not read.
func TestCanonicalStepsReadTheFourSlots(t *testing.T) {
	items, _ := json.Marshal([]domain.Item{
		{Type: domain.ItemFunctionCall, CallID: "c1", Name: "lookup_order", Arguments: `{"order_id":"A-1"}`},
		{Type: domain.ItemFunctionCallResult, CallID: "c1", Name: "lookup_order", Output: json.RawMessage(`"shipped"`)},
		{Type: domain.ItemMessage, Role: domain.RoleAssistant, Content: domain.Text("Sorry, it shipped")},
	})
	step := &domain.TurnStep{AgentID: "a1", Epoch: 1, Step: 1, Pos: 4, Processed: []int64{3}, Entries: items,
		Meter: domain.Meter{domain.CounterSteps: 1}, Notes: []domain.Note{domain.StateNote(json.RawMessage(`{"escalated":true}`))}}
	snap := domain.SessionSnapshot{
		Entries: []domain.LedgerEntry{
			{Pos: 1, Entry: "message", Kind: "user_msg", Seq: 1, ToAgent: "a1", Payload: json.RawMessage(`{"text":"early"}`)},
			{Pos: 2, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "a1", Pos: 2, Processed: []int64{1}}},
			{Pos: 3, Entry: "message", Kind: "user_msg", Seq: 3, ToAgent: "a1", Payload: json.RawMessage(`{"text":"where is A-1"}`)},
			{Pos: 4, Entry: domain.EntryStep, Step: step},
			{Pos: 5, Entry: "outbox", Kind: "reply", FromAgent: "a1", Payload: json.RawMessage(`{"text":"Sorry, it shipped"}`)},
			{Pos: 6, Entry: "message", Kind: "peer_msg", FromAgent: "a1", ToAgent: "a2", Seq: 6, Payload: json.RawMessage(`{"n":1}`), ForkPoint: true},
		},
		Outside: []domain.OutsideEntry{{Pos: 5, Entry: domain.OutsideEmitted, Agent: "a1", Kind: "reply", For: domain.ForRole("customer")}},
	}
	steps := domain.CanonicalSteps(snap, domain.PastPoint(2, false))
	require.Len(t, steps, 1, "the step at 2 is not past the point")
	st := steps[0]
	assert.Equal(t, int64(4), st.Pos)
	require.Len(t, st.Consumed, 1)
	assert.Equal(t, "user_msg", st.Consumed[0].Kind)
	assert.Equal(t, "", st.Consumed[0].From)
	assert.Equal(t, map[string]any{"text": "where is A-1"}, st.Consumed[0].Value)
	assert.Equal(t, []string{`user_msg {"text":"where is A-1"}`}, st.ConsumedLines())
	assert.Equal(t, []string{`call lookup_order {"order_id":"A-1"}`, `result lookup_order "shipped"`, `reply "Sorry, it shipped"`}, st.RecordedLines())
	assert.Equal(t, map[string]any{"order_id": "A-1"}, st.Recorded[0].Value)
	assert.Equal(t, "Sorry, it shipped", st.Recorded[2].Text)
	require.Len(t, st.Sent, 2)
	assert.Equal(t, domain.ForRole("customer"), st.Sent[0].For)
	assert.Equal(t, "a2", st.Sent[1].To)
	assert.Equal(t, []string{`outbox reply {"text":"Sorry, it shipped"}`, `message peer_msg {"n":1}`}, st.SentLines())
	assert.Equal(t, domain.StateHash(json.RawMessage(`{"escalated":true}`)), st.State)
	assert.Equal(t, "Sorry, it shipped", st.Summary)
	assert.Equal(t, int64(1), st.Meter.Get(domain.CounterSteps))

	// a fork read against its origin: its own rows and copies past the point
	fork := domain.PastPoint(10, true)
	assert.True(t, fork(domain.LedgerEntry{Pos: 3, OriginPos: 0}))
	assert.True(t, fork(domain.LedgerEntry{Pos: 3, OriginPos: 11}))
	assert.False(t, fork(domain.LedgerEntry{Pos: 3, OriginPos: 10}))
}

// A step's withdrawal (Step.Withdraw) is a row its write added: the
// canonical reading carries it among what the step wrote, after the step's
// own row and before its sends, so a compare tells a step that took back
// its timer from one that did not.
func TestCanonicalStepsCarryAWithdrawal(t *testing.T) {
	snap := domain.SessionSnapshot{Entries: []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "wake", Seq: 1, FromAgent: "a1", ToAgent: "a1", Payload: json.RawMessage(`{"kind":"call_timeout"}`)},
		{Pos: 2, Entry: domain.EntryStep, Step: &domain.TurnStep{AgentID: "a1", Epoch: 1, Step: 2, Pos: 2}},
		{Pos: 3, Entry: domain.EntryWithdrawn, Kind: "wake", Seq: 1, FromAgent: "a1", ToAgent: "a1", Payload: json.RawMessage(`{"kind":"call_timeout"}`)},
		{Pos: 4, Entry: "message", Kind: "wake", Seq: 4, FromAgent: "a1", ToAgent: "a1", Payload: json.RawMessage(`{"n":2}`), ForkPoint: true},
	}}
	steps := domain.CanonicalSteps(snap, domain.PastPoint(1, false))
	require.Len(t, steps, 1)
	assert.Empty(t, steps[0].Consumed, "a withdrawal is not a consumption")
	assert.Equal(t, []string{`withdrawn wake {"kind":"call_timeout"}`, `message wake {"n":2}`}, steps[0].SentLines())
}
