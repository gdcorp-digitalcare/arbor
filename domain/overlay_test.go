package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// overlayManifest declares two prompts (a file prompt and a store prompt
// an instructions reference names), an agent "front" that loads the
// bundle tool lookup (parameter order), a plain actor "clock", and a var.
func overlayManifest(t *testing.T) domain.Manifest {
	t.Helper()
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "care", "roots": ["front", "clock"], "session": {"exposed": ["front", "clock"]},
	  "prompts": [{"id": "style", "source": "file"}],
	  "prompt_files": {"style": "Be warm."},
	  "vars": {"TONE": {"type": "string"}},
	  "agents": {
	    "front": {"instructions": "prompt:store:greeting", "modules": {}, "tool_params": {"lookup": ["order"]}},
	    "clock": {"kind": "actor", "modules": {}}
	  }
	}`))
	require.NoError(t, err)
	return m
}

func detailFields(err error) []string {
	var out []string
	for _, d := range domain.As(err).Details {
		out = append(out, d.Field)
	}
	return out
}

func detailCodesOf(err error) map[string]string {
	out := map[string]string{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d.Code
	}
	return out
}

// overlayOf is an overlay from a JSON object of flat keys.
func overlayOf(t *testing.T, doc string) domain.Overlay {
	t.Helper()
	var o domain.Overlay
	require.NoError(t, json.Unmarshal([]byte(doc), &o))
	return o
}

// An overlay is a map of the configuration's flat keys under actor.,
// prompt., tool. and var.; it names what the definition declares, and
// anything else is refused req.invalid.overlay, one detail per key (its
// field the key); an empty overlay is no refusal.
func TestOverlay_CheckRefusesWhatTheDefinitionDoesNotDeclare(t *testing.T) {
	m := overlayManifest(t)
	assert.NoError(t, domain.Overlay{}.Check(m, nil))
	assert.NoError(t, overlayOf(t, `{
	  "prompt.style": {"text": "Be terse."}, "prompt.greeting": {"text": "Hello."},
	  "tool.lookup.description": "Looks an order up.", "tool.lookup.name": "find_order",
	  "tool.lookup.params.order.description": "the order's id",
	  "actor.front.model.model": "m2", "actor.front.model": {"temperature": 0.3},
	  "var.TONE": "warm"}`).Check(m, nil))
	// a pointer resolves at the session's creation like the configuration's,
	// and an actor's other keys take effect too (O2 lifted both)
	assert.NoError(t, overlayOf(t, `{
	  "prompt.greeting": "store:greeting@stable", "prompt.style": "file:prompts/style.md",
	  "actor.front.caps": [{"counter": "steps", "scope": "actor", "thresholds": [{"at": 9, "action": "stop"}]}],
	  "actor.front.tools.lookup": false, "actor.front.lifetime.max": "1h",
	  "actor.front.guardrails": {"per_turn_cap": {"lookup": 2}}}`).Check(m, nil))

	err := overlayOf(t, `{
	  "prompt.nope": {"text": "x"}, "prompt.style": {"text": " "}, "prompt.greeting": "greeting@stable",
	  "tool.spawn.description": "x", "tool.nope.description": "x", "tool.lookup.params.size.description": "x",
	  "tool.lookup.name": "spawn", "tool.lookup.params": {"order": {"description": "x"}},
	  "actor.ghost.model.model": "m", "actor.clock.model.model": "m", "actor.front.model.api_key": "k",
	  "actor.front.caps": [{"counter": "steps", "scope": "session", "thresholds": [{"at": 5, "action": "stop"}]}], "actor.clock.tools.lookup": true,
	  "actor.front.tools.bad name": true,
	  "var.NOPE": "x", "var.TONE": 3,
	  "app.budget.session_micros": 100, "schedule.nightly.spec": "@daily", "role.user": ["employee"],
	  "prompt.style.text": "x", "actor.front.model.temperature": null}`).Check(m, nil)
	require.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "%v", err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "a 400")
	assert.Equal(t, map[string]string{
		"prompt.nope":                         "unknown_prompt",
		"prompt.style":                        "required",
		"prompt.greeting":                     "format",
		"prompt.style.text":                   "format",
		"tool.spawn.description":              "reserved",
		"tool.nope.description":               "unknown_tool",
		"tool.lookup.params.size.description": "unknown_param",
		"tool.lookup.name":                    "reserved",
		"tool.lookup.params":                  "format",
		"actor.ghost.model.model":             "unknown_agent",
		"actor.clock.model.model":             "not_an_agent",
		"actor.front.model.api_key":           "not_allowed",
		"actor.front.caps[0].scope":           "range",
		"actor.front.tools.bad name":          "format.tool_name",
		"actor.clock.tools.lookup":            "not_an_agent",
		"actor.front.model.temperature":       "required",
		"var.NOPE":                            "unknown_var",
		"var.TONE":                            "format",
		"app.budget.session_micros":           "prefix",
		"schedule.nightly.spec":               "prefix",
		"role.user":                           "prefix",
	}, detailCodesOf(err))
}

// Effective is the configuration with the overlay over its document: the
// one document a session's pins are resolved from (docs/2026-10-23-design-overlay.md
// §3.7). A key the overlay gives replaces or merges into the
// configuration's (a pointer over a text, a model key into the actor's
// model), every other key and the record's fields are the configuration's,
// and an empty overlay is the configuration itself.
func TestOverlay_EffectiveIsTheConfigurationWithTheOverlayOverIt(t *testing.T) {
	temp := 0.2
	s := domain.AppSettings{App: "care", Version: 4, Roles: map[string][]domain.Admit{"user": {{Audience: "employee"}}},
		Vars:    map[string]string{"TONE": "plain"},
		Prompts: map[string]domain.PromptValue{"style": domain.InlinePrompt("Be warm."), "greeting": domain.PromptPointer("store:greeting@stable")},
		Actors:  map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Model: "m1", API: "chat", Temperature: &temp}}}}
	out, err := overlayOf(t, `{
	  "prompt.style": "store:style@terse", "prompt.greeting": {"text": "Hello there."},
	  "tool.lookup.description": "Looks an order up.", "tool.lookup.name": "find_order",
	  "actor.front.model.model": "m2", "actor.front.caps": [{"counter": "steps", "scope": "actor", "thresholds": [{"at": 9, "action": "stop"}]}],
	  "actor.front.tools.lookup": false, "var.TONE": "warm"}`).Effective(s)
	require.NoError(t, err)
	assert.Equal(t, "care", out.App)
	assert.Equal(t, 4, out.Version, "the record's fields are the configuration's")
	assert.Equal(t, s.Roles, out.Roles, "a key the overlay leaves is the configuration's")
	assert.Equal(t, domain.PromptPointer("store:style@terse"), out.Prompts["style"], "a pointer over a text")
	assert.Equal(t, domain.InlinePrompt("Hello there."), out.Prompts["greeting"], "a text over a pointer")
	assert.Equal(t, domain.ToolTuning{Name: "find_order", Description: "Looks an order up."}, out.Tools["lookup"])
	front := out.Actors["front"]
	require.NotNil(t, front.Model)
	assert.Equal(t, "m2", front.Model.Model)
	assert.Equal(t, "chat", front.Model.API, "merged into the actor's model")
	assert.Equal(t, temp, *front.Model.Temperature)
	assert.Len(t, front.Caps, 1)
	assert.Equal(t, map[string]bool{"lookup": false}, front.Tools)
	assert.Equal(t, "warm", out.Vars["TONE"])

	same, err := domain.Overlay{}.Effective(s)
	require.NoError(t, err)
	assert.Equal(t, s, same, "an empty overlay is the configuration")
}

// A tool's tuning keeps what it does not give, and puts a parameter's
// description into the schema's properties.
func TestToolTuning_Over(t *testing.T) {
	d, p := domain.ToolTuning{Description: "new"}.Over("old", json.RawMessage(`{"type":"object"}`))
	assert.Equal(t, "new", d)
	assert.JSONEq(t, `{"type":"object"}`, string(p))
	d, p = domain.ToolTuning{Params: map[string]domain.ParamTuning{"order": {Description: "the id"}, "absent": {Description: "x"}}}.Over("old",
		json.RawMessage(`{"type":"object","properties":{"order":{"type":"string","description":"was"}}}`))
	assert.Equal(t, "old", d)
	assert.JSONEq(t, `{"type":"object","properties":{"order":{"type":"string","description":"the id"}}}`, string(p))
}

// Over merges the overlay's keys into a document as RFC 7386 does: an
// object member by member, null removes, anything else replaces.
func TestOverlay_OverMergesIntoTheDocument(t *testing.T) {
	doc := json.RawMessage(`{"role":{"user":["employee"]},"actor":{"front":{"model":{"model":"m1","api":"chat"}}},
	  "prompt":{"style":"store:style@stable"},"var":{"TONE":"plain","OLD":"x"}}`)
	out, err := overlayOf(t, `{"actor.front.model.model": "m2", "prompt.style": {"text": "Be brief."}, "var.OLD": null, "tool.lookup.description": "d"}`).Over(doc)
	require.NoError(t, err)
	assert.JSONEq(t, `{"role":{"user":["employee"]},"actor":{"front":{"model":{"model":"m2","api":"chat"}}},
	  "prompt":{"style":{"text":"Be brief."}},"var":{"TONE":"plain"},"tool":{"lookup":{"description":"d"}}}`, string(out))
}

// Flatten is a document's flat keys, each the dotted path to a leaf: a
// map's entry name is a segment, a list and a prompt's value are one leaf,
// the record's keys are none; Unflatten is the document back.
func TestFlattenAndUnflatten(t *testing.T) {
	doc := json.RawMessage(`{"name":"care","version":3,"updated_at":"2026-10-24T00:00:00Z",
	  "app":{"budget":{"session_micros":100},"caps":[{"counter":"steps","scope":"session","thresholds":[{"at":5,"action":"stop"}]}]},
	  "role":{"customer":["customer","anonymous"]},
	  "actor":{"support":{"model":{"model":"m","headers":{"X.Tenant":"acme"}}}},
	  "prompt":{"style":{"text":"Be brief."},"welcome":"store:welcome@stable"},
	  "schedule":{"nightly":{"spec":"@daily"}},"var":{}}`)
	keys, err := domain.Flatten(doc)
	require.NoError(t, err)
	assert.Equal(t, map[string]json.RawMessage{
		"app.budget.session_micros":             json.RawMessage(`100`),
		"app.caps":                              json.RawMessage(`[{"counter":"steps","scope":"session","thresholds":[{"at":5,"action":"stop"}]}]`),
		"role.customer":                         json.RawMessage(`["customer","anonymous"]`),
		"actor.support.model.model":             json.RawMessage(`"m"`),
		`actor.support.model.headers.X\.Tenant`: json.RawMessage(`"acme"`),
		"prompt.style":                          json.RawMessage(`{"text":"Be brief."}`),
		"prompt.welcome":                        json.RawMessage(`"store:welcome@stable"`),
		"schedule.nightly.spec":                 json.RawMessage(`"@daily"`),
		"var":                                   json.RawMessage(`{}`),
	}, keys)

	back, err := domain.Unflatten(keys)
	require.NoError(t, err)
	assert.JSONEq(t, `{"app":{"budget":{"session_micros":100},"caps":[{"counter":"steps","scope":"session","thresholds":[{"at":5,"action":"stop"}]}]},
	  "role":{"customer":["customer","anonymous"]},
	  "actor":{"support":{"model":{"model":"m","headers":{"X.Tenant":"acme"}}}},
	  "prompt":{"style":{"text":"Be brief."},"welcome":"store:welcome@stable"},
	  "schedule":{"nightly":{"spec":"@daily"}},"var":{}}`, string(back), "the document without its record")

	merged, err := domain.Unflatten(map[string]json.RawMessage{"actor.a.model": json.RawMessage(`{"model":"m","api":"chat"}`), "actor.a.model.model": json.RawMessage(`"n"`)})
	require.NoError(t, err)
	assert.JSONEq(t, `{"actor":{"a":{"model":{"model":"n","api":"chat"}}}}`, string(merged), "a longer key merges into a shorter one")

	for _, bad := range []map[string]json.RawMessage{
		{"a..b": json.RawMessage(`1`)},
		{"a.b": json.RawMessage(`1`), "a.b.c": json.RawMessage(`2`)},
		{`a\x`: json.RawMessage(`1`)},
		{"a": json.RawMessage(`{`)},
	} {
		_, err := domain.Unflatten(bad)
		assert.Error(t, err, "%v", bad)
	}
	assert.Equal(t, `a.b\.c.d\\e`, domain.JoinKey("a", "b.c", `d\e`))
	segs, err := domain.SplitKey(`a.b\.c.d\\e`)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b.c", `d\e`}, segs)
}

// An until is a session cap on the kernel's steps with one stop and no
// tell, so the steps cap's reading never takes it for the steps cap.
func TestUntil_IsAStopWithNoTell(t *testing.T) {
	u := domain.Until{Steps: 3}
	assert.True(t, u.Set())
	assert.False(t, domain.Until{}.Set())
	c := u.Cap(7)
	assert.Equal(t, domain.Cap{Counter: domain.CounterSteps, Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapStop}}}, c)
	assert.NoError(t, domain.ValidateCaps([]domain.Cap{c}, true, "caps"))
	s := domain.Session{Caps: append(domain.StepsConfig{Cap: 100}.Caps(), c)}
	assert.Equal(t, domain.StepsConfig{Cap: 100, Grace: 10}, domain.StepsOf(s))
	assert.Equal(t, domain.StepsConfig{}, domain.StepsOf(domain.Session{Caps: []domain.Cap{c}}), "an until alone is no steps cap")
	assert.Equal(t, []string{"until.steps"}, func() []string {
		var out []string
		for _, d := range (domain.Until{Steps: -1}).Details() {
			out = append(out, d.Field)
		}
		return out
	}())
}

// No two of the bundle's tools are shown to the model by one name: a
// rename to another tool's name, the overlay's or the configuration's, is
// a key of the wrong kind (duplicate_name on each renamed tool's name).
func TestATwoToolsModelFacingNameIsRefused(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{"app": "care", "roots": ["front"], "session": {"exposed": ["front"]},
	  "agents": {"front": {"modules": {}, "tool_params": {"lookup": ["order"], "seek": ["q"]}}}}`))
	require.NoError(t, err)
	assert.NoError(t, overlayOf(t, `{"tool.lookup.name": "fetch", "tool.seek.name": "lookup"}`).Check(m, nil), "a swap is two names")

	err = overlayOf(t, `{"tool.lookup.name": "seek"}`).Check(m, nil)
	require.True(t, domain.HasCode(err, domain.CodeInvalidOverlay), "%v", err)
	assert.Equal(t, map[string]string{"tool.lookup.name": "duplicate_name"}, detailCodesOf(err))
	err = overlayOf(t, `{"tool.lookup.name": "fetch", "tool.seek.name": "fetch"}`).Check(m, nil)
	assert.Equal(t, map[string]string{"tool.lookup.name": "duplicate_name", "tool.seek.name": "duplicate_name"}, detailCodesOf(err))

	s := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {{Audience: "employee"}}},
		Tools: map[string]domain.ToolTuning{"seek": {Name: "lookup"}}}
	err = domain.ValidateSettings(s, m)
	require.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	assert.Equal(t, "duplicate_name", detailCodesOf(err)["tool.seek.name"])
}
