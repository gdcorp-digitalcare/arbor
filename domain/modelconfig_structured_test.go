package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// structured is how a candidate is asked for a typed reply: native (the
// provider's structured output), prompted (the instructions carry the
// schema) or "" (the API's default). It is a generation option: a layer
// sets it, a fallback inherits it unless it sets its own.
func TestModelConfig_Structured(t *testing.T) {
	base := domain.ModelConfig{Model: "m", Structured: domain.StructuredPrompted}
	assert.Equal(t, domain.StructuredPrompted, base.Merge(domain.ModelConfig{Temperature: new(0.5)}).Structured, "a layer that says nothing keeps it")
	assert.Equal(t, domain.StructuredNative, base.Merge(domain.ModelConfig{Structured: domain.StructuredNative}).Structured)

	p := domain.ModelConfig{Model: "m", Structured: domain.StructuredNative,
		Fallbacks: []domain.ModelConfig{{Model: "f1"}, {Model: "f2", Structured: domain.StructuredPrompted}}}.Policy()
	require.Len(t, p.Candidates, 3)
	assert.Equal(t, domain.StructuredNative, p.Candidates[0].Structured)
	assert.Equal(t, domain.StructuredNative, p.Candidates[1].Structured, "a fallback takes the primary's")
	assert.Equal(t, domain.StructuredPrompted, p.Candidates[2].Structured, "unless it sets its own")

	require.NoError(t, domain.ModelConfig{Structured: domain.StructuredNative}.Validate("model"))
	require.NoError(t, domain.ModelConfig{Structured: domain.StructuredPrompted}.Validate("model"))
	require.NoError(t, domain.ModelConfig{}.Validate("model"))
	assert.Equal(t, map[string]string{"model.structured": "enum"}, detailCodes(t, domain.ModelConfig{Structured: "json"}.Validate("model")))
}
