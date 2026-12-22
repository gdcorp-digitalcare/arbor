package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func opts(api string, kv ...any) map[string]map[string]json.RawMessage {
	m := map[string]json.RawMessage{}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = json.RawMessage(kv[i+1].(string))
	}
	return map[string]map[string]json.RawMessage{api: m}
}

// Options merge per API, then key by key, the later layer winning; a layer
// never changes the maps of the layers below it.
func TestModelConfig_OptionsMergePerAPIThenKeyByKey(t *testing.T) {
	low := domain.ModelConfig{Options: map[string]map[string]json.RawMessage{
		"anthropic": {"thinking": json.RawMessage(`1`), "metadata": json.RawMessage(`1`)},
		"responses": {"store": json.RawMessage(`true`)},
	}}
	got := low.Merge(domain.ModelConfig{Options: map[string]map[string]json.RawMessage{
		"anthropic": {"metadata": json.RawMessage(`2`)},
		"chat":      {"seed": json.RawMessage(`7`)},
	}})
	assert.Equal(t, map[string]map[string]json.RawMessage{
		"anthropic": {"thinking": json.RawMessage(`1`), "metadata": json.RawMessage(`2`)},
		"responses": {"store": json.RawMessage(`true`)},
		"chat":      {"seed": json.RawMessage(`7`)},
	}, got.Options)
	assert.JSONEq(t, `1`, string(low.Options["anthropic"]["metadata"]), "the lower layer is left as it was")
	assert.Equal(t, low.Options, low.Merge(domain.ModelConfig{Model: "m"}).Options, "a layer with no options keeps them")
}

// A candidate takes its own API's entry; none named is the default API's.
func TestModelConfig_OptionsForIsTheCandidatesOwnAPI(t *testing.T) {
	all := map[string]map[string]json.RawMessage{
		"anthropic":            {"a": json.RawMessage(`1`)},
		domain.DefaultModelAPI: {"d": json.RawMessage(`2`)},
	}
	assert.Equal(t, all["anthropic"], domain.ModelConfig{API: "anthropic", Options: all}.OptionsFor())
	assert.Equal(t, all[domain.DefaultModelAPI], domain.ModelConfig{Options: all}.OptionsFor(), "no api: the default's")
	assert.Nil(t, domain.ModelConfig{API: "chat", Options: all}.OptionsFor())
}

// The options check: an API the node serves, no field the provider builds
// itself, no string reference. A value's shape is the API's to judge.
func TestModelConfig_ValidateOptions(t *testing.T) {
	ok := domain.ModelConfig{Options: map[string]map[string]json.RawMessage{
		"anthropic": {"thinking": json.RawMessage(`{"type":"adaptive"}`), "metadata": json.RawMessage(`"free text"`), "top_k": json.RawMessage(`5`)},
		"responses": {"include": json.RawMessage(`["x"]`)},
		"chat":      {"seed": json.RawMessage(`7`)},
	}}
	require.NoError(t, ok.Validate("model"))

	field := func(c domain.ModelConfig, apis ...string) []domain.Detail {
		err := c.Validate("model", apis...)
		require.Error(t, err)
		require.True(t, domain.HasCode(err, "req.invalid"))
		return domain.As(err).Details
	}

	t.Run("an api the node does not serve", func(t *testing.T) {
		ds := field(domain.ModelConfig{Options: opts("gemini", "a", `1`)})
		require.Len(t, ds, 1)
		assert.Equal(t, "model.options.gemini", ds[0].Field)
		assert.Equal(t, "enum", ds[0].Code)
		// a registered API is served
		require.NoError(t, domain.ModelConfig{Options: opts("gemini", "a", `1`)}.Validate("model", "gemini", "chat"))
	})
	t.Run("the old flat form is an api that does not exist", func(t *testing.T) {
		var c domain.ModelConfig
		require.Error(t, json.Unmarshal([]byte(`{"options":{"seed":7}}`), &c), "a flat value is not a map of fields")
	})
	t.Run("a field the provider builds itself", func(t *testing.T) {
		for _, k := range domain.ModelOptionsReserved() {
			ds := field(domain.ModelConfig{Options: opts("anthropic", k, `"x"`)})
			require.Len(t, ds, 1, k)
			assert.Equal(t, "model.options.anthropic."+k, ds[0].Field)
			assert.Equal(t, "reserved", ds[0].Code)
		}
		assert.ElementsMatch(t, []string{"model", "messages", "system", "tools", "tool_choice", "stream", "input", "instructions"}, domain.ModelOptionsReserved())
	})
	t.Run("a string reference", func(t *testing.T) {
		for _, v := range []string{`"${TOKEN}"`, `"secret:billing/key"`, `"  ${X}"`} {
			ds := field(domain.ModelConfig{Options: opts("responses", "user", v)})
			require.Len(t, ds, 1, v)
			assert.Equal(t, "model.options.responses.user", ds[0].Field)
			assert.Equal(t, "reference", ds[0].Code)
		}
		// only the top of a value is read: a reference-looking string deeper in it, or a plain string, passes
		require.NoError(t, domain.ModelConfig{Options: opts("responses", "metadata", `{"k":"${not resolved}"}`, "user", `"alice"`)}.Validate("model"))
	})
	t.Run("a fallback's options are checked at its own path", func(t *testing.T) {
		ds := field(domain.ModelConfig{Model: "m", Fallbacks: []domain.ModelConfig{{Model: "f", API: "chat", Options: opts("chat", "stream", `true`)}}})
		require.Len(t, ds, 1)
		assert.Equal(t, "model.fallbacks[0].options.chat.stream", ds[0].Field)
	})
}
