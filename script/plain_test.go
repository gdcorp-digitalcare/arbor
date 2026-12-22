package script_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// plainManifest is a bundle published from a manifest alone: no artifact,
// so no hooks and no bundle tools. Its agents still talk.
const plainManifest = `{
  "app": "care",
  "entry": "front",
  "roots": ["front"],
  "session": {"exposed": ["front"]},
  "vars": {"GREETING": {"type": "string", "required": true}},
  "agents": {
    "front": {"instructions": "var:GREETING", "defaults": {"temperature": 0.3}, "modules": {"http": {"path": "/chat"}}},
    "quiet": {"modules": {}}
  }
}`

func plainFixture(t *testing.T, loop script.LoopRunner) *fixture {
	t.Helper()
	f := newFixture(t, func(o *script.Options) { o.Loop = loop })
	var err error
	f.app, err = f.loader.Load(json.RawMessage(plainManifest), nil)
	require.NoError(t, err)
	return f
}

func plainAgent(name string, status domain.AgentStatus) domain.Agent {
	var m domain.Manifest
	_ = json.Unmarshal([]byte(plainManifest), &m)
	return domain.Agent{ID: name + "-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("care", name, "1"),
		Modules: m.Agents[name].Modules, Status: status, State: json.RawMessage(`{}`), Epoch: 2}
}

func TestPlainBundleRunsTheLoopAndEmitsItsReply(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{
		Entries: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"hi"}`), json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"hello"}]}`)},
		Reply:   "hello", Streamed: true,
	}}
	f := plainFixture(t, loop)
	out, err := f.step(t, plainAgent("front", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)

	assert.Equal(t, 1, loop.calls)
	assert.Equal(t, "Be kind.", loop.req.Instructions, "var: instructions resolve from the session")
	assert.Empty(t, loop.req.Tools, "a plain bundle brings no tools of its own")
	require.Len(t, loop.req.Messages, 1)
	assert.Equal(t, domain.KindUserMsg, loop.req.Messages[0].Kind)

	require.Len(t, outboxOf(out), 1)
	assert.Equal(t, "reply", outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"text":"hello"}`, string(outboxOf(out)[0].Payload))
	assert.Empty(t, f.deltas, "the loop streamed it already")
	es := entries(t, out)
	require.Len(t, es, 2, "the loop's items, and nothing journaled twice: %v", es)
	assert.Equal(t, "user", es[0]["role"])
	assert.Equal(t, "assistant", es[1]["role"])
	assert.True(t, out.Done)
}

func TestPlainBundleBootAndTerminateDoNothing(t *testing.T) {
	loop := &fakeLoop{}
	f := plainFixture(t, loop)
	out, err := f.step(t, plainAgent("front", domain.AgentInitializing), msg(0, domain.KindBoot, `{}`))
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, out.Status)
	assert.Equal(t, 0, loop.calls, "boot is not a turn")
	assert.Empty(t, outboxOf(out))

	out, err = f.step(t, plainAgent("front", domain.AgentClosing), msg(2, domain.KindTerminate, `{}`))
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, out.Status)
	assert.Equal(t, 0, loop.calls)
}

// A parked agent sent a terminate takes the close path as a running one
// does: closing first (non-final), the model never called. (A store
// terminate moves it to closing itself; a terminate message sent directly
// finds it parked.)
func TestPlainParkedAgentClosesOnATerminate(t *testing.T) {
	loop := &fakeLoop{}
	f := plainFixture(t, loop)
	out, err := f.step(t, plainAgent("front", domain.AgentParked), msg(1, domain.KindUserMsg, `{"text":"held"}`), msg(2, domain.KindTerminate, `{}`))
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, out.Status)
	assert.False(t, out.Done)
	assert.Equal(t, 0, loop.calls)
}

func TestPlainAgentWithoutInstructionsHasNoLoop(t *testing.T) {
	loop := &fakeLoop{}
	f := plainFixture(t, loop)
	out, err := f.step(t, plainAgent("quiet", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.NoError(t, err)
	assert.Equal(t, 0, loop.calls)
	es := entries(t, out)
	require.Len(t, es, 1, "the host journals the batch when the loop did not run")
	assert.Equal(t, "user_msg", es[0]["kind"])
}

func TestPlainBundleSurfacesTheLoopError(t *testing.T) {
	loop := &fakeLoop{err: domain.Conflict(domain.CodeParked, "a destructive call is unresolved")}
	f := plainFixture(t, loop)
	_, err := f.step(t, plainAgent("front", domain.AgentRunning), msg(1, domain.KindUserMsg, `{"text":"hi"}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeParked), "the park reaches the runtime unchanged: %v", err)
}

func TestPlainProgramIsCachedByHash(t *testing.T) {
	f := plainFixture(t, &fakeLoop{})
	again, err := f.loader.Load(json.RawMessage(plainManifest), nil)
	require.NoError(t, err)
	assert.Equal(t, f.app.Hash, again.Hash)
	other, err := f.loader.Load(json.RawMessage(strings.Replace(plainManifest, `"app": "care"`, `"app": "other"`, 1)), nil)
	require.NoError(t, err, "every manifest compiles to its own plain program")
	assert.NotEqual(t, f.app.Hash, other.Hash)
}
