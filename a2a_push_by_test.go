package arbor

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
	outmod "github.com/loaapp/arbor/module/outbound"
)

// An A2A push (a URL an outside A2A client registered) never carries who
// answered a held call (docs/model.md §"Held calls": by is the ledger
// reader's): the push's formatter turns only a task's status and artifact
// updates into A2A events, so a call_settled entry, by and all, is not
// pushed, and a status update's held call names no answerer.
func TestAnA2APushNeverCarriesWhoAnswered(t *testing.T) {
	c := outmod.Cursor{Session: "s1", Actor: "task-1", Format: "a2a"}
	settled := domain.Entry{Fields: map[string]string{
		domain.StreamFieldKind:    domain.OutboxCallSettled,
		domain.StreamFieldPayload: `{"call_id":"c1","tool":"pick_slot","reason":"client","agent_id":"task-1","settled":"answered","by":"ana"}`,
	}}
	body, deliver, _ := a2aPushBody(c, settled)
	assert.False(t, deliver, "a call_settled is no A2A event: not pushed")
	assert.Empty(t, body)

	status := domain.Entry{Fields: map[string]string{
		domain.StreamFieldKind:    a2a.KindStatus,
		domain.StreamFieldPayload: `{"state":"working","message":{"parts":[{"text":"booking"}],"call":{"callId":"c1","tool":"pick_slot","reason":"client"}}}`,
	}}
	body, deliver, _ = a2aPushBody(c, status)
	require.True(t, deliver)
	var any map[string]any
	require.NoError(t, json.Unmarshal(body, &any))
	assert.NotContains(t, string(body), `"by"`, "a status update names no answerer: %s", body)
}
