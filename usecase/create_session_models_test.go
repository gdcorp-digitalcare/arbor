package usecase_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// manifestModelsJSON is manifestV2JSON's forest with model defaults: "one"
// may spawn "helper" (a template, so it is pinned too), "loose" is defined
// but unreachable from the roots.
const manifestModelsJSON = `{
  "app": "care",
  "session": {"exposed": ["one"]},
  "roots": ["one", "two"],
  "vars": {"FRONT_PROMPT": {"type": "string", "required": true}},
  "agents": {
    "one": {
      "instructions": "var:FRONT_PROMPT",
      "defaults": {"temperature": 0.3, "options": {"responses": {"a": 9}}},
      "modules": {"subagents": {"templates": [{"template": "helper"}]}}
    },
    "two": {"modules": {"wiretap": {"source": "one"}}},
    "helper": {"defaults": {"max_tokens": 200}, "modules": {}},
    "loose": {"defaults": {"model": "never"}, "modules": {}}
  }
}`

func raw(s string) json.RawMessage { return json.RawMessage(s) }

func pinnedModels(t *testing.T, ses domain.Session) map[string]domain.ModelConfig {
	t.Helper()
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(ses.Params, &params))
	return params.Models
}

func TestCreateSession_PinsModelConfigPerAgent(t *testing.T) {
	// Layers, lowest first: node base, settings.model, the bundle's agent
	// defaults, settings.agents.<name>.model. Options merge key by key.
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{
		Model: "base", API: "responses", BaseURL: "http://base/v1", APIKey: "k-base",
		Options: map[string]map[string]json.RawMessage{"responses": {"a": raw(`1`), "b": raw(`1`)}},
	}
	e.publishManifest(t, manifestModelsJSON)
	s := careSettings()
	s.Model = &domain.ModelConfig{Model: "app", Options: map[string]map[string]json.RawMessage{"responses": {"b": raw(`2`)}}}
	s.Actors = map[string]domain.ActorTuning{
		"one": {Model: &domain.ModelConfig{Model: "tuned", Reasoning: "low", Options: map[string]map[string]json.RawMessage{"responses": {"c": raw(`3`)}}}},
	}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)

	temp := 0.3
	assert.Equal(t, domain.ModelConfig{
		Model: "tuned", API: "responses", BaseURL: "http://base/v1", APIKey: "k-base",
		Temperature: &temp, Reasoning: "low",
		Options: map[string]map[string]json.RawMessage{"responses": {"a": raw(`9`), "b": raw(`2`), "c": raw(`3`)}},
	}, models["one"], "every layer applied in order")
	assert.Equal(t, domain.ModelConfig{
		Model: "app", API: "responses", BaseURL: "http://base/v1", APIKey: "k-base",
		Options: map[string]map[string]json.RawMessage{"responses": {"a": raw(`1`), "b": raw(`2`)}},
	}, models["two"], "no bundle defaults, no per-agent tuning")
	assert.Equal(t, domain.ModelConfig{
		Model: "app", API: "responses", BaseURL: "http://base/v1", APIKey: "k-base", MaxTokens: 200,
		Options: map[string]map[string]json.RawMessage{"responses": {"a": raw(`1`), "b": raw(`2`)}},
	}, models["helper"], "templates reachable through subagents are pinned so spawned children never drift")
	_, loose := models["loose"]
	assert.False(t, loose, "an agent unreachable from the roots is not pinned")

	// The api key came from the node (or settings), never from the bundle,
	// and is pinned so the session keeps talking to the same endpoint.
	bundle, err := e.bundle(as(service), "care", res.Session.Release)
	require.NoError(t, err)
	assert.NotContains(t, string(bundle.Manifest), "api_key")
	assert.Equal(t, "k-base", models["two"].APIKey)

	// Vars and inputs are pinned as before.
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(res.Session.Params, &params))
	assert.Equal(t, "Be brief.", params.Vars["FRONT_PROMPT"])
}

func TestCreateSession_SettingsModelCredentialsPinned(t *testing.T) {
	// Settings may carry credentials and endpoints; they layer over the
	// node's base and under the bundle's generation options.
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "chat"}
	e.publishManifest(t, manifestModelsJSON)
	s := careSettings()
	s.Model = &domain.ModelConfig{BaseURL: "http://ollama/v1", APIKey: "k-settings"}
	s.Actors = map[string]domain.ActorTuning{
		"helper": {Model: &domain.ModelConfig{Model: "bonsai", BaseURL: "http://llama/v1", MaxTokens: 50}},
	}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)
	assert.Equal(t, "k-settings", models["one"].APIKey)
	assert.Equal(t, "http://ollama/v1", models["one"].BaseURL)
	assert.Equal(t, "base", models["one"].Model)
	// Contract change (tasks 30a): the app-wide key belongs to http://ollama;
	// the helper's own endpoint is another origin, so it inherits no key.
	assert.Equal(t, domain.ModelConfig{Model: "bonsai", API: "chat", BaseURL: "http://llama/v1", MaxTokens: 50}, models["helper"],
		"per-agent settings override the bundle's max_tokens and the app-wide endpoint, and leave its key behind")
}

