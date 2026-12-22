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

// These tests pin activation.currentState (script/vm.go) and its two
// consumers: the loop (script/turn.go runLoop), which must build on what
// beforeTurn staged rather than the committed row's state, and
// effects.absorb/the loop reply's State, which must let a later hook
// (afterTurn) see the loop's own changes. Before the fix, the loop saw the
// row's stale state and the loop's own state changes clobbered, or were
// clobbered by, a hook's setState (script/effects.go absorb replacing
// e.state outright, and vm.go's agentInfo never consulting it).

// mergeLoop is a fakeLoop that mimics the real engine's state semantics
// (loop/loop.go run.finish: the result's state is layered on top of
// whatever it started from, never a bare replacement): its onRun merges the
// extra field onto the state it actually received, so the test only passes
// when the loop was handed the right input.
func mergeLoop(t *testing.T, extra map[string]any) *fakeLoop {
	t.Helper()
	loop := &fakeLoop{}
	loop.onRun = func(_ context.Context, req script.LoopRequest) {
		base := map[string]any{}
		require.NoError(t, json.Unmarshal(req.Turn.Agent.State, &base))
		for k, v := range extra {
			base[k] = v
		}
		merged, err := json.Marshal(base)
		require.NoError(t, err)
		loop.result = script.LoopResult{State: merged}
	}
	return loop
}

func TestBeforeTurnsStagedStateSurvivesTheLoopsOwnStateChange(t *testing.T) {
	loop := mergeLoop(t, map[string]any{"approval": map[string]any{"tool": "refund", "status": "pending"}})
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	a := f.agent("counter", domain.AgentRunning)
	a.State = json.RawMessage(`{}`)
	out, err := f.step(t, a, msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)

	assert.Equal(t, 1, loop.calls)
	assert.JSONEq(t, `{"turns":1,"approval":{"tool":"refund","status":"pending"}}`, string(out.State),
		"beforeTurn's turns and the loop's approval both land in the committed state")
}

func TestAfterTurnSeesTheLoopsStateAndAddsItsOwn(t *testing.T) {
	loop := mergeLoop(t, map[string]any{"approval": map[string]any{"tool": "refund", "status": "pending"}})
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	a := f.agent("stater", domain.AgentRunning)
	a.State = json.RawMessage(`{}`)
	out, err := f.step(t, a, msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)

	assert.Equal(t, 1, loop.calls)
	assert.JSONEq(t, `{"turns":1,"approval":{"tool":"refund","status":"pending"},"done":true}`, string(out.State),
		"afterTurn's ctx.agent.state saw the loop's approval, so its own setState kept it")
}

func TestHookSeesItsOwnSetStateWithinTheTurn(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}} // the loop leaves state unchanged
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	a := f.agent("stater", domain.AgentRunning)
	a.State = json.RawMessage(`{}`)
	out, err := f.step(t, a, msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)

	assert.Equal(t, 1, loop.calls)
	assert.JSONEq(t, `{"turns":1,"done":true}`, string(out.State),
		"afterTurn's ctx.agent.state saw beforeTurn's own setState, with nothing from the loop to merge")
}

func TestLoopRequestCarriesWhatBeforeTurnStaged(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	a := f.agent("counter", domain.AgentRunning)
	a.State = json.RawMessage(`{}`)
	_, err := f.step(t, a, msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)

	require.Equal(t, 1, loop.calls)
	assert.JSONEq(t, `{"turns":1}`, string(loop.req.Turn.Agent.State),
		"the loop builds on what beforeTurn staged this step, not the committed row's state")
}
