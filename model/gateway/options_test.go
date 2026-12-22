package gateway_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Options are keyed by API and a candidate takes only its own API's entry:
// an Anthropic option on the primary never reaches the Responses fallback,
// which would refuse the unknown field exactly when it is needed.
func TestAFallbackOnAnotherAPIGetsNoneOfThePrimarysOptions(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	p := policy(func(c *domain.ModelConfig) {
		c.Options = map[string]map[string]json.RawMessage{
			"anthropic": {"thinking": json.RawMessage(`{"type":"adaptive"}`)},
			"chat":      {"seed": json.RawMessage(`7`)},
		}
		c.Fallbacks = c.Fallbacks[:1] // beta, on responses
	})
	r := h.run(t.Context(), p, ask())
	require.NoError(t, r.err)
	require.Positive(t, h.a.calls())
	assert.JSONEq(t, `{"type":"adaptive"}`, string(h.a.request(0).Options["thinking"]), "the primary takes its own API's entry")
	require.Equal(t, 1, h.b.calls(), "the fallback served")
	assert.Empty(t, h.b.request(0).Options, "the responses fallback carries nothing of the anthropic entry, nor of chat's")
}

// A candidate that names no API is the default API's, and takes its entry.
func TestACandidateWithNoAPITakesTheDefaultAPIsOptions(t *testing.T) {
	h := newHarness(t)
	p := policy(func(c *domain.ModelConfig) {
		c.Model, c.API, c.Fallbacks = "beta", "", nil
		c.Options = map[string]map[string]json.RawMessage{
			"anthropic":            {"thinking": json.RawMessage(`1`)},
			domain.DefaultModelAPI: {"metadata": json.RawMessage(`{"a":1}`)},
		}
	})
	require.NoError(t, h.run(t.Context(), p, ask()).err)
	got := h.b.request(0).Options
	require.Len(t, got, 1)
	assert.JSONEq(t, `{"a":1}`, string(got["metadata"]))
}

// A fallback's own entry for its API merges over what it inherits, key by key.
func TestAFallbacksOwnOptionsMergeOverTheInheritedEntryOfItsAPI(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	p := policy(func(c *domain.ModelConfig) {
		c.Options = map[string]map[string]json.RawMessage{"responses": {"a": json.RawMessage(`1`), "b": json.RawMessage(`1`)}}
		c.Fallbacks = c.Fallbacks[:1]
		c.Fallbacks[0].Options = map[string]map[string]json.RawMessage{"responses": {"b": json.RawMessage(`2`)}}
	})
	require.NoError(t, h.run(t.Context(), p, ask()).err)
	got := h.b.request(0).Options
	assert.JSONEq(t, `1`, string(got["a"]))
	assert.JSONEq(t, `2`, string(got["b"]))
}

// Server tools are keyed by API as options are: a candidate takes only its
// own API's list, a fallback inherits the primary's lists, and its own list
// for its API replaces the inherited one.
func TestAFallbackOnAnotherAPIGetsNoneOfThePrimarysServerTools(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	p := policy(func(c *domain.ModelConfig) {
		c.ServerTools = map[string][]json.RawMessage{
			"anthropic": {json.RawMessage(`{"type":"web_search"}`)},
			"responses": {json.RawMessage(`{"type":"web_search_preview"}`)},
		}
		c.Fallbacks = c.Fallbacks[:1] // beta, on responses
	})
	require.NoError(t, h.run(t.Context(), p, ask()).err)
	require.Positive(t, h.a.calls())
	require.Len(t, h.a.request(0).ServerTools, 1)
	assert.JSONEq(t, `{"type":"web_search"}`, string(h.a.request(0).ServerTools[0]), "the primary takes its own API's list")
	require.Equal(t, 1, h.b.calls())
	require.Len(t, h.b.request(0).ServerTools, 1)
	assert.JSONEq(t, `{"type":"web_search_preview"}`, string(h.b.request(0).ServerTools[0]), "the fallback takes its own API's list, not the anthropic one")
}

func TestAFallbacksOwnServerToolsReplaceTheInheritedListOfItsAPI(t *testing.T) {
	h := newHarness(t)
	h.a.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	p := policy(func(c *domain.ModelConfig) {
		c.ServerTools = map[string][]json.RawMessage{"responses": {json.RawMessage(`{"type":"a"}`), json.RawMessage(`{"type":"b"}`)}}
		c.Fallbacks = c.Fallbacks[:1]
		c.Fallbacks[0].ServerTools = map[string][]json.RawMessage{"responses": {json.RawMessage(`{"type":"c"}`)}}
	})
	require.NoError(t, h.run(t.Context(), p, ask()).err)
	require.Len(t, h.b.request(0).ServerTools, 1)
	assert.JSONEq(t, `{"type":"c"}`, string(h.b.request(0).ServerTools[0]))
}
