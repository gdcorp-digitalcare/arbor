package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func scopes(ls ...domain.Level) domain.Scopes { return domain.Scopes(ls) }

// KeyPolicy answers today's facts (docs/configuration-model.md §2, §5) for any
// flat key: the environment's homes, the three live families, the
// credentials, the actor section and the first session key.
func TestKeyPolicyAnswersTodaysFacts(t *testing.T) {
	env, app := domain.LevelEnv, domain.LevelApp
	actor, session := domain.LevelActor, domain.LevelSession
	cases := map[string]domain.Policy{
		// the environment's homes
		"model":                       {Scopes: scopes(env)},
		"model.fast":                  {Scopes: scopes(env)},
		"model.fast.model":            {Scopes: scopes(env)},
		"model.fast.api_key":          {Scopes: scopes(env), Secret: true},
		"model.fast.headers.X-Key":    {Scopes: scopes(env), Secret: true},
		"model.fast.options.a.b":      {Scopes: scopes(env)},
		"model.*.price.input":         {Scopes: scopes(env)},
		"app.model":                   {Scopes: scopes(env, actor)},
		"app.model.provider":          {Scopes: scopes(env, actor)},
		"app.model.fallbacks":         {Scopes: scopes(env, actor)},
		"actor.front.model":           {Scopes: scopes(env, actor)},
		"actor.front.model.api_key":   {Scopes: scopes(env, actor), Secret: true},
		"http.crm.url":                {Scopes: scopes(env)},
		"http.crm.credential":         {Scopes: scopes(env), Secret: true},
		"http.crm.headers":            {Scopes: scopes(env), Secret: true},
		"http.crm.timeout":            {Scopes: scopes(app)},
		"app.tools":                   {Scopes: scopes(env)},
		"app.tools.mock":              {Scopes: scopes(env)},
		"capability.arbor:http":       {Scopes: scopes(env)},
		"capability.arbor:http.hosts": {Scopes: scopes(env)},
		// a model API's capability: the environment's say over server tools
		"capability.anthropic.server_tools": {Scopes: scopes(env)},
		// the live families
		"schedule.morning.spec":       {Scopes: scopes(env), Live: true},
		"schedule.morning":            {Scopes: scopes(env), Live: true},
		"app.retention.archive_after": {Scopes: scopes(app), Live: true},
		// ordinary keys and the actor section
		"var.GREETING":                     {Scopes: scopes(app)},
		"role.customer":                    {Scopes: scopes(app)},
		"prompt.style":                     {Scopes: scopes(app)},
		"tool.lookup.params.q.description": {Scopes: scopes(app)},
		"app.budget.soft_pct":              {Scopes: scopes(app)},
		"app.lifetime.max":                 {Scopes: scopes(app, actor)},
		"app.guardrails.rules":             {Scopes: scopes(app, actor)},
		"actor.front.lifetime.idle":        {Scopes: scopes(app, actor)},
		"actor.front.tools.lookup":         {Scopes: scopes(app, actor)},
		"actor.*.caps":                     {Scopes: scopes(app, actor)},
		"app.caps":                         {Scopes: scopes(app, actor, session)},
		"app.caps[].counter":               {Scopes: scopes(app, actor, session)},
	}
	for key, want := range cases {
		got, ok := domain.KernelSettings().KeyPolicy(key)
		if assert.True(t, ok, key) {
			assert.Equal(t, want, got, key)
		}
	}
	for _, key := range []string{"actor", "actor.front", "app", "schedule"} {
		_, ok := domain.KernelSettings().KeyPolicy(key)
		assert.True(t, ok, "a section and an entry are keys too: %s", key)
	}
	for _, key := range []string{"", "budget", "app.budjet", "app.budget.soft_pct.x", "var.A.B", "gateway.x", "app..model", "app.budget[].x"} {
		_, ok := domain.KernelSettings().KeyPolicy(key)
		assert.False(t, ok, key)
	}
}

// Every key the app-wide object lets an actor override has its actor.<name>
// counterpart, with the same scopes; every member of the actor section allows
// the actor level. The actor's tools (which tools it may load) have no
// app-wide key: app.tools is the environment's mock policy, another thing.
func TestTheActorLevelIsOneShape(t *testing.T) {
	var app, act []domain.SettingsField
	for _, f := range domain.KernelSettings().Fields() {
		switch f.Name {
		case "app":
			app = f.Fields
		case "actor":
			act = f.Fields
		}
	}
	require.NotEmpty(t, app)
	require.NotEmpty(t, act)
	members := map[string]domain.SettingsField{}
	for _, f := range act {
		assert.True(t, f.Policy.Scopes.Allows(domain.LevelActor), f.Path)
		members[f.Name] = f
	}
	for _, f := range app {
		if !f.Policy.Scopes.Allows(domain.LevelActor) {
			continue
		}
		m, ok := members[f.Name]
		if assert.True(t, ok, "%s allows the actor level but actor.*.%s is no key", f.Path, f.Name) {
			assert.Equal(t, f.Policy.Scopes.Without(domain.LevelSession), m.Policy.Scopes, f.Path)
		}
		delete(members, f.Name)
	}
	assert.Equal(t, []string{"tools"}, keysOf(members), "the actor section's members with no app-wide key")
}

func keysOf[V any](m map[string]V) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

