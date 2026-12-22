package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// promptedManifest is the care fixture with a declared file prompt, style,
// and the bundle tool lookup (parameter order) on one.
var promptedManifest = strings.Replace(strings.Replace(manifestJSON, `"session": {"exposed": ["one"]},`,
	`"session": {"exposed": ["one"]}, "prompts": [{"id": "style", "source": "file"}], "prompt_files": {"style": "Be warm."},`, 1),
	`"initial_state": {"greeted": false}`, `"initial_state": {"greeted": false}, "tool_params": {"lookup": ["order"]}`, 1)

// overlayOf is an overlay from a JSON object of flat keys.
func overlayOf(t *testing.T, doc string) domain.Overlay {
	t.Helper()
	var o domain.Overlay
	require.NoError(t, json.Unmarshal([]byte(doc), &o))
	return o
}

// createPrompted publishes the prompted care app and opens a session of it.
func (e *env) createPrompted(t *testing.T) usecase.CreateSessionResult {
	t.Helper()
	e.publishManifest(t, promptedManifest)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	return res
}

func overlayFixture() domain.Overlay {
	return domain.Overlay{
		"prompt.style":            json.RawMessage(`{"text":"Be terse."}`),
		"tool.lookup.description": json.RawMessage(`"Looks an order up, overlaid."`),
		"actor.one.model":         json.RawMessage(`{"model":"m2","api":"chat"}`),
	}
}

// A fork with an overlay runs the origin's definition with the overlay
// over its pins: the prompt's text (from "text"), the agent's model,
// the tool's definition; the manifest is the build's, untouched, and the
// fork's mark records the overlay. The origin keeps its own.
func TestForkSession_AnOverlayGoesOverThePin(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	at := forkPointOf(t, e, created.Session.ID)
	u := e.forker(true)

	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Overlay: overlayFixture()})
	require.NoError(t, err)
	p := domain.ParamsOf(res.Session)
	assert.Equal(t, domain.PinnedPrompt{From: domain.PromptFromText, Text: "Be terse."}, p.Prompts["file:style"])
	assert.Equal(t, "m2", p.Models["one"].Model)
	assert.Equal(t, "Looks an order up, overlaid.", p.ToolDefs["lookup"].Description)
	assert.Equal(t, string(created.Session.Manifest), string(res.Session.Manifest), "the manifest is the build's")
	assert.Equal(t, created.Session.Build, res.Session.Build)
	mark, ok := domain.ForkOf(res.Session.Params)
	require.True(t, ok)
	require.NotNil(t, mark.Overlay)
	assert.Equal(t, overlayFixture(), mark.Overlay, "params.fork.overlay records it")

	origin, err := e.coord.GetSession(context.Background(), created.Session.ID)
	require.NoError(t, err)
	assert.Equal(t, "Be warm.", domain.ParamsOf(origin).Prompts["file:style"].Text, "the origin keeps its own")
	assert.Empty(t, domain.ParamsOf(origin).ToolDefs)

	// an empty overlay is a no-op: no mark, the pins as they were
	plain, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at})
	require.NoError(t, err)
	mark, _ = domain.ForkOf(plain.Session.Params)
	assert.Nil(t, mark.Overlay)
	assert.Equal(t, "Be warm.", domain.ParamsOf(plain.Session).Prompts["file:style"].Text)
}

// An overlay that names what the definition does not declare is refused
// req.invalid.overlay, a detail per entry, and nothing is written.
func TestForkSession_AnOverlayTheDefinitionDoesNotDeclareIsRefused(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	at := forkPointOf(t, e, created.Session.ID)
	before, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	u := e.forker(true)

	_, err = call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Overlay: overlayOf(t,
		`{"prompt.nope": {"text": "x"}, "tool.spawn.description": "x", "actor.ghost.model.model": "m"}`)})
	require.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "%v", err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field)
	}
	assert.ElementsMatch(t, []string{"prompt.nope", "tool.spawn.description", "actor.ghost.model.model"}, fields)
	after, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, after, len(before), "no fork was written")
}

// A fork onto a revision puts the overlay over that revision's pin, after
// the compatibility check.
func TestForkSession_AnOverlayOntoARevision(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	at := forkPointOf(t, e, created.Session.ID)
	e.publishManifest(t, strings.Replace(promptedManifest, `"Be warm."`, `"Be warmer."`, 1))
	second := latestRevision(t, e)
	u := e.forker(true)

	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Revision: second,
		Overlay: overlayOf(t, `{"tool.lookup.description": "overlaid"}`)})
	require.NoError(t, err)
	assert.Equal(t, second, res.Session.Revision)
	p := domain.ParamsOf(res.Session)
	assert.Equal(t, "Be warmer.", p.Prompts["file:style"].Text, "the revision's prompt, not overlaid")
	assert.Equal(t, "overlaid", p.ToolDefs["lookup"].Description)
	mark, _ := domain.ForkOf(res.Session.Params)
	require.NotNil(t, mark.Overlay)
	assert.Equal(t, second, mark.Revision)
}

