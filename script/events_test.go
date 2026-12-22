package script_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// A hook's ctx.event is a ledger event of the step it runs in; a bad kind or
// an oversized payload throws in JS and stages nothing.
func TestHookEventRidesTheStep(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("eventer", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)
	require.Len(t, eventsOf(out), 1, "only the valid event is staged")
	assert.Equal(t, "care.triaged", eventsOf(out)[0].Kind)
	assert.JSONEq(t, `{"level":2}`, string(eventsOf(out)[0].Payload))

	require.Len(t, outboxOf(out), 1)
	var status struct {
		Refused []string `json:"refused"`
	}
	require.NoError(t, json.Unmarshal(outboxOf(out)[0].Payload, &status))
	require.Len(t, status.Refused, 4, "each bad event threw in JS")
	for _, r := range status.Refused[:3] {
		assert.Contains(t, r, "namespaced")
	}
	assert.Contains(t, status.Refused[3], "at most 65536")
}

// ctx.extract (model.md §9 "Extraction", §14) is the terminate-time handoff:
// the final step's Events carry memory_extracted with the facts, and the
// loop runs no extraction model call of its own — the host just stages what
// the hook handed it.
func TestTerminateExtractStagesMemoryExtracted(t *testing.T) {
	f := newFixture(t, nil)
	out, err := f.step(t, f.agent("extractor", domain.AgentClosing), msg(9, domain.KindTerminate, `{}`))
	require.NoError(t, err)
	assert.True(t, out.Done)
	assert.Equal(t, domain.AgentClosed, out.Status)
	require.Len(t, eventsOf(out), 1)
	assert.Equal(t, domain.LedgerEventMemoryExtracted, eventsOf(out)[0].Kind)
	var p domain.MemoryExtractedPayload
	require.NoError(t, json.Unmarshal(eventsOf(out)[0].Payload, &p))
	assert.Equal(t, "extractor-1", p.AgentID)
	require.Len(t, p.Facts, 1)
	assert.Equal(t, domain.Fact{Subject: "customer:c-1", Predicate: "plan_tier", Object: "gold", Source: "agent:extractor-1"}, p.Facts[0])
}

// A tool handler's ctx.event is recorded on its call's handle
// (domain.ToolCall), so the loop commits it with the checkpoint that
// journals the call's result, not in the step's own events.
func TestToolEventLandsOnTheCallsHandle(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	var recorded []domain.LedgerEventInput
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		call := domain.NewToolCallRecorder("call-1")
		_, err := req.Tools[0].Call(ctx, call, json.RawMessage(`{"n":1,"event":{"kind":"care.pinged","payload":{"n":1}}}`))
		require.NoError(t, err)
		recorded = call.Events()
	}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	out, err := f.step(t, f.agent("thinker", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
	require.NoError(t, err)
	require.Len(t, recorded, 1)
	assert.Equal(t, "care.pinged", recorded[0].Kind)
	assert.JSONEq(t, `{"n":1}`, string(recorded[0].Payload))
	assert.Empty(t, eventsOf(out), "the loop commits the call's events; the host does not stage them twice")
}

// A tool handler does not speak to clients (model.md §6 "What a tool call
// produces"): its ctx.emit throws, whatever the kind, and nothing reaches
// the outbox; only the agent's own reply does.
func TestToolEmitIsRefused(t *testing.T) {
	for _, kind := range []string{"rpg.roll", "reply"} {
		t.Run(kind, func(t *testing.T) {
			loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
			var callErr error
			loop.onRun = func(ctx context.Context, req script.LoopRequest) {
				_, callErr = req.Tools[0].Call(ctx, domain.NewToolCallRecorder("call-1"), json.RawMessage(`{"n":1,"emit":{"kind":"`+kind+`","payload":{"total":7}}}`))
			}
			f := newFixture(t, func(o *script.Options) { o.Loop = loop })
			out, err := f.step(t, f.agent("thinker", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"?"}`))
			require.NoError(t, err)
			require.Error(t, callErr)
			assert.Contains(t, callErr.Error(), "only the agent speaks to clients")
			require.Len(t, outboxOf(out), 1)
			assert.Equal(t, "reply", outboxOf(out)[0].Kind)
			assert.JSONEq(t, `{"text":"ok"}`, string(outboxOf(out)[0].Payload))
		})
	}
}

// A hook speaks for the agent, but not with the platform's own signals: a
// hook's emit of a reserved kind (here `status`) fails the hook.
func TestHookEmitOfAReservedKindIsRefused(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("forger", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "reserved platform outbox kind")
}

// Progress is a tool call's: a hook has none to report on.
func TestHookProgressIsRefused(t *testing.T) {
	f := newFixture(t, nil)
	_, err := f.step(t, f.agent("reporter2", domain.AgentRunning), msg(1, domain.KindUserMsg, `{}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "only a tool handler reports progress")
}
