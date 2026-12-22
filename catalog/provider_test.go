package catalog_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func fp(v float64) *float64 { return &v }

func price(in, out float64) *domain.ModelPrice {
	return &domain.ModelPrice{Input: fp(in), Output: fp(out), CacheRead: fp(0), CacheWrite: fp(0)}
}

func cfProvider() catalog.Provider {
	return catalog.Provider{
		Name: "cf", API: "chat", BaseURL: "https://gw.example/v1/${ACCOUNT}/compat",
		Headers: map[string]string{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}"},
		Models: []catalog.ProviderModel{
			{ID: "qwen3.8-27b", Offered: true, Note: "cheap, fast", Reasoning: "low"},
			{ID: "llama-3.3", Price: price(0.3, 0.6)},
		},
	}
}

// A provider names itself, its API and where it is; its models are ids,
// once each, with a valid price and reasoning level.
func TestProviderValidate(t *testing.T) {
	require.NoError(t, cfProvider().Validate())
	require.NoError(t, catalog.Provider{Name: "anthropic", API: "anthropic"}.Validate(), "a hosted API has a home")

	bad := catalog.Provider{Name: "Bad", API: "grpc", Models: []catalog.ProviderModel{{ID: ""}, {ID: "a", Reasoning: "loud"}, {ID: "a"},
		{ID: "b", Price: &domain.ModelPrice{Input: fp(1)}}}}
	err := bad.Validate()
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	codes := map[string]string{}
	for _, d := range domain.As(err).Details {
		codes[d.Field] = d.Code
	}
	assert.Equal(t, "format", codes["name"])
	assert.Equal(t, "enum", codes["api"])
	assert.Equal(t, "required", codes["models[0].id"])
	assert.Equal(t, "enum", codes["models[1].reasoning"])
	assert.Equal(t, "duplicate", codes["models[2].id"])
	assert.Equal(t, "required", codes["models[3].price.output"])

	assert.Equal(t, "required", fieldCode(catalog.Provider{Name: "local", API: "chat"}.Validate(), "base_url"), "chat has no home")
	assert.NoError(t, catalog.Provider{Name: "mine", API: "scripted", BaseURL: "x"}.Validate("chat", "scripted"), "the node's APIs")
}

func fieldCode(err error, field string) string {
	for _, d := range domain.As(err).Details {
		if d.Field == field {
			return d.Code
		}
	}
	return ""
}

// A refresh keeps the operator's curation for ids still served, drops ids
// gone, and adds new ones un-offered, in id order.
func TestRefreshModels(t *testing.T) {
	have := cfProvider().Models
	got := catalog.RefreshModels(have, []string{"mistral-7b", "qwen3.8-27b", "mistral-7b"})
	assert.Equal(t, []catalog.ProviderModel{
		{ID: "mistral-7b"},
		{ID: "qwen3.8-27b", Offered: true, Note: "cheap, fast", Reasoning: "low"},
	}, got)
	assert.Empty(t, catalog.RefreshModels(have, nil), "an endpoint that serves nothing")
}

