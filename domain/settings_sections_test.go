package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// widget is a component's section as a test declares one: a binding key, a
// credential, a key an actor may override, an ordinary one.
type widget struct {
	Endpoint string            `json:"endpoint,omitempty" arbor:"scope=env"`
	Token    string            `json:"token,omitempty" arbor:"scope=env,secret"`
	Limits   map[string]int    `json:"limits,omitempty" arbor:"scope=env|actor"`
	Mode     string            `json:"mode,omitempty" arbor:""`
	Labels   map[string]string `json:"labels,omitempty" arbor:"scope=app|actor|session"`
}

// SettingsDetails is the section's own check: a mode is fast or slow.
func (w *widget) SettingsDetails() []domain.Detail {
	if w.Mode != "" && w.Mode != "fast" && w.Mode != "slow" {
		return []domain.Detail{domain.FieldDetail("mode", "enum", "mode is fast or slow")}
	}
	return nil
}

func widgetSection() domain.SettingsSection {
	return domain.SettingsSection{Section: "widget", Tag: "live", Zero: &widget{}, Docs: map[string]domain.SettingsDoc{
		"widget":          {Description: "the widget's configuration"},
		"widget.endpoint": {Description: "where the widget is"},
		"widget.token":    {Description: "the widget's credential, a reference"},
		"widget.limits":   {Description: "limits by name"},
		"widget.mode":     {Description: "fast or slow", Enum: []string{"fast", "slow"}},
		"widget.labels":   {Description: "labels by name"},
	}}
}

func composeWidget(t *testing.T) *domain.SettingsWalk {
	t.Helper()
	w, err := domain.ComposeSettings(widgetSection())
	require.NoError(t, err)
	return w
}

// A component's section composes beside the kernel's: KeyPolicy answers its
// keys from its tags, the section's own facts inherited, and the keys it tags
// actor are an actor's too (actor.<name>.<section>.<path>); the kernel's walk
// alone knows none of them.
func TestComposeSettingsAddsASection(t *testing.T) {
	w := composeWidget(t)
	env, app, actor, session := domain.LevelEnv, domain.LevelApp, domain.LevelActor, domain.LevelSession
	cases := map[string]domain.Policy{
		"widget":                          {Scopes: scopes(app), Live: true},
		"widget.endpoint":                 {Scopes: scopes(env), Live: true},
		"widget.token":                    {Scopes: scopes(env), Live: true, Secret: true},
		"widget.limits.burst":             {Scopes: scopes(env, actor), Live: true},
		"widget.mode":                     {Scopes: scopes(app), Live: true},
		"widget.labels.x":                 {Scopes: scopes(app, actor, session), Live: true},
		"actor.front.widget":              {Scopes: scopes(app, actor), Live: true},
		"actor.front.widget.limits.burst": {Scopes: scopes(env, actor), Live: true},
		"actor.front.widget.labels.x":     {Scopes: scopes(app, actor), Live: true},
		"app.budget.soft_pct":             {Scopes: scopes(app)},
	}
	for key, want := range cases {
		got, ok := w.KeyPolicy(key)
		if assert.True(t, ok, key) {
			assert.Equal(t, want, got, key)
		}
	}
	for _, key := range []string{"actor.front.widget.endpoint", "actor.front.widget.mode", "widget.nope"} {
		_, ok := w.KeyPolicy(key)
		assert.False(t, ok, "%s: no such key", key)
	}
	_, ok := domain.KernelSettings().KeyPolicy("widget.mode")
	assert.False(t, ok, "the kernel's walk knows no component's section")
	var nilWalk *domain.SettingsWalk
	_, ok = nilWalk.KeyPolicy("app.budget.soft_pct")
	assert.True(t, ok, "a nil walk is the kernel's")

	sec, ok := w.Section("widget")
	require.True(t, ok)
	assert.Equal(t, "widget", sec.Section)
	names := []string{}
	for _, f := range w.Fields() {
		names = append(names, f.Name)
	}
	assert.Equal(t, "widget", names[len(names)-1], "a section comes after the kernel's fields")
}