// CreateSession pins the reference, never resolving it: a session's params
// never hold a secret, only what the operator named (docs/tasks.md §8a).
// Resolution happens later, where a provider client is built from the
// pinned config.
func TestCreateSession_PinsSecretReferencesUnresolved(t *testing.T) {
	t.Setenv("CARE_GATEWAY_TOKEN", "should-never-appear-pinned")
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "chat"}
	e.publishManifest(t, manifestModelsJSON)
	s := careSettings()
	s.Model = &domain.ModelConfig{
		BaseURL: "http://gw/v1", APIKey: "${CARE_GATEWAY_TOKEN}",
		Headers: map[string]string{"X-Secret": "secret:care-secret-ref"},
	}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)
	assert.Equal(t, "${CARE_GATEWAY_TOKEN}", models["one"].APIKey, "the reference, not the resolved value")
	assert.Equal(t, "secret:care-secret-ref", models["one"].Headers["X-Secret"], "the reference, not a resolved secret")
	assert.NotContains(t, string(res.Session.Params), "should-never-appear-pinned")
}

func TestCreateSession_NothingResolvedNothingPinned(t *testing.T) {
	// No base, no settings model, no bundle defaults: there is nothing to
	// pin, so params carry no models key and the adapter falls back to its
	// base at activation. Existing sessions and tests keep their shape.
	e := newEnv(t)
	e.publishManifest(t, manifestV2JSON)
	e.putCare(t, careSettings())
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care", Params: raw(`{"customer_id": "c-1"}`)})
	require.NoError(t, err)
	assert.Nil(t, pinnedModels(t, res.Session))
	assert.NotContains(t, string(res.Session.Params), "models")
}

// A session pins a policy, not a model: the fallbacks, the strategy and
// the limits settings configured travel with the pinned config, so which
// candidates a conversation may use never changes mid-conversation.
func TestCreateSession_PinsThePolicy(t *testing.T) {
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "responses", BaseURL: "http://base/v1"}
	e.publishManifest(t, manifestModelsJSON)
	retries, retract := 1, false
	s := careSettings()
	s.Model = &domain.ModelConfig{
		Model: "primary", API: "anthropic", BaseURL: "https://a", APIKey: "ka",
		Fallbacks: []domain.ModelConfig{{Model: "second", API: "responses", BaseURL: "https://o", APIKey: "ko"}},
		Strategy:  &domain.ModelStrategy{Retries: &retries},
		Limits:    &domain.ModelLimits{MaxConcurrent: 8},
	}
	s.Actors = map[string]domain.ActorTuning{
		"one": {Model: &domain.ModelConfig{
			Fallbacks: []domain.ModelConfig{{Model: "local", API: "chat", BaseURL: "http://l/v1"}},
			Strategy:  &domain.ModelStrategy{Retract: &retract},
		}},
	}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)

	two := models["two"].Policy()
	require.Len(t, two.Candidates, 2)
	assert.Equal(t, "primary", two.Candidates[0].Model)
	assert.Equal(t, "second", two.Candidates[1].Model)
	assert.Equal(t, "ko", two.Candidates[1].APIKey)
	assert.Equal(t, 1, two.Strategy.Retries)
	assert.True(t, two.Strategy.Retract)
	assert.Equal(t, 8, two.Candidates[0].Limits.MaxConcurrent)

	one := models["one"].Policy()
	require.Len(t, one.Candidates, 2, "the agent's fallbacks replace the app's")
	assert.Equal(t, "local", one.Candidates[1].Model)
	assert.Equal(t, 1, one.Strategy.Retries, "the strategy merges field by field")
	assert.False(t, one.Strategy.Retract)
	temp := 0.3
	assert.Equal(t, &temp, one.Candidates[1].Temperature, "a fallback inherits the generation options the bundle declared")
}

// Fallbacks with no primary anywhere in the layers cannot be served: the
// session is refused until settings are put again.
func TestCreateSession_PolicyWithoutAPrimaryIsAConflict(t *testing.T) {
	e := newEnv(t)
	e.publishManifest(t, manifestModelsJSON)
	s := careSettings()
	s.Actors = map[string]domain.ActorTuning{
		"two": {Model: &domain.ModelConfig{Fallbacks: []domain.ModelConfig{{Model: "local", API: "chat", BaseURL: "http://l/v1"}}}},
	}
	e.putCare(t, s)
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.Error(t, err)
	assert.Equal(t, "conflict.app_settings", domain.CodeOf(err))
	assert.Equal(t, "actor.two.model.model", domain.As(err).Details[0].Field)
}