// An until is a session stop on steps at the steps the fork carries plus
// N, written with the fork and recorded on its mark; it sits beside the
// steps cap the origin pinned; a negative one is refused.
func TestForkSession_AnUntilIsAStopOnSteps(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	sid := created.Session.ID
	at := forkPointOf(t, e, sid)
	u := e.forker(false)

	res, err := call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true, Until: domain.Until{Steps: 3}})
	require.NoError(t, err)
	carried := res.Session.Meter.Get(domain.CounterSteps)
	stop := domain.Cap{Counter: domain.CounterSteps, Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: carried + 3, Action: domain.CapStop}}}
	assert.Contains(t, res.Session.Caps, stop)
	for _, c := range res.Session.Caps {
		for _, th := range c.Thresholds {
			assert.NotEqual(t, domain.CapTell, th.Action, "no tell: nothing is woken for one more model call")
		}
	}
	mark, _ := domain.ForkOf(res.Session.Params)
	require.NotNil(t, mark.Until)
	assert.Equal(t, domain.Until{Steps: 3}, *mark.Until)

	_, err = call(as(employee), u.Coord, sid, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true, Until: domain.Until{Steps: -1}})
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "until.steps", domain.As(err).Details[0].Field)
}

// A fresh session takes an overlay and an until too: a replay anywhere, a
// live session only in development mode. The overlay is pinned and
// recorded (params.overlay), the until is a stop from 0 (params.until).
func TestCreateSession_AnOverlayAndAnUntil(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, promptedManifest)

	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Overlay: overlayFixture()})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "a live session's overlay outside dev: %v", err)
	_, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Until: domain.Until{Steps: 2}})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "and its until: %v", err)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Kind: domain.SessionReplay, Overlay: overlayFixture(), Until: domain.Until{Steps: 2}})
	require.NoError(t, err)
	p := domain.ParamsOf(res.Session)
	assert.Equal(t, "Be terse.", p.Prompts["file:style"].Text)
	assert.Equal(t, domain.PromptFromText, p.Prompts["file:style"].From)
	assert.Equal(t, "m2", p.Models["one"].Model)
	require.NotNil(t, p.Overlay)
	assert.Equal(t, overlayFixture(), p.Overlay)
	require.NotNil(t, p.Until)
	assert.Equal(t, domain.Until{Steps: 2}, *p.Until)
	assert.Contains(t, res.Session.Caps, domain.Until{Steps: 2}.Cap(0))

	dev := e.create
	dev.Dev = true
	res, err = dev.Do(as(customer), usecase.CreateSessionCmd{App: "care", Overlay: overlayOf(t, `{"prompt.style": {"text": "Be terse."}}`)})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionLive, res.Session.Kind.OrLive())
	assert.Equal(t, "Be terse.", domain.ParamsOf(res.Session).Prompts["file:style"].Text)

	_, err = dev.Do(as(customer), usecase.CreateSessionCmd{App: "care", Overlay: overlayOf(t, `{"prompt.nope": {"text": "x"}}`)})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "%v", err)
	_, err = dev.Do(as(customer), usecase.CreateSessionCmd{App: "care", Until: domain.Until{Steps: -2}})
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)

	// the pinned params decode as the session's params do
	var raw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(res.Session.Params, &raw))
	assert.Contains(t, raw, "overlay")
}

// An overlay's admission is the fork's (model.md §2.12 "An overlay"): off
// --dev a replay takes one, a plain fork with one is refused like any plain
// fork, and nothing is written.
func TestForkSession_AnOverlayOffDevelopmentModeIsAReplays(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	at := forkPointOf(t, e, created.Session.ID)
	u := e.forker(false)
	o := overlayOf(t, `{"prompt.style": {"text": "Be terse."}}`)

	_, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Overlay: o})
	require.True(t, domain.HasCode(err, domain.CodeForbidden), "a live fork with an overlay off --dev: %v", err)
	all, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, all, 1, "nothing written")

	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Replay: true, Overlay: o})
	require.NoError(t, err)
	assert.Equal(t, domain.SessionReplay, res.Session.Kind)
	assert.Equal(t, "Be terse.", domain.ParamsOf(res.Session).Prompts["file:style"].Text)
}

