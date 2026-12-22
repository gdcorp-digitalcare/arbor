package scenarios_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/console"
	"github.com/loaapp/arbor/usecase"
)

// The console module on the real node (docs/2026-10-07-design-drafter.md §4.1): its
// tools wired to the use cases, run as the identity on the call, with the
// edge's access; and an agent that drafts an app's change through them.

const consoleShopApp = `import { agent, bundle, fromPrompt } from '@arbor/sdk';

const front = agent('front', { instructions: fromPrompt('style') }).wake('chat');

export default bundle({ app: 'shop', roots: [front], session: { exposed: [front] } });
`

const consoleDraftingApp = `import { agent, bundle } from '@arbor/sdk';

const stager = agent('stager', { instructions: 'Draft the change the person asks for.' }).wake('chat');

export default bundle({ app: 'drafting', roots: [stager], session: { exposed: [stager] }, uses: { console: {} } });
`

// editor is the scenario's operator audience that may write settings.
const editor domain.Audience = "editor"

func publishShop(t *testing.T, n *arbortest.Node) {
	t.Helper()
	n.PutSettings(domain.AppSettings{App: "shop", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}})
	require.Equal(t, "shop", n.Publish(fstest.MapFS{
		"app.ts":           {Data: []byte(consoleShopApp)},
		"prompts/style.md": {Data: []byte("Answer in one short line.")},
	}))
}

// consoleTools is the console module's tools as the node registered it.
func consoleTools(t *testing.T, n *arbortest.Node) map[string]module.Tool {
	t.Helper()
	m, ok := n.App.Modules.Get(console.Name)
	require.True(t, ok, "every node has the console module")
	d, err := m.Declare(json.RawMessage(`{}`))
	require.NoError(t, err)
	out := map[string]module.Tool{}
	for _, tl := range m.For(module.ActorScope{Kind: domain.DefinitionAgent}, d).Tools() {
		out[tl.Name] = tl
	}
	return out
}

// Each tool as an operator who may read, one who may also write, a
// customer and an anonymous caller: the reads need admin:read, stage and
// discard settings:write, as the edge's draft routes do.
func TestConsoleToolsRefuseAsTheEdgeDoes(t *testing.T) {
	n := arbortest.New(t)
	publishShop(t, n)
	tools := consoleTools(t, n)

	args := map[string]string{
		console.ToolReadSheet: `{"app":"shop"}`, console.ToolReadConfiguration: `{"app":"shop"}`, console.ToolReadReference: `{}`,
		console.ToolListPrompts: `{"app":"shop"}`, console.ToolReadPrompt: `{"app":"shop","id":"style"}`,
		console.ToolListRevisions: `{"app":"shop"}`, console.ToolReadRevision: `{"app":"shop","r":1}`,
		console.ToolReadStats: `{"app":"shop"}`, console.ToolReview: `{"app":"shop"}`,
		console.ToolListProviders: `{}`, console.ToolListModels: `{"provider":"cf"}`,
		console.ToolStage: `{"app":"shop","patch":{"note":"n"}}`, console.ToolDiscard: `{"app":"shop"}`,
		// the source tools (TestConsoleSourceToolsRefuseAsTheEdgeDoes checks them with a build)
		console.ToolListApps: `{}`, console.ToolReadSources: `{"app":"shop"}`, console.ToolCheckBuild: `{"app":"shop"}`,
		console.ToolWriteSources: `{"app":"shop","files":{"app.ts":"export default 1;"}}`, console.ToolRelease: `{"app":"shop","note":"n"}`,
		console.ToolReadExample: `{}`, console.ToolReadGuide: `{}`,
	}
	require.Len(t, args, len(tools), "every tool is checked")
	writes := map[string]bool{console.ToolStage: true, console.ToolDiscard: true, console.ToolRelease: true}
	call := func(id domain.Identity, name string) (json.RawMessage, error) {
		return tools[name].Call(n.Ctx, module.CallInfo{CallID: "call-" + name, Identity: id}, json.RawMessage(args[name]))
	}

	reader := domain.Identity{Subject: "reader", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	writer := domain.Identity{Subject: "writer", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead, domain.ScopeSettingsWrite}}
	customer := domain.Identity{Subject: "cust", Audience: domain.AudienceCustomer}

	// the writer stages first, so the reads have a draft to read
	_, err := call(writer, console.ToolStage)
	require.NoError(t, err)
	for _, name := range slices.Sorted(maps.Keys(tools)) {
		t.Run(name, func(t *testing.T) {
			_, err := call(reader, name)
			if writes[name] {
				assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a reader is refused %s: %v", name, err)
			} else if err != nil {
				assert.False(t, domain.HasCode(err, "auth"), "a reader reads with %s: %v", name, err)
			}
			_, err = call(customer, name)
			assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a customer is refused %s: %v", name, err)
			_, err = call(domain.Anonymous(), name)
			assert.True(t, domain.HasCode(err, domain.CodeUnauthenticated), "anonymous is refused %s: %v", name, err)
		})
	}
	_, err = call(writer, console.ToolDiscard)
	require.NoError(t, err, "a writer discards")
	_, err = n.App.GetDraft.Do(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), "shop")
	assert.True(t, domain.HasCode(err, "not_found"), "the draft is gone: %v", err)
}

