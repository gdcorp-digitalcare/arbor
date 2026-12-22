package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func tools(api string, objs ...string) map[string][]json.RawMessage {
	var l []json.RawMessage
	for _, o := range objs {
		l = append(l, json.RawMessage(o))
	}
	return map[string][]json.RawMessage{api: l}
}

// A layer that sets an API's list replaces the lower layers' list for that
// API whole; the other APIs' lists stay, and no layer changes the one below.
func TestModelConfig_ServerToolsMergePerAPIReplacingTheList(t *testing.T) {
	low := domain.ModelConfig{ServerTools: map[string][]json.RawMessage{
		"anthropic": {json.RawMessage(`{"type":"web_search"}`), json.RawMessage(`{"type":"web_fetch"}`)},
		"responses": {json.RawMessage(`{"type":"web_search"}`)},
	}}
	got := low.Merge(domain.ModelConfig{ServerTools: tools("anthropic", `{"type":"web_fetch","max_uses":1}`)})
	assert.Equal(t, []json.RawMessage{json.RawMessage(`{"type":"web_fetch","max_uses":1}`)}, got.ServerTools["anthropic"])
	assert.Len(t, got.ServerTools["responses"], 1)
	assert.Len(t, low.ServerTools["anthropic"], 2, "the lower layer is left as it was")
	assert.Equal(t, low.ServerTools, low.Merge(domain.ModelConfig{Model: "m"}).ServerTools, "a layer with none keeps them")
}

// A candidate takes its own API's list; none named is the default API's; a
// fallback inherits the primary's lists and still takes only its own API's.
func TestModelConfig_ServerToolsForIsTheCandidatesOwnAPI(t *testing.T) {
	all := map[string][]json.RawMessage{
		"anthropic":            {json.RawMessage(`{"type":"web_search"}`)},
		domain.DefaultModelAPI: {json.RawMessage(`{"type":"x"}`)},
	}
	assert.Equal(t, all["anthropic"], domain.ModelConfig{API: "anthropic", ServerTools: all}.ServerToolsFor())
	assert.Equal(t, all[domain.DefaultModelAPI], domain.ModelConfig{ServerTools: all}.ServerToolsFor())
	assert.Nil(t, domain.ModelConfig{API: "chat", ServerTools: all}.ServerToolsFor())

	p := domain.ModelConfig{Model: "m", API: "anthropic", ServerTools: all,
		Fallbacks: []domain.ModelConfig{{Model: "f", API: "chat"}, {Model: "g", API: "anthropic"}}}.Policy()
	require.Len(t, p.Candidates, 3)
	assert.Nil(t, p.Candidates[1].ServerToolsFor(), "an OpenAI-style fallback takes none of the Anthropic list")
	assert.Equal(t, all["anthropic"], p.Candidates[2].ServerToolsFor(), "an Anthropic fallback inherits it")
}

