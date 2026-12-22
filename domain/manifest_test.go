package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// withLabels builds a minimal valid manifest carrying the given labels section.
func withLabels(labels string) json.RawMessage {
	return json.RawMessage(`{
	  "app": "care",
	  "roots": ["a"], "session": {"exposed": ["a"]},
	  "agents": {"a": {"modules": {}}},
	  "labels": ` + labels + `
	}`)
}

func detailCodes(t *testing.T, err error) map[string]string {
	t.Helper()
	require.Error(t, err)
	de := domain.As(err)
	require.NotNil(t, de)
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	out := map[string]string{}
	for _, d := range de.Details {
		out[d.Field] = d.Code
	}
	return out
}

func TestParseManifest_LabelSpecs(t *testing.T) {
	m, err := domain.ParseManifest(withLabels(`{
	  "correlation_id": {"type": "string", "pattern": "^[a-z0-9-]{1,64}$", "required": true},
	  "channel": {"type": "string", "enum": ["web", "sms", "voice"], "max_length": 5},
	  "sale_captured": {"type": "boolean", "mutable": true},
	  "attempts": {"type": "integer"}
	}`))
	require.NoError(t, err)
	require.Len(t, m.Labels, 4)
	assert.Equal(t, domain.LabelString, m.Labels["correlation_id"].Type)
	assert.Equal(t, "^[a-z0-9-]{1,64}$", m.Labels["correlation_id"].Pattern)
	assert.True(t, m.Labels["correlation_id"].Required)
	assert.Equal(t, []string{"web", "sms", "voice"}, m.Labels["channel"].Enum)
	assert.Equal(t, 5, m.Labels["channel"].MaxLength)
	assert.Equal(t, domain.LabelBoolean, m.Labels["sale_captured"].Type)
	assert.True(t, m.Labels["sale_captured"].Mutable)
	assert.Equal(t, domain.LabelInteger, m.Labels["attempts"].Type)

	// No labels section and an empty one both parse.
	m, err = domain.ParseManifest(json.RawMessage(`{"app":"care","roots":["a"], "session": {"exposed": ["a"]},"agents":{"a":{"modules":{}}}}`))
	require.NoError(t, err)
	assert.Empty(t, m.Labels)
	m, err = domain.ParseManifest(withLabels(`{}`))
	require.NoError(t, err)
	assert.Empty(t, m.Labels)
}

func TestParseManifest_LabelSpecViolations(t *testing.T) {
	cases := map[string]struct {
		labels string
		field  string
		code   string
	}{
		"unknown type":        {`{"k": {"type": "float"}}`, "labels.k.type", "unknown_type"},
		"missing type":        {`{"k": {}}`, "labels.k.type", "required"},
		"bad pattern":         {`{"k": {"type": "string", "pattern": "("}}`, "labels.k.pattern", "format.regexp"},
		"enum on boolean":     {`{"k": {"type": "boolean", "enum": ["true"]}}`, "labels.k.enum", "not_applicable"},
		"enum on integer":     {`{"k": {"type": "integer", "enum": ["1"]}}`, "labels.k.enum", "not_applicable"},
		"pattern on integer":  {`{"k": {"type": "integer", "pattern": "^1$"}}`, "labels.k.pattern", "not_applicable"},
		"empty enum value":    {`{"k": {"type": "string", "enum": ["web", ""]}}`, "labels.k.enum", "empty_value"},
		"negative max_length": {`{"k": {"type": "string", "max_length": -1}}`, "labels.k.max_length", "range"},
		"empty key":           {`{"": {"type": "string"}}`, "labels", "empty_key"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(withLabels(tc.labels))
			codes := detailCodes(t, err)
			assert.Equal(t, tc.code, codes[tc.field], "details: %v", domain.As(err).Details)
		})
	}

	// Every spec violation is reported together, alongside the rest of the
	// manifest's problems, sorted by key.
	_, err := domain.ParseManifest(json.RawMessage(strings.Replace(string(withLabels(`{
	  "b": {"type": "nope"},
	  "a": {"type": "string", "pattern": "["}
	}`)), `"roots": ["a"]`, `"roots": ["zz"]`, 1)))
	de := domain.As(err)
	require.NotNil(t, de)
	var fields []string
	for _, d := range de.Details {
		fields = append(fields, d.Field)
	}
	assert.Equal(t, []string{"roots", "session.exposed[0].root", "labels.a.pattern", "labels.b.type"}, fields)
}

