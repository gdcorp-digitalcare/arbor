package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	mem "github.com/loaapp/arbor/module/memory"
	"github.com/loaapp/arbor/module/memory/store/memory"
	"github.com/loaapp/arbor/module/moduletest"
)

type clock struct{ t time.Time }

func (c *clock) Now() time.Time { return c.t }

var t0 = time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC)

// The RPG's declaration: campaign notes across the partition, the
// narrators' secrets among a group, tonight's scene in the session.
const campaign = `{
  "groups": {"narrator": ["table", "whisper"]},
  "notes": {
    "world":   {"across": "partition", "description": "where we are"},
    "secrets": {"across": "partition", "among": "narrator"},
    "scene":   {}
  },
  "scopes": ["session/definition", "app/all"]
}`

func newModule(t *testing.T) (*mem.Module, *memory.Store, module.Declared) {
	t.Helper()
	store := memory.New()
	m := mem.New(store, &clock{t0})
	d, err := m.Declare(json.RawMessage(campaign))
	require.NoError(t, err)
	return m, store, d
}

func sessionRef(id, partition string) module.SessionRef {
	return module.SessionRef{ID: id, App: "rpg", Partition: partition, Revision: 1}
}

func actor(s module.SessionRef, id, def, parent string) module.ActorScope {
	return module.ActorScope{Session: s, Actor: id, Definition: def, Parent: parent, Kind: domain.DefinitionAgent}
}

func callMethod(t *testing.T, k module.Capability, method, callID string, args any) json.RawMessage {
	t.Helper()
	out, err := callMethodErr(k, method, callID, args)
	require.NoError(t, err, "%s %v", method, args)
	return out
}

func callMethodErr(k module.Capability, method, callID string, args any) (json.RawMessage, error) {
	raw, _ := json.Marshal(args)
	return k.Methods()[method](context.Background(), module.CallInfo{CallID: callID}, raw)
}

func callTool(k module.Capability, name, callID string, args any) (json.RawMessage, error) {
	raw, _ := json.Marshal(args)
	for _, tl := range k.Tools() {
		if tl.Name == name {
			return tl.Call(context.Background(), module.CallInfo{CallID: callID}, raw)
		}
	}
	panic("no tool " + name)
}

func keys(t *testing.T, k module.Capability) []string {
	t.Helper()
	var out struct {
		Notes []mem.NoteJSON `json:"notes"`
	}
	require.NoError(t, json.Unmarshal(callMethod(t, k, "list", "", nil), &out))
	ks := []string{}
	for _, n := range out.Notes {
		ks = append(ks, n.Key+"@"+n.Scope)
	}
	return ks
}

func TestModuleContract(t *testing.T) {
	clk := &clock{t0}
	m := mem.New(memory.New(), clk)
	// memory stores nothing for a write that changes nothing
	// (TestAnIdenticalWriteStoresNothing): the shared check says so, and
	// writes a different note to see a new call id change the state
	moduletest.Run(t, m, moduletest.Spec{
		Declaration:     json.RawMessage(`{}`),
		Write:           "write",
		WriteArgs:       json.RawMessage(`{"key":"pet","text":"a cat"}`),
		OtherWriteArgs:  json.RawMessage(`{"key":"pet","text":"a dog"}`),
		IdenticalIsNoop: true,
		Read:            "read",
		ReadArgs:        json.RawMessage(`{"key":"pet"}`),
		Now:             clk.Now,
		Advance:         func(d time.Duration) { clk.t = clk.t.Add(d) },
	})
}

