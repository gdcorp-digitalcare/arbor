package usecase_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
)

var updateReferenceGolden = flag.Bool("update", false, "rewrite the golden files")

func referenceFields(doc usecase.ConfigurationReferenceDoc) map[string]usecase.ReferenceField {
	out := map[string]usecase.ReferenceField{}
	for _, g := range doc.Groups {
		for _, s := range g.Sections {
			for _, f := range s.Fields {
				out[f.Path] = f
			}
		}
	}
	return out
}

func TestConfigurationReferenceGroupsAsThePageDid(t *testing.T) {
	doc := shippedReference()

	type sec struct{ group, key string }
	var got []sec
	for _, g := range doc.Groups {
		for _, s := range g.Sections {
			got = append(got, sec{g.Title, s.Key})
			assert.NotEmpty(t, s.Title, s.Key)
			assert.NotEmpty(t, s.Sentence, s.Key)
			assert.NotEmpty(t, s.Fields, s.Key)
		}
	}
	assert.Equal(t, []sec{
		{"Access", "role"}, {"Access", "capability"}, {"Access", "http"}, {"Access", "coding"},
		{"Behavior", "var"}, {"Behavior", "app.model"}, {"Behavior", "model"}, {"Behavior", "prompt"}, {"Behavior", "tool"},
		{"Behavior", "actor"}, {"Behavior", "app.guardrails"}, {"Behavior", "app.supervisor"}, {"Behavior", "app.loop"},
		{"Behavior", "app.tools"}, {"Behavior", "schedule"},
		{"Limits and ends", "app.budget"}, {"Limits and ends", "app.caps"}, {"Limits and ends", "app.steps"}, {"Limits and ends", "app.lifetime"},
		{"Limits and ends", "app.retention"}, {"Limits and ends", "app.artifacts"},
	}, got)

	assert.Equal(t, "Who holds each participant role the code declares: audiences your authenticator produces, or attributes it exposes. A caller opens a session at a root when this puts them in a role the root admits.", doc.Groups[0].Sections[0].Sentence)
	assert.Equal(t, "Model roles", doc.Groups[1].Sections[2].Title)
}

// Every field of the tree is in the reference, once, except the record's own
// and the app object itself (its fields are sections of their own).
func TestConfigurationReferenceHoldsEveryField(t *testing.T) {
	fields := referenceFields(shippedReference())

	var want []string
	var walk func(fs []catalog.SchemaField)
	walk = func(fs []catalog.SchemaField) {
		for _, f := range fs {
			want = append(want, f.Path)
			walk(f.Fields)
		}
	}
	for _, f := range catalog.SettingsSchema(shippedWalk()) {
		switch f.Path {
		case "name", "version", "updated_at":
			continue
		case "app":
			walk(f.Fields)
			continue
		}
		walk([]catalog.SchemaField{f})
	}
	assert.Len(t, fields, len(want), "no field twice, none dropped")
	for _, p := range want {
		assert.Contains(t, fields, p)
	}
}

func TestConfigurationReferenceFieldRows(t *testing.T) {
	fields := referenceFields(shippedReference())

	overlap := fields["schedule.*.overlap"]
	assert.Equal(t, "enum", overlap.Type)
	assert.False(t, overlap.Required, "skip by default")
	assert.Equal(t, []string{"skip", "allow"}, overlap.Enum)
	assert.NotEmpty(t, overlap.Description)
	assert.False(t, overlap.Secret)
	_, gateway := fields["gateway.*.kind"]
	assert.False(t, gateway, "no gateway in the configuration")

	soft := fields["app.budget.soft_pct"]
	assert.Equal(t, "integer", soft.Type)
	assert.Equal(t, "80", soft.Default)

	assert.Equal(t, "24h", fields["app.retention.archive_after"].Example)
	assert.Equal(t, "boolean", fields["app.guardrails.pin_signatures"].Type)
	assert.Equal(t, "duration", fields["app.lifetime.max"].Type)

	key := fields["app.model.api_key"]
	assert.True(t, key.Secret)
	assert.Equal(t, "string", key.Type)
	assert.True(t, fields["model.*.headers"].Secret, "the values of headers are credentials")
	assert.True(t, fields["actor.*.model.api_key"].Secret)
	assert.False(t, fields["app.model.model"].Secret)
}

// The wire form is the contract the console and an agent read.
func TestConfigurationReferenceWire(t *testing.T) {
	raw, err := json.Marshal(shippedReference())
	require.NoError(t, err)
	var doc struct {
		Groups []struct {
			Title    string `json:"title"`
			Sections []struct {
				Key      string `json:"key"`
				Title    string `json:"title"`
				Sentence string `json:"sentence"`
				Fields   []map[string]any
			} `json:"sections"`
		} `json:"groups"`
	}
	require.NoError(t, json.Unmarshal(raw, &doc))
	require.Len(t, doc.Groups, 3)
	f := doc.Groups[0].Sections[1].Fields[0]
	for _, k := range []string{"path", "type", "required", "description", "example", "default", "secret"} {
		assert.Contains(t, f, k)
	}
}

// The reference is pinned: a change to the schema tree or to the sections is
// seen in this file's diff (go test ./usecase -run TestConfigurationReferenceGolden -update).
func TestConfigurationReferenceGolden(t *testing.T) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	require.NoError(t, enc.Encode(shippedReference()))
	const golden = "testdata/configuration_reference.json"
	if *updateReferenceGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(golden, buf.Bytes(), 0o644))
	}
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, string(want), buf.String())
}

// shippedWalk is the configuration's walk of a node with the modules Arbor
// ships: the kernel's sections and the coding module's.
func shippedWalk() *domain.SettingsWalk {
	w, err := catalog.ComposeSettings(*codingmod.SettingsFace())
	if err != nil {
		panic(err)
	}
	return w
}

// shippedReference is the reference of a node with the modules Arbor ships.
func shippedReference() usecase.ConfigurationReferenceDoc {
	return usecase.ConfigurationReference{Settings: shippedWalk()}.Do()
}