func TestLabelSpec_Check(t *testing.T) {
	str := domain.LabelSpec{Type: domain.LabelString, Pattern: "^[a-z]+$", MaxLength: 3}
	ok, code, _ := str.Check("abc")
	assert.True(t, ok)
	assert.Empty(t, code)
	ok, code, _ = str.Check("ABC")
	assert.False(t, ok)
	assert.Equal(t, "pattern", code)
	ok, code, _ = str.Check("abcd")
	assert.False(t, ok)
	assert.Equal(t, "max_length", code)

	enum := domain.LabelSpec{Type: domain.LabelString, Enum: []string{"web", "sms"}}
	ok, code, _ = enum.Check("sms")
	assert.True(t, ok)
	ok, code, _ = enum.Check("fax")
	assert.False(t, ok)
	assert.Equal(t, "enum", code)

	boolean := domain.LabelSpec{Type: domain.LabelBoolean}
	for _, v := range []string{"true", "false"} {
		ok, _, _ = boolean.Check(v)
		assert.True(t, ok, v)
	}
	for _, v := range []string{"True", "1", "yes", ""} {
		ok, code, _ = boolean.Check(v)
		assert.False(t, ok, v)
		assert.Equal(t, "format.boolean", code, v)
	}

	integer := domain.LabelSpec{Type: domain.LabelInteger}
	for _, v := range []string{"0", "42", "-7"} {
		ok, _, _ = integer.Check(v)
		assert.True(t, ok, v)
	}
	for _, v := range []string{"4.2", "0x10", "1e3", "seven", ""} {
		ok, code, _ = integer.Check(v)
		assert.False(t, ok, v)
		assert.Equal(t, "format.integer", code, v)
	}
}

// v2With builds a minimal v2 manifest with two roots and one non-root: the
// front agent's instructions and extra top-level JSON members are the
// variable parts.
func v2With(instructions, extra string) json.RawMessage {
	return json.RawMessage(`{
	  "app": "care",
	  "roots": ["front", "observer"],
	  "session": {"exposed": ["front"]},
	  "agents": {
	    "front": {"instructions": "` + instructions + `", "modules": {}},
	    "observer": {"modules": {}},
	    "helper": {"modules": {}}
	  }` + extra + `
	}`)
}

func TestParseManifest_VarsAndInputsSpecs(t *testing.T) {
	m, err := domain.ParseManifest(v2With("hi", `,
	  "vars": {"FRONT_PROMPT": {"type": "string", "required": true}},
	  "inputs": {"customer_id": {"type": "string", "pattern": "^c-[0-9]+$"}, "vip": {"type": "boolean"}}`))
	require.NoError(t, err)
	assert.True(t, m.Vars["FRONT_PROMPT"].Required)
	assert.Equal(t, domain.LabelBoolean, m.Inputs["vip"].Type)
	ok, _, _ := m.Inputs["customer_id"].Check("c-42")
	assert.True(t, ok, "input patterns are compiled at parse time")

	cases := map[string]struct {
		extra string
		field string
		code  string
	}{
		"var unknown type":  {`, "vars": {"K": {"type": "float"}}`, "vars.K.type", "unknown_type"},
		"var missing type":  {`, "vars": {"K": {}}`, "vars.K.type", "required"},
		"var empty key":     {`, "vars": {"": {"type": "string"}}`, "vars", "empty_key"},
		"input bad pattern": {`, "inputs": {"k": {"type": "string", "pattern": "("}}`, "inputs.k.pattern", "format.regexp"},
		"input enum on int": {`, "inputs": {"k": {"type": "integer", "enum": ["1"]}}`, "inputs.k.enum", "not_applicable"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(v2With("hi", tc.extra))
			codes := detailCodes(t, err)
			assert.Equal(t, tc.code, codes[tc.field], "details: %v", domain.As(err).Details)
		})
	}
}

