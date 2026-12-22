package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The APIs a model config may name are the node's: a provider
// registered under a name of its own (arbor.WithProviders) is one. With no
// list given, the built-in three are.
func TestModelConfigAPIsAreTheNodes(t *testing.T) {
	cfg := domain.ModelConfig{Model: "m", API: "scripted"}
	err := cfg.Validate("model")
	require.Error(t, err, "the built-in APIs by default")
	assert.Equal(t, "enum", settingsCodes(t, err)["model.api"])
	assert.NoError(t, cfg.Validate("model", "chat", "scripted"), "a registered API")
	assert.NoError(t, domain.ModelConfig{API: "chat"}.Validate("model"))
	assert.NoError(t, domain.ModelConfig{Model: "m"}.Validate("model", "scripted"), "no api: the node's default")

	err = domain.ModelConfig{API: "responses"}.Validate("model", "scripted")
	assert.Equal(t, "enum", settingsCodes(t, err)["model.api"], "a node without the provider cannot serve it")
	assert.Contains(t, domain.As(err).Details[0].Message, "scripted", "the message names what the node serves")

	withFallback := domain.ModelConfig{Model: "a", API: "chat", Fallbacks: []domain.ModelConfig{{Model: "b", API: "scripted"}}}
	assert.NoError(t, withFallback.Validate("model", "chat", "scripted"))
	assert.Equal(t, "enum", settingsCodes(t, withFallback.Validate("model"))["model.fallbacks[0].api"])
	assert.NoError(t, withFallback.CheckResolved("model.front", "chat", "scripted"))
	assert.Error(t, withFallback.CheckResolved("model.front"))

	s := domain.AppSettings{App: "care", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}},
		Actors:          map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{API: "scripted"}}},
		AppWideSettings: domain.AppWideSettings{Model: &cfg}}
	codes := settingsCodes(t, domain.ValidateSettingsShape(s))
	assert.Equal(t, "enum", codes["app.model.api"])
	assert.Equal(t, "enum", codes["actor.front.model.api"])
	assert.NoError(t, domain.ValidateSettingsShape(s, "scripted"))
}
