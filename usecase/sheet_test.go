package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	catmem "github.com/loaapp/arbor/catalog/store/memory"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The capability sheet (docs/2026-10-07-design-drafter.md §2): one read per app and
// code release, each part from what the bundle declares and the
// configuration it runs on. One test per part.

// sheetManifest is a hall: front (an agent on the fast role, reading the
// shipped narrator prompt, with registry tools, a skill, docs, a client
// event and a scout it spawns), watch (an actor wiretapping front) and scout
// (a template); two roles, a partition input, a mutable label, two vars, two
// model roles, an import that needs a grant, a store prompt and the memory
// module.
const sheetManifest = `{
  "app": "hall",
  "session": {"roles": {"gm": {"max": 1, "principal": true}, "player": {"max": 4}}, "partition": {"by": "campaign"}, "exposed": ["front"]},
  "roots": ["front", "watch"],
  "agents": {
    "front": {
      "instructions": "prompt:file:narrator",
      "model": "fast",
      "participants": ["gm", "player"],
      "modules": {
        "tools": {"select": ["dns.*"]},
        "subagents": {"templates": [{"template": "scout", "when": "a place to look at"}]},
        "docs": {"search": true, "paths": ["docs/**"]},
        "clientEvents": {"subtypes": ["dice"]}
      },
      "skills": [{"name": "combat"}]
    },
    "watch": {
      "kind": "actor",
      "modules": {"wiretap": {"source": "front", "descendants": true}}
    },
    "scout": {
      "instructions": "You scout one place and report.\nKeep it short.",
      "model": "smart",
      "modules": {}
    }
  },
  "inputs": {"campaign": {"type": "string", "required": true}},
  "labels": {"mood": {"type": "string", "enum": ["calm", "tense"], "mutable": true}},
  "vars": {"API_HOST": {"type": "string", "description": "where the dice service runs"}, "TONE": {"type": "string", "default": "warm"}},
  "models": {"fast": {"description": "quick replies", "default": "smart"}, "smart": {"description": "hard thinking"}},
  "imports": ["arbor:http"],
  "prompts": [{"id": "narrator", "source": "file"}, {"id": "tone", "source": "store"}],
  "prompt_files": {"narrator": "You narrate the hall.\nSecond line.", "combat": "Fight rules."},
  "skills": {"combat": {"description": "Fights", "prompt": "prompt:file:combat", "tools": ["strike"]}},
  "uses": {"memory": {}}
}`

const sheetReadme = "# The hall\n\nA table for one evening.\n"

// sheetSettings is the hall's configuration: players by the role map,
// a budget, the smart role on a gateway host (with a literal key the sheet
// must never print), retention, the tone prompt from the store, one var.
func sheetSettings() domain.AppSettings {
	return domain.AppSettings{
		App:             "hall",
		Roles:           map[string][]domain.Admit{"player": {domain.AdmitAudience("player")}},
		Vars:            map[string]string{"API_HOST": "dice.internal"},
		Models:          map[string]domain.ModelConfig{"smart": {Model: "qwen3-30b", API: "chat", BaseURL: "https://gateway.ai.example/v1", APIKey: "sk-literal-never-shown"}},
		Prompts:         map[string]domain.PromptValue{"tone": domain.PromptPointer("store:tone@latest")},
		AppWideSettings: domain.AppWideSettings{Budget: &domain.BudgetConfig{SessionMicros: 100_000, SoftPct: 70}, Retention: &domain.RetentionSettings{ArchiveAfter: domain.Retain(336 * 60 * 60 * 1e9)}, Loop: &domain.LoopSettings{InterimText: domain.InterimDrop}}}
}

// fakeSheetTools is what the node reads of a bundle's code and its
// modules: front's own tools (a bundle tool and a client tool), the combat
// skill's, and the memory module's for every agent.
type fakeSheetTools struct{ asked []string }

