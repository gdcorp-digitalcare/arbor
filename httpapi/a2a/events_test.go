package a2a_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/httpapi/a2a"
)

// The task behavior's entries are the stream's events: a status update
// (final at a terminal state), an artifact update; anything else is no
// event of the protocol's.
func TestTheStreamEventsOfATask(t *testing.T) {
	at := time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC)
	ev, final, ok := a2a.EventOf("a2a.status", json.RawMessage(`{"state":"input-required","message":{"parts":[{"text":"Where?"}]},"final":false}`), "t1", "c1", at)
	assert.True(t, ok)
	assert.False(t, final)
	raw, _ := json.Marshal(ev)
	assert.JSONEq(t, `{"statusUpdate":{"taskId":"t1","contextId":"c1","status":{"state":"TASK_STATE_INPUT_REQUIRED","timestamp":"2026-11-07T12:00:00Z",
	  "message":{"messageId":"t1:status","contextId":"c1","taskId":"t1","role":"ROLE_AGENT","parts":[{"text":"Where?"}]}}}}`, string(raw))
	_, final, _ = a2a.EventOf("a2a.status", json.RawMessage(`{"state":"completed","final":true}`), "t1", "c1", at)
	assert.True(t, final)

	ev, final, ok = a2a.EventOf("a2a.artifact", json.RawMessage(`{"artifact":{"artifactId":"r","kind":"receipt","ref":"receipt/r@1","parts":[{"text":"x"}]},"append":false,"lastChunk":true}`), "t1", "c1", at)
	assert.True(t, ok)
	assert.False(t, final)
	raw, _ = json.Marshal(ev)
	assert.JSONEq(t, `{"artifactUpdate":{"taskId":"t1","contextId":"c1","artifact":{"artifactId":"r","parts":[{"text":"x"}],"metadata":{"arbor.kind":"receipt","arbor.ref":"receipt/r@1"}},"lastChunk":true}}`, string(raw))

	for _, k := range []string{"reply", "a2a.cancel_refused", "status"} {
		_, _, ok := a2a.EventOf(k, json.RawMessage(`{}`), "t1", "c1", at)
		assert.False(t, ok, k)
	}
}