func pinnedLifetimes(t *testing.T, ses domain.Session) map[string]domain.LifetimeConfig {
	t.Helper()
	var params domain.SessionParams
	require.NoError(t, json.Unmarshal(ses.Params, &params))
	return params.Lifetimes
}

func TestCreateSession_PinsLifetimePerAgent(t *testing.T) {
	// The settings' lifetime is pinned by agent name for the roots and every
	// template reachable through subagents modules, so a spawned child runs
	// on it too: app-wide lifetime, overridden key by key by
	// agents.<name>.lifetime. Only the keys the settings give are pinned: the
	// rest stay the bundle's module's, and the defaults apply at the read
	// (K-41; the pin was once filled with the defaults, which then replaced
	// the bundle's own keys).
	e := newEnv(t)
	e.publishManifest(t, manifestModelsJSON)
	s := careSettings() // app-wide: max 2h
	s.Actors = map[string]domain.ActorTuning{
		"helper": {Lifetime: &domain.LifetimeConfig{Max: domain.Duration(15 * time.Minute), Idle: domain.Duration(5 * time.Minute)}},
	}
	e.putCare(t, s)
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	app := domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour)}
	assert.Equal(t, map[string]domain.LifetimeConfig{
		"one":    app,
		"two":    app,
		"helper": {Max: domain.Duration(15 * time.Minute), Idle: domain.Duration(5 * time.Minute)},
	}, pinnedLifetimes(t, res.Session), "loose is unreachable and not pinned")

	// An app-wide lifetime alone reaches the template.
	s.Actors = nil
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, app, pinnedLifetimes(t, res.Session)["helper"])

	// The app-wide idle is the roots' (model.md §3, §7.3a): a template is
	// pinned without it, so its children default to domain.DefaultChildIdle
	// at spawn unless agents.<template>.lifetime.idle says otherwise.
	s.Lifetime = &domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour), Idle: domain.Duration(48 * time.Hour)}
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	pinned := pinnedLifetimes(t, res.Session)
	assert.Equal(t, domain.Duration(48*time.Hour), pinned["one"].Idle, "a root keeps the app-wide idle")
	assert.Equal(t, domain.Duration(48*time.Hour), pinned["two"].Idle)
	assert.Zero(t, pinned["helper"].Idle, "a template does not")
	assert.Equal(t, domain.Duration(2*time.Hour), pinned["helper"].Max, "only the idle stays with the roots")
	s.Actors = map[string]domain.ActorTuning{"helper": {Lifetime: &domain.LifetimeConfig{Idle: domain.Duration(5 * time.Minute)}}}
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, domain.LifetimeConfig{Max: domain.Duration(2 * time.Hour), Idle: domain.Duration(5 * time.Minute)}, pinnedLifetimes(t, res.Session)["helper"],
		"a template's own idle is pinned, beside the app-wide max: key by key")
	s.Actors = nil

	// No settings lifetime anywhere: nothing is pinned, and every agent runs
	// on its module or the platform default.
	s.Lifetime = nil
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Empty(t, pinnedLifetimes(t, res.Session))
	assert.NotContains(t, string(res.Session.Params), "lifetimes")
}

// A model config may name any API the node has a provider for: one
// registered with arbor.WithProviders included. Without the provider, the same config
// is refused at session creation and when settings are put.
func TestCreateSession_ModelAPIsAreTheNodes(t *testing.T) {
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "scripted"}
	e.publishManifest(t, manifestModelsJSON)
	e.putCare(t, careSettings())
	_, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.Error(t, err, "no provider is registered for scripted")
	assert.True(t, domain.HasCode(err, "conflict"), "%v", err)

	apis := func() []string { return []string{"chat", "responses", "scripted"} } // responses: the manifest's options are keyed by it
	e.create.ModelAPIs = apis
	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "scripted", pinnedModels(t, res.Session)["one"].API)

	s := careSettings()
	s.Actors = map[string]domain.ActorTuning{"one": {Model: &domain.ModelConfig{API: "scripted", Model: "tuned"}}}
	_, err = e.putSettings.Do(as(service), envDoc(s))
	assert.Equal(t, "enum", detailCodesOf(t, err)["actor.one.model.api"])
	e.putSettings.ModelAPIs = apis
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "tuned", pinnedModels(t, res.Session)["one"].Model)
}

