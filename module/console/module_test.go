package console_test

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/console"
	"github.com/loaapp/arbor/module/moduletest"
)

// fakeNode is the five interfaces over one app's records, recording the
// identity each call carried.
type fakeNode struct {
	live     json.RawMessage
	draft    json.RawMessage // nil: none staged
	staged   []json.RawMessage
	seen     []domain.Identity
	refuse   error  // every write refused with it
	sheet    string // the sheet's Markdown; "" answers a stand-in naming the app and release
	sheetErr error
}

func (f *fakeNode) saw(ctx context.Context) { f.seen = append(f.seen, domain.IdentityFrom(ctx)) }

func (f *fakeNode) Sheet(ctx context.Context, app string, release string) (string, error) {
	f.saw(ctx)
	if f.sheetErr != nil {
		return "", f.sheetErr
	}
	if f.sheet != "" {
		return f.sheet, nil
	}
	return "# " + app + " sheet " + release, nil
}

func (f *fakeNode) Reference(ctx context.Context, section string) (string, error) {
	f.saw(ctx)
	return "## " + section, nil
}

func (f *fakeNode) Live(ctx context.Context, app string) (json.RawMessage, error) {
	f.saw(ctx)
	return f.live, nil
}

func (f *fakeNode) Draft(ctx context.Context, app string) (json.RawMessage, bool, error) {
	f.saw(ctx)
	if f.draft != nil {
		return f.draft, true, nil
	}
	return json.RawMessage(`{"app":"` + app + `","base_settings":3,"base_revision":2,"settings":` + string(f.live) + `,"release":"","labels":{},"ingresses":{},"note":""}`), false, nil
}

func (f *fakeNode) Stage(ctx context.Context, app string, draft json.RawMessage) (json.RawMessage, error) {
	f.saw(ctx)
	if f.refuse != nil {
		return nil, f.refuse
	}
	f.staged = append(f.staged, draft)
	f.draft = draft
	return draft, nil
}

func (f *fakeNode) Review(ctx context.Context, app string) (json.RawMessage, error) {
	f.saw(ctx)
	if f.draft == nil {
		return nil, domain.NotFound("draft", app)
	}
	return json.RawMessage(`{"app":"` + app + `","changes":[{"kind":"configuration","path":"budget.session_micros","from":null,"to":50000},{"kind":"label","path":"stable","from":1,"to":2}],"blocks":[],"warnings":[],"release":null}`), nil
}

func (f *fakeNode) Discard(ctx context.Context, app string) error {
	f.saw(ctx)
	if f.refuse != nil {
		return f.refuse
	}
	f.draft = nil
	return nil
}

func (f *fakeNode) List(ctx context.Context, app string) (json.RawMessage, error) {
	f.saw(ctx)
	return json.RawMessage(`{"listed":"` + app + `"}`), nil
}

func (f *fakeNode) Read(ctx context.Context, app, id, ref string) (json.RawMessage, error) {
	f.saw(ctx)
	return json.Marshal(map[string]string{"id": id, "ref": ref})
}

func (f *fakeNode) Stats(ctx context.Context, app, by, window string) (json.RawMessage, error) {
	f.saw(ctx)
	return json.Marshal(map[string]string{"by": by, "window": window})
}

// revisions is the fake's Revisions (List clashes with Prompts.List's
// name, so it answers from its own type).
type revisions struct{ f *fakeNode }

func (r revisions) List(ctx context.Context, app string) (json.RawMessage, error) {
	r.f.saw(ctx)
	return json.RawMessage(`{"revisions":[]}`), nil
}

