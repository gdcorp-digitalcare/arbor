package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// arbor watch prints a tool call's attempts under its result when its retry
// made more than one (tasks item 9): each with its number, how it ended and
// how long it ran; nothing when there was one.
func TestWatchPrintsAToolCallsAttempts(t *testing.T) {
	at := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	res := domain.FunctionResult("call_123456", "fetch_order", `{"ok":true}`)
	res.Arbor = &domain.ItemMeta{Attempts: []domain.ToolAttempt{
		{N: 1, At: at, DurationMS: 120, Code: "unavailable.http_timeout", Reason: "timed out", Retryable: true},
		{N: 2, At: at.Add(time.Second), DurationMS: 80},
	}}
	plain := domain.FunctionResult("call_999999", "ping", `{}`)
	entries, err := json.Marshal([]domain.Item{res, plain})
	require.NoError(t, err)

	var out bytes.Buffer
	w := &watcher{out: &out, names: map[string]string{"a1": "front"}, agents: map[string]agentView{}}
	w.printStep(domain.TurnStep{AgentID: "a1", Epoch: 2, Step: 1, Entries: entries})
	assert.Contains(t, out.String(), "result fetch_order → {\"ok\":true} id=call_123456 after 2 attempts [1 unavailable.http_timeout 120ms, 2 ok 80ms]")
	assert.Contains(t, out.String(), "result ping → {} id=call_999999\n", "one attempt: nothing more")
}

// The feed sends the session again whenever it is opened again after a cut
// (and when a participant joins): a status that did not move is no line.
func TestWatchPrintsASessionsStatusOnlyWhenItMoves(t *testing.T) {
	var out bytes.Buffer
	w := &watcher{out: &out, names: map[string]string{}, agents: map[string]agentView{}}
	w.frame("session", "", `{"id":"s1","app":"care","release":"1.0.0","status":"running"}`)
	w.frame("session", "", `{"id":"s1","app":"care","release":"1.0.0","status":"running"}`)
	assert.Equal(t, 1, strings.Count(out.String(), "\n"), "the opening line, and nothing for the repeat: %q", out.String())
	assert.Contains(t, out.String(), "watching session s1")
	w.frame("session", "", `{"id":"s1","app":"care","release":"1.0.0","status":"closed"}`)
	assert.Contains(t, out.String(), "status → closed")
	assert.Equal(t, 2, strings.Count(out.String(), "\n"))
}

// A ledger follow sends rows alone, so a step is read from its "step" row's
// `step` field: the line printed is the one printStep prints for the step,
// once, and a stray `step` frame prints nothing.
func TestWatchPrintsAStepFromItsLedgerRow(t *testing.T) {
	entries := `[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}]`
	step := domain.TurnStep{AgentID: "a1", Epoch: 2, Step: 1, Entries: json.RawMessage(entries), Final: true}

	// one fixed clock for both, so the lines' stamps are equal (printStep stamps the wall clock otherwise)
	at := func() time.Time { return time.Date(2026, 11, 21, 10, 0, 0, 0, time.UTC) }
	var want bytes.Buffer
	(&watcher{out: &want, now: at, names: map[string]string{"a1": "front"}, agents: map[string]agentView{}}).printStep(step)
	require.NotEmpty(t, want.String())

	var out bytes.Buffer
	w := &watcher{out: &out, now: at, names: map[string]string{"a1": "front"}, agents: map[string]agentView{}}
	w.frame("ledger", "7", `{"pos":7,"entry":"step","kind":"","payload":null,"at":"2026-11-21T10:00:00Z","step":{"agent_id":"a1","epoch":2,"step":1,"pos":7,"entries":`+entries+`,"processed":[],"final":true,"committed_at":"2026-11-21T10:00:00Z"}}`)
	assert.Equal(t, want.String(), out.String(), "a step row prints as its step did")
	assert.Contains(t, out.String(), "step 2.1 final: said: hello")

	out.Reset()
	w.frame("step", "", `{"agent_id":"a1","epoch":2,"step":1,"pos":7,"entries":`+entries+`,"final":true}`)
	assert.Empty(t, out.String(), "the feed has no step frame")
}
