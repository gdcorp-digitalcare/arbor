package catalog_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

const settingsGolden = "testdata/settings.schema.json"

// The generated schema is pinned: a change to the tree, or to how it becomes
// a schema, is seen in the diff of this file (go test ./catalog -run
// TestSettingsJSONSchemaGolden -update).
func TestSettingsJSONSchemaGolden(t *testing.T) {
	got := catalog.SettingsJSONSchema(shipped())
	if *updateGolden {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(settingsGolden, got, 0o644))
	}
	want, err := os.ReadFile(settingsGolden)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(got))
}

func resolveSettingsSchema(t *testing.T) *jsonschema.Resolved {
	t.Helper()
	var s jsonschema.Schema
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(shipped()), &s))
	r, err := s.Resolve(nil)
	require.NoError(t, err)
	return r
}

func validateSettings(t *testing.T, r *jsonschema.Resolved, doc string) error {
	t.Helper()
	var v any
	require.NoError(t, json.Unmarshal([]byte(doc), &v))
	return r.Validate(v)
}

func TestSettingsJSONSchemaHeader(t *testing.T) {
	var s map[string]any
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(shipped()), &s))
	assert.Equal(t, "https://json-schema.org/draft/2020-12/schema", s["$schema"])
	assert.Equal(t, "https://loa.run/arbor/settings.schema.json", s["$id"])
	assert.Equal(t, false, s["additionalProperties"], "the settings object is closed")
	assert.Equal(t, []any{"name", "role"}, s["required"])
}