// A section is refused when its struct has a field with no arbor tag, when a
// path it has is not described or its docs describe a path it has not, when
// its name is malformed or taken, or when Zero is not a pointer to a struct.
func TestComposeSettingsRefusesAMalformedSection(t *testing.T) {
	type untagged struct {
		A string `json:"a"`
	}
	bad := map[string]domain.SettingsSection{
		"untagged":    {Section: "w", Zero: &untagged{}, Docs: map[string]domain.SettingsDoc{"w": {Description: "x"}, "w.a": {Description: "x"}}},
		"undescribed": func() domain.SettingsSection { s := widgetSection(); delete(s.Docs, "widget.mode"); return s }(),
		"overdescribed": func() domain.SettingsSection {
			s := widgetSection()
			s.Docs["widget.gone"] = domain.SettingsDoc{Description: "x"}
			return s
		}(),
		"a kernel name": func() domain.SettingsSection { s := widgetSection(); s.Section = "app"; return s }(),
		"malformed":     func() domain.SettingsSection { s := widgetSection(); s.Section = "Widget"; return s }(),
		"not a ptr":     func() domain.SettingsSection { s := widgetSection(); s.Zero = widget{}; return s }(),
		"a bad tag":     func() domain.SettingsSection { s := widgetSection(); s.Tag = "scope=tenant"; return s }(),
	}
	for why, sec := range bad {
		_, err := domain.ComposeSettings(sec)
		assert.Error(t, err, why)
	}
	_, err := domain.ComposeSettings(widgetSection(), widgetSection())
	assert.Error(t, err, "two sections of one name")
	_, err = domain.ComposeSettings(widgetSection())
	assert.NoError(t, err)
}

// In the JSON form a section is a member beside the kernel's: written after
// them, read back into Sections, an actor's override of one likewise; a
// member the kernel does not name is a section, whatever the walk says of
// it (SectionDetails judges it).
func TestASectionRidesTheJSONForm(t *testing.T) {
	s := domain.AppSettings{App: "a", Vars: map[string]string{"A": "a"},
		Actors:   map[string]domain.ActorTuning{"front": {Tools: map[string]bool{"x": true}, Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"limits":{"burst":2}}`)}}},
		Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{ "mode": "fast" }`)}}
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	assert.JSONEq(t, `{"name":"a","role":null,"var":{"A":"a"},"version":0,
		"actor":{"front":{"tools":{"x":true},"widget":{"limits":{"burst":2}}}},
		"widget":{"mode":"fast"}}`, string(raw))
	var back domain.AppSettings
	require.NoError(t, json.Unmarshal(raw, &back))
	assert.Equal(t, `{"mode":"fast"}`, string(back.Sections["widget"]))
	assert.Equal(t, `{"limits":{"burst":2}}`, string(back.Actors["front"].Sections["widget"]))
	assert.Equal(t, domain.SettingsDigest(s), domain.SettingsDigest(back))

	var none domain.AppSettings
	require.NoError(t, json.Unmarshal([]byte(`{"name":"a","var":{"A":"a"},"widget":null}`), &none))
	assert.Nil(t, none.Sections, "a null member is no section")

	keys, err := domain.Flatten(raw)
	require.NoError(t, err)
	assert.Equal(t, `"fast"`, string(keys["widget.mode"]))
	assert.Equal(t, `2`, string(keys["actor.front.widget.limits.burst"]))

	with := s.WithSection("widget", nil)
	assert.Nil(t, with.Sections)
	assert.NotNil(t, s.Sections["widget"], "WithSection never changes the original")
}

// The walk checks the sections a configuration carries: one no component
// declares, a member its struct has not, an actor's override of a key not
// tagged actor, a credential written as a literal, and the section's own
// check, each field under the section's key.
func TestSectionDetails(t *testing.T) {
	w := composeWidget(t)
	ok := domain.AppSettings{Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"endpoint":"https://w","token":"secret:wt","mode":"slow"}`)},
		Actors: map[string]domain.ActorTuning{"front": {Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"limits":{"burst":1}}`)}}}}
	assert.Empty(t, w.SectionDetails(ok))

	bad := domain.AppSettings{Sections: map[string]json.RawMessage{
		"widget": json.RawMessage(`{"token":"hunter2","mode":"medium"}`),
		"gadget": json.RawMessage(`{"a":1}`),
	}, Actors: map[string]domain.ActorTuning{"front": {Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"endpoint":"https://x"}`)}}}}
	codes := map[string]string{}
	for _, d := range w.SectionDetails(bad) {
		codes[d.Field] = d.Code
	}
	assert.Equal(t, map[string]string{
		"gadget":                      "unknown_section",
		"widget.token":                "format.secret_ref",
		"widget.mode":                 "enum",
		"actor.front.widget.endpoint": "scope",
	}, codes)

	unknown := domain.AppSettings{Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"nope":1}`)}}
	ds := w.SectionDetails(unknown)
	require.Len(t, ds, 1)
	assert.Equal(t, "widget", ds[0].Field)
	assert.Equal(t, "format", ds[0].Code)

	assert.NotEmpty(t, domain.KernelSettings().SectionDetails(ok), "the kernel's walk knows no section")
}

