package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/usecase"
)

// The owner's rule and a participant granted nothing (docs/2026-10-04-design-resource.md
// §4, "Access"; defect pass D4, amended by the owner 2026-11-05 twice): an
// owner reads its own instance whatever its role is granted, so a
// participant whose role is granted nothing of the module (an actor made it
// the owner) reaches the module's read routes through the edge and is shown
// only what it owns: its own list, get, versions and search. Another's
// instance is not found, and so is every instance of a kind it owns none
// of. It writes nothing through the routes, its own instance included: a
// write needs a grant of the module.

const ownersApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep the sheets.' }).wake('chat').participants(['gm', 'player']);

export default bundle({
  app: 'owners',
  roots: [table],
  session: { roles: {
    gm: { max: 1, principal: true, may: ['artifacts.*'] },
    player: { max: 4 },
  }, exposed: [table] },
  uses: { artifacts: { kinds: { sheet: { search: 'lexical' }, lore: { search: 'lexical' } } } },
});
`

func TestAnOwnerWithNoGrantReadsItsOwnThroughTheRoutesAndWritesNothing(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(ownersApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"gm":     {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)},
		"player": {domain.AdmitAudience("player")}},
	})
	ops := n.Identity("ops", domain.AudienceEmployee)
	opened := n.OpenAs(ops, app, nil).Session
	sid := opened.ID
	ana, bo := n.Identity("ana", "player"), n.Identity("bo", "player")
	seat := map[string]string{}
	for _, p := range []arbortest.Caller{ana, bo} {
		joined, err := arbortest.CallAs(p.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "player", Name: p.Identity.Subject})
		require.NoError(t, err)
		seat[p.Identity.Subject] = joined.ID
	}
	// the table keeps each player's sheet: an actor's write naming its owner
	declared, err := n.App.Artifacts.Declare(json.RawMessage(`{"kinds": {"sheet": {"search": "lexical"}, "lore": {"search": "lexical"}}}`))
	require.NoError(t, err)
	table := artifacts.Access{Scope: domain.ModuleScope{App: app, Session: sid}, Decl: artifacts.DeclOf(declared),
		Caller: artifacts.Caller{Actor: &artifacts.ActorCaller{ID: opened.EntryAgent, Session: sid, Definition: "table",
			Config: artifacts.Config{Kinds: []string{"sheet"}, Write: []string{"sheet"}}}}}
	for name, sheet := range map[string]struct{ owner, text string }{
		"wren": {"ana", "Wren the wolf-friend"}, "tamsin": {"bo", "Tamsin who fears the wolf"}} {
		_, err := n.App.Artifacts.Write(n.Ctx, table, artifacts.Write{Kind: "sheet", Name: name, Content: []byte(sheet.text), Owner: seat[sheet.owner]})
		require.NoError(t, err)
	}
	call := func(method, path, body, token string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/artifacts"+path, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "text/markdown")
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	q := "?session=" + sid

	code, body := call(http.MethodPut, "/items/lore/mill"+q, "an old mill where the wolf sleeps", ops.Token)
	require.Equal(t, http.StatusCreated, code, body)

	code, body = call(http.MethodGet, "/items"+q, "", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"name":"wren"`, "its own")
	assert.NotContains(t, body, `"name":"tamsin"`, "never another's")
	assert.NotContains(t, body, `"name":"mill"`, "nor a kind its role is granted nothing of")
	code, body = call(http.MethodGet, "/items/sheet/wren"+q, "", ana.Token)
	assert.Equal(t, http.StatusOK, code, body)
	code, body = call(http.MethodGet, "/items/sheet/wren/versions"+q, "", ana.Token)
	assert.Equal(t, http.StatusOK, code, body)
	code, _ = call(http.MethodGet, "/items/sheet/tamsin"+q, "", ana.Token)
	assert.Equal(t, http.StatusNotFound, code, "another's is not found")
	code, _ = call(http.MethodGet, "/items/lore/mill"+q, "", ana.Token)
	assert.Equal(t, http.StatusNotFound, code)

	code, body = call(http.MethodGet, "/search?q=wolf&session="+sid, "", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "sheet/wren", "search reaches its own")
	assert.NotContains(t, body, "tamsin")
	assert.NotContains(t, body, "lore/mill")

	// a write needs a grant of the module: granted nothing, it writes
	// nothing through the routes, not its own instance, not a new one
	for _, w := range []struct{ method, path, what string }{
		{http.MethodPut, "/items/sheet/wren", "its own"},
		{http.MethodPatch, "/items/sheet/wren", "its own, by a patch"},
		{http.MethodDelete, "/items/sheet/wren", "its own, deleted"},
		{http.MethodPut, "/items/sheet/ash", "a new one it would own"},
		{http.MethodPut, "/items/sheet/tamsin", "another's"},
		{http.MethodPut, "/items/lore/tide", "a kind it may not create"},
	} {
		body := "Wren, wounded"
		if w.method == http.MethodDelete {
			body = ""
		}
		code, body = call(w.method, w.path+q, body, ana.Token)
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", w.what, body)
		assert.Contains(t, body, `"code":"auth.forbidden"`, w.what)
	}
	code, body = call(http.MethodGet, "/items/sheet/wren"+q, "", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "Wren the wolf-friend", "nothing was written")
	assert.Contains(t, body, `"version":1`)
	code, _ = call(http.MethodGet, "/items/sheet/ash"+q, "", ana.Token)
	assert.Equal(t, http.StatusNotFound, code, "nothing was created")

	stranger := n.Identity("cy", "player")
	code, _ = call(http.MethodGet, "/items"+q, "", stranger.Token)
	assert.Equal(t, http.StatusForbidden, code, "no standing in the session: still refused")
}

