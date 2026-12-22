package scenarios_test

import (
	"encoding/json"
	"maps"
	"slices"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/console"
	"github.com/loaapp/arbor/usecase"
)

// The console module's source tools on the real node (docs/2026-10-07-design-drafter.md
// §7.3): an agent writes an app as builds, reads the diagnostics, fixes
// them, checks and releases it, with the editor's use case and access.

const consoleCreatingApp = `import { agent, bundle } from '@arbor/sdk';

const creator = agent('creator', { instructions: 'Write the app the person asks for.' }).wake('chat');

export default bundle({ app: 'creating', roots: [creator], session: { exposed: [creator] }, uses: { console: {} } });
`

const consoleNotesApp = `import { agent, bundle, fromPrompt } from '@arbor/sdk';

const front = agent('front', { instructions: fromPrompt('style') }).wake('chat');

export default bundle({ app: 'notes', roots: [front], session: { exposed: [front] } });
`

// An agent of an app that uses the console module writes a two-file app
// with write_sources (app.ts reading fromPrompt('style'), and its README)
// and gets the diagnostic that says the prompt file is missing; writes the
// three files; check_build is clean; release tags v1; list_apps shows it.
// Nothing is published: the app has a release and no revision.
func scnConsoleWritesAnApp(t *testing.T, boot booter) {
	var mu sync.Mutex
	var results []domain.Item // every tool result the model was shown, in order
	readme := "# Notes\n\nKeeps notes.\n"
	n := boot(t,
		arbortest.WithConfig(func(c *arbor.Config) {
			c.OperatorAudiences = []domain.Audience{domain.AudienceEmployee, domain.AudienceService, editor}
			c.AudienceScopes = map[domain.Audience][]string{editor: {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite,
				domain.ScopeAdminRead, domain.ScopeBundlesPublish}}
		}),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			var seen []domain.Item
			for _, it := range req.Items {
				if it.Kind() == domain.ItemFunctionCallResult {
					seen = append(seen, it)
				}
			}
			mu.Lock()
			results = seen
			mu.Unlock()
			switch len(seen) {
			case 0:
				return scripted.Calls(scripted.Call{Name: console.ToolWriteSources, Args: map[string]any{"app": "notes",
					"files": map[string]any{"app.ts": consoleNotesApp, "README.md": readme}}})
			case 1:
				return scripted.Calls(scripted.Call{Name: console.ToolWriteSources, Args: map[string]any{"app": "notes",
					"files": map[string]any{"app.ts": consoleNotesApp, "README.md": readme, "prompts/style.md": "Answer in one short line."}}})
			case 2:
				return scripted.Calls(scripted.Call{Name: console.ToolCheckBuild, Args: map[string]any{"app": "notes"}})
			case 3:
				return scripted.Calls(scripted.Call{Name: console.ToolRelease, Args: map[string]any{"app": "notes", "note": "first"}})
			case 4:
				return scripted.Calls(scripted.Call{Name: console.ToolListApps, Args: map[string]any{}})
			}
			return scripted.Text("Released notes v1. Publish it from the review.")
		}))
	n.PutSettings(domain.AppSettings{App: "creating", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(editor)}}})
	require.Equal(t, "creating", n.Publish(fstest.MapFS{"app.ts": {Data: []byte(consoleCreatingApp)}}))

	ops := n.Identity("ops", editor)
	sid := n.OpenAs(ops, "creating", nil).Session.ID
	creator := n.Say(sid, "creator", "Make an app that keeps notes.", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, creator)) > 0 })

	mu.Lock()
	got := slices.Clone(results)
	mu.Unlock()
	require.Len(t, got, 5, "five calls: two writes, a check, a release, the list")
	decode := func(i int) map[string]any {
		var out map[string]any
		require.NoError(t, json.Unmarshal([]byte(got[i].OutputText()), &out), "%s: %s", got[i].Name, got[i].OutputText())
		return out
	}

	// the first write: not ok, the diagnostic names the missing file and what to do
	first := decode(0)
	assert.Equal(t, false, first["ok"], "%v", first)
	diags, _ := first["diagnostics"].([]any)
	var missing map[string]any
	for _, d := range diags {
		if m := d.(map[string]any); m["code"] == "prompts/missing-file" {
			missing = m
		}
	}
	require.NotNil(t, missing, "the missing prompt file is a diagnostic: %v", diags)
	assert.Equal(t, "app.ts", missing["file"])
	assert.Equal(t, float64(3), missing["line"], "at the fromPrompt call")
	assert.Equal(t, "error", missing["severity"])
	assert.Contains(t, missing["message"], "prompts/style.md is missing: add the file", "the message says what to change, without the code's prefix")

	// the second write: ok, a build row as the operator; the check is clean
	second := decode(1)
	assert.Equal(t, true, second["ok"], "%v", second)
	digest, _ := second["digest"].(string)
	require.NotEmpty(t, digest)
	check := decode(2)
	assert.Equal(t, true, check["ok"], "%v", check)
	assert.Equal(t, digest, check["digest"], "the newest build, checked again")
	for _, d := range check["diagnostics"].([]any) {
		assert.NotEqual(t, "error", d.(map[string]any)["severity"], "clean: %v", d)
	}

	// the release tags that build as a dev build (no package.json); list_apps shows it, released and not published
	assert.Equal(t, map[string]any{"release": "0.1.0-dev.1", "digest": digest}, decode(3))
	var listed map[string]any
	for _, a := range decode(4)["apps"].([]any) {
		if m := a.(map[string]any); m["app"] == "notes" {
			listed = m
		}
	}
	assert.Equal(t, map[string]any{"app": "notes", "latest_release": "0.1.0-dev.1", "latest_revision": float64(0), "saved_only": false}, listed)

	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	builds, err := n.App.ListBuilds.Do(svc, "notes")
	require.NoError(t, err)
	require.Len(t, builds, 1, "the failed write stored nothing")
	assert.Equal(t, "ops", builds[0].CreatedBy, "built as the operator the turn runs as")
	assert.Equal(t, []string{"0.1.0-dev.1"}, builds[0].Releases)
	revs, err := n.App.ListRevisions.Do(svc, "notes")
	require.NoError(t, err)
	assert.Empty(t, revs, "nothing was published")
}

