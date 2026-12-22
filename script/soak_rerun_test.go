package script_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// Found by the soak rerun (2026-10-02): the SDK's `.subagents()` module
// contributes its own `spawn` and `send` script tools, and the loop lets a
// bundle tool shadow a platform tool of the same name (loop.buildTools), so
// on every TypeScript bundle the model calls the SDK's spawn, not the
// loop's. That spawn stages through ctx.spawn (script/effects.go), which
// commits with the turn's final step, not with the call's result row
// (model.md §7.2, #5), and bypasses the fan-out guards (#6: the per-turn
// cap of 8 and the duplicate guard), the boot's `from` (children read
// "Task from : ...") and the checkup wake; its `send` bypasses the
// recipient check (#7). On the real node one care turn spawned 12
// researchers (six tasks, each twice), spawn results read {"child", "name"}
// (the SDK's shape, not the loop's {"child_id", "name", "template"}) and
// every spawn event committed with the final step.
//
// The subagents host module is what the loop builds spawn/join/close/send
// from; the bundle must not hand the loop competing tools under those
// names. Contract change when fixed: TestCareTSEndToEnd's expected tool
// list ([spawn, send, set_label]) loses spawn and send.
func TestSoakRerunSubagentsLeaveSpawnAndSendToThePlatform(t *testing.T) {
	clock := memory.NewClock(t0)
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loader, err := script.NewLoader(script.Options{Clock: clock, IDs: memory.NewIDGen("id"), KV: memory.NewEphemeralStore(), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: buildtest.App(t, "examples/care-ts")})
	require.NoError(t, err)
	manifest, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	app, err := loader.Load(res.Manifest, res.Bundle)
	require.NoError(t, err)

	front := manifest.Agents["front"]
	require.Contains(t, front.Modules, "subagents", "the loop builds spawn, join, close and send from this host module")
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{"vars":{"FRONT_PROMPT":"front","RESEARCHER_PROMPT":"research"},"inputs":{"customer_id":"c-1"}}`)},
		Status:     domain.SessionRunning,
	}
	row := domain.Agent{ID: "front-1", SessionID: "s1", DefinitionURN: "care:front:1", Modules: front.Modules,
		Status: domain.AgentRunning, State: front.InitialState}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"three questions"}`)}})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.Equal(t, 1, loop.calls)

	names := toolNames(loop.req.Tools)
	assert.NotContains(t, names, "spawn", "a bundle spawn shadows the loop's: no per-call commit, no cap, no duplicate guard")
	assert.NotContains(t, names, "send", "a bundle send shadows the loop's: no recipient check")
}