// list_providers and list_models on the node (docs/2026-10-08-design-providers.md §4):
// the providers by name with their counts, a provider's offered models (all
// of them with all), each priced in dollars per million by the price sheet
// when it names the id, else by the price typed on the provider, null when
// neither does; never a credential. A node with none lists none.
func TestConsoleListsTheFleetsProviders(t *testing.T) {
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.EnvRefs = "CF_GW_TOKEN,ANTHROPIC_API_KEY" }))
	tools := consoleTools(t, n)
	reader := domain.Identity{Subject: "reader", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	call := func(name, args string) string {
		t.Helper()
		raw, err := tools[name].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: reader}, json.RawMessage(args))
		require.NoError(t, err, name)
		return string(raw)
	}
	assert.JSONEq(t, `{"providers":[]}`, call(console.ToolListProviders, `{}`), "no providers: an empty list")

	putConsoleProviders(t, n)
	got := call(console.ToolListProviders, `{}`)
	assert.JSONEq(t, `{"providers":[
		{"name":"anthropic","api":"anthropic","note":"Anthropic's API","listing":"","models_offered":1,"models_listed":1},
		{"name":"cf","api":"chat","note":"the AI gateway","listing":"","models_offered":2,"models_listed":3}]}`, got)
	assert.NotContains(t, got, "GW_TOKEN", "no endpoint, no credential")

	assert.JSONEq(t, `{"models":[
		{"id":"llama-4-scout","offered":true,"price":{"input":0.27,"output":0.85},"note":"","reasoning":""},
		{"id":"qwen3-30b","offered":true,"price":{"input":0.3,"output":0.9},"note":"cheap, fast","reasoning":"low"}]}`,
		call(console.ToolListModels, `{"provider":"cf"}`), "the offered models, priced as typed")
	assert.JSONEq(t, `{"models":[
		{"id":"llama-3.1-8b","offered":false,"price":null,"note":"","reasoning":""},
		{"id":"llama-4-scout","offered":true,"price":{"input":0.27,"output":0.85},"note":"","reasoning":""},
		{"id":"qwen3-30b","offered":true,"price":{"input":0.3,"output":0.9},"note":"cheap, fast","reasoning":"low"}]}`,
		call(console.ToolListModels, `{"provider":"cf","all":true}`), "all: every model; unpriced is null")
	assert.JSONEq(t, `{"models":[{"id":"claude-sonnet-5-5","offered":true,"price":{"input":2,"output":10},"note":"careful","reasoning":""}]}`,
		call(console.ToolListModels, `{"provider":"anthropic"}`), "the price sheet's price wins over the typed one")

	_, err := tools[console.ToolListModels].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: reader}, json.RawMessage(`{"provider":"nope"}`))
	assert.True(t, domain.HasCode(err, "not_found.provider"), "%v", err)
}