// Resolution: the provider's endpoint first, the layer's fields on top
// (overrides), the model's default reasoning when the layer names the
// model and sets none; the name rides on for telemetry.
func TestProviderResolve(t *testing.T) {
	p := cfProvider()
	got := p.Resolve(domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b", MaxTokens: 100})
	assert.Equal(t, domain.ModelConfig{Provider: "cf", API: "chat", BaseURL: p.BaseURL, Headers: p.Headers, Model: "qwen3.8-27b", MaxTokens: 100, Reasoning: "low"}, got)

	over := p.Resolve(domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b", Reasoning: "high", Headers: map[string]string{"x-extra": "1"}})
	assert.Equal(t, "high", over.Reasoning, "the layer's reasoning wins")
	assert.Equal(t, map[string]string{"cf-aig-authorization": "Bearer ${CLOUDFLARE_GW_API_TOKEN}", "x-extra": "1"}, over.Headers, "headers merge key by key")

	away := p.Resolve(domain.ModelConfig{Provider: "cf", Model: "m", BaseURL: "http://localhost:8080/v1"})
	assert.Empty(t, away.Headers, "an override at another origin takes none of the provider's credentials")
	assert.Equal(t, "cf", away.Provider, "it is still the provider the operator named")
	p.Headers["cf-aig-authorization"] = "changed"
	assert.Equal(t, "Bearer ${CLOUDFLARE_GW_API_TOKEN}", got.Headers["cf-aig-authorization"], "the resolved config owns its headers")
}

// Every place settings name a provider, by field; resolving them all, a
// missing one is req.invalid.settings at <field>.provider not_found; a
// model the provider's list lacks is a warning at publish, never a block.
func TestResolveAndCheckProviders(t *testing.T) {
	s := domain.AppSettings{App: "care",
		Models:          map[string]domain.ModelConfig{"smart": {Provider: "anthropic", Model: "claude-sonnet-5-5"}, "fast": {Model: "x", API: "chat", BaseURL: "http://l/v1"}},
		Actors:          map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Model: "y", Fallbacks: []domain.ModelConfig{{Provider: "cf", Model: "gone"}}}}},
		AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b"}}}
	refs := catalog.ProviderRefs(s)
	fields := make([]string, len(refs))
	for i, r := range refs {
		fields[i] = r.Field
	}
	assert.Equal(t, []string{"actor.front.model.fallbacks[0]", "app.model", "model.smart"}, fields)

	byName := map[string]catalog.Provider{"cf": cfProvider()}
	_, err := catalog.ResolveProviders(s, byName)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, domain.CodeInvalidSettings), "%v", err)
	assert.Equal(t, []domain.Detail{domain.FieldDetail("model.smart.provider", "not_found", `provider "anthropic" does not exist`)}, domain.As(err).Details)

	blocking, warnings := catalog.CheckProviders(s, []catalog.Provider{cfProvider()})
	assert.Equal(t, []domain.Detail{domain.FieldDetail("model.smart.provider", "not_found", `provider "anthropic" does not exist`)}, blocking)
	assert.Equal(t, []domain.Detail{domain.FieldDetail("actor.front.model.fallbacks[0].model", "not_listed", `model "gone" is not in provider "cf"'s list (the list may be stale: refresh it)`)}, warnings)

	byName["anthropic"] = catalog.Provider{Name: "anthropic", API: "anthropic", APIKey: "${ANTHROPIC_API_KEY}"}
	resolved, err := catalog.ResolveProviders(s, byName)
	require.NoError(t, err)
	assert.Equal(t, "https://gw.example/v1/${ACCOUNT}/compat", resolved.Model.BaseURL)
	assert.Equal(t, "low", resolved.Model.Reasoning)
	assert.Equal(t, "${ANTHROPIC_API_KEY}", resolved.Models["smart"].APIKey)
	assert.Equal(t, "anthropic", resolved.Models["smart"].API)
	assert.Equal(t, "http://l/v1", resolved.Models["fast"].BaseURL, "a config without a provider is the whole configuration")
	assert.Equal(t, "chat", resolved.Actors["front"].Model.Fallbacks[0].API)
	assert.Equal(t, "anthropic", s.Models["smart"].Provider, "the settings given are not changed")
	assert.Empty(t, s.Models["smart"].API)
	assert.Empty(t, s.Actors["front"].Model.Fallbacks[0].API)
}

// What a reader sees: the key and header values as the settings' rule
// shows them, a literal key as [redacted] (so a round trip keeps it), and
// a put of [redacted] keeps what is stored.
func TestProviderRedaction(t *testing.T) {
	stored := catalog.Provider{Name: "anthropic", API: "anthropic", APIKey: "sk-live", Headers: map[string]string{"x-k": "literal", "x-r": "${R}"}, UpdatedAt: time.Unix(1, 0)}
	shown := stored.Redacted()
	assert.Equal(t, domain.Redacted, shown.APIKey)
	assert.Equal(t, map[string]string{"x-k": domain.Redacted, "x-r": "${R}"}, shown.Headers)
	assert.Equal(t, "sk-live", stored.APIKey)
	ref := catalog.Provider{Name: "a", API: "anthropic", APIKey: "${ANTHROPIC_API_KEY}"}
	assert.Equal(t, "${ANTHROPIC_API_KEY}", ref.Redacted().APIKey, "a reference is shown as written")

	back, err := shown.KeepRedacted(&stored)
	require.NoError(t, err)
	assert.Equal(t, "sk-live", back.APIKey)
	assert.Equal(t, "literal", back.Headers["x-k"])
	_, err = shown.KeepRedacted(nil)
	assert.True(t, domain.HasCode(err, "req.invalid"), "nothing stored to keep: %v", err)
}

