package cli

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The overlay program's verification pass (docs/2026-10-24-report-overlay-verification.md,
// task V0 of docs/2026-10-23-design-overlay.md §9): B7, the configuration's half and
// the overlay's (closed by O1's key map, moved here by O3).

// knobPath is the configuration's spelling of one setting the brief's
// scenario tunes (§3.6): the model agent front runs.
const knobPath = "actor.front.model.model"

// schemaPaths is every path catalog.SettingsSchema names, nested fields
// included.
func schemaPaths(fields []catalog.SchemaField) []string {
	var out []string
	for _, f := range fields {
		out = append(out, f.Path)
		out = append(out, schemaPaths(f.Fields)...)
	}
	return out
}

// leafKeys is every leaf of a JSON document as a dotted path, sorted.
func leafKeys(t *testing.T, v any) []string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var doc any
	require.NoError(t, json.Unmarshal(raw, &doc))
	var out []string
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		if m, ok := v.(map[string]any); ok && len(m) > 0 {
			for k, c := range m {
				p := k
				if prefix != "" {
					p = prefix + "." + k
				}
				walk(p, c)
			}
			return
		}
		out = append(out, prefix)
	}
	walk("", doc)
	sort.Strings(out)
	return out
}

// B7, docs/2026-10-23-design-overlay.md §4 (the configuration's half). A
// configuration key and its console path and its CLI flag share one
// spelling: front's model is actor.<name>.model.model in the schema
// (catalog.SettingsSchema, actor.*.model.model), is the path
// `arbor settings set` takes (settingsPath, setPath: the document it
// writes decodes to Agents["front"].Model.Model), and is the path the
// draft's review names the change by (catalog.DiffConfiguration), which
// is what the console shows as the review's row and as its editor's
// marker (web/src/features/apps/configuration/jsonLocate.ts names a field
// by its dotted JSON path, the way the server's details do). The brief's
// "three spellings" does not hold for the configuration: they agree. The
// overlay spells the same knob differently (the red half).
func TestAConfigurationKeyHasOneSpellingInTheSchemaTheCLIAndTheConsole(t *testing.T) {
	assert.Contains(t, schemaPaths(catalog.SettingsSchema(arbor.ShippedSettings())), strings.Replace(knobPath, "front", "*", 1), "the schema")

	keys, err := settingsPath(knobPath)
	require.NoError(t, err)
	doc := map[string]any{"name": "care"}
	setPath(doc, keys, "m2", false)
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	var set domain.AppSettings
	require.NoError(t, json.Unmarshal(raw, &set))
	require.NotNil(t, set.Actors["front"].Model, "the CLI's path is the configuration's: %s", raw)
	assert.Equal(t, "m2", set.Actors["front"].Model.Model)
	assert.Equal(t, []string{knobPath, "name"}, leafKeys(t, doc), "and the document it writes has that one leaf")

	changes := catalog.DiffConfiguration(nil, domain.AppSettings{App: "care"}, set)
	require.Len(t, changes, 1)
	assert.Equal(t, knobPath, changes[0].Path, "the review's row, the console's marker")

}

// B7, docs/2026-10-23-design-overlay.md §4 (the overlay's half) and §3.2 ("An overlay
// is a patch of the same document"). The overlay spells a knob as the
// configuration does: the overlay `arbor quality variant add --overlay` and
// `arbor quality probe --overlay` read (a domain.Overlay document)
// gives front's model as models.front.model, where the configuration's
// key is agents.front.model.model (green half). Worse, models.front.model
// is a configuration key too, with another meaning: the model of the
// model role front (AppSettings.Models, by role), which `arbor settings
// set models.front.model` writes. Cause: domain/overlay.go:21-25 (Overlay
// is its own record: prompts, tools, models by agent name), not a patch of
// domain.AppSettings (domain/settings.go:56-57: models by role, agents by
// name).
func TestAnOverlaySpellsAKnobAsTheConfigurationDoes(t *testing.T) {
	o := domain.Overlay{"actor.front.model.model": json.RawMessage(`"m2"`)}
	overlayKeys := leafKeys(t, o)
	require.Len(t, overlayKeys, 1)
	assert.Equal(t, knobPath, overlayKeys[0], "the overlay's key for front's model")

	// the overlay's key, set in the configuration by the CLI, is front's model
	keys, err := settingsPath(overlayKeys[0])
	require.NoError(t, err)
	doc := map[string]any{"name": "care"}
	setPath(doc, keys, "m2", false)
	raw, err := json.Marshal(doc)
	require.NoError(t, err)
	var set domain.AppSettings
	require.NoError(t, json.Unmarshal(raw, &set))
	if assert.NotNil(t, set.Actors["front"].Model, "the overlay's key %s, as configuration, names %s", overlayKeys[0], strings.TrimSpace(string(raw))) {
		assert.Equal(t, "m2", set.Actors["front"].Model.Model)
	}
	assert.Empty(t, set.Models, "and names no model role")
}