// Every field the tree describes is in the schema with its description, and
// the tree's examples, defaults and enums come through.
func TestSettingsJSONSchemaCarriesTheTree(t *testing.T) {
	var root map[string]any
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(shipped()), &root))

	// walk the schema along a tree path, through $defs where a ref is met
	var find func(node map[string]any, segs []string) map[string]any
	find = func(node map[string]any, segs []string) map[string]any {
		if len(segs) == 0 {
			return node // a ref'd node keeps its own description beside the $ref
		}
		if ref, ok := node["$ref"].(string); ok {
			node = root["$defs"].(map[string]any)[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		}
		seg := segs[0]
		if strings.HasSuffix(seg, "[]") {
			seg = strings.TrimSuffix(seg, "[]")
			child := find(node, []string{seg})
			if child == nil {
				return nil
			}
			return find(child["items"].(map[string]any), segs[1:])
		}
		if seg == "*" {
			ap, _ := node["additionalProperties"].(map[string]any)
			if ap == nil {
				return nil
			}
			return find(ap, segs[1:])
		}
		props, _ := node["properties"].(map[string]any)
		child, _ := props[seg].(map[string]any)
		if child == nil {
			return nil
		}
		return find(child, segs[1:])
	}
	// a path in the tree reads "a.b[].c.*.d": split on dots, keep [] on its segment
	var check func(fields []catalog.SchemaField)
	checked := 0
	check = func(fields []catalog.SchemaField) {
		for _, f := range fields {
			// an actor's or a role's copy of a shared object (its model, lifetime,
			// guardrails) is a $ref: its own fields are checked at the first site
			if (!strings.HasPrefix(f.Path, "actor.*.") && !strings.HasPrefix(f.Path, "model.*.")) || strings.Count(f.Path, ".") < 3 {
				node := find(root, strings.Split(f.Path, "."))
				if assert.NotNil(t, node, "schema has no node for %s", f.Path) {
					checked++
					assert.Equal(t, orNil(f.Description), node["description"], f.Path)
					if len(f.Enum) > 0 && f.Type == catalog.SchemaEnum {
						assert.ElementsMatch(t, toAny(f.Enum), node["enum"], f.Path)
					}
				}
			}
			check(f.Fields)
		}
	}
	check(catalog.SettingsSchema(shipped()))
	assert.Greater(t, checked, 80)

	props := root["properties"].(map[string]any)
	name := props["name"].(map[string]any)
	assert.Equal(t, "the app's name (the record's, never a document's)", name["description"])
	assert.Equal(t, []any{"support-bot"}, name["examples"])
	assert.Equal(t, []any{map[string]any{
		"customer": []any{"customer", "anonymous"},
		"dm":       []any{map[string]any{"attrs": map[string]any{"groups": "rpg-dm"}}},
	}}, props["role"].(map[string]any)["examples"], "a JSON example is parsed")
	budget := props["app"].(map[string]any)["properties"].(map[string]any)["budget"].(map[string]any)["properties"].(map[string]any)
	assert.EqualValues(t, 80, budget["soft_pct"].(map[string]any)["default"], "a numeric default is a number")
	assert.Equal(t, []any{"finish", "refuse"}, budget["on_exhausted"].(map[string]any)["enum"])
	assert.Equal(t, "finish", budget["on_exhausted"].(map[string]any)["default"])
	assert.Equal(t, "number", budget["conserve_child_fraction"].(map[string]any)["type"])
	admit := props["role"].(map[string]any)["additionalProperties"].(map[string]any)["items"].(map[string]any)["oneOf"].([]any)[0].(map[string]any)
	assert.Equal(t, `^[a-z][a-z0-9_-]{0,31}$`, admit["pattern"])
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

func orNil(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// The secret marker sits on exactly what domain.RedactSettings hides: a model
// config's api_key, and the values of its headers; an endpoint's credential
// and headers; and on a component's credential, a repository's auth, which
// is a reference only: a literal is refused where a document is written
// (SettingsWalk.SectionDetails), so none is ever stored or shown.
func TestSettingsJSONSchemaMarksWhatRedactionHides(t *testing.T) {
	var root map[string]any
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(shipped()), &root))
	var marked []string
	var walk func(path string, node any)
	walk = func(path string, node any) {
		m, ok := node.(map[string]any)
		if !ok {
			return
		}
		if m[catalog.SecretMarker] == true {
			marked = append(marked, path)
		}
		if props, ok := m["properties"].(map[string]any); ok {
			for name, p := range props {
				walk(path+"."+name, p)
			}
		}
		walk(path+"[]", m["items"])
		walk(path+".*", m["additionalProperties"])
	}
	walk("", root)
	for name, def := range root["$defs"].(map[string]any) {
		walk("$defs."+name, def)
	}
	sort.Strings(marked)
	assert.Equal(t, []string{"$defs.ModelConfig.api_key", "$defs.ModelConfig.headers",
		".coding.repo.*.auth", ".http.*.credential", ".http.*.headers"}, marked)

	// and redaction does change those, and only them
	secret := "sk-literal"
	m := domain.ModelConfig{Model: "m", APIKey: secret, Headers: map[string]string{"x": "literal"}}
	red := domain.RedactSettings(domain.AppSettings{AppWideSettings: domain.AppWideSettings{Model: &m}}).Model
	assert.Empty(t, red.APIKey)
	assert.Equal(t, domain.Redacted, red.Headers["x"])
	assert.Equal(t, "m", red.Model)
	h := domain.RedactSettings(domain.AppSettings{HTTP: map[string]domain.HTTPEndpointSettings{
		"billing": {URL: "https://b.example", Credential: secret, Headers: map[string]string{"x": "literal"}}}}).HTTP["billing"]
	assert.Equal(t, domain.Redacted, h.Credential)
	assert.Equal(t, domain.Redacted, h.Headers["x"])
	assert.Equal(t, "https://b.example", h.URL)
	lit := domain.AppSettings{}.WithSection("coding", json.RawMessage(`{"repo":{"app":{"url":"https://git.example/app.git","auth":"`+secret+`"},"ref":{"url":"x","auth":"secret:github-token"}}}`))
	ds := shipped().SectionDetails(lit)
	require.Len(t, ds, 1, "a literal credential is refused, a reference is not: %v", ds)
	assert.Equal(t, "coding.repo.app.auth", ds[0].Field)
	assert.Equal(t, "format.secret_ref", ds[0].Code)
}