func (r revisions) Read(ctx context.Context, app string, n int) (json.RawMessage, error) {
	r.f.saw(ctx)
	return json.Marshal(map[string]int{"number": n})
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// providers is the fake's Providers: one provider, cf, with an offered
// and an un-offered model.
type providers struct{ f *fakeNode }

func (p providers) Providers(ctx context.Context) (json.RawMessage, error) {
	p.f.saw(ctx)
	return json.RawMessage(`{"providers":[{"name":"cf","api":"chat","note":"the gateway","listing":"","models_offered":1,"models_listed":2}]}`), nil
}

func (p providers) Models(ctx context.Context, provider string, all bool) (json.RawMessage, error) {
	p.f.saw(ctx)
	if provider != "cf" {
		return nil, domain.NotFound("provider", provider)
	}
	if all {
		return json.RawMessage(`{"models":[{"id":"llama-3.3","offered":false,"price":null,"note":"","reasoning":""},{"id":"qwen3-30b","offered":true,"price":{"input":0.3,"output":0.9},"note":"cheap","reasoning":"low"}]}`), nil
	}
	return json.RawMessage(`{"models":[{"id":"qwen3-30b","offered":true,"price":{"input":0.3,"output":0.9},"note":"cheap","reasoning":"low"}]}`), nil
}

func newModule(f *fakeNode) *console.Module {
	return console.New(console.Deps{Sheets: f, Drafts: f, Prompts: f, Revisions: revisions{f}, Stats: f, Providers: providers{f}})
}

var operator = domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}

func tool(t *testing.T, m *console.Module, name string) module.Tool {
	t.Helper()
	for _, tl := range m.For(module.ActorScope{}, json.RawMessage(`{}`)).Tools() {
		if tl.Name == name {
			return tl
		}
	}
	t.Fatalf("no tool %s", name)
	return module.Tool{}
}

func callTool(t *testing.T, m *console.Module, name, args string) (map[string]any, error) {
	t.Helper()
	raw, err := tool(t, m, name).Call(context.Background(), module.CallInfo{CallID: "c1", Identity: operator}, json.RawMessage(args))
	if err != nil {
		return nil, err
	}
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	return out, nil
}

func TestTheModuleRunsTheModuleChecks(t *testing.T) {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop"}`)}
	moduletest.Run(t, newModule(f), moduletest.Spec{Declaration: json.RawMessage(`{}`)})
}

