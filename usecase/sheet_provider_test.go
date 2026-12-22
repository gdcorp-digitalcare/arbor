package usecase

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The capability sheet says which provider a model runs on, not the host
// behind it (docs/2026-10-08-design-providers.md §2): "the fast role runs qwen3.8-27b on
// cf"; an override of the provider's endpoint is said too.
func TestModelSentenceNamesTheProvider(t *testing.T) {
	assert.Equal(t, "qwen3.8-27b on cf", modelSentence(domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b"}))
	assert.Equal(t, "qwen3.8-27b on cf, with reasoning low", modelSentence(domain.ModelConfig{Provider: "cf", Model: "qwen3.8-27b", Reasoning: "low"}))
	assert.Equal(t, "the provider's model on cf (chat) through other.example", modelSentence(domain.ModelConfig{Provider: "cf", API: "chat", BaseURL: "https://other.example/v1"}))
	assert.Equal(t, "qwen3.8-27b (chat) through gateway.ai.example", modelSentence(domain.ModelConfig{Model: "qwen3.8-27b", API: "chat", BaseURL: "https://gateway.ai.example/v1"}))
}