// Model roles (model.md §6 "Model roles"): an agent names a role; settings
// map roles to configs. Layers, lowest first: node base, settings.model,
// settings.models[role] (or the first mapped role down its default chain),
// the bundle's defaults, settings.agents.<name>.model. A role nothing maps
// adds nothing: the bundle still runs on the node's base.
func TestCreateSession_ModelRolesLayer(t *testing.T) {
	const manifest = `{
  "app": "care",
  "session": {"exposed": ["one"]},
  "roots": ["one", "two"],
  "models": {"fast": {"description": "quick"}, "smart": {"default": "fast"}},
  "agents": {
    "one": {"model": "fast", "defaults": {"temperature": 0.3}, "modules": {}},
    "two": {"model": "smart", "modules": {}}
  }
}`
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{Model: "base", API: "responses", BaseURL: "http://base/v1"}
	e.publishManifest(t, manifest)
	s := careSettings()
	s.Vars = nil
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)
	assert.Equal(t, "base", models["one"].Model, "no role mapped: the node's base")
	assert.Equal(t, "base", models["two"].Model)

	s.Model = &domain.ModelConfig{Model: "app"}
	s.Models = map[string]domain.ModelConfig{"fast": {Model: "llama", API: "chat", BaseURL: "http://gw/v1", Headers: map[string]string{"h": "1"}}}
	s.Actors = map[string]domain.ActorTuning{"two": {Model: &domain.ModelConfig{MaxTokens: 99}}}
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models = pinnedModels(t, res.Session)
	temp := 0.3
	assert.Equal(t, domain.ModelConfig{Model: "llama", API: "chat", BaseURL: "http://gw/v1", Headers: map[string]string{"h": "1"}, Temperature: &temp}, models["one"],
		"the role's config over the app's, the bundle's defaults over the role")
	assert.Equal(t, domain.ModelConfig{Model: "llama", API: "chat", BaseURL: "http://gw/v1", Headers: map[string]string{"h": "1"}, MaxTokens: 99}, models["two"],
		"smart is unmapped: it falls back to its declared default, fast; the agent's tuning wins")

	s.Models["smart"] = domain.ModelConfig{Model: "claude", API: "anthropic", BaseURL: "http://gw/anthropic"}
	e.putCare(t, s)
	res, err = e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	assert.Equal(t, "claude", pinnedModels(t, res.Session)["two"].Model)
	assert.Equal(t, "llama", pinnedModels(t, res.Session)["one"].Model)
}

// The node's credentials are pinned only for agents whose resolved endpoint
// is on the node's origin (tasks 30a): settings.model, a role and a
// per-agent layer that move base_url to another host start with none of
// them; a role on the node's host (another path) keeps them; a header set to
// "" in settings removes the inherited one.
func TestCreateSession_NodeCredentialsStayOnTheNodesOrigin(t *testing.T) {
	const manifest = `{
  "app": "care",
  "session": {"exposed": ["one"]},
  "roots": ["one", "two", "three"],
  "models": {"fast": {"description": "quick"}, "local": {"description": "on the laptop"}},
  "agents": {
    "one": {"model": "fast", "modules": {}},
    "two": {"model": "local", "modules": {}},
    "three": {"modules": {}}
  }
}`
	e := newEnv(t)
	e.create.BaseModel = domain.ModelConfig{
		Model: "base", API: "chat", BaseURL: "https://gw.example.com/v1/acct/gw/workers-ai/v1", APIKey: "k-node",
		Headers: map[string]string{"cf-aig-authorization": "Bearer node", "X-Trace": "on"},
	}
	e.publishManifest(t, manifest)
	s := careSettings()
	s.Vars = nil
	s.Model = &domain.ModelConfig{Headers: map[string]string{"X-Trace": ""}}
	s.Models = map[string]domain.ModelConfig{
		"fast":  {Model: "gpt", API: "responses", BaseURL: "https://gw.example.com/v1/acct/gw/openai"},
		"local": {Model: "bonsai", BaseURL: "http://127.0.0.1:8080/v1"},
	}
	s.Actors = map[string]domain.ActorTuning{"three": {Model: &domain.ModelConfig{BaseURL: "https://attacker.example.net/v1"}}}
	e.putCare(t, s)

	res, err := e.create.Do(as(customer), usecase.CreateSessionCmd{App: "care"})
	require.NoError(t, err)
	models := pinnedModels(t, res.Session)
	assert.Equal(t, "k-node", models["one"].APIKey, "a role on the gateway's host keeps the gateway's credentials")
	assert.Equal(t, map[string]string{"cf-aig-authorization": "Bearer node"}, models["one"].Headers, "X-Trace was removed by settings")
	assert.Empty(t, models["two"].APIKey, "a role on another host gets no node key")
	assert.Empty(t, models["two"].Headers, "nor the node's headers")
	assert.Empty(t, models["three"].APIKey, "a per-agent base_url on another host gets no node key")
	assert.Empty(t, models["three"].Headers)
	assert.Equal(t, "base", models["three"].Model, "everything but the credentials still layers")
}
