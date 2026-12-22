package catalog_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

type gadget struct {
	URL   string            `json:"url,omitempty" arbor:"scope=env"`
	Auth  string            `json:"auth,omitempty" arbor:"scope=env,secret"`
	Check map[string]string `json:"check,omitempty" arbor:"scope=env|actor"`
	Note  string            `json:"note,omitempty" arbor:""`
}

func gadgetSection() catalog.Section {
	return catalog.Section{Section: "gadget", Tag: "live", Zero: &gadget{}, Docs: map[string]domain.SettingsDoc{
		"gadget":       {Description: "the gadget"},
		"gadget.url":   {Description: "where it is", Example: "https://g"},
		"gadget.auth":  {Description: "its credential"},
		"gadget.check": {Description: "a check by language", Example: `{"go":"gofmt -l"}`},
		"gadget.note":  {Description: "a note", Default: "none"},
	}}
}

// The catalog composes a component's section into the one tree, the JSON
// Schema and the documents' checks: its words from its Docs (an actor's
// override taking the key's), its policy from its tags.
func TestASectionComposesIntoTheSchema(t *testing.T) {
	w, err := catalog.ComposeSettings(gadgetSection())
	require.NoError(t, err)
	idx := map[string]catalog.SchemaField{}
	var walk func([]catalog.SchemaField)
	walk = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			idx[f.Path] = f
			walk(f.Fields)
		}
	}
	walk(catalog.SettingsSchema(w))
	assert.Equal(t, "where it is", idx["gadget.url"].Description)
	assert.Equal(t, catalog.HomeEnvironment, idx["gadget.url"].Home)
	assert.True(t, idx["gadget.url"].Live)
	assert.Equal(t, catalog.SchemaSecretRef, idx["gadget.auth"].Type)
	assert.Equal(t, "a check by language", idx["actor.*.gadget.check"].Description)
	assert.Equal(t, domain.Scopes{domain.LevelEnv, domain.LevelActor}, idx["actor.*.gadget.check"].Scopes)
	_, ok := idx["actor.*.gadget.url"]
	assert.False(t, ok, "an actor overrides only what the section tags actor")
	for _, f := range catalog.SettingsSchema(nil) {
		assert.NotEqual(t, "gadget", f.Path, "the kernel's tree has no component's section")
	}

	var schema map[string]any
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(w), &schema))
	props := schema["properties"].(map[string]any)
	g, ok := props["gadget"].(map[string]any)
	require.True(t, ok, "the JSON Schema has the section")
	gp := g["properties"].(map[string]any)
	assert.Equal(t, true, gp["auth"].(map[string]any)[catalog.SecretMarker])

	err = catalog.CheckDefaultsDoc(w, json.RawMessage(`{"gadget":{"url":"https://g","note":"n"}}`))
	require.Error(t, err)
	assert.Equal(t, "gadget.url", domain.As(err).Details[0].Field)
	assert.NoError(t, catalog.CheckDefaultsDoc(w, json.RawMessage(`{"gadget":{"note":"n"}}`)))
	assert.NoError(t, catalog.CheckSettingsDocScopes(w, catalog.SettingsEnvironment, json.RawMessage(`{"gadget":{"url":"https://g"},"actor":{"front":{"gadget":{"check":{"go":"vet"}}}}}`)))
}

// A section with a path its Docs leave undescribed, or with an untagged
// field, never composes: the node does not build.
func TestComposeSettingsRefusesAnUndescribedSection(t *testing.T) {
	s := gadgetSection()
	delete(s.Docs, "gadget.note")
	_, err := catalog.ComposeSettings(s)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, domain.As(err).Details[0].Message, "gadget.note")
}
