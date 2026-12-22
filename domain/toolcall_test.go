package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The recorder is the handle a tool test passes in place of the loop's: it
// keeps what the tool did (its events, what it refused, its cost and its
// progress) so the test asserts on it. It validates exactly as the loop's
// handle does, since the loop builds its handle on it.
func TestToolCallRecorderRecordsWhatAToolDid(t *testing.T) {
	rec := domain.NewToolCallRecorder("call-1")
	rec.Ref = domain.AgentRef{SessionID: "s1", AgentID: "a1", DefinitionURN: "app:narrator:1", Name: "narrator"}
	var call domain.ToolCall = rec
	assert.Equal(t, "call-1", call.ID())
	assert.Equal(t, "a1", call.Agent().AgentID)
	assert.Equal(t, "s1", call.Agent().SessionID)

	require.NoError(t, call.RecordEvent("tldr.toolset_loaded", json.RawMessage(`{"toolset":"dns"}`)))
	require.NoError(t, call.RecordEvent("a.b", nil), "an empty payload is {}")
	assert.Error(t, call.RecordEvent("Not A Kind", json.RawMessage(`{}`)))
	assert.Error(t, call.RecordEvent("memory_write", json.RawMessage(`{}`)), "a platform kind cannot be forged")
	assert.Error(t, call.RecordEvent("a.b", json.RawMessage(`{not json`)))
	assert.Error(t, call.RecordEvent("a.b", json.RawMessage(`"`+strings.Repeat("x", domain.MaxEventPayloadBytes)+`"`)))
	evs := rec.Events()
	require.Len(t, evs, 2)
	assert.Equal(t, "tldr.toolset_loaded", evs[0].Kind)
	assert.JSONEq(t, `{}`, string(evs[1].Payload))
	assert.Len(t, rec.Rejected(), 4)

	_, ok := rec.Cost()
	assert.False(t, ok, "nothing reported yet")
	call.ReportCost(domain.Unpriced())
	_, ok = rec.Cost()
	assert.False(t, ok, "an unpriced report says nothing")
	call.ReportCost(domain.Priced(7, domain.CostFromProvider, ""))
	call.ReportCost(domain.Priced(3, domain.CostFromProvider, ""))
	c, ok := rec.Cost()
	require.True(t, ok)
	assert.Equal(t, int64(10), c.Total, "several reports add up")

	call.Progress("searching…")
	call.Progress(strings.Repeat("x", domain.MaxToolProgressChars+50))
	got := rec.Progressed()
	require.Len(t, got, 2)
	assert.Equal(t, "searching…", got[0])
	assert.Len(t, []rune(got[1]), domain.MaxToolProgressChars, "progress text is capped")
}

// A recorder draws from a seeded source unless given one, so a tool test is
// reproducible; the loop hands the node's injected Random.
func TestToolCallRecorderRandom(t *testing.T) {
	a, b := domain.NewToolCallRecorder("x"), domain.NewToolCallRecorder("y")
	for range 20 {
		require.Equal(t, a.Random().Intn(1000), b.Random().Intn(1000))
	}
	seeded := domain.SeededRandom(9)
	rec := domain.NewToolCallRecorder("z")
	rec.Rand = seeded
	assert.Same(t, seeded, rec.Random())
}

// A hook may speak (reply, outcome, its own kinds); the platform's own
// signals are not its to forge.
func TestReservedOutboxKinds(t *testing.T) {
	for _, kind := range []string{"error", "status", domain.OutboxCallWaiting, "approval_required", "retract", "fallback", domain.StreamKindToolProgress} {
		assert.True(t, domain.ReservedOutboxKind(kind), "%s is reserved", kind)
	}
	for _, kind := range []string{"reply", domain.KindOutcome, "rpg.roll", "card"} {
		assert.False(t, domain.ReservedOutboxKind(kind), "%s is the agent's to emit", kind)
	}
}
