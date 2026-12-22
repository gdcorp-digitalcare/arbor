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

// fakeToolSource resolves selectors over a fixed list, as the registry would,
// and records which agents it was asked about.
type fakeToolSource struct {
	tools []domain.LoopTool
	asked []string
}

func (f *fakeToolSource) Tools(_ context.Context, a domain.Agent, selectors []string) ([]domain.LoopTool, error) {
	f.asked = append(f.asked, a.DefinitionURN)
	var out []domain.LoopTool
	for _, t := range f.tools {
		if domain.MatchAnySelector(selectors, t.Name) {
			out = append(out, t)
		}
	}
	return out, nil
}

// manifestToolsJSON is manifestV2JSON with tools modules on one (dns.*) and
// on the helper one spawns (billing.lookup).
func manifestToolsJSON() string {
	m := strings.Replace(manifestV2JSON, `"instructions": "var:FRONT_PROMPT",
      "modules": {},`, `"instructions": "var:FRONT_PROMPT",
      "modules": {"tools": {"select": ["dns.*"]}, "subagents": {"templates": [{"template": "helper"}]}},`, 1)
	return strings.Replace(m, `"helper": {
      "modules": {}`, `"helper": {
      "modules": {"tools": {"select": ["billing.lookup"]}}`, 1)
}

// Settings' guardrails are pinned per agent at creation like lifetimes:
// agents.<name>.guardrails resolves over the app-wide policy key by key.
// Without pin_signatures no tool is resolved at creation.
func TestCreateSession_PinsGuardrailsPerAgent(t *testing.T) {
	e := newEnv(t)
	src := &fakeToolSource{}
	e.create.Tools = src
	e.publishManifest(t, manifestToolsJSON())
	s := careSettings()
	s.Guardrails = &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "dns.*", Action: "warn"}}, MaxRepeatCalls: 2}
	s.Actors = map[string]domain.ActorTuning{"two": {Guardrails: &domain.GuardrailsConfig{PerTurnCap: map[string]int{"*": 1}}}}
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	assert.Equal(t, *s.Guardrails, params.Guardrails["one"], "app-wide")
	assert.Equal(t, *s.Guardrails, params.Guardrails["helper"], "a template is pinned too: a child lives by the session's policy")
	assert.Equal(t, domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "dns.*", Action: "warn"}}, MaxRepeatCalls: 2, PerTurnCap: map[string]int{"*": 1}},
		params.Guardrails["two"], "per agent resolves over the app's key by key")
	assert.Empty(t, params.Tools, "nothing pins signatures")
	assert.Empty(t, src.asked, "no tool is resolved at creation unless signatures are pinned")
}

// pin_signatures: the schema hash of every registry tool the pinning
// agents' selectors resolve is pinned into the session's params.
func TestCreateSession_PinsToolSignatures(t *testing.T) {
	e := newEnv(t)
	params := json.RawMessage(`{"type":"object","properties":{"name":{"type":"string"}}}`)
	src := &fakeToolSource{tools: []domain.LoopTool{
		{Name: "dns.lookup", Parameters: params}, {Name: "dns.whois", Parameters: json.RawMessage(`{"type":"object"}`)},
		{Name: "billing.lookup", Parameters: params}, {Name: "billing.refund", Parameters: params},
	}}
	e.create.Tools = src
	e.publishManifest(t, manifestToolsJSON())
	s := careSettings()
	s.Guardrails = &domain.GuardrailsConfig{PinSignatures: true}
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	var got domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &got))
	assert.Equal(t, map[string]string{
		"dns.lookup":     domain.SchemaHash(params),
		"dns.whois":      domain.SchemaHash(json.RawMessage(`{"type":"object"}`)),
		"billing.lookup": domain.SchemaHash(params),
	}, got.Tools)
	assert.Equal(t, "Be brief.", got.Vars["FRONT_PROMPT"], "the rest of the params stays")
	assert.ElementsMatch(t, []string{"care:one:0.1.0-dev.1", "care:helper:0.1.0-dev.1"}, src.asked, "only agents with a tools module are resolved")
}

// An actor's guardrails resolve over the app's key by key
// (docs/configuration-model.md §5): an actor that sets one key keeps the
// app's rules, which still judge its calls. rules is one key, replaced
// whole, and `rules: []` (dropping the app's rules) stays apart from absent
// through the settings document.
func TestCreateSession_AnActorsGuardrailsKeyKeepsTheAppsRules(t *testing.T) {
	e := newEnv(t)
	e.create.Tools = &fakeToolSource{}
	e.publishManifest(t, manifestToolsJSON())
	s := careSettings()
	s.Guardrails = &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "dns.*", Action: "block"}}, PerTurnCap: map[string]int{"*": 5, "dns.lookup": 1}}
	s.Actors = map[string]domain.ActorTuning{
		"two":    {Guardrails: &domain.GuardrailsConfig{MaxRepeatCalls: 3, PerTurnCap: map[string]int{"billing.lookup": 2}}},
		"helper": {Guardrails: &domain.GuardrailsConfig{Rules: []domain.GuardrailRule{}}},
	}
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: json.RawMessage(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))

	two := params.Guardrails["two"]
	rule, ok := two.Rule("dns.lookup")
	require.True(t, ok, "the app's rules still judge the actor's calls")
	assert.Equal(t, "block", rule.Action)
	assert.Equal(t, 3, two.MaxRepeatCalls, "the actor's key")
	assert.Equal(t, map[string]int{"*": 5, "dns.lookup": 1, "billing.lookup": 2}, two.PerTurnCap, "per_turn_cap merges by tool name")

	helper := params.Guardrails["helper"]
	_, ok = helper.Rule("dns.lookup")
	assert.False(t, ok, "rules: [] drops the app's rules")
	assert.Equal(t, map[string]int{"*": 5, "dns.lookup": 1}, helper.PerTurnCap, "the app's other keys stay")
}