// An agent of an app that uses the console module reads an app's
// configuration and stages a merge patch, as the operator it runs as; the
// draft has the change and the review lists it; then it discards the draft.
// Nothing is published.
func scnConsoleDraftsThroughAnAgent(t *testing.T, boot booter) {
	var mu sync.Mutex
	outputs := map[string]string{} // tool → its newest output
	n := boot(t,
		arbortest.WithConfig(func(c *arbor.Config) {
			c.OperatorAudiences = []domain.Audience{domain.AudienceEmployee, domain.AudienceService, editor}
			c.AudienceScopes = map[domain.Audience][]string{editor: {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite, domain.ScopeSettingsWrite}}
		}),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			mu.Lock()
			for _, it := range req.Items {
				if it.Kind() == domain.ItemFunctionCallResult {
					outputs[it.Name] = it.OutputText()
				}
			}
			mu.Unlock()
			if strings.Contains(scripted.LastUserText(req), "discard") {
				if scripted.CalledSinceUser(req, console.ToolDiscard) {
					return scripted.Text("Discarded.")
				}
				return scripted.Calls(scripted.Call{Name: console.ToolDiscard, Args: map[string]any{"app": "shop"}})
			}
			switch {
			case !scripted.CalledSinceUser(req, console.ToolReadConfiguration):
				return scripted.Calls(scripted.Call{Name: console.ToolReadConfiguration, Args: map[string]any{"app": "shop"}})
			case !scripted.CalledSinceUser(req, console.ToolStage):
				return scripted.Calls(scripted.Call{Name: console.ToolStage, Args: map[string]any{"app": "shop",
					"patch": map[string]any{"configuration": map[string]any{"app": map[string]any{"budget": map[string]any{"session_micros": 50000}}}, "note": "cap it"}}})
			}
			return scripted.Text("Staged: sessions may spend 50000 micros. Review it and publish.")
		}))
	publishShop(t, n)
	n.PutSettings(domain.AppSettings{App: "drafting", Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(editor)}}})
	require.Equal(t, "drafting", n.Publish(fstest.MapFS{"app.ts": {Data: []byte(consoleDraftingApp)}}))

	ops := n.Identity("ops", editor)
	ses := n.OpenAs(ops, "drafting", nil)
	sid := ses.Session.ID
	stager := n.Say(sid, "stager", "Cap a session's spend at 50000 micros.", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, stager)) > 0 })

	reqs := n.Model.Requests()
	require.NotEmpty(t, reqs)
	for _, name := range []string{console.ToolReadConfiguration, console.ToolStage, console.ToolReview, console.ToolDiscard} {
		assert.True(t, scripted.Offers(reqs[0], name), "the agent is offered %s", name)
	}
	mu.Lock()
	read, staged := outputs[console.ToolReadConfiguration], outputs[console.ToolStage]
	mu.Unlock()
	assert.Contains(t, read, `"draft":false`, "it read the live configuration: %s", read)
	assert.Contains(t, read, `"customer"`, "the live document: %s", read)
	assert.Contains(t, staged, `"app.budget.session_micros"`, "the stage answered the review's changes: %s", staged)

	// the draft has the change, made as the operator; the review lists it; nothing was published
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	d, err := n.App.GetDraft.Do(svc, "shop")
	require.NoError(t, err)
	require.NotNil(t, d.Settings.Budget)
	assert.Equal(t, int64(50000), d.Settings.Budget.SessionMicros)
	assert.Equal(t, "cap it", d.Note)
	assert.Equal(t, "ops", d.UpdatedBy, "staged as the operator the turn runs as")
	assert.Equal(t, map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}, d.Settings.Roles, "the rest of the configuration is kept")
	review, err := n.App.ReviewDraft.Do(svc, "shop")
	require.NoError(t, err)
	assert.Contains(t, review.Changes, catalog.DraftChange{Kind: catalog.ChangeConfiguration, Path: "app.budget.session_micros", From: nil, To: float64(50000), Scopes: []string{"app"}})
	revs, err := n.App.ListRevisions.Do(svc, "shop")
	require.NoError(t, err)
	assert.Len(t, revs, 1, "nothing was published")

	// then it discards the draft
	again := n.Say(sid, "stager", "Please discard that draft.", ops)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, again)) > 1 })
	_, err = n.App.GetDraft.Do(svc, "shop")
	assert.True(t, domain.HasCode(err, "not_found"), "the draft is gone: %v", err)
}

const consolePairApp = `import { agent, bundle } from '@arbor/sdk';

const stager = agent('stager', { instructions: 'Draft the change the person asks for.' }).wake('chat');

export default bundle({ app: 'pairing', roots: [stager], session: { roles: { operator: { max: 4, principal: true } }, exposed: [stager] }, uses: { console: {} } });
`

// viewer is the scenario's operator audience that may read, never write,
// settings.
const viewer domain.Audience = "viewer"