func TestModelConfig_ValidateServerTools(t *testing.T) {
	require.NoError(t, domain.ModelConfig{ServerTools: tools("anthropic", `{"type":"web_search","max_uses":5}`, `{"type":"web_fetch_20260209"}`)}.Validate("model"))

	field := func(c domain.ModelConfig, apis ...string) []domain.Detail {
		err := c.Validate("model", apis...)
		require.Error(t, err)
		return domain.As(err).Details
	}
	t.Run("an api the node does not serve", func(t *testing.T) {
		ds := field(domain.ModelConfig{ServerTools: tools("gemini", `{"type":"x"}`)})
		require.Len(t, ds, 1)
		assert.Equal(t, "model.server_tools.gemini", ds[0].Field)
		assert.Equal(t, "enum", ds[0].Code)
		require.NoError(t, domain.ModelConfig{ServerTools: tools("gemini", `{"type":"x"}`)}.Validate("model", "gemini"))
	})
	t.Run("an element that is not an object", func(t *testing.T) {
		for _, v := range []string{`"web_search"`, `5`, `[1]`, `null`} {
			ds := field(domain.ModelConfig{ServerTools: tools("anthropic", v)})
			require.Len(t, ds, 1, v)
			assert.Equal(t, "model.server_tools.anthropic[0]", ds[0].Field)
			assert.Equal(t, "format", ds[0].Code)
		}
	})
	t.Run("an object with no type, or one that is not a non-empty string", func(t *testing.T) {
		for _, v := range []string{`{}`, `{"max_uses":5}`, `{"type":""}`, `{"type":7}`, `{"type":null}`} {
			ds := field(domain.ModelConfig{ServerTools: tools("anthropic", `{"type":"web_search"}`, v)})
			require.Len(t, ds, 1, v)
			assert.Equal(t, "model.server_tools.anthropic[1].type", ds[0].Field)
			assert.Equal(t, "required", ds[0].Code)
		}
	})
	t.Run("a string reference", func(t *testing.T) {
		for _, v := range []string{`"${TOOL}"`, `"secret:tools/x"`} {
			ds := field(domain.ModelConfig{ServerTools: tools("anthropic", v)})
			require.Len(t, ds, 1, v)
			assert.Equal(t, "reference", ds[0].Code)
		}
	})
	t.Run("a fallback's tools are checked at its own path", func(t *testing.T) {
		ds := field(domain.ModelConfig{Model: "m", Fallbacks: []domain.ModelConfig{{Model: "f", API: "anthropic", ServerTools: tools("anthropic", `{}`)}}})
		require.Len(t, ds, 1)
		assert.Equal(t, "model.fallbacks[0].server_tools.anthropic[0].type", ds[0].Field)
	})
}

func TestServerToolName(t *testing.T) {
	for in, want := range map[string]string{
		"web_search": "web_search", "web_search_20260209": "web_search", "web_fetch_20250910": "web_fetch",
		"code_execution_20250522": "code_execution", "x_12345": "x_12345", "": "",
	} {
		assert.Equal(t, want, domain.ServerToolName(in), in)
	}
}

func modelWithTools(api string, objs ...string) *domain.ModelConfig {
	return &domain.ModelConfig{Model: "m", API: api, ServerTools: tools(api, objs...)}
}