func TestTheDeclarationIsEmpty(t *testing.T) {
	m := newModule(&fakeNode{})
	for _, ok := range []string{`{}`, `null`, ``, ` {} `} {
		d, err := m.Declare(json.RawMessage(ok))
		require.NoError(t, err, "%q", ok)
		assert.JSONEq(t, `{}`, string(d))
	}
	for _, bad := range []string{`{"apps":["shop"]}`, `[]`, `true`, `"x"`} {
		_, err := m.Declare(json.RawMessage(bad))
		require.Error(t, err, "%q", bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%q: %v", bad, err)
	}
	_, err := m.Declare(json.RawMessage(`{"apps":["shop"]}`))
	require.NotNil(t, domain.As(err))
	assert.Equal(t, "uses.console.apps", domain.As(err).Details[0].Field)
}

// The module's tools are the brief's, each with a description and an
// object schema; none publishes, and nothing the module reaches can.
func TestTheToolsAndNoPublish(t *testing.T) {
	m := newModule(&fakeNode{})
	var names []string
	for _, tl := range m.For(module.ActorScope{Kind: domain.DefinitionAgent}, json.RawMessage(`{}`)).Tools() {
		names = append(names, tl.Name)
		assert.NotEmpty(t, tl.Description, tl.Name)
		var s map[string]any
		require.NoError(t, json.Unmarshal(tl.Parameters, &s), tl.Name)
		assert.Equal(t, "object", s["type"], tl.Name)
		assert.NotContains(t, strings.ToLower(tl.Name), "publish")
		if tl.Name != console.ToolStage && tl.Name != console.ToolDiscard && tl.Name != console.ToolWriteSources && tl.Name != console.ToolRelease {
			assert.True(t, tl.Annotations.ReadOnly, "%s reads", tl.Name)
		}
	}
	assert.Equal(t, []string{"read_sheet", "read_configuration", "read_reference", "list_prompts", "read_prompt",
		"list_revisions", "read_revision", "read_stats", "list_providers", "list_models", "stage", "review", "discard",
		"list_apps", "read_sources", "write_sources", "check_build", "release", "read_example", "read_guide"}, names)
	assert.Empty(t, m.Routes(), "no routes")
	assert.Empty(t, m.Actions(), "no actions")
	assert.Empty(t, m.Views(), "no views")
	methods := m.For(module.ActorScope{}, nil).Methods()
	assert.Equal(t, []string{"review"}, slices.Sorted(maps.Keys(methods)), "one method, a read: a bundle's code reads the review")

	for _, iface := range []reflect.Type{
		reflect.TypeFor[console.Sheets](), reflect.TypeFor[console.Drafts](), reflect.TypeFor[console.Prompts](),
		reflect.TypeFor[console.Revisions](), reflect.TypeFor[console.Stats](), reflect.TypeFor[console.Sources](),
		reflect.TypeFor[console.Providers](),
	} {
		for i := 0; i < iface.NumMethod(); i++ {
			assert.NotContains(t, strings.ToLower(iface.Method(i).Name), "publish", "%s.%s", iface.Name(), iface.Method(i).Name)
		}
	}
}

// Every call reaches the node as the call's identity.
func TestEveryCallRunsAsTheCallsIdentity(t *testing.T) {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop","version":3}`)}
	m := newModule(f)
	calls := map[string]string{
		"read_sheet": `{"app":"shop","release":"1.2.0"}`, "read_configuration": `{"app":"shop"}`, "read_reference": `{"section":"budget"}`,
		"list_prompts": `{"app":"shop"}`, "read_prompt": `{"app":"shop","id":"style","ref":"stable"}`,
		"list_revisions": `{"app":"shop"}`, "read_revision": `{"app":"shop","r":2}`, "read_stats": `{"app":"shop","by":"ingress","window":"7d"}`,
		"list_providers": `{}`, "list_models": `{"provider":"cf","all":true}`,
		"stage": `{"app":"shop","patch":{"note":"n"}}`, "review": `{"app":"shop"}`, "discard": `{"app":"shop"}`,
	}
	// In a fixed order: discard removes the fake's draft, so it goes last,
	// after review (a map's order would make this flaky).
	order := []string{"read_sheet", "read_configuration", "read_reference", "list_prompts", "read_prompt",
		"list_revisions", "read_revision", "read_stats", "list_providers", "list_models", "stage", "review", "discard"}
	require.Len(t, order, len(calls))
	for _, name := range order {
		args := calls[name]
		f.seen = nil
		_, err := callTool(t, m, name, args)
		require.NoError(t, err, name)
		require.NotEmpty(t, f.seen, name)
		for _, id := range f.seen {
			assert.Equal(t, operator, id, name)
		}
	}
}

func TestTheReads(t *testing.T) {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop","audiences":["customer"],"version":3,"updated_at":"2026-10-07T00:00:00Z"}`)}
	m := newModule(f)

	out, err := callTool(t, m, "read_sheet", `{"app":"shop","release":"v1.4.0"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"markdown": "# shop sheet 1.4.0"}, out)
	out, err = callTool(t, m, "read_reference", `{}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"markdown": "## "}, out)

	// no draft: the live document, its bookkeeping left out
	out, err = callTool(t, m, "read_configuration", `{"app":"shop"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"configuration": map[string]any{"app": "shop", "audiences": []any{"customer"}}, "draft": false, "staged_paths": []any{}}, out)

	// a draft: its document, with the configuration paths it changes
	f.draft = json.RawMessage(`{"app":"shop","settings":{"app":"shop","budget":{"session_micros":50000},"version":0},"labels":{"stable":2}}`)
	out, err = callTool(t, m, "read_configuration", `{"app":"shop"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"configuration": map[string]any{"app": "shop", "budget": map[string]any{"session_micros": float64(50000)}},
		"draft": true, "staged_paths": []any{"budget.session_micros"}}, out)

	out, err = callTool(t, m, "read_revision", `{"app":"shop","r":"r12"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"number": float64(12)}, out)
	out, err = callTool(t, m, "read_stats", `{"app":"shop"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"by": "revision", "window": ""}, out, "by defaults to revision; the window is the node's")
	out, err = callTool(t, m, "read_prompt", `{"app":"shop","id":"style"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"id": "style", "ref": ""}, out)

	for name, args := range map[string]string{
		"read_configuration": `{}`, "read_prompt": `{"app":"shop"}`, "read_revision": `{"app":"shop"}`,
		"read_stats": `{"app":"shop","by":"app"}`, "list_prompts": `{"app":"shop","extra":1}`, "stage": `{"app":"shop"}`,
	} {
		_, err := callTool(t, m, name, args)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s %s: %v", name, args, err)
	}
}

// The fleet's providers (docs/2026-10-08-design-providers.md §4): list_providers
// lists them, list_models a provider's offered models (every one with
// all), both reads; a provider is required, and one that does not exist is
// the node's not_found.
func TestTheProviderReads(t *testing.T) {
	f := &fakeNode{}
	m := newModule(f)
	for _, name := range []string{console.ToolListProviders, console.ToolListModels} {
		tl := tool(t, m, name)
		assert.True(t, tl.Annotations.ReadOnly, name)
		assert.Contains(t, tl.Description, "never ask", "%s: the operator is never asked for an id", name)
	}

	out, err := callTool(t, m, "list_providers", `{}`)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"name": "cf", "api": "chat", "note": "the gateway", "listing": "", "models_offered": float64(1), "models_listed": float64(2)}}, out["providers"])

	out, err = callTool(t, m, "list_models", `{"provider":"cf"}`)
	require.NoError(t, err)
	assert.Equal(t, []any{map[string]any{"id": "qwen3-30b", "offered": true, "price": map[string]any{"input": 0.3, "output": 0.9}, "note": "cheap", "reasoning": "low"}}, out["models"],
		"the offered models only")
	out, err = callTool(t, m, "list_models", `{"provider":"cf","all":true}`)
	require.NoError(t, err)
	assert.Len(t, out["models"], 2, "all: every model")

	for _, args := range []string{`{}`, `{"provider":" "}`, `{"provider":"cf","extra":1}`} {
		_, err := callTool(t, m, "list_models", args)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", args, err)
	}
	_, err = callTool(t, m, "list_providers", `{"app":"shop"}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "list_providers takes nothing: %v", err)
	_, err = callTool(t, m, "list_models", `{"provider":"nope"}`)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

func TestStageMergesThePatchOverTheDraft(t *testing.T) {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop","audiences":["customer"],"budget":{"soft_pct":70},"prompts":{"style":"store:style@v1"},"version":3}`)}
	m := newModule(f)

	// no draft yet: one is started on the live configuration
	out, err := callTool(t, m, "stage", `{"app":"shop","patch":{"configuration":{"budget":{"session_micros":50000},"prompts":null},"labels":{"stable":2,"old":-1},"note":"cap it"}}`)
	require.NoError(t, err)
	require.Len(t, f.staged, 1)
	var d map[string]any
	require.NoError(t, json.Unmarshal(f.staged[0], &d))
	assert.Equal(t, map[string]any{"app": "shop", "audiences": []any{"customer"}, "budget": map[string]any{"soft_pct": float64(70), "session_micros": float64(50000)}, "version": float64(3)}, d["settings"],
		"merged key by key; null deleted prompts")
	assert.Equal(t, map[string]any{"stable": float64(2), "old": float64(-1)}, d["labels"])
	assert.Equal(t, "cap it", d["note"])
	assert.Equal(t, float64(3), d["base_settings"], "the draft's base is kept")
	assert.Equal(t, d, out["draft"], "the draft as stored")
	assert.Len(t, out["changes"], 2, "the review's changes")

	// a second patch over the staged draft: labels entry by entry, a null drops one; ingresses; release
	_, err = callTool(t, m, "stage", `{"app":"shop","patch":{"labels":{"old":null,"canary":3},"ingresses":{"beta":{"target":{"kind":"revision","revision":1}}},"release":"v1.2.0"}}`)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(f.staged[1], &d))
	assert.Equal(t, map[string]any{"stable": float64(2), "canary": float64(3)}, d["labels"])
	assert.Equal(t, map[string]any{"beta": map[string]any{"target": map[string]any{"kind": "revision", "revision": float64(1)}}}, d["ingresses"])
	assert.Equal(t, "1.2.0", d["release"], "a leading v is dropped")
	assert.Equal(t, "cap it", d["note"], "the note stays when the patch does not name it")
	assert.Equal(t, float64(50000), d["settings"].(map[string]any)["budget"].(map[string]any)["session_micros"], "the configuration stays")

	// the same patch again is the same draft (a retried call changes nothing)
	_, err = callTool(t, m, "stage", `{"app":"shop","patch":{"labels":{"old":null,"canary":3},"ingresses":{"beta":{"target":{"kind":"revision","revision":1}}},"release":"v1.2.0"}}`)
	require.NoError(t, err)
	assert.JSONEq(t, string(f.staged[1]), string(f.staged[2]))

	// a configuration patch that is not an object is refused before anything is staged
	_, err = callTool(t, m, "stage", `{"app":"shop","patch":{"configuration":[1]}}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Len(t, f.staged, 3)

	// a refusal from the node is the tool's
	f.refuse = domain.Forbidden(`scope "settings:write" required`)
	_, err = callTool(t, m, "stage", `{"app":"shop","patch":{"note":"x"}}`)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	_, err = callTool(t, m, "discard", `{"app":"shop"}`)
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}

func TestANodeWithoutTheInterfacesAnswersUnavailable(t *testing.T) {
	m := console.New(console.Deps{})
	for name, args := range map[string]string{"read_sheet": `{"app":"a"}`, "read_reference": `{}`, "read_configuration": `{"app":"a"}`,
		"list_prompts": `{"app":"a"}`, "read_revision": `{"app":"a","r":1}`, "read_stats": `{"app":"a"}`, "stage": `{"app":"a","patch":{}}`,
		"list_providers": `{}`, "list_models": `{"provider":"cf"}`} {
		_, err := callTool(t, m, name, args)
		assert.True(t, domain.HasCode(err, console.CodeUnavailable), "%s: %v", name, err)
	}
}

// A model writes the note beside the patch as often as inside it, and
// sometimes the parts at the top level; both shapes stage, and a shape that
// is neither is refused with the field named in the reason.
func TestStageReadsTheLooseShapesAModelWrites(t *testing.T) {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop","budget":{"session_micros":500000},"version":3}`)}
	m := newModule(f)

	_, err := callTool(t, m, "stage", `{"app":"shop","patch":{"configuration":{"budget":{"session_micros":100000}}},"note":"ten cents"}`)
	require.NoError(t, err, "the note beside the patch")
	var d map[string]any
	require.NoError(t, json.Unmarshal(f.staged[0], &d))
	assert.Equal(t, float64(100000), d["settings"].(map[string]any)["budget"].(map[string]any)["session_micros"])
	assert.Equal(t, "ten cents", d["note"])

	_, err = callTool(t, m, "stage", `{"app":"shop","configuration":{"budget":{"session_micros":200000}},"note":"twenty"}`)
	require.NoError(t, err, "the parts at the top level")
	require.NoError(t, json.Unmarshal(f.staged[1], &d))
	assert.Equal(t, float64(200000), d["settings"].(map[string]any)["budget"].(map[string]any)["session_micros"])
	assert.Equal(t, "twenty", d["note"])

	_, err = callTool(t, m, "stage", `{"app":"shop","patch":{"configuration":{}},"nonsense":1}`)
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, err.Error(), `unknown field "nonsense"`, "the reason names the field: a model reads the reason")
	assert.Len(t, f.staged, 2)
}

