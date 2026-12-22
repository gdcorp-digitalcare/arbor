package script_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// The care app (examples/care-ts, the docs/model.md §6 example) built with
// the esbuild Go API in-test, so no node is needed, then driven through the
// Behavior like the runtime would.
func TestCareTSEndToEnd(t *testing.T) {
	clock := memory.NewClock(t0)
	kv := memory.NewEphemeralStore()
	logs := &bytes.Buffer{}
	loop := &fakeLoop{result: script.LoopResult{Reply: "  42 "}}
	loader, err := script.NewLoader(script.Options{Clock: clock, IDs: memory.NewIDGen("id"), KV: kv, Loop: loop,
		Log: slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	require.NoError(t, err)

	res, err := build.Build(context.Background(), loader, build.Options{Dir: buildtest.App(t, "examples/care-ts")})
	require.NoError(t, err)
	assert.Len(t, res.Hash, 64)

	// Manifest v2 shape: the session declaration, labels, vars, inputs; no audiences or grants.
	manifest, err := domain.ParseManifest(res.Manifest)
	require.NoError(t, err)
	assert.Equal(t, "care", manifest.App)
	assert.Equal(t, []domain.ExposedRoot{{Root: "front"}}, manifest.Session.Exposed, "the care app exposes front; the observer and the supervisor are internal")
	assert.Equal(t, []string{"front", "observer", "supervisor"}, manifest.Roots)
	assert.ElementsMatch(t, []string{"front", "observer", "supervisor", "researcher"}, keys(manifest.Agents), "the researcher is discovered through subagents")
	assert.Equal(t, map[string]domain.LabelSpec{"sale_captured": {Type: "boolean", Mutable: true}}, stripRE(manifest.Labels))
	assert.Equal(t, map[string]domain.LabelSpec{"FRONT_PROMPT": {Type: "string"}, "RESEARCHER_PROMPT": {Type: "string"}}, stripRE(manifest.Vars))
	assert.Equal(t, map[string]domain.LabelSpec{"customer_id": {Type: "string"}}, stripRE(manifest.Inputs))
	var rawKeys map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(res.Manifest, &rawKeys))
	for _, k := range []string{"audiences", "grants", "http", "params_schema"} {
		assert.NotContains(t, rawKeys, k)
	}

	front := manifest.Agents["front"]
	assert.Equal(t, "var:FRONT_PROMPT", front.Instructions)
	assert.JSONEq(t, `{"select":["dns.*","billing.lookup"]}`, string(front.Modules["tools"]))
	assert.JSONEq(t, `{"templates":[{"template":"researcher"}]}`, string(front.Modules["subagents"]))
	assert.JSONEq(t, `{"keys":{"sale_captured":{"type":"boolean","mutable":true}}}`, string(front.Modules["labels"]))
	assert.NotContains(t, front.Modules, "notes", "notes are the memory module's: declared once, in uses.memory")
	assert.JSONEq(t, `{"notes":{"tone":{"across":"session","among":"subtree","description":"the tone this conversation settled on"}},"scopes":["app/all"]}`, string(manifest.Uses["memory"]))
	assert.JSONEq(t, `{"debounce":"300ms","debounceInitial":"0ms","debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25}`, string(front.Modules["wake"]))
	assert.JSONEq(t, `{"turns":0}`, string(front.InitialState))
	assert.NotContains(t, front.Modules, "http", "exposure is settings, not bundle")
	assert.NotContains(t, front.Modules, "lifetime", "lifetime is settings, not bundle")
	assert.Equal(t, "", manifest.Agents["observer"].Instructions, "an actor: no model, ever")
	assert.JSONEq(t, `{"on":["wiretap"],"batch":{"count":10,"within":"10s"}}`, string(manifest.Agents["observer"].Modules["wake"]))
	assert.JSONEq(t, `{"source":"front","descendants":true,"outbound":["reply"]}`, string(manifest.Agents["observer"].Modules["wiretap"]))
	assert.Equal(t, "var:RESEARCHER_PROMPT", manifest.Agents["researcher"].Instructions)

	// The supervisor (sdk supervisor()): the forest's supervisor, woken by park, crash and budget events.
	rng := manifest.Agents["supervisor"]
	assert.Contains(t, rng.Instructions, "You are the supervisor")
	assert.JSONEq(t, `{}`, string(rng.Modules["supervisor"]))
	assert.JSONEq(t, `{"source":"*","descendants":true,"events":["park","cap_reached","turn_crashed"],"inbound":[],"outbound":[]}`, string(rng.Modules["wiretap"]))
	assert.JSONEq(t, `{"on":["wiretap"],"batch":{"count":5,"within":"5s"}}`, string(rng.Modules["wake"]))
	assert.NotContains(t, rng.Modules, "notes")
	assert.JSONEq(t, `{"select":["supervisor.*"]}`, string(rng.Modules["tools"]))
	assert.JSONEq(t, `{"max_memory":50}`, string(rng.Modules["context"]))

	app, err := loader.Load(res.Manifest, res.Bundle)
	require.NoError(t, err)

	// The session pins the var the front agent reads; CreateSession would
	// also have put the exposed root's http module on the front row.
	ses := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{"vars":{"FRONT_PROMPT":"You are the front-line agent.","RESEARCHER_PROMPT":"Research one question."},"inputs":{"customer_id":"c-1"}}`)},
		Status:     domain.SessionRunning,
	}
	frontModules := map[string]json.RawMessage{"http": json.RawMessage(`{"path":"/chat","audiences":["anonymous","customer"]}`)}
	for k, v := range front.Modules {
		frontModules[k] = v
	}
	frontRow := domain.Agent{ID: "front-1", SessionID: "s1", DefinitionURN: "care:front:1", Modules: frontModules,
		Status: domain.AgentInitializing, State: front.InitialState}
	observerModules := map[string]json.RawMessage{
		"wiretap": json.RawMessage(`{"source":"front-1","descendants":true,"inbound":["user_msg","child_report"],"outbound":["reply"]}`),
	}
	observer := domain.Agent{ID: "obs-1", SessionID: "s1", DefinitionURN: "care:observer:1", Modules: observerModules, Status: domain.AgentRunning,
		State: manifest.Agents["observer"].InitialState}

	run := func(a domain.Agent, due ...domain.Message) domain.Step {
		t.Helper()
		turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: a, Batch: due})
		require.NoError(t, err)
		out, err := turn.Step(context.Background(), nil)
		require.NoError(t, err)
		return out
	}

	// Boot: greet; no loop.
	out := run(frontRow, msg(1, domain.KindBoot, `{}`))
	assert.Equal(t, domain.AgentRunning, out.Status)
	require.Len(t, outboxOf(out), 1)
	assert.Equal(t, "reply", outboxOf(out)[0].Kind)
	assert.JSONEq(t, `{"text":"hello from care:front:1"}`, string(outboxOf(out)[0].Payload))
	assert.Equal(t, 0, loop.calls)
	assert.Nil(t, out.State)

	// Turn: beforeTurn answers "ping" directly, the loop never runs.
	frontRow.Status = domain.AgentRunning
	out = run(frontRow, msg(2, domain.KindUserMsg, `{"text":"ping"}`))
	assert.Equal(t, 0, loop.calls)
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"pong"}`, string(outboxOf(out)[0].Payload))
	assert.JSONEq(t, `{"turns":1}`, string(out.State))
	assert.Equal(t, map[string]any{"role": "hook", "name": "beforeTurn", "answered": true}, entries(t, out)[1])
	frontRow.State = out.State

	// Turn: the loop runs with the resolved instructions and the host tool
	// selectors; afterTurn trims the reply. The model still gets spawn,
	// send and set_label, but from the loop, built off the subagents and
	// labels host modules (model.md §6, reserved platform tools): the
	// bundle hands it no tools of its own (found by the soak rerun: the
	// SDK's spawn and send shadowed the loop's and skipped its guards).
	out = run(frontRow, msg(3, domain.KindUserMsg, `{"text":"what is my bill?"}`))
	assert.Equal(t, 1, loop.calls)
	assert.Equal(t, "You are the front-line agent.", loop.req.Instructions)
	assert.Equal(t, []string{"dns.*", "billing.lookup"}, loop.req.ToolSelectors)
	assert.Empty(t, toolNames(loop.req.Tools), "spawn, send and set_label come from the loop")
	assert.Contains(t, frontRow.Modules, "subagents", "the loop's spawn, send, join and close")
	assert.JSONEq(t, `{"keys":{"sale_captured":{"type":"boolean","mutable":true}}}`, string(frontRow.Modules["labels"]), "the loop's set_label")
	require.Len(t, outboxOf(out), 1)
	assert.JSONEq(t, `{"text":"42"}`, string(outboxOf(out)[0].Payload))
	assert.JSONEq(t, `{"turns":2}`, string(out.State))

	// Observer: an actor; each tap (a delivered outbox entry) becomes a note in its state; the loop has no reply to give.
	tap := func(kind string) domain.Message {
		return domain.Message{Kind: domain.MessageKind(kind), FromAgent: "front-1", SessionID: "s1", DeliverAt: t0, Payload: json.RawMessage(`{"text":"x"}`),
			Via: &domain.Delivery{Binding: "b1", Made: domain.MadeByDefinition, Entry: domain.BoundOutbox, Pos: 7, SourceURN: "care:front:1"}}
	}
	loop.result = script.LoopResult{}
	out = run(observer, tap("reply"))
	assert.Empty(t, outboxOf(out))
	assert.Empty(t, messagesOf(out))
	assert.Equal(t, 1, loop.calls, "an actor observer never calls the model")
	assert.JSONEq(t, `{"notes":["reply"]}`, string(out.State))
	observer.State = out.State
	out = run(observer, tap("reply"))
	assert.JSONEq(t, `{"notes":["reply","reply"]}`, string(out.State))
	assert.Contains(t, logs.String(), "level=DEBUG msg=observed")
	assert.Contains(t, logs.String(), "agent.id=obs-1")
	assert.Contains(t, logs.String(), "notes=2")

	// Terminate: running -> closing (step 1), terminate hook + closed (step 2).
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: frontRow, Batch: []domain.Message{msg(4, domain.KindTerminate, `{}`)}})
	require.NoError(t, err)
	first, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosing, first.Status)
	assert.False(t, first.Done)
	second, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentClosed, second.Status)
	assert.True(t, second.Done)
	assert.Contains(t, logs.String(), "msg=\"front closing\"")
	assert.Contains(t, logs.String(), "turns=1")
}