func (f *fakeSheetTools) BundleTools(_ context.Context, artifact []byte) (usecase.BundleTools, error) {
	f.asked = append(f.asked, "bundle:"+string(artifact))
	return usecase.BundleTools{
		Agents: map[string][]usecase.SheetTool{"front": {
			{Name: "note", Description: "Note something behind the screen."},
			{Name: "roll", Description: "Ask a player to roll.", Client: true},
		}},
		Skills: map[string][]usecase.SheetTool{"combat": {{Name: "strike", Description: "Resolve one attack."}}},
	}, nil
}

func (f *fakeSheetTools) ModuleTools(_ context.Context, _, name string, _ json.RawMessage, agent string, _ domain.AgentDef) ([]usecase.SheetTool, error) {
	f.asked = append(f.asked, "module:"+name+":"+agent)
	if name != "memory" {
		return nil, nil
	}
	return []usecase.SheetTool{{Name: "remember", Description: "Keeps a short note. Never a secret, never a card number."}}, nil
}

type sheetEnv struct {
	cat   *catmem.Store
	tools *fakeSheetTools
}

// newSheetEnv publishes the hall as v1 with its README, puts the settings
// and revises (r1); the store holds two versions of tone.
func newSheetEnv(t *testing.T) *sheetEnv {
	t.Helper()
	e := &sheetEnv{cat: catmem.New(), tools: &fakeSheetTools{}}
	e.release(t, sheetManifest, "d1")
	ctx := context.Background()
	for _, text := range []string{"Be warm.", "Be tense."} {
		_, _, err := e.cat.PutPrompt(ctx, catalog.Prompt{App: "hall", ID: "tone", Text: text, By: "op", CreatedAt: T0})
		require.NoError(t, err)
	}
	s, err := catalog.PutSettingsAs(ctx, e.cat, catalog.SettingsEnvironment, sheetSettings())
	require.NoError(t, err)
	_, err = e.cat.CreateRevision(ctx, catalog.Revision{App: "hall", ReleaseVersion: "1.0.0", SettingsVersion: s.Version, Settings: s, CreatedAt: T0})
	require.NoError(t, err)
	return e
}