// ResolveSection resolves each of a section's keys as Resolve resolves one:
// the session's value for a key tagged session, else the actor's override of
// a key tagged actor, else the configuration's.
func TestResolveSectionTakesTheMostSpecific(t *testing.T) {
	w := composeWidget(t)
	cfg := &domain.AppSettings{Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"endpoint":"https://w","limits":{"burst":1,"rate":5},"labels":{"a":"app"},"mode":"fast"}`)},
		Actors: map[string]domain.ActorTuning{"front": {Sections: map[string]json.RawMessage{"widget": json.RawMessage(`{"limits":{"burst":9},"labels":{"a":"actor"}}`)}}}}
	session := domain.SessionSettings{"widget.labels.a": json.RawMessage(`"session"`), "widget.mode": json.RawMessage(`"slow"`)}

	raw, err := w.ResolveSection(cfg, "", nil, "widget")
	require.NoError(t, err)
	assert.JSONEq(t, `{"endpoint":"https://w","limits":{"burst":1,"rate":5},"labels":{"a":"app"},"mode":"fast"}`, string(raw))

	raw, err = w.ResolveSection(cfg, "front", nil, "widget")
	require.NoError(t, err)
	assert.JSONEq(t, `{"endpoint":"https://w","limits":{"burst":9,"rate":5},"labels":{"a":"actor"},"mode":"fast"}`, string(raw))

	raw, err = w.ResolveSection(cfg, "front", session, "widget")
	require.NoError(t, err)
	assert.JSONEq(t, `{"endpoint":"https://w","limits":{"burst":9,"rate":5},"labels":{"a":"session"},"mode":"fast"}`, string(raw),
		"mode is no session key: the session's value is never read")

	raw, err = w.ResolveSection(nil, "front", nil, "widget")
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(raw))

	v, from := w.Resolve(cfg, "front", nil, "widget.limits.burst")
	assert.Equal(t, domain.LevelActor, from)
	assert.Equal(t, `9`, string(v))
}

// The actor level is one rule for every section (docs/configuration-model.md
// §6, point 4): a key a section tags actor has its actor.<name>.<section>
// counterpart, its scopes less the session level, and nothing else of the
// section has one; the kernel's own actor members are as they were.
func TestEveryActorTaggedKeyHasItsActorCounterpart(t *testing.T) {
	w := composeWidget(t)
	var visit func([]domain.SettingsField)
	n := 0
	visit = func(fs []domain.SettingsField) {
		for _, f := range fs {
			over, ok := w.KeyPolicy("actor.someone." + f.Path)
			if f.Policy.Scopes.Allows(domain.LevelActor) {
				n++
				if assert.True(t, ok, "%s allows the actor level but actor.<name>.%s is no key", f.Path, f.Path) {
					assert.Equal(t, f.Policy.Scopes.Without(domain.LevelSession), over.Scopes, f.Path)
				}
			} else if len(f.Fields) == 0 {
				assert.False(t, ok, "%s does not allow the actor level, yet actor.<name>.%s is a key", f.Path, f.Path)
			}
			visit(f.Fields)
		}
	}
	for _, f := range w.Fields() {
		if f.Name == "widget" {
			visit([]domain.SettingsField{f})
		}
	}
	assert.Equal(t, 2, n, "limits and labels")
	_, ok := w.KeyPolicy("actor.front.lifetime.max")
	assert.True(t, ok, "the kernel's actor members are unchanged")
}

// An overlay patches an actor's override of a component's key as it patches a
// kernel's: admitted when the section tags the key actor, refused (no such
// key for an actor) when it does not, its value checked by the section's
// struct.
func TestAnOverlayPatchesAnActorsComponentKey(t *testing.T) {
	m := overlayManifest(t)
	w := composeWidget(t)
	assert.NoError(t, overlayOf(t, `{"actor.front.widget.limits.burst": 3, "actor.front.lifetime.max": "1h"}`).Check(m, w))
	err := overlayOf(t, `{"actor.front.widget.endpoint": "https://x", "actor.front.widget.limits.burst": "many"}`).Check(m, w)
	require.Error(t, err)
	codes := detailCodesOf(err)
	assert.Equal(t, "format", codes["actor.front.widget.endpoint"], "an actor has no such key")
	assert.Equal(t, "format", codes["actor.front.widget"], "a value its struct does not take: %v", codes)
	assert.Error(t, overlayOf(t, `{"actor.front.widget.limits.burst": 3}`).Check(m, nil), "the kernel's walk knows no widget")
}
