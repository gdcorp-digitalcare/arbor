package usecase_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// K-41's class (docs/configuration-model.md §2, §5: a key resolves on its
// own, never a block as a whole): each test sets ONE key at one level and
// checks that the keys it does not give survive from the level below. The
// survey: docs/tasks.md K-41's detail row.

// manifestSurviveJSON is a bundle whose agent "one" declares a full model
// default and whose agent "two" declares a lifetime module with two keys.
const manifestSurviveJSON = `{
  "app": "care",
  "session": {"exposed": ["one"]},
  "roots": ["one", "two"],
  "vars": {"FRONT_PROMPT": {"type": "string", "required": true}},
  "agents": {
    "one": {
      "instructions": "var:FRONT_PROMPT",
      "defaults": {"model": "bundle-model", "api": "responses", "temperature": 0.3, "max_tokens": 300, "reasoning": "low", "options": {"responses": {"seed": 7}}},
      "modules": {}
    },
    "two": {"modules": {"wiretap": {"source": "one"}, "lifetime": {"max": "10m", "maxRetries": 4}}}
  }
}`

func (e *env) openSurvive(t *testing.T, s domain.AppSettings, overlay domain.Overlay) (domain.Session, map[string]domain.Agent) {
	t.Helper()
	e.create.BaseModel = domain.ModelConfig{BaseURL: "http://base/v1", APIKey: "k-base"}
	e.publishManifest(t, manifestSurviveJSON)
	e.putCare(t, s)
	cmd := usecase.CreateSessionCmd{App: "care"}
	if !overlay.Empty() {
		cmd.Kind, cmd.Overlay = domain.SessionReplay, overlay
	}
	res, err := e.create.Do(as(customer), cmd)
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	agents := map[string]domain.Agent{}
	for name, id := range res.Roots {
		a, err := e.coord.GetAgent(context.Background(), id)
		require.NoError(t, err)
		agents[name] = a
	}
	return res.Session, agents
}

// The bundle's agent defaults are a layer of keys: settings giving one key
// of actor.<name>.model (a) at the actor level, (b) as the app-wide model,
// or (c) through a replay's overlay leave the bundle's other keys.
func TestKeysSurvive_AModelKeyFromSettingsKeepsTheBundlesAgentDefaults(t *testing.T) {
	temp := 0.3
	bundle := domain.ModelConfig{Model: "bundle-model", API: "responses", BaseURL: "http://base/v1", APIKey: "k-base",
		Temperature: &temp, MaxTokens: 300, Reasoning: "low", Options: map[string]map[string]json.RawMessage{"responses": {"seed": raw(`7`)}}}

	t.Run("actor.one.model.max_tokens", func(t *testing.T) {
		s := careSettings()
		s.Actors = map[string]domain.ActorTuning{"one": {Model: &domain.ModelConfig{MaxTokens: 500}}}
		ses, _ := newEnv(t).openSurvive(t, s, nil)
		want := bundle
		want.MaxTokens = 500
		assert.Equal(t, want, pinnedModels(t, ses)["one"])
	})
	t.Run("actor.one.model.temperature", func(t *testing.T) {
		s := careSettings()
		hot := 0.9
		s.Actors = map[string]domain.ActorTuning{"one": {Model: &domain.ModelConfig{Temperature: &hot}}}
		ses, _ := newEnv(t).openSurvive(t, s, nil)
		want := bundle
		want.Temperature = &hot
		assert.Equal(t, want, pinnedModels(t, ses)["one"])
	})
	t.Run("model.max_tokens, the app-wide model, under the bundle's defaults", func(t *testing.T) {
		s := careSettings()
		s.Model = &domain.ModelConfig{MaxTokens: 50, TopP: ptr(0.5)}
		ses, _ := newEnv(t).openSurvive(t, s, nil)
		want := bundle
		want.TopP = ptr(0.5) // the bundle did not give top_p: the app's
		assert.Equal(t, want, pinnedModels(t, ses)["one"], "max_tokens is the bundle's (its defaults beat the app model)")
	})
	t.Run("overlay actor.one.model.reasoning over settings and the bundle", func(t *testing.T) {
		s := careSettings()
		s.Actors = map[string]domain.ActorTuning{"one": {Model: &domain.ModelConfig{MaxTokens: 500}}}
		ses, _ := newEnv(t).openSurvive(t, s, overlayOf(t, `{"actor.one.model.reasoning": "high"}`))
		want := bundle
		want.MaxTokens, want.Reasoning = 500, "high"
		assert.Equal(t, want, pinnedModels(t, ses)["one"])
	})
}