// release stores a build of manifest with the README as a source and tags
// it as release N.0.0, N one past the app's count of releases.
func (e *sheetEnv) release(t *testing.T, manifest, digest string) {
	t.Helper()
	ctx := context.Background()
	_, err := domain.ParseManifest(json.RawMessage(manifest))
	require.NoError(t, err)
	_, _, err = e.cat.PutBuild(ctx, catalog.Build{App: "hall", Digest: digest, Manifest: json.RawMessage(manifest), Artifact: []byte("js-" + digest),
		Source: &catalog.Source{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;", "README.md": sheetReadme}}, CreatedAt: T0})
	require.NoError(t, err)
	rels, err := e.cat.ListReleases(ctx, "hall")
	require.NoError(t, err)
	_, err = e.cat.CreateRelease(ctx, catalog.Release{App: "hall", Version: fmt.Sprintf("%d.0.0", len(rels)+1), Digest: digest, Note: "the first evening", CreatedAt: T0})
	require.NoError(t, err)
}

func (e *sheetEnv) sheet(t *testing.T, q usecase.SheetQuery) usecase.Sheet {
	t.Helper()
	if q.App == "" {
		q.App = "hall"
	}
	s, err := usecase.CapabilitySheet{Catalog: e.cat, Tools: e.tools}.Do(as(employee), q)
	require.NoError(t, err)
	return s
}

func sheetSection(t *testing.T, s usecase.Sheet, key string) usecase.SheetSection {
	t.Helper()
	for _, sec := range s.Sections {
		if sec.Key == key {
			return sec
		}
	}
	t.Fatalf("no section %q", key)
	return usecase.SheetSection{}
}

func sheetRow(t *testing.T, sec usecase.SheetSection, label string) usecase.SheetRow {
	t.Helper()
	for _, r := range sec.Rows {
		if r.Label == label {
			return r
		}
	}
	var labels []string
	for _, r := range sec.Rows {
		labels = append(labels, r.Label)
	}
	t.Fatalf("section %s has no row %q (has %v)", sec.Key, label, labels)
	return usecase.SheetRow{}
}

func ok(b bool) *bool { return &b }

func TestCapabilitySheet_SectionsInOrder(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	assert.Equal(t, "hall", s.App)
	assert.Equal(t, "1.0.0", s.Release, "the release the newest revision runs")
	assert.Equal(t, 1, s.Revision, "the configuration is the newest revision's")
	var keys []string
	for _, sec := range s.Sections {
		keys = append(keys, sec.Key)
		assert.NotEmpty(t, sec.Title)
	}
	assert.Equal(t, []string{"about", "actors", "people", "session", "prompts", "needs", "configuration"}, keys)
}

func TestCapabilitySheet_About(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	about := sheetSection(t, s, usecase.SheetAbout)
	assert.Equal(t, sheetReadme, about.Text, "the README shipped with the bundle, as written")
	rel := sheetRow(t, about, "release")
	assert.Equal(t, "1.0.0: the first evening", rel.Text)
	assert.Nil(t, rel.OK)
}

func TestCapabilitySheet_AboutWithoutAReadme(t *testing.T) {
	e := &sheetEnv{cat: catmem.New(), tools: &fakeSheetTools{}}
	ctx := context.Background()
	_, _, err := e.cat.PutBuild(ctx, catalog.Build{App: "hall", Digest: "d1", Manifest: json.RawMessage(sheetManifest), CreatedAt: T0})
	require.NoError(t, err)
	_, err = e.cat.CreateRelease(ctx, catalog.Release{App: "hall", Version: "1.0.0", Digest: "d1", CreatedAt: T0})
	require.NoError(t, err)
	s := e.sheet(t, usecase.SheetQuery{})
	assert.Equal(t, "1.0.0", s.Release, "no revision yet: the newest release")
	assert.Equal(t, 0, s.Revision)
	assert.Empty(t, sheetSection(t, s, usecase.SheetAbout).Text)
}

func TestCapabilitySheet_Actors(t *testing.T) {
	e := newSheetEnv(t)
	s := e.sheet(t, usecase.SheetQuery{})
	actors := sheetSection(t, s, usecase.SheetActors)
	var labels []string
	for _, r := range actors.Rows {
		labels = append(labels, r.Label)
	}
	assert.Equal(t, []string{"front", "watch", "scout"}, labels, "roots in their order, then the templates")

	front := sheetRow(t, actors, "front")
	assert.Contains(t, front.Text, "agent")
	assert.Contains(t, front.Text, "exposed root")
	assert.Equal(t, "agent", front.Cells["kind"])
	assert.Equal(t, "exposed root", front.Cells["place"])
	assert.Contains(t, front.Cells["model"], "fast")
	assert.Contains(t, front.Cells["instructions"], "narrator")
	assert.Contains(t, front.Cells["instructions"], "You narrate the hall.", "the first line of the prompt it reads")
	assert.NotContains(t, front.Cells["instructions"], "Second line.")
	assert.Equal(t, "Note something behind the screen. (bundle)", front.Cells["tool note"])
	assert.Equal(t, "Ask a player to roll. (client)", front.Cells["tool roll"])
	assert.Equal(t, "Resolve one attack. (skill combat)", front.Cells["tool strike"])
	assert.Equal(t, "Keeps a short note. (module memory)", front.Cells["tool remember"])
	assert.Equal(t, "dns.*", front.Cells["registry tools"])
	assert.Contains(t, front.Cells["spawns"], "scout")
	assert.Contains(t, front.Cells["spawns"], "a place to look at")
	assert.Contains(t, front.Cells["skills"], "combat")
	assert.Equal(t, "gm, player", front.Cells["participants"])
	assert.Equal(t, "dice", front.Cells["client events"])
	assert.Contains(t, front.Cells["docs"], "docs/**")
	assert.Equal(t, "memory", front.Cells["modules"])

	watch := sheetRow(t, actors, "watch")
	assert.Equal(t, "actor", watch.Cells["kind"])
	assert.Equal(t, "internal root", watch.Cells["place"], "the session declaration exposes front only")
	assert.Equal(t, "front and its descendants", watch.Cells["wiretaps"])
	for k := range watch.Cells {
		assert.False(t, strings.HasPrefix(k, "tool "), "an actor has no model, so no tools: %s", k)
	}

	scout := sheetRow(t, actors, "scout")
	assert.Equal(t, "template, spawned by front", scout.Cells["place"])
	assert.Equal(t, "You scout one place and report.", scout.Cells["instructions"])
	assert.Contains(t, scout.Cells["model"], "smart")
	assert.Equal(t, []string{"bundle:js-d1", "module:memory:front", "module:memory:scout"}, e.tools.asked, "the code read once, a module per agent")
}

func TestCapabilitySheet_ActorsWithoutTheNodeTools(t *testing.T) {
	e := newSheetEnv(t)
	s, err := usecase.CapabilitySheet{Catalog: e.cat}.Do(as(employee), usecase.SheetQuery{App: "hall"})
	require.NoError(t, err)
	front := sheetRow(t, sheetSection(t, s, usecase.SheetActors), "front")
	assert.Equal(t, "dns.*", front.Cells["registry tools"], "what the manifest says is still there")
	assert.Empty(t, front.Cells["tool note"])
}

func TestCapabilitySheet_People(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	people := sheetSection(t, s, usecase.SheetPeople)
	gm := sheetRow(t, people, "gm")
	assert.Equal(t, ok(false), gm.OK, "the role map admits no one to the gm role")
	assert.Contains(t, gm.Text, "principal")
	player := sheetRow(t, people, "player")
	assert.Equal(t, ok(true), player.OK)
	assert.Contains(t, player.Text, "at most 4")
	assert.Contains(t, player.Text, "player")
	assert.Contains(t, gm.Text, "no one is admitted to it")
	front := sheetRow(t, people, "exposed front")
	assert.Equal(t, "takes posts from gm, player (admitting player)", front.Text, "the root's gate, and whom the role map admits to it")
}

func TestCapabilitySheet_Session(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	ses := sheetSection(t, s, usecase.SheetSession)
	assert.Equal(t, "string, required", sheetRow(t, ses, "input campaign").Text)
	mood := sheetRow(t, ses, "label mood")
	assert.Contains(t, mood.Text, "calm, tense")
	assert.Contains(t, mood.Text, "mutable")
	assert.Equal(t, "by the input campaign, its value from the input", sheetRow(t, ses, "partition").Text, "the session declaration's partition and its from")
}

func TestCapabilitySheet_Prompts(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	prompts := sheetSection(t, s, usecase.SheetPrompts)
	narrator := sheetRow(t, prompts, "narrator")
	assert.Equal(t, "shipped with the bundle (prompts/narrator.md)", narrator.Text)
	assert.Equal(t, ok(true), narrator.OK)
	tone := sheetRow(t, prompts, "tone")
	assert.Equal(t, "overridden: store:tone@latest, today v2", tone.Text)
	assert.Equal(t, ok(true), tone.OK)
	assert.Equal(t, "store", tone.Cells["source"])
	assert.Equal(t, "2", tone.Cells["version"])
	combat := sheetRow(t, prompts, "combat")
	assert.Equal(t, ok(true), combat.OK, "a skill's prompt is a declared prompt")
}

func TestCapabilitySheet_PromptTheStoreLacks(t *testing.T) {
	e := newSheetEnv(t)
	_, err := e.cat.CreateRevision(context.Background(), catalog.Revision{App: "hall", ReleaseVersion: "1.0.0", SettingsVersion: 2,
		Settings: domain.AppSettings{App: "hall", Prompts: map[string]domain.PromptValue{"narrator": domain.PromptPointer("store:narrator@stable")}}, CreatedAt: T0})
	require.NoError(t, err)
	s := e.sheet(t, usecase.SheetQuery{})
	narrator := sheetRow(t, sheetSection(t, s, usecase.SheetPrompts), "narrator")
	assert.Equal(t, ok(false), narrator.OK)
	assert.Equal(t, "overridden: store:narrator@stable, which the store does not have", narrator.Text)
	need := sheetRow(t, sheetSection(t, s, usecase.SheetNeeds), "prompt narrator")
	assert.Equal(t, ok(false), need.OK)
}

func TestCapabilitySheet_Needs(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	needs := sheetSection(t, s, usecase.SheetNeeds)
	host := sheetRow(t, needs, "var API_HOST")
	assert.Equal(t, ok(true), host.OK)
	assert.Contains(t, host.Text, "required")
	assert.Contains(t, host.Text, "where the dice service runs")
	tone := sheetRow(t, needs, "var TONE")
	assert.Equal(t, ok(true), tone.OK)
	assert.Contains(t, tone.Text, `default "warm"`)
	fast := sheetRow(t, needs, "model role fast")
	assert.Equal(t, ok(true), fast.OK)
	assert.Equal(t, "not mapped; falls back to the smart role", fast.Text)
	assert.Equal(t, ok(true), sheetRow(t, needs, "model role smart").OK)
	for _, r := range needs.Rows {
		assert.NotContains(t, r.Label, "arbor:http", "the import is the grant: nothing to provide")
	}
	assert.Equal(t, ok(true), sheetRow(t, needs, "prompt tone").OK)
	assert.Equal(t, "Everything is met.", needs.Text)
}

// A capability the node lacks, or the environment refuses, is a need not
// met, named with which of the two it is.
func TestCapabilitySheet_NeedsCapabilities(t *testing.T) {
	e := newSheetEnv(t)
	s, err := usecase.CapabilitySheet{Catalog: e.cat, Tools: e.tools, Capabilities: func() []string { return []string{"arbor:crypto", "arbor:memory"} }}.
		Do(as(employee), usecase.SheetQuery{App: "hall"})
	require.NoError(t, err)
	needs := sheetSection(t, s, usecase.SheetNeeds)
	row := sheetRow(t, needs, "capability arbor:http")
	assert.Equal(t, ok(false), row.OK)
	assert.Contains(t, row.Text, "absent: this node has no module arbor:http")
	assert.Equal(t, "1 of 6 not met.", needs.Text)
}

func TestCapabilitySheet_NeedsUnmetWithoutConfiguration(t *testing.T) {
	e := &sheetEnv{cat: catmem.New(), tools: &fakeSheetTools{}}
	e.release(t, sheetManifest, "d1")
	s := e.sheet(t, usecase.SheetQuery{})
	needs := sheetSection(t, s, usecase.SheetNeeds)
	assert.Equal(t, ok(false), sheetRow(t, needs, "var API_HOST").OK)
	smart := sheetRow(t, needs, "model role smart")
	assert.Equal(t, ok(false), smart.OK)
	assert.Equal(t, "not mapped; its agents run on the node's model", smart.Text)
	assert.Equal(t, ok(false), sheetRow(t, needs, "prompt tone").OK, "the store has no tone yet")
	conf := sheetSection(t, s, usecase.SheetConfiguration)
	assert.Contains(t, conf.Text, "no configuration")
}

func TestCapabilitySheet_Configuration(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	conf := sheetSection(t, s, usecase.SheetConfiguration)
	assert.Equal(t, "From revision r1.", conf.Text)
	assert.Equal(t, "sessions may spend $0.10", sheetRow(t, conf, "app.budget.session_micros").Text)
	assert.Equal(t, "70: conserve mode from here, as a percentage of the pool", sheetRow(t, conf, "app.budget.soft_pct").Text)
	assert.Equal(t, "closed sessions are archived after 14 days", sheetRow(t, conf, "app.retention.archive_after").Text)
	assert.Equal(t, "the smart role runs qwen3-30b (chat) through gateway.ai.example", sheetRow(t, conf, "model.smart").Text)
	assert.Equal(t, "the role player is held by player", sheetRow(t, conf, "role.player").Text)
	assert.Equal(t, `API_HOST is "dice.internal"`, sheetRow(t, conf, "var.API_HOST").Text)
	assert.Equal(t, "read from store:tone@latest", sheetRow(t, conf, "prompt.tone").Text)
	assert.Contains(t, sheetRow(t, conf, "app.loop.interim_text").Text, "drop")
	last := conf.Rows[len(conf.Rows)-1]
	assert.Equal(t, "everything else", last.Label)
	assert.Equal(t, "is the node's default", last.Text)
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "sk-literal", "a credential is never on the sheet")
	assert.NotContains(t, s.Markdown, "sk-literal")
}

// A definition's caps (agents.<name>.caps) are on the sheet beside its
// other overrides, in the words the app-wide caps use.
func TestCapabilitySheet_AgentCaps(t *testing.T) {
	e := newSheetEnv(t)
	ctx := context.Background()
	settings := sheetSettings()
	settings.Actors = map[string]domain.ActorTuning{"front": {Caps: []domain.Cap{{Counter: domain.CounterCostMicros, Scope: domain.CapSubtree,
		Thresholds: []domain.Threshold{{At: 400_000, Action: domain.CapNotify}, {At: 500_000, Action: domain.CapStop}}}}}}
	s, err := catalog.PutSettingsAs(ctx, e.cat, catalog.SettingsEnvironment, settings)
	require.NoError(t, err)
	_, err = e.cat.CreateRevision(ctx, catalog.Revision{App: "hall", ReleaseVersion: "1.0.0", SettingsVersion: s.Version, Settings: s, CreatedAt: T0})
	require.NoError(t, err)
	conf := sheetSection(t, e.sheet(t, usecase.SheetQuery{}), usecase.SheetConfiguration)
	assert.Equal(t, "agent front is capped: a subtree cap on cost_micros: notify at 400000, stop at 500000", sheetRow(t, conf, "actor.front").Text)
}

func TestCapabilitySheet_PicksTheRelease(t *testing.T) {
	e := newSheetEnv(t)
	second := strings.Replace(sheetManifest, `"You scout one place and report.\nKeep it short."`, `"You scout two places."`, 1)
	e.release(t, second, "d2")
	s := e.sheet(t, usecase.SheetQuery{})
	assert.Equal(t, "1.0.0", s.Release, "the newest revision still runs v1")
	s = e.sheet(t, usecase.SheetQuery{Release: "2.0.0"})
	assert.Equal(t, "2.0.0", s.Release)
	assert.Equal(t, "You scout two places.", sheetRow(t, sheetSection(t, s, usecase.SheetActors), "scout").Cells["instructions"])
	assert.Equal(t, 1, s.Revision, "the configuration is still the newest revision's")

	_, err := usecase.CapabilitySheet{Catalog: e.cat}.Do(as(employee), usecase.SheetQuery{App: "hall", Release: "9.0.0"})
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)
	_, err = usecase.CapabilitySheet{Catalog: e.cat}.Do(as(employee), usecase.SheetQuery{App: "nope"})
	assert.True(t, domain.HasCode(err, "not_found.release"), "%v", err)
	_, err = usecase.CapabilitySheet{Catalog: e.cat}.Do(as(employee), usecase.SheetQuery{})
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
}

// An app with builds and no release yet (one being written: the creator's
// steps save builds and release only at the end) has the sheet of its
// newest build, with the draft's configuration when asked, not
// not_found.release.
func TestCapabilitySheet_TheNewestBuildBeforeAnyRelease(t *testing.T) {
	e := &sheetEnv{cat: catmem.New(), tools: &fakeSheetTools{}}
	ctx := context.Background()
	second := strings.Replace(sheetManifest, `"You scout one place and report.\nKeep it short."`, `"You scout two places."`, 1)
	for i, m := range []string{sheetManifest, second} {
		digest := "d" + strconv.Itoa(i+1)
		_, _, err := e.cat.PutBuild(ctx, catalog.Build{App: "hall", Digest: digest, Manifest: json.RawMessage(m), Artifact: []byte("js-" + digest),
			Source: &catalog.Source{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;", "README.md": sheetReadme}}, CreatedAt: T0.Add(time.Duration(i) * time.Minute)})
		require.NoError(t, err)
	}
	d := sheetSettings()
	d.Budget = &domain.BudgetConfig{SessionMicros: 2_000_000}
	_, err := e.cat.PutDraft(ctx, catalog.Draft{App: "hall", Settings: d, UpdatedAt: T0})
	require.NoError(t, err)

	s := e.sheet(t, usecase.SheetQuery{Draft: true})
	assert.Equal(t, "", s.Release, "no release yet")
	assert.Equal(t, "You scout two places.", sheetRow(t, sheetSection(t, s, usecase.SheetActors), "scout").Cells["instructions"], "the newest build's manifest")
	assert.Equal(t, "no release yet: the newest build (d2)", sheetRow(t, sheetSection(t, s, usecase.SheetAbout), "release").Text)
	assert.Equal(t, sheetReadme, sheetSection(t, s, usecase.SheetAbout).Text, "the README the build was saved with")
	assert.Equal(t, "sessions may spend $2.00", sheetRow(t, sheetSection(t, s, usecase.SheetConfiguration), "app.budget.session_micros").Text)

	s = e.sheet(t, usecase.SheetQuery{})
	assert.Equal(t, "", s.Release, "without the draft too")
}

func TestCapabilitySheet_TheDraft(t *testing.T) {
	e := newSheetEnv(t)
	d := sheetSettings()
	d.Budget = &domain.BudgetConfig{SessionMicros: 2_000_000}
	_, err := e.cat.PutDraft(context.Background(), catalog.Draft{App: "hall", BaseSettings: 1, BaseRevision: 1, Settings: d, UpdatedAt: T0})
	require.NoError(t, err)

	s := e.sheet(t, usecase.SheetQuery{})
	assert.Equal(t, "sessions may spend $0.10", sheetRow(t, sheetSection(t, s, usecase.SheetConfiguration), "app.budget.session_micros").Text, "the draft only when asked")

	s = e.sheet(t, usecase.SheetQuery{Draft: true})
	conf := sheetSection(t, s, usecase.SheetConfiguration)
	assert.Equal(t, "From the draft.", conf.Text)
	assert.Equal(t, "sessions may spend $2.00", sheetRow(t, conf, "app.budget.session_micros").Text)
	assert.Equal(t, 0, s.Revision, "a draft is no revision")
}

func TestCapabilitySheet_LiveRecordWithoutARevision(t *testing.T) {
	e := &sheetEnv{cat: catmem.New(), tools: &fakeSheetTools{}}
	e.release(t, sheetManifest, "d1")
	_, err := catalog.PutSettingsAs(context.Background(), e.cat, catalog.SettingsEnvironment, sheetSettings())
	require.NoError(t, err)
	s := e.sheet(t, usecase.SheetQuery{})
	assert.Equal(t, "From the live configuration (no revision yet).", sheetSection(t, s, usecase.SheetConfiguration).Text)
	assert.Equal(t, ok(true), sheetRow(t, sheetSection(t, s, usecase.SheetNeeds), "var API_HOST").OK)
}

func TestCapabilitySheet_Markdown(t *testing.T) {
	s := newSheetEnv(t).sheet(t, usecase.SheetQuery{})
	md := s.Markdown
	assert.True(t, strings.HasPrefix(md, "# Capability sheet: hall\n"), md)
	for _, h := range []string{"## About", "## Actors", "## People", "## A session", "## Prompts", "## Needs", "## Configuration"} {
		assert.Contains(t, md, "\n"+h+"\n")
	}
	assert.Contains(t, md, "\n### The hall\n", "the README's headings sit under About")
	assert.Contains(t, md, "- [ ] **gm**:")
	assert.Contains(t, md, "- [x] **player**:")
	assert.Contains(t, md, "- **front**:")
	assert.Contains(t, md, "  - tool note: Note something behind the screen. (bundle)\n")
	assert.Contains(t, md, "- **app.budget.session_micros**: sessions may spend $0.10\n")
	assert.Equal(t, md, usecase.SheetMarkdown(s), "the use case's Markdown is the writer's")
}

// An outbound endpoint the bundle declares is a need: where its URL comes
// from, the credential the configuration gives (a reference as it is, a
// literal redacted, never the value), what this node's environment lacks of
// what it references (a warning: another node may have it).
func TestCapabilitySheet_NeedsOutboundEndpoints(t *testing.T) {
	manifest := strings.Replace(sheetManifest, `"imports": ["arbor:http"],`, `"imports": ["arbor:http"],
  "http": {"billing": {"auth": {"header": "Authorization", "prefix": "Bearer "}}, "dice": {"url": "https://dice.example", "auth": {"query": "key"}}, "weather": {"url": "https://api.weather.gov"}},`, 1)
	e := &sheetEnv{cat: catmem.New(), tools: &fakeSheetTools{}}
	e.release(t, manifest, "d1")
	ctx := context.Background()
	s := sheetSettings()
	s.HTTP = map[string]domain.HTTPEndpointSettings{
		"billing": {URL: "${BILLING_URL}", Credential: "secret:billing-token"},
		"dice":    {Credential: "dice-literal-never-shown"},
	}
	put, err := catalog.PutSettingsAs(ctx, e.cat, catalog.SettingsEnvironment, s)
	require.NoError(t, err)
	_, err = e.cat.CreateRevision(ctx, catalog.Revision{App: "hall", ReleaseVersion: "1.0.0", SettingsVersion: put.Version, Settings: put, CreatedAt: T0})
	require.NoError(t, err)

	var probed []string
	probe := func(_ context.Context, app, v string) []string {
		assert.Equal(t, "hall", app, "a reference is probed in the app's context")
		probed = append(probed, v)
		if v == "${BILLING_URL}" {
			return []string{"BILLING_URL"}
		}
		return nil
	}
	sheet, err := usecase.CapabilitySheet{Catalog: e.cat, Tools: e.tools, Env: probe}.Do(as(employee), usecase.SheetQuery{App: "hall"})
	require.NoError(t, err)
	needs := sheetSection(t, sheet, usecase.SheetNeeds)
	billing := sheetRow(t, needs, "endpoint billing")
	assert.Equal(t, ok(true), billing.OK)
	assert.Equal(t, "${BILLING_URL} (from the configuration); credential secret:billing-token; this node lacks BILLING_URL (missing_env)", billing.Text)
	dice := sheetRow(t, needs, "endpoint dice")
	assert.Equal(t, ok(true), dice.OK)
	assert.Equal(t, "https://dice.example (from the bundle); credential [redacted]", dice.Text)
	assert.Equal(t, ok(true), sheetRow(t, needs, "endpoint weather").OK)
	assert.ElementsMatch(t, []string{"${BILLING_URL}", "secret:billing-token"}, probed, "references only: a literal is never probed (nor shown)")
	assert.NotContains(t, sheet.Markdown, "dice-literal-never-shown")
	assert.Contains(t, sheetRow(t, sheetSection(t, sheet, usecase.SheetConfiguration), "http.billing").Text, "carries the credential secret:billing-token")

	// with no credential, the endpoint is not met
	s.HTTP = nil
	put, err = catalog.PutSettingsAs(ctx, e.cat, catalog.SettingsEnvironment, s)
	require.NoError(t, err)
	_, err = e.cat.CreateRevision(ctx, catalog.Revision{App: "hall", ReleaseVersion: "1.0.0", SettingsVersion: put.Version, Settings: put, CreatedAt: T0})
	require.NoError(t, err)
	sheet, err = usecase.CapabilitySheet{Catalog: e.cat}.Do(as(employee), usecase.SheetQuery{App: "hall"})
	require.NoError(t, err)
	billing = sheetRow(t, sheetSection(t, sheet, usecase.SheetNeeds), "endpoint billing")
	assert.Equal(t, ok(false), billing.OK)
	assert.Equal(t, "no URL: set http.billing.url; needs a credential: set http.billing.credential", billing.Text)
}
