package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

const treeManifest = `{
  "app": "care",
  "roots": ["front"],
  "agents": {"front": {"instructions": "hi"}},
  "vars": {"TONE": {"type": "string", "default": "warm"}, "FRONT": {"type": "string", "required": true}},
  "models": {"fast": {"description": "quick"}},
  "prompts": [{"id": "style", "source": "store", "ref": "stable"}, {"id": "welcome", "source": "file"}],
  "http": {"billing": {"url": "https://billing.example/api", "timeout": "15s"}},
  "imports": ["arbor:http"]
}`

func treeOf(t *testing.T, settings, pending string) []catalog.ConfigNode {
	t.Helper()
	var m domain.Manifest
	require.NoError(t, json.Unmarshal([]byte(treeManifest), &m))
	in := catalog.ConfigTreeInput{Manifest: m, Settings: json.RawMessage(settings)}
	if pending != "" {
		in.Pending = json.RawMessage(pending)
	}
	return catalog.ConfigurationTree(in)
}

func findNode(nodes []catalog.ConfigNode, key string) (catalog.ConfigNode, bool) {
	for _, n := range nodes {
		if n.Key == key {
			return n, true
		}
		if f, ok := findNode(n.Fields, key); ok {
			return f, true
		}
	}
	return catalog.ConfigNode{}, false
}

func leaf(t *testing.T, nodes []catalog.ConfigNode, key string) catalog.ConfigNode {
	t.Helper()
	n, ok := findNode(nodes, key)
	require.True(t, ok, "no node %s", key)
	require.Nil(t, n.Fields, "%s is a leaf", key)
	return n
}

const treeSettings = `{"var":{"FRONT":"hello"},"actor":{"front":{"model":{"model":"m1"}}},"app":{"budget":{"soft_pct":70}},"capability":{"arbor:http":false}}`

// Every key of the schema, instantiated over the configuration: the
// bundle's default or else the schema's, what the configuration sets, what
// runs, and the key's home inherited from the field above it.
func TestConfigurationTreeGivesEachKeyItsValuesAndHome(t *testing.T) {
	tree := treeOf(t, treeSettings, "")
	for _, c := range []struct {
		key, def, override, effective string
		home                          catalog.SettingsHome
	}{
		{"var.TONE", `"warm"`, `null`, `"warm"`, catalog.HomeAny},
		{"var.FRONT", `null`, `"hello"`, `"hello"`, catalog.HomeAny},
		{"actor.front.model.model", `null`, `"m1"`, `"m1"`, catalog.HomeEnvironment},
		{"actor.front.lifetime.max", `null`, `null`, `null`, catalog.HomeAny},
		{"app.budget.soft_pct", `80`, `70`, `70`, catalog.HomeAny},
		{"app.budget.wrap_pct", `95`, `null`, `95`, catalog.HomeAny},
		{"app.loop.interim_text", `"reply"`, `null`, `"reply"`, catalog.HomeAny},
		{"prompt.style", `"store:style@stable"`, `null`, `"store:style@stable"`, catalog.HomeAny},
		{"prompt.welcome", `"file:prompts/welcome.md"`, `null`, `"file:prompts/welcome.md"`, catalog.HomeAny},
		{"http.billing.url", `"https://billing.example/api"`, `null`, `"https://billing.example/api"`, catalog.HomeEnvironment},
		{"http.billing.timeout", `"15s"`, `null`, `"15s"`, catalog.HomeAny},
		{"capability.arbor:http", `null`, `false`, `false`, catalog.HomeEnvironment},
		{"model.fast.model", `null`, `null`, `null`, catalog.HomeEnvironment},
	} {
		n := leaf(t, tree, c.key)
		assert.JSONEq(t, c.def, string(n.Default), "%s default", c.key)
		assert.JSONEq(t, c.override, string(n.Override), "%s override", c.key)
		assert.JSONEq(t, c.effective, string(n.Effective), "%s effective", c.key)
		assert.Equal(t, c.home, n.Home, "%s home", c.key)
		assert.False(t, n.Changed, "%s: not a draft", c.key)
	}
	front, ok := findNode(tree, "actor.front")
	require.True(t, ok)
	assert.Equal(t, "actor.*", front.Path)
	assert.Equal(t, catalog.SchemaObject, front.Type)
	_, ok = findNode(tree, "name")
	assert.False(t, ok, "the record's bookkeeping is not a key")
	sched, ok := findNode(tree, "schedule")
	require.True(t, ok)
	assert.NotNil(t, sched.Fields, "a map with no entries is still a map")
	assert.Empty(t, sched.Fields)
}

// A draft's tree carries pending beside effective on the keys the draft
// changes, null for a key it removes, and nothing on the others.
func TestConfigurationTreeMarksWhatTheDraftChanges(t *testing.T) {
	pending := `{"var":{"FRONT":"yo","TONE":"terse"},"actor":{"front":{"model":{"model":"m1"}}},"capability":{"arbor:http":false}}`
	tree := treeOf(t, treeSettings, pending)
	front := leaf(t, tree, "var.FRONT")
	assert.True(t, front.Changed)
	assert.JSONEq(t, `"yo"`, string(front.Pending))
	assert.JSONEq(t, `"hello"`, string(front.Effective))
	tone := leaf(t, tree, "var.TONE")
	assert.True(t, tone.Changed)
	assert.JSONEq(t, `"terse"`, string(tone.Pending))
	soft := leaf(t, tree, "app.budget.soft_pct")
	assert.True(t, soft.Changed, "the draft removes it")
	assert.JSONEq(t, `null`, string(soft.Pending))
	model := leaf(t, tree, "actor.front.model.model")
	assert.False(t, model.Changed)
	assert.Nil(t, model.Pending)
}

// The changes between two configurations by key, each added, removed or
// changed, with both values.
func TestConfigurationChangesNamesTheKind(t *testing.T) {
	from := domain.AppSettings{Vars: map[string]string{"A": "1", "B": "2"}}
	to := domain.AppSettings{Vars: map[string]string{"B": "3", "C": "4"}}
	got := catalog.ConfigurationChanges(from, to)
	assert.Equal(t, []catalog.ConfigChange{
		{Key: "var.A", Change: catalog.ChangeRemoved, From: "1", To: nil},
		{Key: "var.B", Change: catalog.ChangeChanged, From: "2", To: "3"},
		{Key: "var.C", Change: catalog.ChangeAdded, From: nil, To: "4"},
	}, got)
	assert.Empty(t, catalog.ConfigurationChanges(to, to))
}