// Two operators in one session of an app that uses the console module:
// the one who may only read asks the agent to stage and the stage is
// refused as them (auth.forbidden); the one who may write asks the same and
// it goes through, staged as them. The turn runs as the speaker who woke
// it, not as the session's creator (docs/model.md §4.1).
func scnConsoleStagesAsTheSpeaker(t *testing.T, boot booter) {
	var mu sync.Mutex
	var stages []string // the stage tool's outputs, in order
	sessionScopes := []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	n := boot(t,
		arbortest.WithConfig(func(c *arbor.Config) {
			c.OperatorAudiences = []domain.Audience{domain.AudienceEmployee, domain.AudienceService, editor, viewer}
			c.AudienceScopes = map[domain.Audience][]string{
				editor: append(slices.Clone(sessionScopes), domain.ScopeSettingsWrite),
				viewer: sessionScopes,
			}
		}),
		arbortest.WithResponder(func(req model.Request) scripted.Reply {
			if !scripted.CalledSinceUser(req, console.ToolStage) {
				return scripted.Calls(scripted.Call{Name: console.ToolStage, Args: map[string]any{"app": "shop",
					"patch": map[string]any{"configuration": map[string]any{"app": map[string]any{"budget": map[string]any{"session_micros": 50000}}}, "note": "cap it"}}})
			}
			var last string
			for _, it := range req.Items {
				if it.Kind() == domain.ItemFunctionCallResult && it.Name == console.ToolStage {
					last = it.OutputText()
				}
			}
			mu.Lock()
			stages = append(stages, last)
			mu.Unlock()
			return scripted.Text("Done.")
		}))
	publishShop(t, n)
	both := []domain.Audience{editor, viewer}
	n.PutSettings(domain.AppSettings{App: "pairing", Roles: map[string][]domain.Admit{"operator": arbortest.AdmitsOf(both)}})
	require.Equal(t, "pairing", n.Publish(fstest.MapFS{"app.ts": {Data: []byte(consolePairApp)}}))

	ed, view := n.Identity("ed", editor), n.Identity("vi", viewer)
	sid := n.OpenAs(ed, "pairing", nil).Session.ID
	_, err := arbortest.CallAs(view.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "operator"})
	require.NoError(t, err, "the second operator joins")
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	ask := "Stage this: cap a session's spend at 50000 micros."

	// the reader asks first: the stage is refused as them, and nothing is staged
	stager := n.Say(sid, "stager", ask, view)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, stager)) > 0 })
	mu.Lock()
	require.Len(t, stages, 1, "the agent called stage once")
	refused := stages[0]
	mu.Unlock()
	assert.Contains(t, refused, domain.CodeForbidden, "the reader's stage is refused as them: %s", refused)
	_, err = n.App.GetDraft.Do(svc, "shop")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was staged: %v", err)

	// the writer asks the same: it goes through, as them
	n.Say(sid, "stager", ask, ed)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, stager)) > 1 })
	mu.Lock()
	require.Len(t, stages, 2, "the agent called stage again")
	staged := stages[1]
	mu.Unlock()
	assert.NotContains(t, staged, domain.CodeForbidden, "the writer's stage goes through: %s", staged)
	d, err := n.App.GetDraft.Do(svc, "shop")
	require.NoError(t, err)
	assert.Equal(t, "ed", d.UpdatedBy, "staged as the operator who asked")
}

