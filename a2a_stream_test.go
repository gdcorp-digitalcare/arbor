package arbor_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// streamKinds is each event's kind and, for a status, its state.
func streamKinds(t *testing.T, evs []json.RawMessage) []string {
	t.Helper()
	var out []string
	for _, raw := range evs {
		var ev struct {
			Task         *a2aTask `json:"task"`
			StatusUpdate *struct {
				Status struct {
					State string `json:"state"`
				} `json:"status"`
			} `json:"statusUpdate"`
			ArtifactUpdate *json.RawMessage `json:"artifactUpdate"`
		}
		require.NoError(t, json.Unmarshal(raw, &ev), string(raw))
		switch {
		case ev.Task != nil:
			out = append(out, "task:"+ev.Task.Status.State)
		case ev.StatusUpdate != nil:
			out = append(out, "status:"+ev.StatusUpdate.Status.State)
		case ev.ArtifactUpdate != nil:
			out = append(out, "artifact")
		}
	}
	return out
}

// SendStreamingMessage answers the task, then its events as the task
// instance's stream carries them, and stays open through input-required
// (A2A 1.0 §3.1.2): it closes at the terminal state, here after the
// answer, sent on its own, completes the task. SubscribeToTask follows a
// live task the same way and refuses a terminal one.
func TestA2AStreaming(t *testing.T) {
	n, app := a2aNode(t, nil)
	cl := newA2AClient(t, n, app, "agents", "front", n.Identity("ana", "customer").Token)
	got := make(chan []json.RawMessage, 1)
	go func() { got <- cl.stream("SendStreamingMessage", a2aText("m1", "a lamp")) }()

	// the task the stream opened, found by listing the caller's tasks
	var task a2aTask
	for task.Status.State != "TASK_STATE_INPUT_REQUIRED" {
		var list struct{ Tasks []a2aTask }
		cl.must("ListTasks", map[string]any{}, &list)
		if len(list.Tasks) == 1 {
			task = list.Tasks[0]
		}
	}
	subc := cl.streamCh("SubscribeToTask", map[string]any{"id": task.ID})
	first, ok := <-subc // the subscription is open before the answer goes
	require.True(t, ok)
	done := cl.send(a2aText("m2", "12 Elm St", task.ContextID, task.ID))
	require.Equal(t, "TASK_STATE_COMPLETED", done.Status.State)

	kinds := streamKinds(t, <-got)
	require.NotEmpty(t, kinds)
	assert.Contains(t, []string{"task:TASK_STATE_SUBMITTED", "task:TASK_STATE_WORKING"}, kinds[0], "the task first")
	assert.Equal(t, []string{"status:TASK_STATE_INPUT_REQUIRED", "status:TASK_STATE_WORKING", "artifact", "status:TASK_STATE_COMPLETED"}, kinds[len(kinds)-4:],
		"through input-required to the terminal state: %v", kinds)
	evs := []json.RawMessage{first}
	for ev := range subc {
		evs = append(evs, ev)
	}
	skinds := streamKinds(t, evs)
	assert.Equal(t, "task:TASK_STATE_INPUT_REQUIRED", skinds[0])
	assert.Equal(t, "status:TASK_STATE_COMPLETED", skinds[len(skinds)-1])

	_, e := cl.call("SubscribeToTask", map[string]any{"id": task.ID})
	require.NotNil(t, e)
	assert.Equal(t, -32004, e.Code, "a terminal task has nothing to subscribe to")
}