func TestParseManifest_ExposedMustBeARoot(t *testing.T) {
	m, err := domain.ParseManifest(v2With("hi", `, "session": {"exposed": ["front", {"root": "observer", "events": {"fallback": true}}]}`))
	require.NoError(t, err)
	assert.Equal(t, []string{"front", "observer"}, m.ExposedRoots())
	e, ok := m.Exposure("observer")
	require.True(t, ok)
	assert.True(t, *e.Events.Fallback, "the entry's signals")

	for name, root := range map[string]string{"non-root agent": "helper", "undefined agent": "nope"} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(v2With("hi", `, "session": {"exposed": ["`+root+`"]}`))
			codes := detailCodes(t, err)
			assert.Equal(t, "not_root", codes["session.exposed[0].root"], "details: %v", domain.As(err).Details)
		})
	}
	_, err = domain.ParseManifest(v2With("hi", `, "session": {"exposed": []}`))
	assert.Equal(t, "required", detailCodes(t, err)["session.exposed"], "an app nobody can reach is refused")
}

func TestParseManifest_InstructionReferences(t *testing.T) {
	// A var reference must name a declared var.
	m, err := domain.ParseManifest(v2With("var:FRONT_PROMPT", `, "vars": {"FRONT_PROMPT": {"type": "string"}}`))
	require.NoError(t, err)
	assert.Equal(t, "var:FRONT_PROMPT", m.Agents["front"].Instructions, "references are resolved at session creation, not parse time")

	_, err = domain.ParseManifest(v2With("var:FRONT_PROMPT", ``))
	codes := detailCodes(t, err)
	assert.Equal(t, "unknown_var", codes["agents.front.instructions"], "details: %v", domain.As(err).Details)

	_, err = domain.ParseManifest(v2With("var:OTHER", `, "vars": {"FRONT_PROMPT": {"type": "string"}}`))
	codes = detailCodes(t, err)
	assert.Equal(t, "unknown_var", codes["agents.front.instructions"])

	// Prompt references and literals pass as they are.
	for _, instr := range []string{"prompt:care/front", "You are front.", "variables: none", ""} {
		_, err := domain.ParseManifest(v2With(instr, ``))
		assert.NoError(t, err, instr)
	}
}

