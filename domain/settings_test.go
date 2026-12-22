package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func careManifest(t *testing.T) domain.Manifest {
	t.Helper()
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "care",
	  "roots": ["front", "observer"],
	  "session": {"exposed": ["front"]},
	  "vars": {"FRONT_PROMPT": {"type": "string", "required": true}, "TONE": {"type": "string", "enum": ["warm", "terse"], "default": "warm"}},
	  "agents": {
	    "front": {"instructions": "var:FRONT_PROMPT", "modules": {}},
	    "observer": {"modules": {}},
	    "helper": {"modules": {}}
	  }
	}`))
	require.NoError(t, err)
	return m
}

func goodSettings() domain.AppSettings {
	return domain.AppSettings{
		App:             "care",
		Roles:           map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceAnonymous), domain.AdmitAudience(domain.AudienceCustomer)}},
		Vars:            map[string]string{"FRONT_PROMPT": "Be brief.", "TONE": "warm"},
		AppWideSettings: domain.AppWideSettings{Lifetime: &domain.LifetimeConfig{Max: domain.Duration(6 * time.Hour)}}}
}

func settingsCodes(t *testing.T, err error) map[string]string {
	t.Helper()
	require.Error(t, err)
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	out := map[string]string{}
	for _, d := range domain.As(err).Details {
		out[d.Field] = d.Code
	}
	return out
}

func TestValidateSettings_AgainstManifest(t *testing.T) {
	m := careManifest(t)
	require.NoError(t, domain.ValidateSettings(goodSettings(), m))

	// A var settings DO supply with an invalid value is still refused here;
	// a var left out entirely (FRONT_PROMPT, required) is not — that is
	// CheckCrashRisk's job (TestCheckCrashRisk_Vars in requirements_test.go).
	s := goodSettings()
	delete(s.Vars, "FRONT_PROMPT")
	s.Vars["TONE"] = "loud"
	s.Roles["chef"] = []domain.Admit{domain.AdmitAudience(domain.AudienceEmployee)}
	codes := settingsCodes(t, domain.ValidateSettings(s, m))
	_, missing := codes["var.FRONT_PROMPT"]
	assert.False(t, missing, "a var left unset entirely is not a ValidateSettings error")
	assert.Equal(t, "enum", codes["var.TONE"])
	assert.Equal(t, "unknown_role", codes["role.chef"], "the role map maps the bundle's roles only")

	// With nothing else wrong, leaving every var out passes ValidateSettings.
	s = goodSettings()
	s.Vars = nil
	require.NoError(t, domain.ValidateSettings(s, m), "a missing required var is CheckCrashRisk's refusal, not ValidateSettings'")
}

func TestValidateSettingsShape(t *testing.T) {
	// Shape checks need no manifest: they are what PutAppSettings can verify
	// before the app has a bundle.
	require.NoError(t, domain.ValidateSettingsShape(goodSettings()))

	s := goodSettings()
	s.App = ""
	s.Roles = nil
	codes := settingsCodes(t, domain.ValidateSettingsShape(s))
	assert.Equal(t, "required", codes["name"])
	assert.Equal(t, "required", codes["role"])

	// Malformed audiences are rejected up front; the audience set itself is
	// open (model.md §4), so any well-formed id is accepted.
	s = goodSettings()
	s.Roles = map[string][]domain.Admit{"user": {domain.AdmitAudience("Robots!")}}
	codes = settingsCodes(t, domain.ValidateSettingsShape(s))
	assert.Equal(t, "format.audience", codes["role.user[0]"])

	// The full validation includes the shape checks.
	s = goodSettings()
	s.Roles = nil
	codes = settingsCodes(t, domain.ValidateSettings(s, careManifest(t)))
	assert.Equal(t, "required", codes["role"])
}

// actor.<name>.caps (the actor as an operator unit): an actor or subtree
// cap on every actor of that definition; a session cap does not belong to
// an actor, and each cap's shape is checked as the app-wide caps' are.
func TestValidateSettingsShape_AgentCaps(t *testing.T) {
	cap := func(scope domain.CapScope) domain.Cap {
		return domain.Cap{Counter: domain.CounterCostMicros, Scope: scope, Thresholds: []domain.Threshold{{At: 500_000, Action: domain.CapStop}}}
	}
	s := goodSettings()
	s.Actors = map[string]domain.ActorTuning{"front": {Caps: []domain.Cap{cap(domain.CapActor), cap(domain.CapSubtree)}}}
	require.NoError(t, domain.ValidateSettingsShape(s))
	require.NoError(t, domain.ValidateSettings(s, careManifest(t)))

	s.Actors = map[string]domain.ActorTuning{"front": {Caps: []domain.Cap{cap(domain.CapActor), cap(domain.CapSession), {Scope: domain.CapActor}}}}
	err := domain.ValidateSettingsShape(s)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	codes := settingsCodes(t, err)
	assert.Equal(t, "range", codes["actor.front.caps[1].scope"], "a session cap is the session's (app.caps), never an actor's")
	assert.Equal(t, "required", codes["actor.front.caps[2].counter"])
	assert.Equal(t, "required", codes["actor.front.caps[2].thresholds"])
	_, ok := codes["actor.front.caps[0].scope"]
	assert.False(t, ok)
}

// The configuration says nothing about an app's roots or how it is
// reached (docs/2026-11-06-design-exposure.md D6): a document naming a gateway is no
// configuration. A member the kernel does not name is read as a component's
// section (AppSettings.Sections), and the walk refuses one no component
// declares.
func TestSettingsHaveNoGateways(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name": "care", "role": {"user": ["customer"]}, "gateway": {"front": {"kind": "http"}}}`), &s))
	ds := domain.KernelSettings().SectionDetails(s)
	require.Len(t, ds, 1)
	assert.Equal(t, "gateway", ds[0].Field)
	assert.Equal(t, "unknown_section", ds[0].Code)
}

