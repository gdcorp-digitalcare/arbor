package a2a_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
)

func taskActor(status domain.AgentStatus, record string) domain.Agent {
	at := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	proj := json.RawMessage(`{"status":{"text":"x"}}`)
	if record != "" {
		proj = domain.WithShown(proj, map[string]json.RawMessage{a2a.ShownKey: json.RawMessage(record)})
	}
	return domain.Agent{ID: "shop.t1", SessionID: "shop.s1", Status: status, Projection: proj, LastTurnAt: &at}
}

// A task is derived from the task actor's declared state alone: the state
// the behavior shows, its message (a held call as metadata), its
// artifacts (a stored one's kind and ref as metadata), and the history cut
// to its newest n. An actor that shows no task is none.
func TestTheTaskOfATaskActor(t *testing.T) {
	rec := `{"state":"input-required","message":{"parts":[{"text":"Where to?"}],"call":{"callId":"c1","tool":"ask","reason":"client"}},
	  "artifacts":[{"artifactId":"r1","name":"r1","kind":"receipt","ref":"receipt/r1@1","parts":[{"text":"Shipped","mediaType":"text/plain"}]},{"artifactId":"d","parts":[{"data":{"n":1}}]}]}`
	two := 2
	task, ok := a2a.TaskOf(a2a.TaskInput{Actor: taskActor(domain.AgentRunning, rec), Context: "shop.s1", HistoryLength: &two,
		History: []a2a.HistoryItem{{ID: "1", User: true, Text: "a lamp"}, {ID: "2", Text: "Which one?"}, {ID: "3", User: true, Text: "the red", Data: json.RawMessage(`{"color":"red"}`)}}})
	require.True(t, ok)
	raw, _ := json.Marshal(task)
	var got map[string]any
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, "shop.t1", got["id"])
	assert.Equal(t, "shop.s1", got["contextId"])
	status := got["status"].(map[string]any)
	assert.Equal(t, "TASK_STATE_INPUT_REQUIRED", status["state"])
	assert.Equal(t, "2026-11-07T12:00:00Z", status["timestamp"])
	msg := status["message"].(map[string]any)
	assert.Equal(t, "ROLE_AGENT", msg["role"])
	assert.Equal(t, []any{map[string]any{"text": "Where to?"}}, msg["parts"])
	assert.Equal(t, map[string]any{"arbor.call": map[string]any{"callId": "c1", "tool": "ask", "reason": "client"}}, msg["metadata"])
	arts := got["artifacts"].([]any)
	require.Len(t, arts, 2)
	assert.Equal(t, map[string]any{"artifactId": "r1", "name": "r1", "parts": []any{map[string]any{"text": "Shipped", "mediaType": "text/plain"}},
		"metadata": map[string]any{"arbor.kind": "receipt", "arbor.ref": "receipt/r1@1"}}, arts[0])
	assert.Equal(t, []any{map[string]any{"data": map[string]any{"n": float64(1)}, "mediaType": "application/json"}}, arts[1].(map[string]any)["parts"])
	hist := got["history"].([]any)
	require.Len(t, hist, 2, "the newest two")
	assert.Equal(t, "ROLE_AGENT", hist[0].(map[string]any)["role"])
	assert.Equal(t, "ROLE_USER", hist[1].(map[string]any)["role"])
	assert.Len(t, hist[1].(map[string]any)["parts"], 2)

	_, ok = a2a.TaskOf(a2a.TaskInput{Actor: taskActor(domain.AgentRunning, "")})
	assert.False(t, ok, "no task shown")
	for state, want := range map[string]a2a.TaskState{"submitted": a2a.StateSubmitted, "working": a2a.StateWorking, "completed": a2a.StateCompleted, "failed": a2a.StateFailed, "rejected": a2a.StateRejected, "canceled": a2a.StateCanceled} {
		task, _ := a2a.TaskOf(a2a.TaskInput{Actor: taskActor(domain.AgentRunning, `{"state":"`+state+`","artifacts":[]}`)})
		assert.Equal(t, want, task.Status.State)
	}
}

// Where the behavior could not say an end the kernel's lifecycle shows it:
// a parked task actor is failed; a closed one whose task is live is
// canceled after a cancel, failed otherwise; a terminal state stands.
func TestTheKernelsEndOfATask(t *testing.T) {
	state := func(status domain.AgentStatus, rec string) a2a.TaskState {
		task, ok := a2a.TaskOf(a2a.TaskInput{Actor: taskActor(status, rec)})
		require.True(t, ok)
		return task.Status.State
	}
	assert.Equal(t, a2a.StateFailed, state(domain.AgentParked, `{"state":"working","artifacts":[]}`))
	assert.Equal(t, a2a.StateFailed, state(domain.AgentClosed, `{"state":"input-required","artifacts":[]}`))
	assert.Equal(t, a2a.StateCanceled, state(domain.AgentClosed, `{"state":"working","artifacts":[],"cancelRequested":true}`))
	assert.Equal(t, a2a.StateCompleted, state(domain.AgentClosed, `{"state":"completed","artifacts":[]}`))
}

// A task waiting on a connection the caller authorizes is the protocol's
// auth-required: the URL a part, the connection on the call's metadata;
// a stream event says the same, and it is interrupted, not final.
func TestAConnectionHoldIsAuthRequired(t *testing.T) {
	rec := `{"state":"auth-required","message":{"parts":[{"text":"connect jira"},{"url":"https://auth.example/a?state=S1"}],
	  "call":{"callId":"c1","tool":"jira.search","reason":"client","connection":"jira","url":"https://auth.example/a?state=S1"}},"artifacts":[]}`
	task, ok := a2a.TaskOf(a2a.TaskInput{Actor: taskActor(domain.AgentRunning, rec), Context: "shop.s1"})
	require.True(t, ok)
	assert.Equal(t, a2a.StateAuthRequired, task.Status.State)
	assert.True(t, task.Status.State.Interrupted())
	raw, _ := json.Marshal(task.Status.Message)
	assert.JSONEq(t, `{"messageId":"shop.t1:status","contextId":"shop.s1","taskId":"shop.t1","role":"ROLE_AGENT",
	  "parts":[{"text":"connect jira"},{"url":"https://auth.example/a?state=S1"}],
	  "metadata":{"arbor.call":{"callId":"c1","tool":"jira.search","reason":"client","connection":"jira","url":"https://auth.example/a?state=S1"}}}`, string(raw))

	ev, final, ok := a2a.EventOf("a2a.status", json.RawMessage(rec), "shop.t1", "shop.s1", time.Time{})
	require.True(t, ok)
	assert.False(t, final)
	assert.Equal(t, a2a.StateAuthRequired, ev.StatusUpdate.Status.State)
}