// A write that changes nothing stores nothing: no version, no new stamp;
// the tool says so (found live: a weak model rewrote the same note turn
// after turn). The call id still takes precedence.
func TestAnIdenticalWriteStoresNothing(t *testing.T) {
	m, store, d := newModule(t)
	table := m.For(actor(sessionRef("ev1", "camp"), "table-1", "table", ""), d)
	out, err := callTool(table, "remember", "t1", map[string]any{"key": "pet", "text": "a cat"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1}`, string(out))
	out, err = callTool(table, "remember", "t2", map[string]any{"key": "pet", "text": "a cat"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1,"unchanged":true}`, string(out))
	n, ok, err := store.Get(context.Background(), mem.Ref{App: "rpg", Session: "ev1", Among: mem.AmongActor, Owner: "table-1", Key: "pet"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.EqualValues(t, 1, n.Version)
	assert.Equal(t, "t1", n.CallID, "the stamp is the write that stored")
	out, err = callTool(table, "remember", "t3", map[string]any{"key": "pet", "text": "a cat", "description": "the pet"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":2}`, string(out), "a new description is a change")
	out, err = callTool(table, "remember", "t2", map[string]any{"key": "pet", "text": "a dog"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1,"unchanged":true}`, string(out), "a repeated call id returns its first result")
}

func TestDeclare(t *testing.T) {
	m := mem.New(memory.New(), &clock{t0})
	d, err := m.Declare(json.RawMessage(campaign))
	require.NoError(t, err)
	assert.JSONEq(t, `{"groups":{"narrator":["table","whisper"]},"notes":{
		"world":{"across":"partition","among":"all","description":"where we are"},
		"secrets":{"across":"partition","among":"narrator"},
		"scene":{"across":"session","among":"all"}},
		"scopes":["app/all","session/definition"]}`, string(d), "pinned canonical")
	d, err = m.Declare(json.RawMessage(`null`))
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(d), "null declares working memory only")

	for _, c := range []struct{ decl, field, code string }{
		{`{"notes":{"x":{"among":"crew"}}}`, "notes.x.among", "unknown_group"},
		{`{"notes":{"x":{"across":"partition","among":"actor"}}}`, "notes.x", "enum"},
		{`{"notes":{"x":{"across":"galaxy"}}}`, "notes.x", "enum"},
		{`{"notes":{"two words":{}}}`, "notes.two words", "format"},
		{`{"groups":{"all":["table"]}}`, "groups.all", "format.group"},
		{`{"groups":{"crew":[]}}`, "groups.crew", "required"},
		{`{"scopes":["partition/actor"]}`, "scopes[0]", "enum"},
		{`{"scopes":["session"]}`, "scopes[0]", "enum"},
		{`{"scopes":["app/crew"]}`, "scopes[0]", "unknown_group"},
		{`{"keys":{}}`, "", "format"},
	} {
		_, err := m.Declare(json.RawMessage(c.decl))
		require.Error(t, err, c.decl)
		de := domain.As(err)
		require.NotNil(t, de, c.decl)
		require.NotEmpty(t, de.Details, c.decl)
		assert.Equal(t, c.field, de.Details[0].Field, c.decl)
		assert.Equal(t, c.code, de.Details[0].Code, c.decl)
	}
}

// Visibility across the two axes: one partition, two evenings (sessions);
// the narrators (table, a whisper), a player-facing child, a chronicler.
func TestVisibility(t *testing.T) {
	m, _, d := newModule(t)
	ev1, ev2 := sessionRef("ev1", "camp"), sessionRef("ev2", "camp")
	other := sessionRef("ev9", "other-camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	whisper := m.For(actor(ev1, "whisper-1", "whisper", ""), d)
	npc := m.For(actor(ev1, "npc-1", "npc", "table-1"), d)
	sibling := m.For(actor(ev1, "npc-2", "npc", "table-1"), d)
	chronicler := m.For(actor(ev1, "chron-1", "chronicler", ""), d)
	table2 := m.For(actor(ev2, "table-2", "table", ""), d)
	whisper2 := m.For(actor(ev2, "whisper-2", "whisper", ""), d)
	elsewhere := m.For(actor(other, "table-9", "table", ""), d)

	callMethod(t, table, "write", "c1", map[string]any{"key": "world", "text": "the city of Vell"})
	callMethod(t, table, "write", "c2", map[string]any{"key": "secrets", "text": "the mayor is a ghost"})
	callMethod(t, table, "write", "c3", map[string]any{"key": "scene", "text": "the inn"})
	callMethod(t, table, "write", "c4", map[string]any{"key": "mood", "text": "grim"}) // working memory
	assert.Empty(t, keys(t, npc)[2:], "a child of the table sees the partition's and the session's, not its parent's memory")
	_ = sibling

	assert.Equal(t, []string{"world@partition/all", "secrets@partition/narrator", "scene@session/all", "mood@session/actor"}, keys(t, table))
	assert.Equal(t, []string{"world@partition/all", "secrets@partition/narrator", "scene@session/all"}, keys(t, whisper), "a narrator; not the table's own memory")
	assert.Equal(t, []string{"world@partition/all", "scene@session/all"}, keys(t, chronicler), "not a narrator")
	assert.Equal(t, []string{"world@partition/all", "secrets@partition/narrator"}, keys(t, table2), "the next evening: the partition's notes, not the session's")
	assert.Equal(t, []string{"world@partition/all", "secrets@partition/narrator"}, keys(t, whisper2))
	assert.Empty(t, keys(t, elsewhere), "another partition sees none of it")
}

func TestScopesAnActorMayWrite(t *testing.T) {
	m, _, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	npc := m.For(actor(ev1, "npc-1", "npc", "table-1"), d)
	sibling := m.For(actor(ev1, "npc-2", "npc", "table-1"), d)
	chronicler := m.For(actor(ev1, "chron-1", "chronicler", ""), d)
	solo := m.For(actor(sessionRef("ev0", ""), "solo-1", "table", ""), d)

	_, err := callMethodErr(npc, "write", "c1", map[string]any{"key": "plan", "text": "flee", "scope": "session/subtree"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "subtree is not among the declared scopes: %v", err)
	_, err = callMethodErr(chronicler, "write", "c2", map[string]any{"key": "secrets", "text": "x"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "a group's note is written by its participants only: %v", err)
	_, err = callMethodErr(table, "write", "c3", map[string]any{"key": "world", "text": "x", "scope": "session/all"})
	assert.True(t, domain.HasCode(err, "req.invalid"), "a declared key stays at its scope: %v", err)
	_, err = callMethodErr(solo, "write", "c4", map[string]any{"key": "world", "text": "x"})
	assert.True(t, domain.HasCode(err, mem.CodeNoPartition), "a partition note needs a partition: %v", err)

	callMethod(t, npc, "write", "c5", map[string]any{"key": "lead", "text": "the docks", "scope": "session/definition"})
	assert.Contains(t, keys(t, sibling), "lead@session/definition", "every instance of the definition")
	assert.NotContains(t, keys(t, table), "lead@session/definition")
	callMethod(t, chronicler, "write", "c6", map[string]any{"key": "supervisor:loop:1", "text": "x", "scope": "app/all"})
	assert.Contains(t, keys(t, m.For(actor(sessionRef("other", "p"), "x", "anyone", ""), d)), "supervisor:loop:1@app/all", "every session of the app")
}

func TestSubtreeAmong(t *testing.T) {
	m := mem.New(memory.New(), &clock{t0})
	d, err := m.Declare(json.RawMessage(`{"notes":{"tone":{"among":"subtree"}}}`))
	require.NoError(t, err)
	s := sessionRef("s1", "")
	root := m.For(actor(s, "root", "lead", ""), d)
	kid := m.For(actor(s, "kid", "helper", "root"), d)
	kid2 := m.For(actor(s, "kid2", "helper", "root"), d)
	grandkid := m.For(actor(s, "gk", "helper", "kid"), d)
	other := m.For(actor(s, "other", "lead", ""), d)
	callMethod(t, kid, "write", "c1", map[string]any{"key": "tone", "text": "warm"})
	assert.Equal(t, []string{"tone@session/subtree"}, keys(t, root), "the parent")
	assert.Equal(t, []string{"tone@session/subtree"}, keys(t, kid2), "a sibling")
	assert.Empty(t, keys(t, grandkid), "not a grandchild")
	assert.Empty(t, keys(t, other), "not another root")
}

func TestToolsAndContext(t *testing.T) {
	m, _, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	whisper := m.For(actor(ev1, "whisper-1", "whisper", ""), d)

	var names []string
	for _, tl := range table.Tools() {
		names = append(names, tl.Name)
	}
	assert.Equal(t, []string{"remember", "recall", "forget"}, names)
	assert.Equal(t, []string{"scene", "secrets", "world"}, table.Tools()[0].Keys, "remember names the declared keys it writes (the leaked-call guard's tags)")
	assert.Equal(t, []string{"scene", "world"}, m.For(actor(ev1, "chron-1", "chronicler", ""), d).Tools()[0].Keys, "not a group's key the actor is not in")

	out, err := callTool(table, "remember", "t1", map[string]any{"key": "Fact:Pet", "text": "a cat named Moss", "description": "the customer's pet"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1}`, string(out))
	for _, bad := range []map[string]any{
		{"key": "a key with spaces", "text": "x"},
		{"key": "pet", "text": strings.Repeat("x", 401)},
		{"key": "card", "text": "4111 1111 1111 1111"},
		{"key": "pet", "text": ""},
		{"key": "pet", "text": "x", "scope": "partition/all"},
	} {
		_, err := callTool(table, "remember", "t-bad", bad)
		assert.Error(t, err, "%v", bad)
	}
	_, err = callTool(table, "remember", "t2", map[string]any{"key": "world", "text": "Vell, a city of canals and " + strings.Repeat("ghosts ", 80)})
	require.NoError(t, err, "a declared key is the app's: its length is the note's, not a fact's")
	_, err = callTool(whisper, "remember", "t3", map[string]any{"key": "secrets", "text": "the mayor is a ghost"})
	require.NoError(t, err, "a declared key's name is not checked for secrets")
	_, err = callTool(table, "remember", "t4", map[string]any{"key": "scene", "text": "the inn", "_conversation": "we walk into the inn"})
	require.NoError(t, err, "a declared note is the app's: never refused as an echo")
	_, err = callTool(table, "remember", "t5", map[string]any{"key": "plan", "text": "walk into the inn", "_conversation": "we walk into the inn"})
	require.ErrorContains(t, err, "never remember your own conversation", "working memory is")

	out, err = callTool(table, "recall", "", map[string]any{"key": "fact:pet"})
	require.NoError(t, err)
	assert.JSONEq(t, `"a cat named Moss"`, string(out))
	out, err = callTool(table, "recall", "", map[string]any{"key": "dog"})
	require.NoError(t, err, "a key not written yet is an answer, not a failure to retry")
	assert.Contains(t, string(out), `"found":false`)
	assert.Contains(t, string(out), `"pet"`, "it lists the keys that exist")
	assert.Contains(t, string(out), "do not retry")

	ctxText, err := table.Context(context.Background())
	require.NoError(t, err)
	assert.Contains(t, ctxText, "Notes (partition):\n- world: Vell", "a declared note is pushed in full")
	assert.Contains(t, ctxText, "Notes (partition, narrator):\n- secrets: the mayor is a ghost")
	assert.Contains(t, ctxText, "Notes (session):\n- scene: the inn")
	assert.Contains(t, ctxText, mem.IndexHeader+"\n- pet — the customer's pet", "working memory is indexed")
	assert.NotContains(t, ctxText, "Moss", "its text is a recall away")

	out, err = callTool(table, "forget", "t6", map[string]any{"key": "pet"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"key":"pet","deleted":true}`, string(out))
	out, err = callTool(table, "forget", "t6", map[string]any{"key": "pet"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"key":"pet","deleted":true}`, string(out), "the repeated call returns its first result")
	ctxText, _ = table.Context(context.Background())
	assert.NotContains(t, ctxText, mem.IndexHeader)
}

func TestIdempotentWrite(t *testing.T) {
	m, store, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	callMethod(t, table, "write", "step-7/1", map[string]any{"key": "world", "text": "first"})
	callMethod(t, table, "write", "step-7/1", map[string]any{"key": "world", "text": "first"})
	n, ok, err := store.Get(context.Background(), mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "world"})
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, int64(1), n.Version, "one note, one version")
	assert.Equal(t, "table-1", n.By)
	assert.Equal(t, t0, n.UpdatedAt)
}

func TestLifecycle(t *testing.T) {
	m, _, d := newModule(t)
	ev1, fork := sessionRef("ev1", "camp"), sessionRef("ev1-fork", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	callMethod(t, table, "write", "c1", map[string]any{"key": "world", "text": "Vell"})
	callMethod(t, table, "write", "c2", map[string]any{"key": "scene", "text": "the inn"})
	callMethod(t, table, "write", "c3", map[string]any{"key": "mood", "text": "grim"})
	renamed := map[string]string{"table-1": "table-f"} // a fork gives the actors it copies new ids
	require.NoError(t, m.SessionForkedAs(context.Background(), ev1, fork, 42, time.Time{}, renamed))
	require.NoError(t, m.SessionForkedAs(context.Background(), ev1, fork, 42, time.Time{}, renamed), "idempotent")
	forked := m.For(actor(fork, "table-f", "table", ""), d)
	assert.Equal(t, []string{"world@partition/all", "scene@session/all", "mood@session/actor"}, keys(t, forked), "session notes copied (the actor's to its new id), partition notes shared")
	assert.Equal(t, []string{"world@partition/all", "scene@session/all"}, keys(t, m.For(actor(fork, "table-1", "table", ""), d)), "the old id owns nothing in the fork")

	callMethod(t, forked, "write", "c4", map[string]any{"key": "scene", "text": "the road"})
	callMethod(t, forked, "write", "c5", map[string]any{"key": "world", "text": "Vell, burning"})
	out := callMethod(t, table, "read", "", map[string]any{"key": "scene"})
	assert.Contains(t, string(out), `"text":"the inn"`, "the copy is the fork's own")
	out = callMethod(t, table, "read", "", map[string]any{"key": "world"})
	assert.Contains(t, string(out), `"text":"Vell, burning"`, "the partition's note is one note")

	require.NoError(t, m.SessionClosed(context.Background(), ev1))
	assert.Len(t, keys(t, table), 3, "closing keeps everything")
	require.NoError(t, m.SessionDeleted(context.Background(), ev1))
	assert.Equal(t, []string{"world@partition/all"}, keys(t, table), "deleting the session drops its notes")
	assert.Len(t, keys(t, forked), 3, "the fork's stay")
}

func serve(t *testing.T, m *mem.Module, method, path string, body any, req module.Request) (*httptest.ResponseRecorder, error) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
	}
	r := httptest.NewRequest(method, "/x"+path, &buf)
	u := r.URL.Path[len("/x"):]
	rt, vals, ok := module.Match(m, method, u)
	require.True(t, ok, "%s %s", method, u)
	w := httptest.NewRecorder()
	return w, module.Serve(w, r, rt, vals, req)
}

func TestRoutes(t *testing.T) {
	m, _, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	callMethod(t, table, "write", "c1", map[string]any{"key": "world", "text": "Vell"})
	callMethod(t, table, "write", "c2", map[string]any{"key": "secrets", "text": "ghost mayor"})
	callMethod(t, table, "write", "c3", map[string]any{"key": "mood", "text": "grim"})

	scope := domain.ModuleScope{App: "rpg", Partition: "camp", Session: "ev1"}
	player := domain.Participant{ID: "p1", Role: "player", Subject: "ann"}
	granted := module.Request{Scope: scope, Declared: d, Caller: domain.Caller{Identity: domain.Identity{Subject: "ann", Audience: "player"}, Kind: domain.CallerParticipant, Participant: &player, Grants: []string{mem.ActionRead, mem.ActionWrite}}}
	readOnly := granted
	readOnly.Caller.Grants = []string{mem.ActionRead}
	op := module.Request{Scope: domain.ModuleScope{App: "rpg"}, Declared: d, Caller: domain.Caller{Identity: domain.Identity{Subject: "gm", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}}

	items := func(w *httptest.ResponseRecorder) []string {
		var out struct {
			Items []mem.NoteJSON `json:"items"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		ks := []string{}
		for _, n := range out.Items {
			ks = append(ks, n.Key)
		}
		return ks
	}

	t.Run("a granted participant sees what is among all", func(t *testing.T) {
		w, err := serve(t, m, http.MethodGet, "/session/notes", nil, granted)
		require.NoError(t, err)
		assert.Equal(t, []string{"world"}, items(w), "never the narrators' secrets nor an actor's memory")
		_, err = serve(t, m, http.MethodGet, "/session/notes/secrets", nil, granted)
		assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	})
	t.Run("a granted participant writes the declared notes among all", func(t *testing.T) {
		w, err := serve(t, m, http.MethodPut, "/session/notes/scene", map[string]any{"text": "the docks"}, granted)
		require.NoError(t, err)
		assert.JSONEq(t, `{"key":"scene","scope":"session/all","version":1,"written":true}`, w.Body.String())
		out := callMethod(t, table, "read", "", map[string]any{"key": "scene"})
		assert.Contains(t, string(out), `"by":"participant:ann"`, "one path, one stamp of who wrote")
		_, err = serve(t, m, http.MethodPut, "/session/notes/secrets", map[string]any{"text": "x"}, granted)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
		_, err = serve(t, m, http.MethodPut, "/session/notes/anything", map[string]any{"text": "x"}, granted)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	})
	t.Run("an admin scope alone reads as a participant", func(t *testing.T) {
		admin := granted
		admin.Caller = domain.NewCaller(domain.Identity{Subject: "ann", Audience: "player", Scopes: []string{domain.ScopeAdminRead}}, scope, nil, &player, []string{mem.ActionRead, mem.ActionWrite})
		w, err := serve(t, m, http.MethodGet, "/session/notes", nil, admin)
		require.NoError(t, err)
		assert.Equal(t, []string{"world", "scene"}, items(w), "never the narrators' secrets")
	})
	t.Run("a participant granted read only does not write", func(t *testing.T) {
		_, err := serve(t, m, http.MethodPut, "/session/notes/scene", map[string]any{"text": "x"}, readOnly)
		assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	})
	t.Run("an operator sees everything and writes what the declaration names", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/x/notes?session=ev1&partition=camp", nil)
		rt, vals, ok := module.Match(m, http.MethodGet, "/notes")
		require.True(t, ok)
		w := httptest.NewRecorder()
		require.NoError(t, module.Serve(w, r, rt, vals, op))
		assert.Equal(t, []string{"world", "secrets", "scene", "mood"}, items(w))

		w, err := serve(t, m, http.MethodPut, "/notes/world", map[string]any{"text": "The Drowned City", "scope": "partition/all"}, op)
		require.Error(t, err, "a partition note needs ?partition=")
		r = httptest.NewRequest(http.MethodPut, "/x/notes/world?partition=camp", strings.NewReader(`{"text":"The Drowned City","scope":"partition/all"}`))
		r.Header.Set("Idempotency-Key", "k1")
		rt, vals, ok = module.Match(m, http.MethodPut, "/notes/world")
		require.True(t, ok)
		w = httptest.NewRecorder()
		require.NoError(t, module.Serve(w, r, rt, vals, op))
		out := callMethod(t, table, "read", "", map[string]any{"key": "world"})
		assert.Contains(t, string(out), `"by":"operator:gm"`)
		assert.Contains(t, string(out), `"text":"The Drowned City"`)

		r = httptest.NewRequest(http.MethodDelete, "/x/notes/mood?session=ev1&scope=session/actor&owner=table-1", nil)
		rt, vals, ok = module.Match(m, http.MethodDelete, "/notes/mood")
		require.True(t, ok)
		w = httptest.NewRecorder()
		require.NoError(t, module.Serve(w, r, rt, vals, op))
		assert.JSONEq(t, `{"key":"mood","scope":"session/actor","deleted":true}`, w.Body.String(), "an operator curates an actor's memory")
	})
}

// A write outside what the bundle declares is refused for every caller,
// the operator too (live RPG kernel run N8: an operator's PUT of the
// declared note secrets with scope "partition" answered 200 and stored an
// undeclared note at partition/all beside the narrators' one). The rule is
// the declaration's: a declared key at its declared scope, an undeclared
// key in working memory or at a scope uses.memory.scopes lists. The
// refusal is the one an actor gets: req.invalid with the scope detail.
func TestAWriteOutsideTheDeclarationIsRefusedForEveryone(t *testing.T) {
	m, store, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	callMethod(t, table, "write", "c1", map[string]any{"key": "secrets", "text": "ghost mayor"})
	op := module.Request{Scope: domain.ModuleScope{App: "rpg", Partition: "camp"}, Declared: d,
		Caller: domain.Caller{Identity: domain.Identity{Subject: "gm", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}}
	refused := func(t *testing.T, err error, code string) {
		t.Helper()
		require.Error(t, err)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		de := domain.As(err)
		require.NotEmpty(t, de.Details, "%v", err)
		assert.Equal(t, "scope", de.Details[0].Field)
		assert.Equal(t, code, de.Details[0].Code)
	}
	partitionNotes := func() []string {
		ns, err := store.List(context.Background(), mem.Filter{App: "rpg", Partitions: []string{"camp"}})
		require.NoError(t, err)
		out := []string{}
		for _, n := range ns {
			out = append(out, n.Key+"@"+n.Scope().String())
		}
		return out
	}

	t.Run("a declared key at another scope", func(t *testing.T) {
		_, err := serve(t, m, http.MethodPut, "/partition/notes/secrets", map[string]any{"text": "stray", "scope": "partition"}, op)
		refused(t, err, "declared")
		_, err = serve(t, m, http.MethodPut, "/partition/notes/world", map[string]any{"text": "stray", "scope": "partition/narrator"}, op)
		refused(t, err, "declared")
		assert.Equal(t, []string{"secrets@partition/narrator"}, partitionNotes(), "nothing stored beside the declared note")
	})
	t.Run("an undeclared key at a scope the declaration does not list", func(t *testing.T) {
		_, err := serve(t, m, http.MethodPut, "/partition/notes/title", map[string]any{"text": "The Drowned City", "scope": "partition/all"}, op)
		refused(t, err, "not_allowed")
		_, err = serve(t, m, http.MethodPut, "/partition/notes/title", map[string]any{"text": "The Drowned City"}, op)
		refused(t, err, "not_allowed")
		_, ok, err := store.Get(context.Background(), mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "title"})
		require.NoError(t, err)
		assert.False(t, ok)
	})
	t.Run("inside the declaration an operator writes", func(t *testing.T) {
		w, err := serve(t, m, http.MethodPut, "/partition/notes/secrets", map[string]any{"text": "the mayor is two ghosts"}, op)
		require.NoError(t, err)
		assert.Contains(t, w.Body.String(), `"scope":"partition/narrator"`, "a declared key without a scope is its declared one")
		_, err = serve(t, m, http.MethodPut, "/partition/notes/secrets", map[string]any{"text": "three ghosts", "scope": "partition/narrator"}, op)
		require.NoError(t, err)
		_, err = serve(t, m, http.MethodPut, "/notes/rules", map[string]any{"text": "pbta", "scope": "app/all"}, op)
		require.NoError(t, err, "an undeclared key at a listed scope")
		r := httptest.NewRequest(http.MethodPut, "/x/notes/mood?session=ev1", strings.NewReader(`{"text":"grim","scope":"session/actor","owner":"table-1"}`))
		atApp := op
		atApp.Scope = domain.ModuleScope{App: "rpg"}
		rt, vals, ok := module.Match(m, http.MethodPut, "/notes/mood")
		require.True(t, ok)
		require.NoError(t, module.Serve(httptest.NewRecorder(), r, rt, vals, atApp), "an actor's working memory, its owner named")
	})
	t.Run("an operator still deletes a stray note", func(t *testing.T) {
		_, err := store.Put(context.Background(), mem.Write{Ref: mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "secrets"}, Text: "stray",
			Call: mem.Call{App: "rpg", By: "operator:gm", At: t0}})
		require.NoError(t, err)
		_, err = serve(t, m, http.MethodDelete, "/partition/notes/secrets?scope=partition/all", nil, op)
		require.NoError(t, err, "a note an earlier declaration allowed is cleaned up")
	})
}

// A delete says what it removed (live RPG rerun N4: DELETE
// …/partition/notes/secrets without the scope and owner answered 200
// deleted: true and removed nothing, because a note's identity includes
// its scope and owner). A delete that matches no note answers deleted:
// false (the tool and the method) and 404 not_found.note on the route,
// naming the scope looked in. Without a scope, the one note of that key the
// caller may write is the one removed; with several, the caller chooses.
func TestDeleteSaysWhatItRemoved(t *testing.T) {
	m, _, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	callMethod(t, table, "write", "c1", map[string]any{"key": "secrets", "text": "ghost mayor"})
	callMethod(t, table, "write", "c2", map[string]any{"key": "lead", "text": "the docks", "scope": "session/definition"})

	op := module.Request{Scope: domain.ModuleScope{App: "rpg", Partition: "camp"}, Declared: d,
		Caller: domain.Caller{Identity: domain.Identity{Subject: "gm", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}}
	// a stray copy of the key beside the narrators' note (one an earlier
	// declaration allowed: no write outside this one lands, Within)
	_, err := m.Store().Put(context.Background(), mem.Write{Ref: mem.Ref{App: "rpg", Partition: "camp", Among: mem.AmongAll, Key: "secrets"}, Text: "stray",
		Call: mem.Call{App: "rpg", By: "operator:gm", At: t0}})
	require.NoError(t, err)

	t.Run("several notes of the key: the caller chooses", func(t *testing.T) {
		_, err := serve(t, m, http.MethodDelete, "/partition/notes/secrets", nil, op)
		require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		de := domain.As(err)
		assert.Contains(t, de.Reason, "partition/all")
		assert.Contains(t, de.Reason, "partition/narrator")
		require.NotEmpty(t, de.Details)
		assert.Equal(t, "scope", de.Details[0].Field)
		assert.Contains(t, keys(t, table), "secrets@partition/narrator", "nothing was removed")
	})
	t.Run("a scope names one", func(t *testing.T) {
		w, err := serve(t, m, http.MethodDelete, "/partition/notes/secrets?scope=partition/all", nil, op)
		require.NoError(t, err)
		assert.JSONEq(t, `{"key":"secrets","scope":"partition/all","deleted":true}`, w.Body.String())
	})
	t.Run("one note of the key: a delete without a scope removes it", func(t *testing.T) {
		w, err := serve(t, m, http.MethodDelete, "/partition/notes/secrets", nil, op)
		require.NoError(t, err)
		assert.JSONEq(t, `{"key":"secrets","scope":"partition/narrator","deleted":true}`, w.Body.String())
		assert.NotContains(t, keys(t, table), "secrets@partition/narrator")
	})
	t.Run("no note: 404 naming the scope looked in", func(t *testing.T) {
		_, err := serve(t, m, http.MethodDelete, "/partition/notes/secrets", nil, op)
		require.True(t, domain.HasCode(err, "not_found.note"), "%v", err)
		assert.Contains(t, domain.As(err).Reason, "partition/narrator")
		_, err = serve(t, m, http.MethodDelete, "/partition/notes/secrets?scope=partition/all", nil, op)
		require.True(t, domain.HasCode(err, "not_found.note"), "%v", err)
		assert.Contains(t, domain.As(err).Reason, "partition/all")
	})
	t.Run("the method and the tool answer deleted: false", func(t *testing.T) {
		out := callMethod(t, table, "delete", "c3", map[string]any{"key": "nothing"})
		assert.JSONEq(t, `{"key":"nothing","scope":"session/actor","deleted":false}`, string(out))
		out, err := callTool(table, "forget", "c4", map[string]any{"key": "nothing"})
		require.NoError(t, err)
		assert.JSONEq(t, `{"key":"nothing","deleted":false}`, string(out))
	})
	t.Run("an actor forgets the one note of a key it may write, at any scope", func(t *testing.T) {
		out, err := callTool(table, "forget", "c5", map[string]any{"key": "lead"})
		require.NoError(t, err)
		assert.JSONEq(t, `{"key":"lead","deleted":true}`, string(out), "session/definition, not working memory")
		assert.NotContains(t, keys(t, table), "lead@session/definition")
	})
	t.Run("an actor with the key at two scopes chooses", func(t *testing.T) {
		callMethod(t, table, "write", "c6", map[string]any{"key": "plan", "text": "flee"})
		callMethod(t, table, "write", "c7", map[string]any{"key": "plan", "text": "hide", "scope": "session/definition"})
		_, err := callMethodErr(table, "delete", "c8", map[string]any{"key": "plan"})
		require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
		_, err = callTool(table, "forget", "c9", map[string]any{"key": "plan"})
		require.ErrorContains(t, err, "session/actor")
		assert.Contains(t, keys(t, table), "plan@session/actor")
		out := callMethod(t, table, "delete", "c10", map[string]any{"key": "plan", "scope": "session/actor"})
		assert.JSONEq(t, `{"key":"plan","scope":"session/actor","deleted":true}`, string(out))
	})
	t.Run("a participant deletes only what it may write", func(t *testing.T) {
		player := domain.Participant{ID: "p1", Role: "player", Subject: "ann"}
		participant := module.Request{Scope: domain.ModuleScope{App: "rpg", Partition: "camp", Session: "ev1"}, Declared: d,
			Caller: domain.Caller{Identity: domain.Identity{Subject: "ann", Audience: "player"}, Kind: domain.CallerParticipant, Participant: &player, Grants: []string{mem.ActionRead, mem.ActionWrite}}}
		_, err := serve(t, m, http.MethodDelete, "/session/notes/scene", nil, participant)
		require.True(t, domain.HasCode(err, "not_found.note"), "%v", err)
		assert.Contains(t, domain.As(err).Reason, "session/all")
		_, err = serve(t, m, http.MethodDelete, "/session/notes/plan", nil, participant)
		require.True(t, domain.HasCode(err, domain.CodeForbidden), "an actor's memory is not a participant's to delete: %v", err)
	})
}

// An import restores the session's notes from the archive's export
// (model.md §2.13 "Import"), its actor's working memory under the actor's
// new id; the partition's notes are not the session's and are not copied;
// the old id owns nothing in the import; and a note's version starts
// again at 1.
func TestAnImportRestoresTheSessionsNotesUnderTheRenamedActors(t *testing.T) {
	m, _, d := newModule(t)
	ctx := context.Background()
	ev1 := sessionRef("ev1", "camp")
	table := m.For(actor(ev1, "table-1", "table", ""), d)
	callMethod(t, table, "write", "c1", map[string]any{"key": "world", "text": "Vell"})
	callMethod(t, table, "write", "c2", map[string]any{"key": "scene", "text": "the inn"})
	callMethod(t, table, "write", "c3", map[string]any{"key": "scene", "text": "the road"})
	callMethod(t, table, "write", "c4", map[string]any{"key": "mood", "text": "grim"})
	var was struct {
		mem.NoteJSON
	}
	require.NoError(t, json.Unmarshal(callMethod(t, table, "read", "", map[string]any{"key": "scene"}), &was))
	require.Equal(t, int64(2), was.Version, "written twice")
	export, err := m.SessionExport(ctx, ev1)
	require.NoError(t, err)

	imp := sessionRef("imp1", "")
	require.NoError(t, m.SessionImported(ctx, imp, ev1, export, map[string]string{"table-1": "table-i"}))
	restored := m.For(actor(imp, "table-i", "table", ""), d)
	assert.Equal(t, []string{"scene@session/all", "mood@session/actor"}, keys(t, restored), "the session's notes, the actor's under its new id; no partition, so none of the partition's")
	assert.Equal(t, []string{"scene@session/all"}, keys(t, m.For(actor(imp, "table-1", "table", ""), d)), "the old id owns nothing in the import")
	var got struct {
		mem.NoteJSON
	}
	require.NoError(t, json.Unmarshal(callMethod(t, restored, "read", "", map[string]any{"key": "scene"}), &got))
	assert.Equal(t, "the road", got.Text, "the note as it stood")
	assert.Equal(t, int64(1), got.Version, "the versions start again")
}

// The check that refuses credentials and card numbers reads what is
// remembered, never the name it is remembered under: a key such as
// secret_plan, secrets or password_hint is not a reason to refuse, and
// prose that mentions a secret is a fact like any other (found live on
// seed 13, 2026-11-05: the whisper's secret_plan and secret_mill were
// refused). A credential-shaped or card-shaped text still is, under any key.
func TestRememberChecksWhatIsRememberedNotItsKey(t *testing.T) {
	m, _, d := newModule(t)
	ev1 := sessionRef("ev1", "camp")
	whisper := m.For(actor(ev1, "whisper-1", "whisper", ""), d)

	for i, ok := range []map[string]any{
		{"key": "secret_plan", "text": "the miller's daughter hides the key under the third stone"},
		{"key": "secret_mill", "text": "the mill tower has a hidden room"},
		{"key": "password_hint", "text": "the name of the first dog"},
		{"key": "api_password", "text": "hunter2"},
		{"key": "plan", "text": "the secret is that the mayor is a ghost; keep it from the table"},
		{"key": "secrets", "text": "the secret passage behind the inn's hearth"},
	} {
		_, err := callTool(whisper, "remember", fmt.Sprintf("ok-%d", i), ok)
		assert.NoError(t, err, "%v", ok)
	}
	for i, bad := range []map[string]any{
		{"key": "secret_plan", "text": "4111 1111 1111 1111"},
		{"key": "plan", "text": "the token is sk-ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"},
		{"key": "secrets", "text": "AKIAIOSFODNN7EXAMPLE"},
		{"key": "note", "text": "a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4"},
	} {
		_, err := callTool(whisper, "remember", fmt.Sprintf("bad-%d", i), bad)
		assert.ErrorContains(t, err, "never remember credentials or card numbers", "%v", bad)
	}
}

// A remember or a forget that changed a note records it on the call: a
// memory.note fact {key, op, scope}, never the note's text; one that
// changed nothing records nothing. A method's write records it through
// its emit.
func TestAWriteOrADeleteRecordsWhatItChangedOnTheCall(t *testing.T) {
	m, _, d := newModule(t)
	table := m.For(actor(sessionRef("ev1", "camp"), "table-1", "table", ""), d)
	tool := func(name, id string, args any) []domain.LedgerEventInput {
		t.Helper()
		raw, _ := json.Marshal(args)
		rec := domain.NewToolCallRecorder(id)
		for _, tl := range table.Tools() {
			if tl.Name == name {
				_, err := tl.Call(context.Background(), module.CallInfo{CallID: id, Handle: rec}, raw)
				require.NoError(t, err)
			}
		}
		return rec.Events()
	}
	got := tool("remember", "t1", map[string]any{"key": "pet", "text": "a cat"})
	require.Len(t, got, 1)
	assert.Equal(t, mem.FactNote, got[0].Kind)
	assert.JSONEq(t, `{"key":"pet","op":"remember","scope":"session/actor"}`, string(got[0].Payload))
	assert.NotContains(t, string(got[0].Payload), "cat", "never the text")
	assert.Empty(t, tool("remember", "t2", map[string]any{"key": "pet", "text": "a cat"}), "an identical write changed nothing")
	got = tool("forget", "t3", map[string]any{"key": "pet"})
	require.Len(t, got, 1)
	assert.JSONEq(t, `{"key":"pet","op":"forget","scope":"session/actor"}`, string(got[0].Payload))
	assert.Empty(t, tool("forget", "t4", map[string]any{"key": "pet"}), "nothing left to forget")

	var emitted []string
	raw, _ := json.Marshal(map[string]any{"key": "scene", "text": "the docks"})
	_, err := table.Methods()["write"](context.Background(), module.CallInfo{CallID: "m1", Emit: func(typ string, body json.RawMessage) error {
		emitted = append(emitted, typ+" "+string(body))
		return nil
	}}, raw)
	require.NoError(t, err)
	require.Len(t, emitted, 1)
	assert.Contains(t, emitted[0], mem.FactNote+` {"key":"scene","op":"remember"`)
}
