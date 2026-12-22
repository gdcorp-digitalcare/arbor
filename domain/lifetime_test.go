package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A spawned child whose template declares no lifetime.idle gets the short
// child default (a backstop: a forgotten child is swept, model.md §7.3a);
// one that declares it keeps its own.
func TestChildLifetime(t *testing.T) {
	assert.Equal(t, 15*time.Minute, domain.DefaultChildIdle)

	none := domain.LifetimeConfig{Max: domain.Duration(time.Hour), OnCrash: domain.CrashRetry, MaxRetries: 3}
	got := domain.ChildLifetime(none)
	assert.Equal(t, domain.Duration(domain.DefaultChildIdle), got.Idle)
	assert.Equal(t, none.Max, got.Max, "only idle is defaulted")
	assert.Equal(t, none.OnCrash, got.OnCrash)

	declared := none
	declared.Idle = domain.Duration(5 * time.Minute)
	assert.Equal(t, domain.Duration(5*time.Minute), domain.ChildLifetime(declared).Idle)
	declared.Idle = domain.Duration(48 * time.Hour)
	assert.Equal(t, domain.Duration(48*time.Hour), domain.ChildLifetime(declared).Idle, "a template may ask for a long idle")
}

// The settings' lifetime for an agent name: agents.<name>.lifetime, else
// the app-wide lifetime. The app-wide idle is the roots' (a conversation's
// patience); a template takes only its own, so a child template without
// agents.<name>.lifetime.idle falls to DefaultChildIdle at spawn.
func TestLifetimeFor(t *testing.T) {
	app := domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour), Idle: domain.Duration(48 * time.Hour)}
	own := domain.LifetimeConfig{Max: domain.Duration(20 * time.Minute), Idle: domain.Duration(5 * time.Minute)}
	ownNoIdle := domain.LifetimeConfig{Max: domain.Duration(20 * time.Minute)}
	s := domain.AppSettings{Actors: map[string]domain.ActorTuning{
		"helper": {Lifetime: &own}, "scout": {Lifetime: &ownNoIdle}, "plain": {},
	},
		AppWideSettings: domain.AppWideSettings{Lifetime: &app}}

	got, ok := s.LifetimeFor("front", true)
	assert.True(t, ok)
	assert.Equal(t, app, got, "a root takes the app-wide lifetime whole")

	got, ok = s.LifetimeFor("researcher", false)
	assert.True(t, ok)
	assert.Equal(t, domain.Duration(2*time.Hour), got.Max, "a template takes the app-wide max")
	assert.Zero(t, got.Idle, "but not the roots' idle")

	got, ok = s.LifetimeFor("plain", false)
	assert.True(t, ok)
	assert.Zero(t, got.Idle, "a tuning without a lifetime is the app-wide one")

	got, ok = s.LifetimeFor("helper", false)
	assert.True(t, ok)
	assert.Equal(t, own, got, "a template's own lifetime, idle included")

	got, ok = s.LifetimeFor("scout", false)
	assert.True(t, ok)
	assert.Equal(t, ownNoIdle, got)

	got, ok = s.LifetimeFor("helper", true)
	assert.True(t, ok)
	assert.Equal(t, own, got)

	_, ok = domain.AppSettings{}.LifetimeFor("front", true)
	assert.False(t, ok, "nothing set: nothing pinned")
}

