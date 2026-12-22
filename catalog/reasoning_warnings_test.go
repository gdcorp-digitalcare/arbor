package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An agent whose reasoning its model's profile does not accept is warned
// of at write time, naming the level it will be sent at; never a block.
// A level the profile accepts, a model with no profile and an agent with
// no reasoning set warn of nothing.
func TestAnAgentReasoningTheModelLacksWarns(t *testing.T) {
	raw := json.RawMessage(`{"app":"care","roots":["front"], "session": {"exposed": ["front"]},
	  "models":{"fast":{}},
	  "agents":{"front":{"model":"fast","modules":{}},"quiet":{"defaults":{"model":"other","reasoning":"none"},"modules":{}}}}`)
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	profile := catalog.EffortsFunc(func(model string) ([]string, bool) {
		if model == "@cf/qwen/qwen3.8-27b" {
			return []string{"low", "medium", "xhigh"}, true
		}
		return nil, false
	})
	settings := func(reasoning string) domain.AppSettings {
		return domain.AppSettings{Models: map[string]domain.ModelConfig{"fast": {Model: "@cf/qwen/qwen3.8-27b", Reasoning: reasoning}}}
	}

	got := catalog.ReasoningWarnings(m, settings("none"), profile)
	require.Len(t, got, 1)
	assert.Equal(t, "actor.front.model.reasoning", got[0].Field)
	assert.Equal(t, "unsupported_effort", got[0].Code)
	assert.Contains(t, got[0].Message, `"none"`)
	assert.Contains(t, got[0].Message, "@cf/qwen/qwen3.8-27b accepts low, medium, xhigh")
	assert.Contains(t, got[0].Message, `sent as "low"`)

	got = catalog.ReasoningWarnings(m, settings("max"), profile)
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Message, `sent as "xhigh"`)

	assert.Empty(t, catalog.ReasoningWarnings(m, settings("medium"), profile), "accepted")
	assert.Empty(t, catalog.ReasoningWarnings(m, settings(""), profile), "no reasoning set: the model's own default")
	assert.Empty(t, catalog.ReasoningWarnings(m, settings("none"), func(string) ([]string, bool) { return nil, false }), "profile unknown")
	assert.Empty(t, catalog.ReasoningWarnings(m, settings("none"), nil), "no lookup")

	// the actor's own tuning is the last word
	s := settings("medium")
	s.Actors = map[string]domain.ActorTuning{"front": {Model: &domain.ModelConfig{Reasoning: "high"}}}
	got = catalog.ReasoningWarnings(m, s, profile)
	require.Len(t, got, 1)
	assert.Contains(t, got[0].Message, `sent as "medium"`)
}