// A model overlay may say only what a bundle's defaults may: each of the
// settings-only fields (the provider, the endpoint, its credentials and
// its policy, the price) is refused req.invalid.overlay with the field
// named, and nothing is written.
func TestForkSession_AModelOverlayRefusesEverySettingsOnlyField(t *testing.T) {
	e := newEnv(t)
	created := e.createPrompted(t)
	at := forkPointOf(t, e, created.Session.ID)
	u := e.forker(true)
	for field, value := range map[string]string{
		"provider":  `"cf"`,
		"base_url":  `"https://elsewhere.example"`,
		"api_key":   `"k"`,
		"headers":   `{"x": "y"}`,
		"fallbacks": `[{"model": "m3"}]`,
		"strategy":  `{}`,
		"limits":    `{}`,
		"price":     `{"input": 1, "output": 1, "cache_read": 1, "cache_write": 1}`,
	} {
		_, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at,
			Overlay: domain.Overlay{"actor.one.model." + field: json.RawMessage(value)}})
		require.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "%s: %v", field, err)
		var fields []string
		for _, d := range domain.As(err).Details {
			fields = append(fields, d.Field)
		}
		assert.Contains(t, fields, "actor.one.model."+field, field)
	}
	all, err := e.coord.FindSessions(context.Background(), domain.SessionFilter{Kind: domain.SessionKindAny})
	require.NoError(t, err)
	assert.Len(t, all, 1, "nothing written")

	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Overlay: overlayOf(t,
		`{"actor.one.model": {"model": "m2", "temperature": 0.3, "top_p": 0.8}, "actor.one.model.max_tokens": 800, "actor.one.model.reasoning": "low"}`)})
	require.NoError(t, err, "what a bundle's defaults may say")
	m := domain.ParamsOf(res.Session).Models["one"]
	assert.Equal(t, "m2", m.Model)
	assert.Equal(t, 800, m.MaxTokens)
	assert.Equal(t, "low", m.Reasoning)
}

// An overlay-only fork runs what the origin ran with the overlay's keys
// over it: what the origin's plan read beyond its revision's document (the
// fleet's providers, the node's base model, the tools' schemas) is pinned
// with the definition, and the fork plans from those pins, not from the
// live sources, which moved since.
func TestForkSession_AnOverlayOnlyForkPlansFromTheOriginsSources(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "chat", BaseURL: "http://local/v1"}
	require.NoError(t, e.cat.PutProvider(ctx, cfProvider()))
	schema := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)
	src := &fakeToolSource{tools: []domain.LoopTool{{Name: "dns.lookup", Parameters: schema}}}
	e.create.Tools = src
	e.publishManifest(t, manifestToolsJSON())
	s := careSettings()
	s.Guardrails = &domain.GuardrailsConfig{PinSignatures: true}
	s.Actors = map[string]domain.ActorTuning{"two": {Model: &domain.ModelConfig{Provider: "cf", Model: "qwen3-30b"}}}
	e.putCare(t, s)
	created, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	origin := domain.ParamsOf(created.Session)
	require.Equal(t, "base", origin.Models["one"].Model)
	require.Equal(t, "https://gw.example/v1/${ACCOUNT}/compat", origin.Models["two"].BaseURL)
	require.Equal(t, domain.SchemaHash(schema), origin.Tools["dns.lookup"])

	// the live sources move
	e.create.BaseModel = domain.ModelConfig{Model: "base-2", API: "chat", BaseURL: "http://elsewhere/v1"}
	moved := cfProvider()
	moved.BaseURL = "https://moved.example/v1"
	require.NoError(t, e.cat.PutProvider(ctx, moved))
	src.tools = []domain.LoopTool{{Name: "dns.lookup", Parameters: json.RawMessage(`{"type":"object"}`)}}

	at := forkPointOf(t, e, created.Session.ID)
	u := e.forker(true)
	res, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Overlay: overlayOf(t, `{"var.TONE": "terse"}`)})
	require.NoError(t, err)
	p := domain.ParamsOf(res.Session)
	assert.Equal(t, "terse", p.Vars["TONE"], "the overlay's key")
	assert.Equal(t, origin.Models, p.Models, "the models the origin's sources resolved, not the live ones")
	assert.Equal(t, origin.Tools, p.Tools, "the tool schemas the origin pinned")

	// a fork onto a revision is a new plan: the live sources
	onto, err := call(as(employee), u.Coord, created.Session.ID, "", u.Do, usecase.ForkSessionCmd{At: at, Revision: created.Session.Revision})
	require.NoError(t, err)
	q := domain.ParamsOf(onto.Session)
	assert.Equal(t, "base-2", q.Models["one"].Model)
	assert.Equal(t, "https://moved.example/v1", q.Models["two"].BaseURL)
}