// An absent list is omitted, never null: a field a model's patch sets to
// null inside a list it replaces (an entry's field) is dropped from the
// staged draft, and the configuration document read back has no null.
func TestAbsentListsAreOmitted(t *testing.T) {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop","audiences":null,"version":3}`)}
	m := newModule(f)
	out, err := callTool(t, m, "read_configuration", `{"app":"shop"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"app": "shop"}, out["configuration"], "a null field is not shown")

	_, err = callTool(t, m, "stage", `{"app":"shop","patch":{"configuration":{"audiences":["customer"],"entries":[{"kind":"http","agent":"front","audiences":["customer"],"grants":null}]}}}`)
	require.NoError(t, err)
	var d struct {
		Settings map[string]any `json:"settings"`
	}
	require.NoError(t, json.Unmarshal(f.staged[0], &d))
	assert.Equal(t, []any{map[string]any{"kind": "http", "agent": "front", "audiences": []any{"customer"}}}, d.Settings["entries"], "grants: null is dropped")
	assert.NotContains(t, d.Settings, "vars")
}

// The review method is the review tool for a bundle's code
// (ctx.use('console').call('review', {app})), as the call's identity.
func TestTheReviewMethod(t *testing.T) {
	f := &fakeNode{draft: json.RawMessage(`{"app":"shop","settings":{"app":"shop"}}`)}
	m := newModule(f)
	raw, err := m.For(module.ActorScope{}, nil).Methods()["review"](context.Background(), module.CallInfo{CallID: "c", Identity: operator}, json.RawMessage(`{"app":"shop"}`))
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"blocks":[]`)
	assert.Equal(t, []domain.Identity{operator}, f.seen)
}