// A negative lifetime.maxRetries would mean "never park": the runtime parks
// after maxRetries crashes only when the count is positive, so a turn that
// crashes every time would be retried for ever. It is refused where the
// bundle and the settings are checked, naming the field; 0 is the default
// (three) and a positive count stands. A negative retry_wakes is not the
// same hole (no wake is staged and the park is for good), and is left as it
// was.
func TestANegativeMaxRetriesIsRefused(t *testing.T) {
	manifest := func(life string) json.RawMessage {
		return json.RawMessage(`{"app": "desk", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"kind": "actor", "modules": {"lifetime": ` + life + `}}}}`)
	}
	_, err := domain.ParseManifest(manifest(`{"maxRetries": -1}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "range", detailCodesOf(err)["agents.front.modules.lifetime.maxRetries"], "details: %v", domain.As(err).Details)
	for _, ok := range []string{`{"maxRetries": 0}`, `{"maxRetries": 2}`, `{}`, `{"retry_wakes": -1}`} {
		_, err := domain.ParseManifest(manifest(ok))
		assert.NoError(t, err, ok)
	}

	neg := domain.LifetimeConfig{MaxRetries: -1}
	s := goodSettings()
	s.Lifetime = &neg
	s.Actors = map[string]domain.ActorTuning{"front": {Lifetime: &neg}}
	err = domain.ValidateSettingsShape(s)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	codes := detailCodesOf(err)
	assert.Equal(t, "range", codes["app.lifetime.maxRetries"], "details: %v", domain.As(err).Details)
	assert.Equal(t, "range", codes["actor.front.lifetime.maxRetries"], "details: %v", domain.As(err).Details)

	zero := domain.LifetimeConfig{}
	s.Lifetime = &zero
	s.Actors = map[string]domain.ActorTuning{"front": {Lifetime: &domain.LifetimeConfig{MaxRetries: 5}}}
	assert.NoError(t, domain.ValidateSettingsShape(s))
}

// lifetime.maxRetries has a ceiling, domain.MaxRetriesCeiling (10): a
// crashed turn is run again at once, a model call each time for an agent,
// so the count bounds what one failing message may cost. Above it the count
// is refused where the bundle and the settings are checked, naming the
// field and the ceiling; the ceiling itself stands.
func TestAMaxRetriesAboveTheCeilingIsRefused(t *testing.T) {
	assert.Equal(t, 10, domain.MaxRetriesCeiling)
	manifest := func(life string) json.RawMessage {
		return json.RawMessage(`{"app": "desk", "roots": ["front"], "session": {"exposed": ["front"]}, "agents": {"front": {"kind": "actor", "modules": {"lifetime": ` + life + `}}}}`)
	}
	_, err := domain.ParseManifest(manifest(`{"maxRetries": 11}`))
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	field := "agents.front.modules.lifetime.maxRetries"
	assert.Equal(t, "range", detailCodesOf(err)[field], "details: %v", domain.As(err).Details)
	for _, d := range domain.As(err).Details {
		if d.Field == field {
			assert.Contains(t, d.Message, "to 10", "the detail names the ceiling")
		}
	}
	_, err = domain.ParseManifest(manifest(`{"maxRetries": 10}`))
	assert.NoError(t, err, "the ceiling itself stands")

	over := domain.LifetimeConfig{MaxRetries: domain.MaxRetriesCeiling + 1}
	s := goodSettings()
	s.Lifetime = &over
	s.Actors = map[string]domain.ActorTuning{"front": {Lifetime: &over}}
	err = domain.ValidateSettingsShape(s)
	require.Error(t, err)
	codes := detailCodesOf(err)
	assert.Equal(t, "range", codes["app.lifetime.maxRetries"], "details: %v", domain.As(err).Details)
	assert.Equal(t, "range", codes["actor.front.lifetime.maxRetries"], "details: %v", domain.As(err).Details)

	at := domain.LifetimeConfig{MaxRetries: domain.MaxRetriesCeiling}
	s.Lifetime = &at
	s.Actors = map[string]domain.ActorTuning{"front": {Lifetime: &at}}
	assert.NoError(t, domain.ValidateSettingsShape(s))
}

// K-41: a lifetime resolves key by key. An actor's own keys go over the
// app-wide ones (a root keeping the app-wide idle), and a session's pinned
// keys over the bundle's lifetime module at a child's spawn.
func TestALifetimeResolvesKeyByKey(t *testing.T) {
	app := domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour), Idle: domain.Duration(48 * time.Hour), MaxRetries: 5}
	s := domain.AppSettings{Actors: map[string]domain.ActorTuning{"scout": {Lifetime: &domain.LifetimeConfig{RetryWakes: 2}}},
		AppWideSettings: domain.AppWideSettings{Lifetime: &app}}
	got, ok := s.LifetimeFor("scout", true)
	require.True(t, ok)
	assert.Equal(t, domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour), Idle: domain.Duration(48 * time.Hour), MaxRetries: 5, RetryWakes: 2}, got,
		"the actor's key beside the app-wide others")
	got, _ = s.LifetimeFor("scout", false)
	assert.Zero(t, got.Idle, "a template does not take the app-wide idle")
	assert.Equal(t, 2, got.RetryWakes)

	modules := map[string]json.RawMessage{domain.ModuleLifetime: json.RawMessage(`{"max":"24h","maxRetries":10,"onCrash":"park"}`)}
	p := domain.SessionParams{Lifetimes: map[string]domain.LifetimeConfig{"helper": {RetryWakes: 2}}}
	require.NoError(t, p.StampLifetime("helper", modules))
	life, err := domain.LifetimeOf(domain.Agent{Modules: modules})
	require.NoError(t, err)
	assert.Equal(t, domain.LifetimeConfig{Max: domain.Duration(24 * time.Hour), OnCrash: domain.CrashPark, MaxRetries: 10, RetryWakes: 2}, life,
		"the pinned key over the bundle's module, the bundle's others kept")

	bare := map[string]json.RawMessage{}
	require.NoError(t, p.StampLifetime("helper", bare))
	life, err = domain.LifetimeOf(domain.Agent{Modules: bare})
	require.NoError(t, err)
	assert.Equal(t, 2, life.RetryWakes)
	assert.Equal(t, domain.DefaultLifetime().MaxRetries, life.MaxRetries, "no bundle module: the defaults")
}

// K-41: a lifetime module without a max reads as the default max (Idle
// stays: zero is never), so a child spawned from a template whose module
// omits max lives the default, as one with no module does.
func TestALifetimeModuleWithoutAMaxReadsTheDefaultMax(t *testing.T) {
	life, err := domain.LifetimeOf(domain.Agent{Modules: map[string]json.RawMessage{domain.ModuleLifetime: json.RawMessage(`{"maxRetries":4}`)}})
	require.NoError(t, err)
	assert.Equal(t, domain.DefaultLifetime().Max, life.Max)
	assert.Zero(t, life.Idle, "idle zero is never, not a default")
	assert.Equal(t, 4, life.MaxRetries)
}