func ptr[T any](v T) *T { return &v }

// A lifetime key resolves key by key across all three layers: the bundle's
// module, the app-wide lifetime and the actor's; none gives its keys away.
func TestKeysSurvive_TheLifetimeLayersEachKeepTheOthersKeys(t *testing.T) {
	s := careSettings()
	s.Lifetime = &domain.LifetimeConfig{MaxRetries: 5}
	s.Actors = map[string]domain.ActorTuning{"two": {Lifetime: &domain.LifetimeConfig{RetryWakes: 2}}}
	_, agents := newEnv(t).openSurvive(t, s, nil)
	life, err := domain.LifetimeOf(agents["two"])
	require.NoError(t, err)
	assert.Equal(t, domain.Duration(10*time.Minute), life.Max, "the bundle's module's max")
	assert.Equal(t, 5, life.MaxRetries, "the app-wide key over the bundle's 4")
	assert.Equal(t, 2, life.RetryWakes, "the actor's key")

	// the same through a replay's overlay: one key of the actor's lifetime
	s = careSettings()
	s.Lifetime = &domain.LifetimeConfig{MaxRetries: 5}
	_, agents = newEnv(t).openSurvive(t, s, overlayOf(t, `{"actor.two.lifetime.retry_wakes": 2}`))
	life, err = domain.LifetimeOf(agents["two"])
	require.NoError(t, err)
	assert.Equal(t, domain.Duration(10*time.Minute), life.Max)
	assert.Equal(t, 5, life.MaxRetries)
	assert.Equal(t, 2, life.RetryWakes)
}

// A patch to the draft is a patch of flat keys (RFC 7386 at the keys): one
// key under a model, a lifetime or a guardrails policy leaves its siblings,
// and so does the patch an experiment's promote stages (the same use case).
func TestKeysSurvive_APatchOfOneKeyKeepsItsSiblingsInTheDraft(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	s.Actors = map[string]domain.ActorTuning{
		"one": {Model: &domain.ModelConfig{Model: "m", MaxTokens: 300, Reasoning: "low"}, Guardrails: &domain.GuardrailsConfig{MaxRepeatCalls: 3, PerTurnCap: map[string]int{"a": 1, "b": 2}}},
		"two": {Lifetime: &domain.LifetimeConfig{MaxRetries: 4, Idle: domain.Duration(time.Hour)}},
	}
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.publishManifest(t, manifestV2JSON)

	got, err := patcherOf(e).Do(as(employee), usecase.PatchDraftCmd{App: "care", Overlay: overlayOf(t, `{
	  "actor.one.model.temperature": 0.4, "actor.two.lifetime.retry_wakes": 2, "actor.one.guardrails.per_turn_cap.c": 3}`)})
	require.NoError(t, err)
	one, two := got.Settings.Actors["one"], got.Settings.Actors["two"]
	assert.Equal(t, "m", one.Model.Model)
	assert.Equal(t, 300, one.Model.MaxTokens)
	assert.Equal(t, "low", one.Model.Reasoning)
	assert.Equal(t, 0.4, *one.Model.Temperature)
	assert.Equal(t, 3, one.Guardrails.MaxRepeatCalls)
	assert.Equal(t, map[string]int{"a": 1, "b": 2, "c": 3}, one.Guardrails.PerTurnCap)
	assert.Equal(t, 4, two.Lifetime.MaxRetries)
	assert.Equal(t, domain.Duration(time.Hour), two.Lifetime.Idle)
	assert.Equal(t, 2, two.Lifetime.RetryWakes)
}