// The source tools refuse as the edge does: a reader (admin:read) reads,
// builds (the editor's Save) and reads the examples and the guide, and is
// refused a release, which is bundles:publish; a customer and an anonymous
// caller are refused everything.
func TestConsoleSourceToolsRefuseAsTheEdgeDoes(t *testing.T) {
	// a guide of one section, so a reader's read_guide succeeds: what the
	// shipped guide holds is tests/shipped's
	n := arbortest.New(t, arbortest.WithArborOptions(arbor.WithDocs(fstest.MapFS{
		"docs/scripting.md": {Data: []byte("# Guide\n\n### Prompts\n\nPrompts are files.\n")},
	})))
	publishShop(t, n)
	tools := consoleTools(t, n)
	files := map[string]string{"app.ts": consoleShopApp, "prompts/style.md": "Answer in one short line."}
	write, _ := json.Marshal(map[string]any{"app": "shop", "files": files})
	args := map[string]string{
		console.ToolListApps: `{}`, console.ToolReadSources: `{"app":"shop"}`, console.ToolWriteSources: string(write),
		console.ToolCheckBuild: `{"app":"shop"}`, console.ToolRelease: `{"app":"shop","note":"n"}`,
		console.ToolReadExample: `{"name":"10-prompts"}`, console.ToolReadGuide: `{"section":"Prompts"}`,
	}
	call := func(id domain.Identity, name string) (json.RawMessage, error) {
		return tools[name].Call(n.Ctx, module.CallInfo{CallID: "call-" + name, Identity: id}, json.RawMessage(args[name]))
	}
	reader := domain.Identity{Subject: "reader", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	publisher := domain.Identity{Subject: "pub", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead, domain.ScopeBundlesPublish}}
	customer := domain.Identity{Subject: "cust", Audience: domain.AudienceCustomer}
	for _, name := range slices.Sorted(maps.Keys(args)) {
		t.Run(name, func(t *testing.T) {
			_, err := call(reader, name)
			if name == console.ToolRelease {
				assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a reader is refused a release: %v", err)
			} else {
				assert.NoError(t, err, "a reader may %s", name)
			}
			_, err = call(customer, name)
			assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a customer is refused %s: %v", name, err)
			_, err = call(domain.Anonymous(), name)
			assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "anonymous is refused %s: %v", name, err)
		})
	}
	out, err := call(publisher, console.ToolRelease)
	require.NoError(t, err, "a publisher releases")
	assert.Contains(t, string(out), `"release":`)
}

// read_sources is the newest build's files; an app with none is
// not_found.build. read_example lists the embedded examples and reads one;
// read_guide, on a node given no documentation, is unavailable.
func TestConsoleReadsSourcesExamplesAndTheGuide(t *testing.T) {
	n := arbortest.New(t)
	publishShop(t, n)
	tools := consoleTools(t, n)
	ops := domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	call := func(name, args string) map[string]any {
		t.Helper()
		raw, err := tools[name].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(args))
		require.NoError(t, err, "%s %s", name, args)
		var out map[string]any
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}

	src := call(console.ToolReadSources, `{"app":"shop"}`)
	assert.Equal(t, "app.ts", src["entry"])
	assert.Equal(t, map[string]any{"app.ts": consoleShopApp, "prompts/style.md": "Answer in one short line."}, src["files"])
	assert.NotEmpty(t, src["digest"])
	_, err := tools[console.ToolReadSources].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{"app":"nothing"}`))
	assert.True(t, domain.HasCode(err, "not_found.build"), "%v", err)

	// a write whose entry is not among the files is a failed build the model can read, not an error
	bad := call(console.ToolWriteSources, `{"app":"shop","files":{"main.ts":"x"}}`)
	assert.Equal(t, false, bad["ok"])
	require.NotEmpty(t, bad["diagnostics"])
	assert.Equal(t, "app.ts", bad["diagnostics"].([]any)[0].(map[string]any)["file"])

	list := call(console.ToolReadExample, `{}`)
	var names []string
	for _, e := range list["examples"].([]any) {
		m := e.(map[string]any)
		names = append(names, m["name"].(string))
		assert.NotEmpty(t, m["summary"], "%v", m)
	}
	assert.Contains(t, names, "10-prompts")
	assert.Contains(t, names, "care-ts")
	ex := call(console.ToolReadExample, `{"name":"10-prompts"}`)
	assert.Contains(t, ex["readme"], "# 10 prompts")
	assert.Contains(t, ex["files"], "app.ts")
	assert.Contains(t, ex["files"], "prompts/style.md")
	assert.NotContains(t, ex["files"], "README.md", "the README is its own field")
	_, err = tools[console.ToolReadExample].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{"name":"99-nope"}`))
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	assert.Contains(t, err.Error(), "10-prompts", "the refusal lists the examples")

	// the guide is docs/scripting.md from the shipped documentation the
	// binary's main hands the node (arbor.WithDocs); this node has none.
	// What read_guide reads from the real guide is tests/shipped's.
	_, err = tools[console.ToolReadGuide].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{}`))
	assert.True(t, domain.HasCode(err, "unavailable.guide"), "%v", err)
}
