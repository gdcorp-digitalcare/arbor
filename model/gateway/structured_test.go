package gateway_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// structured travels with each candidate as reasoning does: the gateway
// hands every provider the request's schema with the structured of the
// candidate it calls (a fallback's own, or the primary's inherited).
func TestEachCandidateIsAskedForTheSchemaItsWay(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.b.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	p := policy(func(c *domain.ModelConfig) {
		c.Structured = domain.StructuredNative
		c.Fallbacks[1].Structured = domain.StructuredPrompted
	})
	req := ask()
	req.Format, req.Schema = model.FormatSchema, &model.Schema{Name: "desk", Schema: json.RawMessage(`{"type":"object"}`)}
	r := h.run(t.Context(), p, req)
	require.NoError(t, r.err)
	assert.Equal(t, domain.StructuredNative, h.a.request(0).Structured, "the primary's")
	assert.Equal(t, domain.StructuredNative, h.b.request(0).Structured, "a fallback inherits the primary's")
	sent := h.c.request(0)
	assert.Equal(t, domain.StructuredPrompted, sent.Structured, "unless it sets its own")
	assert.Equal(t, model.FormatSchema, sent.Format)
	assert.JSONEq(t, `{"type":"object"}`, string(sent.Schema.Schema), "the schema reaches every candidate")
}