// capability.<api>.server_tools: unset is on, false refuses every tool of
// the API, a list allows the tools it names (versionless) and refuses the
// rest; a detail names the tool and its place. The same check runs on the
// settings' shape and, with the bundle's own defaults, at a session's open.
func TestServerToolsCapability(t *testing.T) {
	settings := func(policy string) domain.AppSettings {
		s := goodSettings()
		s.Model = modelWithTools("anthropic", `{"type":"web_search_20260209"}`, `{"type":"web_fetch"}`)
		if policy != "" {
			require.NoError(t, json.Unmarshal([]byte(`{"anthropic":`+policy+`}`), &s.Capabilities))
		}
		return s
	}

	t.Run("unset is on", func(t *testing.T) {
		require.NoError(t, domain.ValidateSettingsShape(settings("")))
		assert.Empty(t, domain.ServerToolDetails(domain.Manifest{}, settings("")))
		assert.Empty(t, domain.ServerToolDetails(domain.Manifest{}, settings(`{"server_tools":true}`)))
	})
	t.Run("false refuses every tool on the api", func(t *testing.T) {
		err := domain.ValidateSettingsShape(settings(`{"server_tools":false}`))
		got := settingsCodes(t, err)
		assert.Equal(t, "refused", got["app.model.server_tools.anthropic[0]"])
		assert.Equal(t, "refused", got["app.model.server_tools.anthropic[1]"])
		assert.Contains(t, domain.As(err).Details[0].Message, "web_search")
	})
	t.Run("a list allows one and refuses another", func(t *testing.T) {
		err := domain.ValidateSettingsShape(settings(`{"server_tools":["web_search"]}`))
		got := settingsCodes(t, err)
		assert.Len(t, got, 1)
		assert.Equal(t, "refused", got["app.model.server_tools.anthropic[1]"], "web_fetch is not listed")
		assert.Contains(t, domain.As(err).Details[0].Message, "web_fetch")
	})
	t.Run("an empty list allows none", func(t *testing.T) {
		assert.Len(t, domain.ServerToolDetails(domain.Manifest{}, settings(`{"server_tools":[]}`)), 2)
	})
	t.Run("another api's capability does not reach it", func(t *testing.T) {
		s := settings("")
		s.Capabilities = map[string]domain.CapabilityPolicy{"responses": {NoServerTools: true}}
		assert.Empty(t, domain.ServerToolDetails(domain.Manifest{}, s))
	})
	t.Run("a role, an actor and a fallback are checked too", func(t *testing.T) {
		s := settings(`{"server_tools":false}`)
		s.Model = nil
		s.Models = map[string]domain.ModelConfig{"smart": *modelWithTools("anthropic", `{"type":"web_search"}`)}
		s.Actors = map[string]domain.ActorTuning{"a": {Model: &domain.ModelConfig{Fallbacks: []domain.ModelConfig{*modelWithTools("anthropic", `{"type":"web_fetch"}`)}}}}
		var fields []string
		for _, d := range domain.ServerToolDetails(domain.Manifest{}, s) {
			fields = append(fields, d.Field)
		}
		assert.ElementsMatch(t, []string{"model.smart.server_tools.anthropic[0]", "actor.a.model.fallbacks[0].server_tools.anthropic[0]"}, fields)
	})
	t.Run("the bundle's own defaults are checked at the open", func(t *testing.T) {
		m, err := domain.ParseManifest([]byte(`{"app":"care","roots":["one"],"session":{"exposed":["one"]},"agents":{"one":{"modules":{},"defaults":{"api":"anthropic","server_tools":{"anthropic":[{"type":"web_search"}]}}}}}`))
		require.NoError(t, err)
		s := goodSettings()
		require.NoError(t, json.Unmarshal([]byte(`{"anthropic":{"server_tools":false}}`), &s.Capabilities))
		ds := domain.ServerToolDetails(m, s)
		require.Len(t, ds, 1)
		assert.Equal(t, "agents.one.defaults.server_tools.anthropic[0]", ds[0].Field)
	})
}

func TestServerToolsCapabilityForms(t *testing.T) {
	var c map[string]domain.CapabilityPolicy
	require.NoError(t, json.Unmarshal([]byte(`{"anthropic":{"server_tools":["web_search"]},"arbor:http":{"hosts":["a.test"]}}`), &c))
	out, err := json.Marshal(c)
	require.NoError(t, err)
	assert.JSONEq(t, `{"anthropic":{"server_tools":["web_search"]},"arbor:http":{"hosts":["a.test"]}}`, string(out))
	require.NoError(t, json.Unmarshal([]byte(`{"anthropic":{"server_tools":false}}`), &c))
	assert.True(t, c["anthropic"].NoServerTools)

	for _, bad := range []string{`{"anthropic":{"server_tools":"all"}}`, `{"anthropic":{"server_tools":false,"hosts":[]}}`, `{"anthropic":{"server_tools":[1]}}`} {
		assert.Error(t, json.Unmarshal([]byte(bad), &c), bad)
	}
	// server_tools is an API's capability, and an API's capability is only that
	s := goodSettings()
	s.Capabilities = map[string]domain.CapabilityPolicy{"arbor:http": {NoServerTools: true}}
	assert.Equal(t, "server_tools_api_only", settingsCodes(t, domain.ValidateSettingsShape(s))["capability.arbor:http.server_tools"])
	no := false
	s.Capabilities = map[string]domain.CapabilityPolicy{"anthropic": {Allow: &no}}
	assert.Equal(t, "server_tools_only", settingsCodes(t, domain.ValidateSettingsShape(s))["capability.anthropic"])
	s.Capabilities = map[string]domain.CapabilityPolicy{"anthropic": {ServerTools: []string{"web_search_20260209"}}}
	assert.Equal(t, "format", settingsCodes(t, domain.ValidateSettingsShape(s))["capability.anthropic.server_tools[0]"])
}