func TestParseManifest_ModelDefaults(t *testing.T) {
	// defaults is a ModelConfig: generation options a bundle may pin.
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "care",
	  "roots": ["front"],
	  "session": {"exposed": ["front"]},
	  "agents": {
	    "front": {"modules": {}, "defaults": {"model": "qwen", "api": "chat", "temperature": 0.3, "top_p": 0.9, "max_tokens": 300, "reasoning": "none", "options": {"chat": {"seed": 7}}}},
	    "bare": {"modules": {}}
	  }
	}`))
	require.NoError(t, err)
	got, err := m.Agents["front"].ModelDefaults()
	require.NoError(t, err)
	assert.Equal(t, "qwen", got.Model)
	assert.Equal(t, "chat", got.API)
	require.NotNil(t, got.Temperature)
	assert.Equal(t, 0.3, *got.Temperature)
	require.NotNil(t, got.TopP)
	assert.Equal(t, 0.9, *got.TopP)
	assert.Equal(t, 300, got.MaxTokens)
	assert.Equal(t, "none", got.Reasoning)
	assert.JSONEq(t, `7`, string(got.Options["chat"]["seed"]))

	bare, err := m.Agents["bare"].ModelDefaults()
	require.NoError(t, err)
	assert.Equal(t, domain.ModelConfig{}, bare, "no defaults is the zero config")

	// Enumerations and ranges are checked at parse time, bound to the agent.
	_, err = domain.ParseManifest(json.RawMessage(`{
	  "app": "care",
	  "roots": ["front"],
	  "session": {"exposed": ["front"]},
	  "agents": {"front": {"modules": {}, "defaults": {"api": "grpc", "reasoning": "enormous", "temperature": 3}}}
	}`))
	codes := detailCodes(t, err)
	assert.Equal(t, "enum", codes["agents.front.defaults.api"])
	assert.Equal(t, "enum", codes["agents.front.defaults.reasoning"])
	assert.Equal(t, "range", codes["agents.front.defaults.temperature"])

	// Credentials and endpoints are settings, never bundle content.
	_, err = domain.ParseManifest(json.RawMessage(`{
	  "app": "care",
	  "roots": ["front"],
	  "session": {"exposed": ["front"]},
	  "agents": {"front": {"modules": {}, "defaults": {"api_key": "sk-secret", "base_url": "http://localhost:11434/v1"}}}
	}`))
	codes = detailCodes(t, err)
	assert.Equal(t, "not_allowed", codes["agents.front.defaults.api_key"])
	assert.Equal(t, "not_allowed", codes["agents.front.defaults.base_url"])

	// Malformed defaults are a shape error on the field.
	_, err = domain.ParseManifest(json.RawMessage(`{
	  "app": "care",
	  "roots": ["front"],
	  "session": {"exposed": ["front"]},
	  "agents": {"front": {"modules": {}, "defaults": {"temperature": "warm"}}}
	}`))
	codes = detailCodes(t, err)
	assert.Equal(t, "format.json", codes["agents.front.defaults"])
}

func TestParseManifest_Prompts(t *testing.T) {
	m, err := domain.ParseManifest(v2With("prompt:store:dm_intro@stable", `,
	  "prompts": [{"id": "dm_intro", "source": "store", "ref": "stable"}, {"id": "closing", "source": "file"}],
	  "prompt_files": {"closing": "Say goodbye."}`))
	require.NoError(t, err)
	assert.Equal(t, []domain.PromptDecl{{ID: "dm_intro", Source: "store", Ref: "stable"}, {ID: "closing", Source: "file"}}, m.Prompts)
	assert.Equal(t, "Say goodbye.", m.PromptFiles["closing"])
	assert.Equal(t, []domain.PromptDecl{{ID: "closing", Source: "file"}, {ID: "dm_intro", Source: "store", Ref: "stable"}}, m.PromptDecls())

	cases := map[string]struct {
		instr, extra, field, code string
	}{
		"no source":    {"hi", `, "prompts": [{"id": "a"}]`, "prompts[0].source", "required"},
		"bad id":       {"hi", `, "prompts": [{"id": "Has Space", "source": "store"}]`, "prompts[0].id", "format"},
		"bad ref":      {"hi", `, "prompts": [{"id": "a", "source": "store", "ref": "x@y"}]`, "prompts[0].ref", "format"},
		"duplicate":    {"hi", `, "prompts": [{"id": "a", "source": "store"}, {"id": "a", "source": "store", "ref": "stable"}]`, "prompts[1].id", "duplicate"},
		"bad file id":  {"hi", `, "prompt_files": {"../etc": "x"}`, "prompt_files.../etc", "format"},
		"ref conflict": {"prompt:store:a@stable", `, "prompts": [{"id": "a", "source": "store"}]`, "agents.front.instructions", "prompt_ref_conflict"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(v2With(c.instr, c.extra))
			codes := detailCodes(t, err)
			assert.Equal(t, c.code, codes[c.field], "details: %v", domain.As(err).Details)
		})
	}
}

// A wake batch with a count and no window would hold messages that never
// fill the count: the declaration is refused with a field detail. A window
// alone, or both, stands.
func TestParseManifest_AWakeBatchWithACountNeedsAWindow(t *testing.T) {
	manifest := func(wake string) json.RawMessage {
		return json.RawMessage(`{"app": "desk", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"kind": "actor", "modules": {"wake": ` + wake + `}}}}`)
	}
	_, err := domain.ParseManifest(manifest(`{"batch": {"count": 5}}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Equal(t, "required", detailCodes(t, err)["agents.front.modules.wake.batch.within"], "details: %v", domain.As(err).Details)

	for _, ok := range []string{`{"batch": {"count": 5, "within": "10s"}}`, `{"batch": {"within": "10s"}}`, `{"on": ["user_msg"]}`, `{"policy": "custom"}`} {
		_, err := domain.ParseManifest(manifest(ok))
		assert.NoError(t, err, ok)
	}
}