func TestResolveInstructions(t *testing.T) {
	params := domain.SessionParams{Vars: map[string]string{"FRONT_PROMPT": "Be brief."}}

	got, err := domain.ResolveInstructions("var:FRONT_PROMPT", params)
	require.NoError(t, err)
	assert.Equal(t, "Be brief.", got)

	got, err = domain.ResolveInstructions("You are front.", params)
	require.NoError(t, err)
	assert.Equal(t, "You are front.", got)

	got, err = domain.ResolveInstructions("prompt:care/front", params)
	require.NoError(t, err)
	assert.Equal(t, "prompt:care/front", got, "prompt references pass through until the prompt service lands")

	got, err = domain.ResolveInstructions("", params)
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = domain.ResolveInstructions("var:MISSING", params)
	assert.Equal(t, "not_found.var", domain.CodeOf(err))
	_, err = domain.ResolveInstructions("var:FRONT_PROMPT", domain.SessionParams{})
	assert.Equal(t, "not_found.var", domain.CodeOf(err), "nil vars map")
}

func TestValidateSettings_ModelConfig(t *testing.T) {
	temp := 0.2
	s := goodSettings()
	s.Model = &domain.ModelConfig{Model: "qwen3.8:27b", API: "responses", BaseURL: "http://localhost:11434/v1", APIKey: "sk-ok"}
	s.Actors = map[string]domain.ActorTuning{
		"observer": {Model: &domain.ModelConfig{Model: "bonsai", API: "chat", Temperature: &temp}},
		"helper":   {Model: &domain.ModelConfig{Reasoning: "low"}},
	}
	require.NoError(t, domain.ValidateSettingsShape(s))
	require.NoError(t, domain.ValidateSettings(s, careManifest(t)))

	// The app-wide and per-agent configs are validated as model configs,
	// with and without a manifest.
	bad := 5.0
	s.Model = &domain.ModelConfig{API: "grpc"}
	s.Actors["observer"] = domain.ActorTuning{Model: &domain.ModelConfig{Reasoning: "enormous", TopP: &bad}}
	codes := settingsCodes(t, domain.ValidateSettingsShape(s))
	assert.Equal(t, "enum", codes["app.model.api"])
	assert.Equal(t, "enum", codes["actor.observer.model.reasoning"])
	assert.Equal(t, "range", codes["actor.observer.model.top_p"])
	codes = settingsCodes(t, domain.ValidateSettings(s, careManifest(t)))
	assert.Equal(t, "enum", codes["app.model.api"])
	assert.Equal(t, "enum", codes["actor.observer.model.reasoning"])

	// A key naming an actor the release does not define is no refusal
	// (docs/2026-10-23-design-overlay.md §3.4): a draft may precede the release that
	// adds it, and the publish's check warns it unused
	// (catalog.CheckRevision).
	s = goodSettings()
	s.Actors = map[string]domain.ActorTuning{"ghost": {Model: &domain.ModelConfig{Model: "x"}}}
	require.NoError(t, domain.ValidateSettingsShape(s), "no manifest, no actor names to check")
	require.NoError(t, domain.ValidateSettings(s, careManifest(t)), "an unknown name is the warning unused, not a block")
}