func TestBuildFailsOnMissingEntryAndBadTypeScript(t *testing.T) {
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	_, err = build.Build(context.Background(), loader, build.Options{Dir: t.TempDir()})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))

	dir := t.TempDir()
	require.NoError(t, writeFile(filepath.Join(dir, "app.ts"), "import { nope } from './missing';\nexport default nope;\n"))
	_, err = build.Build(context.Background(), loader, build.Options{Dir: dir})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Contains(t, err.Error(), "bundle failed")

	// Bundles fine but exports no bundle.
	require.NoError(t, writeFile(filepath.Join(dir, "app.ts"), "export default { hello: 1 };\n"))
	_, err = build.Build(context.Background(), loader, build.Options{Dir: dir})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "manifest()")
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// stripRE drops the compiled pattern ParseManifest caches on string specs
// so the map compares by declared fields only.
func stripRE(m map[string]domain.LabelSpec) map[string]domain.LabelSpec {
	out := make(map[string]domain.LabelSpec, len(m))
	for k, s := range m {
		out[k] = domain.LabelSpec{Type: s.Type, Enum: s.Enum, Pattern: s.Pattern, MaxLength: s.MaxLength, Mutable: s.Mutable, Required: s.Required}
	}
	return out
}

func toolNames(tools []script.Tool) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Name
	}
	return out
}