// Resolve is the precedence of the configuration model's §1: the session's
// value for a session key, then the actor's override for an actor key, then
// the effective configuration, then nothing; from names the level.
func TestResolveTakesTheMostSpecificLevel(t *testing.T) {
	appCaps := []domain.Cap{{Counter: "steps", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 10, Action: domain.CapStop}}}}
	cfg := &domain.AppSettings{
		AppWideSettings: domain.AppWideSettings{
			Lifetime: &domain.LifetimeConfig{Max: domain.Duration(3600e9)},
			Caps:     appCaps,
			Model:    &domain.ModelConfig{Model: "app-model"},
			Budget:   &domain.BudgetConfig{SoftPct: 70},
		},
		Actors: map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Model: "front-model"}}},
		Vars:   map[string]string{"A": "a"},
	}
	session := domain.SessionSettings{
		"app.caps":            json.RawMessage(`[{"counter":"steps","scope":"session","thresholds":[{"at":3,"action":"stop"}]}]`),
		"app.budget.soft_pct": json.RawMessage(`50`), // not a session key: never read
	}

	v, from := domain.KernelSettings().Resolve(cfg, "front", session, "app.caps")
	assert.Equal(t, domain.LevelSession, from)
	assert.JSONEq(t, string(session["app.caps"]), string(v))

	v, from = domain.KernelSettings().Resolve(cfg, "front", nil, "app.caps")
	assert.Equal(t, domain.LevelApp, from)
	var caps []domain.Cap
	require.NoError(t, json.Unmarshal(v, &caps))
	assert.Equal(t, appCaps, caps)

	v, from = domain.KernelSettings().Resolve(cfg, "front", session, "app.budget.soft_pct")
	assert.Equal(t, domain.LevelApp, from, "a key that does not allow the session level ignores the session's value")
	assert.JSONEq(t, `70`, string(v))

	v, from = domain.KernelSettings().Resolve(cfg, "front", nil, "app.model.model")
	assert.Equal(t, domain.LevelActor, from)
	assert.JSONEq(t, `"front-model"`, string(v))
	v, from = domain.KernelSettings().Resolve(cfg, "back", nil, "app.model.model")
	assert.Equal(t, domain.LevelApp, from)
	assert.JSONEq(t, `"app-model"`, string(v))
	v, from = domain.KernelSettings().Resolve(cfg, "front", nil, "app.model")
	assert.Equal(t, domain.LevelActor, from, "an object resolves whole at the most specific level that sets it")
	assert.JSONEq(t, `{"model":"front-model"}`, string(v))

	v, from = domain.KernelSettings().Resolve(cfg, "", nil, "var.A")
	assert.Equal(t, domain.LevelApp, from)
	assert.JSONEq(t, `"a"`, string(v))

	v, from = domain.KernelSettings().Resolve(cfg, "front", nil, "app.steps.cap")
	assert.Nil(t, v, "unset: the zero value")
	assert.Equal(t, domain.Level(""), from)
	v, from = domain.KernelSettings().Resolve(nil, "", nil, "app.nonsense")
	assert.Nil(t, v)
	assert.Equal(t, domain.Level(""), from)

	var got []domain.Cap
	from, err := domain.KernelSettings().ResolveInto(cfg, "", session, "app.caps", &got)
	require.NoError(t, err)
	assert.Equal(t, domain.LevelSession, from)
	assert.Equal(t, int64(3), got[0].Thresholds[0].At)
}

// A session's settings name only keys that allow the session level.
func TestCheckSessionSettings(t *testing.T) {
	require.NoError(t, domain.KernelSettings().CheckSession(nil))
	require.NoError(t, domain.KernelSettings().CheckSession(domain.SessionSettings{"app.caps": json.RawMessage(`[]`)}))
	err := domain.KernelSettings().CheckSession(domain.SessionSettings{
		"app.budget.soft_pct": json.RawMessage(`50`),
		"app.bogus":           json.RawMessage(`1`),
		"app.caps":            json.RawMessage(`null`),
	})
	require.Error(t, err)
	assert.Equal(t, domain.CodeInvalidParams, domain.CodeOf(err))
	byField := map[string]domain.Detail{}
	for _, d := range domain.As(err).Details {
		byField[d.Field] = d
	}
	assert.Equal(t, "scope", byField["settings.app.budget.soft_pct"].Code)
	assert.Equal(t, "app", byField["settings.app.budget.soft_pct"].Value)
	assert.Equal(t, "unknown_key", byField["settings.app.bogus"].Code)
	assert.Equal(t, "format.json", byField["settings.app.caps"].Code)
}

// The families a session reads live (docs/configuration-model.md §2) are
// tagged live, and nothing else of the kernel's is: schedule.*,
// app.retention.* (the third, coding.*, is the coding module's section,
// tagged live by its face: module/coding's TestTheCodingSectionsPolicy).
func TestTheLiveFamiliesAreTaggedLive(t *testing.T) {
	families := []string{"schedule", "app.retention"}
	for _, f := range families {
		pol, ok := domain.KernelSettings().KeyPolicy(f)
		require.True(t, ok, f)
		assert.True(t, pol.Live, f)
	}
	var walk func([]domain.SettingsField)
	walk = func(fs []domain.SettingsField) {
		for _, f := range fs {
			if f.Policy.Live {
				under := false
				for _, fam := range families {
					under = under || f.Path == fam || strings.HasPrefix(f.Path, fam+".")
				}
				assert.True(t, under, "%s is live but under none of the live families", f.Path)
			}
			walk(f.Fields)
		}
	}
	walk(domain.KernelSettings().Fields())
}