// base_url may name a "${VAR}" reference (a gateway account id or route
// segment that lives in .env, e.g. the Cloudflare AI Gateway's
// <account>/<gateway> path) rather than a literal URL. Validation never
// tries to parse it as a URL (it does not parse base_url at all; that
// happens, on the resolved value, at provider construction), and
// RedactSettings leaves it visible either way: a reference is not a
// secret.
func TestValidateSettings_ModelConfigBaseURLReference(t *testing.T) {
	s := goodSettings()
	s.Model = &domain.ModelConfig{
		Model: "claude-sonnet-5", API: "anthropic",
		BaseURL: "https://gateway.ai.cloudflare.com/v1/${CF_ACCOUNT_ID}/${CF_AIG_GATEWAY}/anthropic",
		APIKey:  "${ANTHROPIC_API_KEY}",
	}
	require.NoError(t, domain.ValidateSettingsShape(s))
	require.NoError(t, domain.ValidateSettings(s, careManifest(t)))

	out := domain.RedactSettings(s)
	require.NotNil(t, out.Model)
	assert.Equal(t, s.Model.BaseURL, out.Model.BaseURL, "a base_url reference is not a secret: shown verbatim")
	assert.Equal(t, s.Model.APIKey, out.Model.APIKey, "an api_key reference is kept verbatim too (IsSecretRef)")
}

// loop.interim_text is reply (the default) or drop (D1).
func TestLoopInterimTextIsReplyOrDrop(t *testing.T) {
	base := domain.AppSettings{App: "x", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience("customer")}}}
	for _, ok := range []string{"", domain.InterimReply, domain.InterimDrop} {
		s := base
		s.Loop = &domain.LoopSettings{InterimText: ok}
		require.NoError(t, domain.ValidateSettingsShape(s), ok)
	}
	s := base
	s.Loop = &domain.LoopSettings{InterimText: "shout"}
	err := domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.Equal(t, "app.loop.interim_text", domain.As(err).Details[0].Field)
	assert.Equal(t, domain.InterimReply, (*domain.LoopSettings)(nil).InterimTextOrDefault())
}