// Creating takes a grant, and the creator owns what it creates (the owner,
// 2026-11-05), through the edge: a role granted artifacts.create:sheet PUTs
// a new sheet (owned by its creator), writes, patches and deletes its own
// and nothing of another's, and reads nothing of another's; a role granted
// only artifacts.read:sheet reads every sheet and creates none (before, a
// kind declared owner: true let it create one).

const creatorsApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'Keep the sheets.' }).wake('chat').participants(['gm', 'maker', 'reader']);

export default bundle({
  app: 'creators',
  roots: [table],
  session: { roles: {
    gm: { max: 1, principal: true, may: ['artifacts.*'] },
    maker: { max: 4, may: ['artifacts.create:sheet', 'artifacts.create:stat'] },
    reader: { max: 4, may: ['artifacts.read:sheet'] },
  }, exposed: [table] },
  uses: { artifacts: { kinds: {
    sheet: { search: 'lexical' },
    stat: { schema: { type: 'object', properties: { name: { type: 'string' }, hp: { type: 'integer' } }, required: ['name'] } },
  } } },
});
`

func TestARoleGrantedCreateMakesAndKeepsItsOwnAndAReaderCreatesNothing(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(creatorsApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"gm":     {domain.AdmitAudience(domain.AudienceService), domain.AdmitAudience(domain.AudienceEmployee)},
		"maker":  {domain.AdmitAudience("player")},
		"reader": {domain.AdmitAudience("player")}},
	})
	ops := n.Identity("ops", domain.AudienceEmployee)
	sid := n.OpenAs(ops, app, nil).Session.ID
	ana, bo, cy := n.Identity("ana", "player"), n.Identity("bo", "player"), n.Identity("cy", "player")
	for _, j := range []struct {
		p    arbortest.Caller
		role string
	}{{ana, "maker"}, {bo, "maker"}, {cy, "reader"}} {
		_, err := arbortest.CallAs(j.p.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: j.role, Name: j.p.Identity.Subject})
		require.NoError(t, err)
	}
	call := func(method, path, ctype, body, token string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+"/v1/apps/"+app+"/m/artifacts"+path+"?session="+sid, strings.NewReader(body))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(b)
	}
	const md, patch = "text/markdown", "application/merge-patch+json"
	yours := func(body string) bool {
		t.Helper()
		var v struct {
			Artifact struct{ Yours bool } `json:"artifact"`
		}
		require.NoError(t, json.Unmarshal([]byte(body), &v), body)
		return v.Artifact.Yours
	}

	// a maker creates its own and owns it
	code, body := call(http.MethodPut, "/items/sheet/wren", md, "Wren the wolf-friend", ana.Token)
	require.Equal(t, http.StatusCreated, code, body)
	assert.True(t, yours(body), "the creator owns it")
	code, body = call(http.MethodPut, "/items/sheet/tamsin", md, "Tamsin who fears the wolf", bo.Token)
	require.Equal(t, http.StatusCreated, code, body)
	assert.True(t, yours(body), "the creator owns it")

	// writes its own whole
	code, body = call(http.MethodPut, "/items/sheet/wren", md, "Wren, wounded", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"version":2`)
	assert.True(t, yours(body), "a later write keeps the owner")
	code, body = call(http.MethodGet, "/items/sheet/wren", "", "", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "Wren, wounded")

	// and patches its own structured one, not another's
	code, body = call(http.MethodPut, "/items/stat/wren", "application/json", `{"name":"Wren","hp":12}`, ana.Token)
	require.Equal(t, http.StatusCreated, code, body)
	code, body = call(http.MethodPatch, "/items/stat/wren", patch, `{"hp":7}`, ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"version":2`)
	code, body = call(http.MethodPatch, "/items/stat/wren", patch, `{"hp":1}`, bo.Token)
	assert.Equal(t, http.StatusForbidden, code, "not another's: %s", body)

	// nothing of another's: no write, no delete, no read
	for _, w := range []struct{ method, ctype, body, what string }{
		{http.MethodPut, md, "Tamsin, gone", "another's, whole"},
		{http.MethodDelete, "", "", "another's, deleted"},
	} {
		code, body = call(w.method, "/items/sheet/tamsin", w.ctype, w.body, ana.Token)
		assert.Equal(t, http.StatusForbidden, code, "%s: %s", w.what, body)
		assert.Contains(t, body, `"code":"auth.forbidden"`, w.what)
	}
	code, body = call(http.MethodGet, "/items/sheet/tamsin", "", "", ana.Token)
	assert.Equal(t, http.StatusNotFound, code, "another's is not found: %s", body)
	code, body = call(http.MethodGet, "/items", "", "", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"name":"wren"`)
	assert.NotContains(t, body, `"name":"tamsin"`)

	// a reader reads every sheet and creates none, writes none
	code, body = call(http.MethodGet, "/items/sheet/tamsin", "", "", cy.Token)
	assert.Equal(t, http.StatusOK, code, body)
	code, body = call(http.MethodPut, "/items/sheet/ash", md, "Ash", cy.Token)
	assert.Equal(t, http.StatusForbidden, code, "a reader creates nothing: %s", body)
	assert.Contains(t, body, `"code":"auth.forbidden"`)
	code, body = call(http.MethodPut, "/items/sheet/wren", md, "Wren, taken", cy.Token)
	assert.Equal(t, http.StatusForbidden, code, "nor writes another's: %s", body)
	code, _ = call(http.MethodGet, "/items/sheet/ash", "", "", ops.Token)
	assert.Equal(t, http.StatusNotFound, code, "nothing was created")

	// its own deleted, the name is created again by another, who owns it
	code, body = call(http.MethodDelete, "/items/sheet/wren", "", "", ana.Token)
	require.Equal(t, http.StatusOK, code, body)
	code, body = call(http.MethodPut, "/items/sheet/wren", md, "Wren the second", bo.Token)
	require.Equal(t, http.StatusOK, code, "a name with versions answers 200: %s", body)
	assert.True(t, yours(body), "its new creator owns it")
	code, body = call(http.MethodPut, "/items/sheet/wren", md, "Wren, mine again", ana.Token)
	assert.Equal(t, http.StatusForbidden, code, "the old owner writes nothing of it: %s", body)
	code, body = call(http.MethodGet, "/items/sheet/wren", "", "", ops.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, `"owner":"bo"`, "an operator sees whose")
}