// The tree calls a float "string" (its vocabulary has none): every float in the
// struct must be a number in the schema.
func TestSettingsJSONSchemaFloatsAreNumbers(t *testing.T) {
	floats := map[string]bool{}
	var walk func(typ reflect.Type, seen map[reflect.Type]bool)
	walk = func(typ reflect.Type, seen map[reflect.Type]bool) {
		for typ.Kind() == reflect.Ptr || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		for i := 0; i < typ.NumField(); i++ {
			f := typ.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || name == "-" {
				continue
			}
			ft := f.Type
			for ft.Kind() == reflect.Ptr {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Float32 || ft.Kind() == reflect.Float64 {
				floats[name] = true
			}
			walk(f.Type, seen)
		}
	}
	walk(reflect.TypeOf(domain.AppSettings{}), map[reflect.Type]bool{})
	// the sections of the modules shipped with the node are in the schema too (coding.workspace.host.cpus)
	walk(reflect.TypeOf(codingmod.Config{}), map[reflect.Type]bool{})
	require.NotEmpty(t, floats)

	var root map[string]any
	require.NoError(t, json.Unmarshal(catalog.SettingsJSONSchema(shipped()), &root))
	numbers := map[string]bool{}
	var scan func(node any)
	scan = func(node any) {
		m, ok := node.(map[string]any)
		if !ok {
			return
		}
		if props, ok := m["properties"].(map[string]any); ok {
			for name, p := range props {
				if pm, ok := p.(map[string]any); ok && pm["type"] == "number" {
					numbers[name] = true
				}
				scan(p)
			}
		}
		scan(m["items"])
		scan(m["additionalProperties"])
	}
	scan(root)
	for _, d := range root["$defs"].(map[string]any) {
		scan(d)
	}
	assert.Equal(t, floats, numbers)
}

// The seeds' and the examples' settings are valid against the schema, and so
// is a configuration that exercises the shapes no seed does.
func TestSettingsJSONSchemaAcceptsTheShippedSettings(t *testing.T) {
	r := resolveSettingsSchema(t)
	var files []string
	for _, pat := range []string{"../examples/seed/*/settings.yaml", "../examples/settings/*.yaml"} {
		m, err := filepath.Glob(pat)
		require.NoError(t, err)
		files = append(files, m...)
	}
	require.Greater(t, len(files), 10)
	for _, f := range files {
		raw, err := os.ReadFile(f)
		require.NoError(t, err)
		var doc any
		require.NoError(t, yaml.Unmarshal(raw, &doc), f)
		js, err := json.Marshal(doc)
		require.NoError(t, err, f)
		var v any
		require.NoError(t, json.Unmarshal(js, &v))
		assert.NoError(t, r.Validate(v), f)
	}
}

func TestSettingsJSONSchemaValidatesShapes(t *testing.T) {
	r := resolveSettingsSchema(t)
	good := `{
	  "name": "x", "role": {"customer": ["customer", "anonymous"], "dm": [{"audience": "employee", "attrs": {"groups": "rpg-dm"}}], "player": ["anonymous", "player"]},
	  "var": {"A": "b"},
	  "app": {
	    "lifetime": {"max": "2h", "idle": 1800000, "onCrash": "retry"},
	    "budget": {"session_micros": 100000, "on_exhausted": "refuse", "conserve_child_fraction": 0.25},
	    "caps": [{"counter": "steps", "scope": "session", "thresholds": [{"at": 50, "action": "stop"}]}],
	    "model": {"model": "m", "api": "chat", "api_key": "${KEY}", "temperature": 0.2, "headers": {"h": "v"},
	       "price": {"input": 0, "output": 0, "cache_read": 0, "cache_write": 0},
	       "fallbacks": [{"model": "n", "fallbacks": [{"model": "o"}]}]},
	    "guardrails": {"per_turn_cap": {"*": 3}, "cycles": {"max_period": 4}},
	    "supervisor": {"mode": "heal"}, "loop": {"interim_text": "drop"},
	    "artifacts": {"sheet": {"max_bytes": 65536}},
	    "retention": {"archive_after": "24h", "purge_after": "never"}
	  },
	  "model": {"fast": {"model": "f", "options": {"responses": {"anything": [1, {"x": true}]}}}},
	  "actor": {"front": {"lifetime": {"max": "1h"}, "model": {"model": "z"}, "guardrails": {"rules": [{"match": "*", "action": "warn"}]}, "tools": {"lookup": true}}},
	  "capability": {"arbor:http": {"hosts": ["billing.example"]}, "arbor:memory": false, "arbor:node": {"scopes": ["admin:read"], "apps": ["self"]}},
	  "prompt": {"welcome": "store:welcome@stable", "style": {"text": "Be brief."}, "rules": "file:prompts/rules.md"},
	  "tool": {"lookup": {"name": "find_order", "description": "Finds an order.", "params": {"order": {"description": "its id"}}}},
	  "version": 3
	}`
	require.NoError(t, validateSettings(t, r, good))

	bad := map[string]string{
		"unknown top-level key":      `{"name":"x","role":{"u":["a"]},"budjet":{}}`,
		"an app-wide key at the top": `{"name":"x","role":{"u":["a"]},"budget":{}}`,
		"no name":                    `{"role":{"u":["a"]}}`,
		"no role":                    `{"name":"x"}`,
		"old attr admit":             `{"name":"x","role":{"u":[{"attr":"g","value":"v"}]}}`,
		"empty admit object":         `{"name":"x","role":{"u":[{}]}}`,
		"bad audience id":            `{"name":"x","role":{"u":["Customer"]}}`,
		"bad enum":                   `{"name":"x","role":{"u":["a"]},"app":{"budget":{"on_exhausted":"explode"}}}`,
		"unknown nested key":         `{"name":"x","role":{"u":["a"]},"app":{"model":{"mdoel":"m"}}}`,
		"unknown key in fallback":    `{"name":"x","role":{"u":["a"]},"app":{"model":{"fallbacks":[{"bogus":1}]}}}`,
		"string for a number":        `{"name":"x","role":{"u":["a"]},"app":{"budget":{"session_micros":"lots"}}}`,
		"temperature out of range":   `{"name":"x","role":{"u":["a"]},"app":{"model":{"temperature":3}}}`,
		"a gateway":                  `{"name":"x","role":{"u":["a"]},"gateway":{"f":{"kind":"http"}}}`,
		"capability not a policy":    `{"name":"x","role":{"u":["a"]},"capability":{"arbor:http":"yes"}}`,
		"node policy bad scope":      `{"name":"x","role":{"u":["a"]},"capability":{"arbor:node":{"scopes":["root"],"apps":["self"]}}}`,
		"node policy no scopes":      `{"name":"x","role":{"u":["a"]},"capability":{"arbor:node":{"apps":["self"]}}}`,
		"var not a string":           `{"name":"x","role":{"u":["a"]},"var":{"A":1}}`,
		"prompt not a value":         `{"name":"x","role":{"u":["a"]},"prompt":{"style":{"txt":"x"}}}`,
		"prompt a bare tag":          `{"name":"x","role":{"u":["a"]},"prompt":{"style":"stable"}}`,
		"actor tool not a bool":      `{"name":"x","role":{"u":["a"]},"actor":{"front":{"tools":{"lookup":"yes"}}}}`,
		"tool unknown key":           `{"name":"x","role":{"u":["a"]},"tool":{"lookup":{"text":"x"}}}`,
	}
	for name, doc := range bad {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, validateSettings(t, r, doc))
		})
	}
}