// The context face: an actor whose state names an app under the module's
// key (state.console.app: an agent working on one app) has that app's sheet so far
// (with the draft) and its configuration in its window at every model
// call, read as the turn's identity, bounded: a long sheet is cut per
// section with a pointer to read_sheet. An actor naming no app has no text.
func TestTheContextShowsTheAppBeingWritten(t *testing.T) {
	long := strings.Repeat("a line of the actors section that goes on and on\n", 200)
	f := &fakeNode{live: json.RawMessage(`{"app":"shop","audiences":["customer"],"version":3}`)}
	f.sheet = "# shop\n\n## About\n\nA shop.\n\n## Actors\n\n" + long + "\n## People\n\nCustomers.\n"
	m := newModule(f)
	ctx := domain.WithIdentity(context.Background(), operator)

	text, err := m.For(module.ActorScope{State: json.RawMessage(`{"app":"shop"}`)}, json.RawMessage(`{}`)).Context(ctx)
	require.NoError(t, err)
	assert.Contains(t, text, "shop")
	assert.Contains(t, text, "## About\n\nA shop.", "the sheet")
	assert.Contains(t, text, "## People\n\nCustomers.", "every section, the long one cut")
	assert.Contains(t, text, "read_sheet", "a cut section says where the rest is")
	assert.Less(t, len(text), 12000, "bounded: a few thousand tokens")
	assert.Contains(t, text, `"audiences":["customer"]`, "the configuration: the live one with no draft")
	assert.Contains(t, text, "live")
	require.NotEmpty(t, f.seen)
	for _, id := range f.seen {
		assert.Equal(t, operator, id, "read as the turn's identity")
	}

	f.draft = json.RawMessage(`{"app":"shop","settings":{"app":"shop","budget":{"session_micros":50000}}}`)
	text, err = m.For(module.ActorScope{State: json.RawMessage(`{"app":"shop"}`)}, json.RawMessage(`{}`)).Context(ctx)
	require.NoError(t, err)
	assert.Contains(t, text, `"session_micros":50000`, "the draft's configuration once one is staged")
	assert.Contains(t, text, "draft")

	f.sheetErr = domain.NotFound("release", "shop")
	text, err = m.For(module.ActorScope{State: json.RawMessage(`{"app":"shop"}`)}, json.RawMessage(`{}`)).Context(ctx)
	require.NoError(t, err, "a sheet that cannot be read is said, not a failed call")
	assert.Contains(t, text, "no build yet")

	for _, state := range []string{``, `{}`, `{"app":""}`, `"shop"`} {
		text, err := m.For(module.ActorScope{State: json.RawMessage(state)}, json.RawMessage(`{}`)).Context(ctx)
		require.NoError(t, err, state)
		assert.Empty(t, text, "no app named (%s): no text", state)
	}
}