// Two employees in one session of an app that uses the console module,
// under the node's default scope table, whose employee row lacks
// settings:write: the one whose token carries settings:write (what their
// authenticator gave them, beyond their audience's row) asks the agent to
// stage and it goes through, as them; the one whose token lacks it asks the
// same and is refused. The turn carries the scopes the speaker's
// participant row keeps (docs/model.md §4.1), the console's check unions
// in the audience's (docs/2026-10-07-design-drafter.md §4.1 "Access").
func scnConsoleStagesWithTheSpeakersOwnScopes(t *testing.T, boot booter) {
	var mu sync.Mutex
	var stages []string // the stage tool's outputs, in order
	n := boot(t, arbortest.WithResponder(func(req model.Request) scripted.Reply {
		if !scripted.CalledSinceUser(req, console.ToolStage) {
			return scripted.Calls(scripted.Call{Name: console.ToolStage, Args: map[string]any{"app": "shop",
				"patch": map[string]any{"configuration": map[string]any{"app": map[string]any{"budget": map[string]any{"session_micros": 50000}}}, "note": "cap it"}}})
		}
		var last string
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult && it.Name == console.ToolStage {
				last = it.OutputText()
			}
		}
		mu.Lock()
		stages = append(stages, last)
		mu.Unlock()
		return scripted.Text("Done.")
	}))
	publishShop(t, n)
	employees := []domain.Audience{domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: "pairing", Roles: map[string][]domain.Admit{"operator": arbortest.AdmitsOf(employees)}})
	require.Equal(t, "pairing", n.Publish(fstest.MapFS{"app.ts": {Data: []byte(consolePairApp)}}))

	plain := n.Identity("pat", domain.AudienceEmployee) // the employee row's scopes, as the token gives them
	require.NotContains(t, plain.Scopes, domain.ScopeSettingsWrite, "the default employee row lacks settings:write")
	writer := n.Identity("wes", domain.AudienceEmployee, append(slices.Clone(plain.Scopes), domain.ScopeSettingsWrite)...)
	sid := n.OpenAs(plain, "pairing", nil).Session.ID
	_, err := arbortest.CallAs(writer.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "operator"})
	require.NoError(t, err, "the second employee joins")
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	ask := "Stage this: cap a session's spend at 50000 micros."

	// the employee whose token lacks settings:write asks first: refused as them
	stager := n.Say(sid, "stager", ask, plain)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, stager)) > 0 })
	mu.Lock()
	require.Len(t, stages, 1, "the agent called stage once")
	refused := stages[0]
	mu.Unlock()
	assert.Contains(t, refused, domain.CodeForbidden, "a token without settings:write is refused: %s", refused)
	_, err = n.App.GetDraft.Do(svc, "shop")
	assert.True(t, domain.HasCode(err, "not_found"), "nothing was staged: %v", err)

	// the one whose token carries it asks the same: it goes through, as them
	n.Say(sid, "stager", ask, writer)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, stager)) > 1 })
	mu.Lock()
	require.Len(t, stages, 2, "the agent called stage again")
	staged := stages[1]
	mu.Unlock()
	assert.NotContains(t, staged, domain.CodeForbidden, "a token carrying settings:write stages: %s", staged)
	d, err := n.App.GetDraft.Do(svc, "shop")
	require.NoError(t, err)
	assert.Equal(t, "wes", d.UpdatedBy, "staged as the employee who asked")
}

// review on an app with no draft is an empty review (no changes, nothing
// blocks), not not_found.draft: an agent may review before anything is staged.
func TestConsoleReviewsAnAppWithNoDraft(t *testing.T) {
	n := arbortest.New(t)
	publishShop(t, n)
	ops := domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeAdminRead}}
	raw, err := consoleTools(t, n)[console.ToolReview].Call(n.Ctx, module.CallInfo{CallID: "c", Identity: ops}, json.RawMessage(`{"app":"shop"}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"app":"shop","changes":[],"blocks":[],"warnings":[],"release":null}`, string(raw))
}

func perMillion(in, out float64) *domain.ModelPrice {
	return &domain.ModelPrice{Input: &in, Output: &out, CacheRead: &in, CacheWrite: &in}
}

// putConsoleProviders puts the fleet's two providers (docs/2026-10-08-design-providers.md):
// cf, a gateway over the chat API, with two offered models priced as typed
// and one it lists but does not offer; anthropic with one offered model,
// which the price sheet prices (over the price typed on it).
func putConsoleProviders(t *testing.T, n *arbortest.Node) {
	t.Helper()
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	_, err := n.App.PutProvider.Do(svc, "cf", catalog.Provider{API: "chat", BaseURL: "https://gw.example/v1/compat", Note: "the AI gateway",
		Headers: map[string]string{"cf-aig-authorization": "Bearer ${CF_GW_TOKEN}"},
		Models: []catalog.ProviderModel{
			{ID: "llama-3.1-8b"},
			{ID: "llama-4-scout", Offered: true, Price: perMillion(0.27, 0.85)},
			{ID: "qwen3-30b", Offered: true, Price: perMillion(0.30, 0.90), Note: "cheap, fast", Reasoning: "low"},
		}})
	require.NoError(t, err)
	_, err = n.App.PutProvider.Do(svc, "anthropic", catalog.Provider{API: "anthropic", APIKey: "${ANTHROPIC_API_KEY}", Note: "Anthropic's API",
		Models: []catalog.ProviderModel{{ID: "claude-sonnet-5-5", Offered: true, Price: perMillion(9, 9), Note: "careful"}}})
	require.NoError(t, err)
}