// A model's options are the operator's, keyed by API as a configuration's
// are, and below the layer's: its keys win key by key, an API it leaves
// alone keeps the operator's entry. They ride in a session's pin.
func TestProviderResolveTakesTheModelsOptionsBelowTheLayers(t *testing.T) {
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	p := cfProvider()
	p.Models[0].Options = map[string]map[string]json.RawMessage{
		"chat":      {"seed": raw(`1`), "top_k": raw(`40`)},
		"anthropic": {"thinking": raw(`{"type":"adaptive"}`)},
	}
	got := p.Resolve(domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b", Options: map[string]map[string]json.RawMessage{"chat": {"seed": raw(`9`)}}})
	assert.Equal(t, map[string]map[string]json.RawMessage{
		"chat":      {"seed": raw(`9`), "top_k": raw(`40`)},
		"anthropic": {"thinking": raw(`{"type":"adaptive"}`)},
	}, got.Options, "the settings' keys win; the operator's fill the rest")

	other := p.Resolve(domain.ModelConfig{Provider: "cf", Model: "llama-3.3"})
	assert.Empty(t, other.Options, "another model of the provider has none")
	assert.Empty(t, p.Resolve(domain.ModelConfig{Provider: "cf"}).Options, "no model named, none taken")

	got.Options["chat"]["top_k"] = raw(`1`)
	assert.JSONEq(t, `40`, string(p.Models[0].Options["chat"]["top_k"]), "the resolved config owns its options")

	pinned := catalog.ProviderOfPin("cf", p.Pin())
	assert.Equal(t, p.Models[0].Options, pinned.Models[0].Options, "a session's pin carries them")
	assert.Equal(t, got.Options["anthropic"], pinned.Resolve(domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b"}).Options["anthropic"])
}

// A model record's options are checked like a configuration's.
func TestProviderValidateChecksModelOptions(t *testing.T) {
	p := cfProvider()
	p.Models[0].Options = map[string]map[string]json.RawMessage{"chat": {"seed": json.RawMessage(`1`)}}
	require.NoError(t, p.Validate())
	p.Models[0].Options = map[string]map[string]json.RawMessage{"chat": {"tools": json.RawMessage(`[]`)}, "nope": {"a": json.RawMessage(`1`)}}
	err := p.Validate()
	require.Error(t, err)
	var fields []string
	for _, d := range domain.As(err).Details {
		fields = append(fields, d.Field)
	}
	assert.Contains(t, fields, "models[0].options.chat.tools")
	assert.Contains(t, fields, "models[0].options.nope")
}

// A fallback that names a provider and no api takes the provider's API
// before the session pins it (ResolveProviders, run by CreateSession ahead
// of the pin), so the gateway's candidate asks for its own API's options and
// never the default API's: an anthropic primary with a fallback on the
// chat provider gets only the chat entry.
func TestAFallbackOnAProviderTakesThatProvidersAPIsOptions(t *testing.T) {
	opts := map[string]map[string]json.RawMessage{
		"anthropic": {"thinking": json.RawMessage(`{"type":"adaptive"}`)},
		"chat":      {"seed": json.RawMessage(`7`)},
		"responses": {"store": json.RawMessage(`false`)},
	}
	s := domain.AppSettings{AppWideSettings: domain.AppWideSettings{Model: &domain.ModelConfig{API: "anthropic", Model: "claude", Options: opts,
		Fallbacks: []domain.ModelConfig{{Provider: "cf", Model: "qwen3.8-27b"}}}}}
	require.Empty(t, s.Model.Fallbacks[0].API, "the configuration names no api")
	unresolved := s.Model.Policy().Candidates[1].OptionsFor()
	require.Equal(t, map[string]json.RawMessage{"store": json.RawMessage(`false`)}, unresolved, "unresolved, it would take the default API's entry: the resolution is what prevents it")

	resolved, err := catalog.ResolveProviders(s, map[string]catalog.Provider{"cf": cfProvider()})
	require.NoError(t, err)
	cands := resolved.Model.Policy().Candidates
	require.Len(t, cands, 2)
	assert.Equal(t, "chat", cands[1].API, "the provider record's api")
	assert.Equal(t, map[string]json.RawMessage{"seed": json.RawMessage(`7`)}, cands[1].OptionsFor(), "only the chat entry, never responses' (the default API)")
	assert.Equal(t, map[string]json.RawMessage{"thinking": json.RawMessage(`{"type":"adaptive"}`)}, cands[0].OptionsFor())
}