// retention.archive_after and retention.purge_after (docs/2026-10-04-design-archive.md
// §4): a positive duration is how long, "never" keeps for good, and "" or
// absent is the default (archive_after: DefaultArchiveAfter, 14 days;
// purge_after: keep). A bare 0 is refused (it would say neither never nor
// at once) and so is a negative duration.
func TestRetentionArchiveAndPurgeAfter(t *testing.T) {
	var s domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name":"care","role":{"user":["employee"]},"app":{"retention":{"archive_after":"24h","purge_after":""}}}`), &s))
	d, ok := s.ArchiveAfterFor()
	require.True(t, ok)
	assert.Equal(t, 24*time.Hour, d)
	_, ok = s.PurgeAfterFor()
	assert.False(t, ok, `"" keeps archived sessions for good`)
	require.NoError(t, domain.ValidateSettingsShape(s))
	s.Retention.PurgeAfter = domain.Retain(720 * time.Hour)
	d, ok = s.PurgeAfterFor()
	require.True(t, ok)
	assert.Equal(t, 720*time.Hour, d)

	d, ok = domain.AppSettings{}.ArchiveAfterFor()
	require.True(t, ok, "absent archives after the default")
	assert.Equal(t, 14*24*time.Hour, d)
	assert.Equal(t, d, domain.DefaultArchiveAfter())
	d, ok = domain.AppSettings{AppWideSettings: domain.AppWideSettings{Retention: &domain.RetentionSettings{}}}.ArchiveAfterFor()
	require.True(t, ok, "an empty retention archives after the default")
	assert.Equal(t, 14*24*time.Hour, d)

	var never domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name":"care","role":{"user":["employee"]},"app":{"retention":{"archive_after":"never","purge_after":"never"}}}`), &never))
	_, ok = never.ArchiveAfterFor()
	assert.False(t, ok, `"never" keeps closed sessions in the tables`)
	_, ok = never.PurgeAfterFor()
	assert.False(t, ok)
	require.NoError(t, domain.ValidateSettingsShape(never))
	out, err := json.Marshal(never.Retention)
	require.NoError(t, err)
	assert.JSONEq(t, `{"archive_after":"never","purge_after":"never"}`, string(out))

	for _, bad := range []string{`0`, `"0s"`, `"-1h"`, `"soon"`} {
		var r domain.RetentionSettings
		assert.Error(t, json.Unmarshal([]byte(`{"archive_after":`+bad+`}`), &r), bad)
		assert.Error(t, json.Unmarshal([]byte(`{"purge_after":`+bad+`}`), &r), bad)
	}

	s.Retention.ArchiveAfter = domain.Retain(-time.Hour)
	err = domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.Equal(t, "app.retention.archive_after", domain.As(err).Details[0].Field)
	s.Retention.ArchiveAfter, s.Retention.PurgeAfter = 0, domain.Retain(-time.Hour)
	err = domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.Equal(t, "app.retention.purge_after", domain.As(err).Details[0].Field)
}

// A key of the wrong kind for the release is a block,
// req.invalid.settings naming the key (docs/2026-10-23-design-overlay.md §3.4): an
// agent's key (model, tools) on an actor that is not an agent, a tool key
// on a platform tool or on a tool the bundle does not declare, a
// parameter the tool does not have. A name the release does not use at
// all is no block (the publish's check warns it unused).
func TestValidateSettings_AKeyOfTheWrongKindIsABlock(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(`{
	  "app": "care", "roots": ["front", "clock"], "session": {"exposed": ["front", "clock"]},
	  "agents": {
	    "front": {"modules": {}, "tool_params": {"lookup": ["order"]}},
	    "clock": {"kind": "actor", "modules": {}}
	  }
	}`))
	require.NoError(t, err)
	ok := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}},
		Actors: map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Model: "m"}, Tools: map[string]bool{"lookup": true}},
			"clock": {Lifetime: &domain.LifetimeConfig{Idle: domain.Duration(time.Hour)}}, "ghost": {Model: &domain.ModelConfig{Model: "m"}}},
		Tools: map[string]domain.ToolTuning{"lookup": {Name: "find_order", Description: "Finds an order.", Params: map[string]domain.ParamTuning{"order": {Description: "its id"}}}}}
	require.NoError(t, domain.ValidateSettings(ok, m), "a plain actor's lifetime, an agent's model and tools, an unknown name")

	bad := ok
	bad.Actors = map[string]domain.ActorTuning{"clock": {Model: &domain.ModelConfig{Model: "m"}, Tools: map[string]bool{"lookup": false}}}
	bad.Tools = map[string]domain.ToolTuning{"spawn": {Description: "x"}, "nope": {Description: "x"},
		"lookup": {Params: map[string]domain.ParamTuning{"size": {Description: "x"}}}}
	err = domain.ValidateSettings(bad, m)
	require.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	codes := map[string]string{}
	for _, d := range domain.As(err).Details {
		codes[d.Field] = d.Code
	}
	assert.Equal(t, map[string]string{
		"actor.clock.model":       "not_an_agent",
		"actor.clock.tools":       "not_an_agent",
		"tool.spawn":              "reserved",
		"tool.nope":               "unknown_tool",
		"tool.lookup.params.size": "unknown_param",
	}, codes)
	require.NoError(t, domain.ValidateSettingsShape(domain.AppSettings{App: "care", Roles: ok.Roles, Tools: map[string]domain.ToolTuning{"nope": {Description: "x"}}}),
		"no release, no tool names to check")
}
