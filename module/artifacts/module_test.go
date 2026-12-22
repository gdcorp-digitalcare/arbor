package artifacts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/artifacts"
	artmem "github.com/loaapp/arbor/module/artifacts/store/memory"
	"github.com/loaapp/arbor/module/moduletest"
	"github.com/loaapp/arbor/store/memory"
)

// fakeKernel is what the module reads of the kernel: sessions by id (any
// other id is a running session of app "moduletest"), each pinning one
// manifest with the reference files, no settings.
type fakeKernel struct {
	mu       sync.Mutex
	sessions map[string]domain.Session
	docs     map[string]string
}

func (k *fakeKernel) GetSession(_ context.Context, id string) (domain.Session, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	s, ok := k.sessions[id]
	if !ok {
		s = domain.Session{ID: id, Definition: domain.Definition{App: "moduletest", Release: "1.0.0"}, Status: domain.SessionRunning}
	}
	s.Manifest, _ = json.Marshal(map[string]any{"app": s.App, "doc_files": k.docs})
	s.Build = "h-" + s.App
	return s, nil
}

func (k *fakeKernel) GetAppSettings(context.Context, string) (domain.AppSettings, error) {
	return domain.AppSettings{}, domain.NotFound("settings", "x")
}

type clock struct{ t time.Time }

func (c *clock) Now() time.Time { c.t = c.t.Add(time.Second); return c.t }

type fixture struct {
	m      *artifacts.Module
	store  *artmem.Store
	blobs  domain.ArtifactStore
	kernel *fakeKernel
	clock  *clock
	n      int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{store: artmem.New(), blobs: memory.NewArtifactStore(), kernel: &fakeKernel{sessions: map[string]domain.Session{}},
		clock: &clock{t: time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)}}
	f.m = artifacts.New(artifacts.Deps{Store: f.store, Blobs: f.blobs, Kernel: f.kernel, Clock: f.clock})
	return f
}

// The RPG's kinds, as the bundle declares them now.
const rpgDecl = `{"kinds": {
  "sheet":   {"schema": {"type": "object", "properties": {"name": {"type": "string"}, "harm": {"type": "integer"}}, "required": ["name"]}, "across": "partition"},
  "lore":    {"across": "partition", "search": "lexical"},
  "gm_lore": {"across": "partition", "search": "lexical", "agents": ["table", "whisper"]},
  "handout": {"across": "partition", "search": "lexical"},
  "draft":   {},
  "diary":   {"agents": "self"}
}}`

func decl(t *testing.T, m *artifacts.Module, raw string) artifacts.Decl {
	t.Helper()
	d, err := m.Declare(json.RawMessage(raw))
	require.NoError(t, err)
	return artifacts.DeclOf(d)
}

var playerGrants = []string{"artifacts.read:sheet", "artifacts.create:sheet", "artifacts.read:lore", "artifacts.read:handout"}

func participant(subject, id, role string, grants ...string) artifacts.Caller {
	p := domain.Participant{ID: id, Role: role, Subject: subject}
	return artifacts.Caller{Edge: domain.Caller{Identity: domain.Identity{Subject: subject, Audience: "player"}, Kind: domain.CallerParticipant, Participant: &p, Grants: grants}}
}

var operator = artifacts.Caller{Edge: domain.Caller{Identity: domain.Identity{Subject: "ops", Audience: "employee", Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}}

func agentCaller(id, def string, kinds, write []string) artifacts.Caller {
	return artifacts.Caller{Actor: &artifacts.ActorCaller{ID: id, Session: "s1", Definition: def, Config: artifacts.Config{Kinds: kinds, Write: write}}}
}

func at(d artifacts.Decl, c artifacts.Caller, scope domain.ModuleScope) artifacts.Access {
	return artifacts.Access{Scope: scope, Caller: c, Decl: d}
}

var vale = domain.ModuleScope{App: "rpg", Partition: "vale"}

func TestPassesTheModuleHarness(t *testing.T) {
	f := newFixture(t)
	moduletest.Run(t, f.m, moduletest.Spec{
		Declaration: json.RawMessage(`{"kinds":{"note":{}}}`),
		Modules:     map[string]json.RawMessage{"artifacts": json.RawMessage(`{"kinds":["note"],"write":["note"]}`)},
		Write:       "write", WriteArgs: json.RawMessage(`{"kind":"note","name":"plan","content":"to the mill"}`),
		OtherWriteArgs:  json.RawMessage(`{"kind":"note","name":"plan","content":"to the inn"}`),
		IdenticalIsNoop: true,
		Read:            "get", ReadArgs: json.RawMessage(`{"kind":"note","name":"plan"}`),
		Now:     f.clock.Now,
		Advance: func(d time.Duration) { f.clock.t = f.clock.t.Add(d) },
		// every kind's instances may have an owner, who reads its own
		// whatever its role is granted (artifacts.OwnerAdmits)
		OwnerRoutes: []string{"GET /items", "GET /items/{kind}/{name}", "GET /items/{kind}/{name}/versions", "GET /search"},
	})
}

func TestDeclare(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.Declare(json.RawMessage(`null`))
	require.NoError(t, err, "no kinds: search over the reference files only")
	for raw, field := range map[string]string{
		`{"kinds":{"sheet":{"participants":{"read":"all"}}}}`:     "kinds.sheet.participants",
		`{"kinds":{"Sheet":{}}}`:                                  "kinds.Sheet",
		`{"kinds":{"docs":{}}}`:                                   "kinds.docs",
		`{"kinds":{"x":{"across":"world"}}}`:                      "kinds.x.across",
		`{"kinds":{"x":{"agents":"narrator"}}}`:                   "kinds.x.agents",
		`{"kinds":{"x":{"agents":"self","across":"app"}}}`:        "kinds.x.agents",
		`{"kinds":{"x":{"schema":{"type":"object","oneOf":[]}}}}`: "kinds.x.schema",
		`{"kinds":{"x":{"search":"vector"}}}`:                     "kinds.x.search",
		`{"kinds":{},"extra":1}`:                                  "extra",
		`{"kinds":{"x":{"owner":true}}}`:                          "kinds.x.owner",
	} {
		_, err := f.m.Declare(json.RawMessage(raw))
		require.Error(t, err, raw)
		var fields []string
		for _, d := range domain.As(err).Details {
			fields = append(fields, d.Field)
		}
		assert.Contains(t, fields, field, raw)
	}
	d := decl(t, f.m, rpgDecl)
	assert.Equal(t, []string{"table", "whisper"}, d.Kinds["gm_lore"].Agents.Definitions)
	_, err = f.m.Declare(json.RawMessage(`{"kinds":{"x":{"owner":true}}}`))
	assert.ErrorContains(t, err, "the artifacts declaration is not valid")
	assert.Contains(t, domain.As(err).Details[0].Message, "owner is gone", "the flag's refusal names what replaced it")
	assert.Contains(t, domain.As(err).Details[0].Message, "artifacts.create")
}

// Granted and ungranted participants, the owner rule, an operator; gm_lore never
// reaches a player through list, get, versions or search.
func TestAccess(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	gm := participant("gm-1", "p1", "gm", "artifacts.*")
	ana := participant("ana", "p2", "player", playerGrants...)
	bo := participant("bo", "p3", "player", playerGrants...)
	stranger := participant("cy", "p4", "guest")

	_, err := f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "gm_lore", Name: "miller", Content: []byte("the miller is the wolf")})
	require.NoError(t, err)
	_, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("an old mill by the river; the wolf hunts there")})
	require.NoError(t, err)
	_, err = f.m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "lore", Name: "x", Content: []byte("no")})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a player may not write lore: %v", err)

	// a player granted artifacts.create:sheet creates its sheet (and owns
	// it) and writes it, not another's
	w, err := f.m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: []byte(`{"name":"Wren"}`)})
	require.NoError(t, err)
	assert.Equal(t, "ana", w.Version.Owner, "the creator owns it")
	_, err = f.m.Write(ctx, at(d, ana, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":1}`)})
	require.NoError(t, err, "the owner writes its own")
	_, err = f.m.Write(ctx, at(d, bo, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":2}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "not another's: %v", err)
	_, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":3}`)})
	require.NoError(t, err, "the gm writes every sheet (artifacts.*)")
	_, err = f.m.Write(ctx, at(d, stranger, vale), artifacts.Write{Kind: "sheet", Name: "cy", Content: []byte(`{"name":"Cy"}`)})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "creating takes a grant: %v", err)
	maker := participant("cy", "p4", "guest", "artifacts.create:sheet")
	_, err = f.m.Write(ctx, at(d, maker, vale), artifacts.Write{Kind: "sheet", Name: "cy", Content: []byte(`{"name":"Cy"}`)})
	require.NoError(t, err, "granted artifacts.create, a participant creates its own")
	v, _, err := f.m.Get(ctx, at(d, maker, vale), artifacts.Path{Kind: "sheet", Name: "cy"}, "", false)
	require.NoError(t, err, "and reads it without a read grant (the owner)")
	assert.Equal(t, "cy", v.Owner)
	_, _, err = f.m.Get(ctx, at(d, maker, vale), artifacts.Path{Kind: "sheet", Name: "wren"}, "", false)
	assert.True(t, domain.HasCode(err, "not_found"), "but not another's: %v", err)

	// a player never sees gm_lore
	list, err := f.m.List(ctx, at(d, bo, vale), artifacts.ListQuery{})
	require.NoError(t, err)
	var refs []string
	for _, v := range list {
		refs = append(refs, v.Kind+"/"+v.Name)
	}
	assert.ElementsMatch(t, []string{"lore/mill", "sheet/wren", "sheet/cy"}, refs)
	_, _, err = f.m.Get(ctx, at(d, bo, vale), artifacts.Path{Kind: "gm_lore", Name: "miller"}, "", true)
	assert.True(t, domain.HasCode(err, "not_found"), "get: %v", err)
	_, err = f.m.Versions(ctx, at(d, bo, vale), "gm_lore", "miller", "")
	assert.True(t, domain.HasCode(err, "not_found"), "versions: %v", err)
	hits, err := f.m.Search(ctx, at(d, bo, vale), "wolf", nil, 10)
	require.NoError(t, err)
	require.NotEmpty(t, hits)
	for _, h := range hits {
		assert.NotEqual(t, "gm_lore", h.Source, "search")
	}
	hits, err = f.m.Search(ctx, at(d, gm, vale), "wolf", []string{"gm_lore"}, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1, "the gm finds it")
	assert.Equal(t, "gm_lore/miller@1", hits[0].Ref)

	// an operator reads and writes everything; nobody anonymous does
	_, err = f.m.Write(ctx, at(d, operator, vale), artifacts.Write{Kind: "gm_lore", Name: "keep", Content: []byte("x")})
	require.NoError(t, err)
	anon := artifacts.Caller{Edge: domain.AppCaller(domain.Anonymous(), "tale")}
	list, err = f.m.List(ctx, at(d, anon, vale), artifacts.ListQuery{})
	require.NoError(t, err)
	assert.Empty(t, list)

	// a narrowed write grant
	editor := participant("ed", "p5", "editor", "artifacts.write:handout")
	_, err = f.m.Write(ctx, at(d, editor, vale), artifacts.Write{Kind: "handout", Name: "letter", Content: []byte("dear")})
	require.NoError(t, err)
	_, err = f.m.Write(ctx, at(d, editor, vale), artifacts.Write{Kind: "lore", Name: "y", Content: []byte("no")})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)

	// agents: the kinds their definition lists, and gm_lore's definitions
	table := agentCaller("a1", "table", []string{"lore", "gm_lore"}, []string{"lore"})
	scribe := agentCaller("a2", "scribe", []string{"lore", "gm_lore"}, nil)
	f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning}
	s1 := domain.ModuleScope{App: "rpg", Session: "s1"}
	_, _, err = f.m.Get(ctx, at(d, table, s1), artifacts.Path{Kind: "gm_lore", Name: "miller"}, "", true)
	require.NoError(t, err, "a narrator reads gm_lore")
	_, _, err = f.m.Get(ctx, at(d, scribe, s1), artifacts.Path{Kind: "gm_lore", Name: "miller"}, "", true)
	assert.Error(t, err, "an agent not listed by gm_lore does not")
	_, err = f.m.Write(ctx, at(d, scribe, s1), artifacts.Write{Kind: "lore", Name: "z", Content: []byte("z")})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "it reads lore, does not write it: %v", err)
}

// The owner's rule reaches an agent's private cells (defect pass D4): an
// agent keeps a diary entry (a self kind) owned by a participant, and the
// participant, granted nothing, finds it by list and by search, and never
// the entry another participant owns; a participant granted the kind finds
// every entry it may read in the session's tree, as its list does.
func TestAnOwnerFindsItsOwnInAnAgentsPrivateCell(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, `{"kinds": {"diary": {"agents": "self", "search": "lexical"}}}`)
	f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg"}, Status: domain.SessionRunning,
		Participants: []domain.Participant{{ID: "p2", Role: "player", Subject: "ana"}, {ID: "p3", Role: "player", Subject: "bo"}}}
	s1 := domain.ModuleScope{App: "rpg", Session: "s1"}
	scribe := agentCaller("a1", "scribe", []string{"diary"}, []string{"diary"})
	_, err := f.m.Write(ctx, at(d, scribe, s1), artifacts.Write{Kind: "diary", Name: "ana", Content: []byte("Ana saw the wolf at the mill"), Owner: "p2"})
	require.NoError(t, err)
	_, err = f.m.Write(ctx, at(d, scribe, s1), artifacts.Write{Kind: "diary", Name: "bo", Content: []byte("Bo fled the wolf"), Owner: "p3"})
	require.NoError(t, err)

	ana := participant("ana", "p2", "player")
	list, err := f.m.List(ctx, at(d, ana, s1), artifacts.ListQuery{})
	require.NoError(t, err)
	require.Len(t, list, 1, "its own, in the agent's cell")
	assert.Equal(t, "ana", list[0].Name)
	hits, err := f.m.Search(ctx, at(d, ana, s1), "wolf", nil, 10)
	require.NoError(t, err)
	require.Len(t, hits, 1, "search finds what the list shows: %+v", hits)
	assert.Equal(t, "diary/ana@1", hits[0].Ref)

	reader := participant("gm", "p1", "gm", "artifacts.read:diary")
	hits, err = f.m.Search(ctx, at(d, reader, s1), "wolf", nil, 10)
	require.NoError(t, err)
	assert.Len(t, hits, 2, "a reader of the kind finds every entry of the session's tree")
}

// A write is idempotent on its call id: a retried step stores one version.
// if_version refuses a stale write.
func TestIdempotentAndIfVersion(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	gm := participant("gm-1", "p1", "gm", "artifacts.*")
	w := artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("v1"), CallID: "tool:c1"}
	first, err := f.m.Write(ctx, at(d, gm, vale), w)
	require.NoError(t, err)
	require.True(t, first.Stored())
	zero := 0
	w.IfVersion = &zero // stale by its own write: the call id answers first
	again, err := f.m.Write(ctx, at(d, gm, vale), w)
	require.NoError(t, err)
	assert.True(t, again.Replayed)
	assert.Equal(t, first.Version.Version, again.Version.Version)
	all, err := f.m.Versions(ctx, at(d, gm, vale), "lore", "mill", "")
	require.NoError(t, err)
	assert.Len(t, all, 1)

	_, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("v2"), IfVersion: &zero})
	assert.True(t, domain.HasCode(err, artifacts.CodeVersion), "%v", err)
	one := 1
	_, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("v2"), IfVersion: &one})
	require.NoError(t, err)
	// a whole write that changes nothing stores nothing, under any new call id
	for _, call := range []string{"tool:c8", "tool:c9", ""} {
		same, err := f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("v2"), CallID: call})
		require.NoError(t, err)
		assert.True(t, same.Unchanged, "call %q", call)
		assert.Equal(t, 2, same.Version.Version)
	}
	all, err = f.m.Versions(ctx, at(d, gm, vale), "lore", "mill", "")
	require.NoError(t, err)
	assert.Len(t, all, 2, "eight identical writes are one version")
	// a patch that changes nothing stores nothing
	_, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "wren", Content: []byte(`{"name":"Wren","harm":1}`)})
	require.NoError(t, err)
	res, err := f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":1}`)})
	require.NoError(t, err)
	assert.True(t, res.Unchanged)
	res, err = f.m.Write(ctx, at(d, gm, vale), artifacts.Write{Kind: "sheet", Name: "wren", Patch: json.RawMessage(`{"harm":2}`)})
	require.NoError(t, err)
	assert.JSONEq(t, `{"from":1,"to":2}`, string(mustJSON(res.Changed["harm"])))
	assert.JSONEq(t, `{"harm":2}`, string(res.Version.Patch), "the patch is on the version row")
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// Lifecycle: a deleted session's instances and content go; a fork copies
// the session-wide ones; a partition's delete path removes its rows and
// its home.
func TestLifecycle(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning}
	f.kernel.sessions["s2"] = domain.Session{ID: "s2", Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning}
	s1 := domain.ModuleScope{App: "rpg", Session: "s1"}
	s2 := domain.ModuleScope{App: "rpg", Session: "s2"}
	_, err := f.m.Write(ctx, at(d, operator, s1), artifacts.Write{Kind: "draft", Name: "plan", Content: []byte("to the mill")})
	require.NoError(t, err)
	_, err = f.m.Write(ctx, at(d, operator, s1), artifacts.Write{Kind: "lore", Name: "mill", Content: []byte("old")})
	require.NoError(t, err)

	ref := func(id string) module.SessionRef { return module.SessionRef{ID: id, App: "rpg", Partition: "vale"} }
	require.NoError(t, f.m.SessionForked(ctx, ref("s1"), ref("s2"), 9, time.Time{}))
	require.NoError(t, f.m.SessionForked(ctx, ref("s1"), ref("s2"), 9, time.Time{}), "a repeat")
	_, data, err := f.m.Get(ctx, at(d, operator, s2), artifacts.Path{Kind: "draft", Name: "plan"}, "", true)
	require.NoError(t, err, "the fork has the draft")
	assert.Equal(t, "to the mill", string(data))
	_, err = f.m.Write(ctx, at(d, operator, s2), artifacts.Write{Kind: "draft", Name: "plan", Content: []byte("to the inn")})
	require.NoError(t, err)
	_, data, err = f.m.Get(ctx, at(d, operator, s1), artifacts.Path{Kind: "draft", Name: "plan"}, "", true)
	require.NoError(t, err)
	assert.Equal(t, "to the mill", string(data), "they diverge")

	// an agent's own instance follows the agent the fork renames
	diarist := agentCaller("a1", "table", []string{"diary"}, []string{"diary"})
	_, err = f.m.Write(ctx, at(d, diarist, s1), artifacts.Write{Kind: "diary", Name: "day1", Content: []byte("rain")})
	require.NoError(t, err)
	f.kernel.sessions["s3"] = domain.Session{ID: "s3", Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning}
	for range 2 {
		require.NoError(t, f.m.SessionForkedAs(ctx, ref("s1"), ref("s3"), 9, time.Time{}, map[string]string{"a1": "b1"}))
	}
	renamed := agentCaller("b1", "table", []string{"diary"}, nil)
	renamed.Actor.Session = "s3"
	_, data, err = f.m.Get(ctx, at(d, renamed, domain.ModuleScope{App: "rpg", Session: "s3"}), artifacts.Path{Kind: "diary", Name: "day1"}, "", true)
	require.NoError(t, err, "the renamed agent has its own instance in the fork")
	assert.Equal(t, "rain", string(data))
	all, err := f.m.Versions(ctx, at(d, renamed, domain.ModuleScope{App: "rpg", Session: "s3"}), "diary", "day1", "")
	require.NoError(t, err)
	assert.Len(t, all, 1, "a repeat copies nothing new")

	require.NoError(t, f.m.SessionDeleted(ctx, ref("s1")))
	require.NoError(t, f.m.SessionDeleted(ctx, ref("s1")), "idempotent")
	_, _, err = f.m.Get(ctx, at(d, operator, s1), artifacts.Path{Kind: "draft", Name: "plan"}, "", false)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
	arts, err := f.blobs.List(ctx, "s1")
	require.NoError(t, err)
	// contract change (docs/2026-10-04-design-archive.md §2): the content stays in the
	// session's home, which an archived session keeps; its purge removes it
	assert.Len(t, arts, 2, "the session's content stays in its home")
	_, data, err = f.m.Get(ctx, at(d, operator, s2), artifacts.Path{Kind: "draft", Name: "plan"}, "", true)
	require.NoError(t, err, "the fork's survives the origin")
	assert.Equal(t, "to the inn", string(data))
	_, _, err = f.m.Get(ctx, at(d, operator, s2), artifacts.Path{Kind: "lore", Name: "mill"}, "", false)
	require.NoError(t, err, "partition instances are shared and stay")

	home := artifacts.Home("rpg", artifacts.PartitionScope("vale"))
	assert.False(t, strings.HasPrefix(home, "@"), "a real home key: %s", home)
	held, err := f.blobs.List(ctx, home)
	require.NoError(t, err)
	assert.NotEmpty(t, held)
	require.NoError(t, f.m.DeletePartition(ctx, "rpg", "vale"))
	held, err = f.blobs.List(ctx, home)
	require.NoError(t, err)
	assert.Empty(t, held, "the partition's content has a delete path")
	_, _, err = f.m.Get(ctx, at(d, operator, vale), artifacts.Path{Kind: "lore", Name: "mill"}, "", false)
	assert.True(t, domain.HasCode(err, "not_found"), "%v", err)
}

// handle is a step's call handle as a tool sees it: state, emitted
// entries, the journal's placeholder.
type handle struct {
	mu      sync.Mutex
	state   json.RawMessage
	emitted []string
	journal json.RawMessage
}

func (h *handle) info(id string) module.CallInfo {
	return module.CallInfo{CallID: id, Session: module.SessionRef{ID: "s1", App: "rpg", Partition: "vale"}, Actor: "a1",
		Emit: func(typ string, body json.RawMessage) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.emitted = append(h.emitted, typ+" "+string(body))
			return nil
		},
		State: h.state,
		UpdateState: func(fn func(json.RawMessage) (json.RawMessage, error)) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			next, err := fn(h.state)
			if err != nil {
				return err
			}
			h.state = next
			return nil
		},
		Journal: func(p json.RawMessage) { h.journal = p },
	}
}

func toolOf(t *testing.T, c module.Capability, name string) module.Tool {
	t.Helper()
	for _, tool := range c.Tools() {
		if tool.Name == name {
			return tool
		}
	}
	t.Fatalf("no tool %s", name)
	return module.Tool{}
}

// The tools: a write emits on the writer's outbox and is idempotent on the
// tool call's id; pins ride the agent's state and the window shows them;
// a read keeps a placeholder in the journal; search.
func TestTools(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.kernel.docs = map[string]string{"docs/rules.md": "# Moves\n\n## Defy danger\nRoll +cool when the river rises."}
	f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "vale", Release: "1.0.0"}, Status: domain.SessionRunning}
	raw, err := f.m.Declare(json.RawMessage(rpgDecl))
	require.NoError(t, err)
	scope := module.ActorScope{Session: module.SessionRef{ID: "s1", App: "rpg", Partition: "vale"}, Actor: "a1", Definition: "table", Kind: domain.DefinitionAgent,
		Modules: map[string]json.RawMessage{
			"artifacts": json.RawMessage(`{"kinds":["sheet","lore","gm_lore"],"write":["sheet","lore"],"max_pins":1}`),
			"docs":      json.RawMessage(`{"search":true}`),
		}}
	c := f.m.For(scope, raw)
	var names []string
	for _, tool := range c.Tools() {
		names = append(names, tool.Name)
	}
	assert.ElementsMatch(t, []string{"artifact_list", "artifact_pin", "artifact_unpin", "artifact_write", "artifact_patch", "artifact_delete", "read", "search"}, names)

	h := &handle{}
	out, err := toolOf(t, c, "artifact_write").Call(ctx, h.info("call-1"), json.RawMessage(`{"kind":"lore","name":"mill","content":"an old mill on the river"}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"version":1`)
	_, err = toolOf(t, c, "artifact_write").Call(ctx, h.info("call-1"), json.RawMessage(`{"kind":"lore","name":"mill","content":"an old mill on the river"}`))
	require.NoError(t, err, "the step retried")
	require.Len(t, h.emitted, 1, "one entry, once")
	assert.True(t, strings.HasPrefix(h.emitted[0], "artifact_written "), h.emitted[0])
	assert.Contains(t, h.emitted[0], `"agent_id":"a1"`)
	all, err := f.m.Versions(ctx, at(artifacts.DeclOf(raw), operator, vale), "lore", "mill", "")
	require.NoError(t, err)
	assert.Len(t, all, 1, "one version")

	_, err = toolOf(t, c, "artifact_pin").Call(ctx, h.info("call-2"), json.RawMessage(`{"kind":"lore","name":"mill"}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"pinned":[{"kind":"lore","name":"mill"}]}`, string(h.state), "the pin is the agent's state")
	_, err = toolOf(t, c, "artifact_write").Call(ctx, h.info("call-3"), json.RawMessage(`{"kind":"sheet","name":"wren","content":{"name":"Wren"}}`))
	require.NoError(t, err)
	_, err = toolOf(t, c, "artifact_pin").Call(ctx, h.info("call-4"), json.RawMessage(`{"kind":"sheet","name":"wren"}`))
	require.ErrorContains(t, err, "at most 1", "the bound")

	scope.State = h.state
	text, err := f.m.For(scope, raw).Context(ctx)
	require.NoError(t, err)
	assert.Contains(t, text, "[artifact: lore/mill@1]\nan old mill on the river", "the pinned document")
	assert.Contains(t, text, artifacts.IndexHeader)
	assert.Contains(t, text, "- sheet/wren v1")

	_, err = toolOf(t, c, "artifact_unpin").Call(ctx, h.info("call-5"), json.RawMessage(`{"kind":"lore","name":"mill"}`))
	require.NoError(t, err)
	assert.JSONEq(t, `{"pinned":[]}`, string(h.state))

	out, err = toolOf(t, c, "read").Call(ctx, h.info("call-6"), json.RawMessage(`{"ref":"lore/mill"}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), "an old mill on the river", "the model has it this turn")
	assert.Contains(t, string(h.journal), `"artifact":"lore/mill@1"`, "the journal keeps a placeholder")
	out, err = toolOf(t, c, "read").Call(ctx, h.info("call-7"), json.RawMessage(`{"ref":"docs/rules.md","section":"Defy danger"}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), "river rises")

	out, err = toolOf(t, c, "search").Call(ctx, h.info("call-8"), json.RawMessage(`{"query":"river"}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"source":"docs"`)
	assert.Contains(t, string(out), `"source":"lore"`)
	out, err = toolOf(t, c, "search").Call(ctx, h.info("call-9"), json.RawMessage(`{"query":"wren","in":["sheet"]}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), "sheet is not a searchable kind")

	// D6: a text kind takes text; anything else is refused, naming what it takes
	for _, bad := range []string{`15`, `{"a":1}`, `["x"]`, `true`, `null`} {
		_, err = toolOf(t, c, "artifact_write").Call(ctx, h.info("bad-"+bad), json.RawMessage(`{"kind":"lore","name":"tide-halls","content":`+bad+`}`))
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "takes text", bad)
	}
	_, err = f.m.For(scope, raw).Methods()["write"](ctx, h.info("m-1"), json.RawMessage(`{"kind":"lore","name":"tide-halls","content":15}`))
	require.Error(t, err, "the method door too")
	assert.Equal(t, artifacts.CodeContent, domain.As(err).Code)
	_, _, err = f.m.Get(ctx, at(artifacts.DeclOf(raw), operator, vale), artifacts.Path{Kind: "lore", Name: "tide-halls"}, "", true)
	require.Error(t, err, "nothing was stored")

	// D3: read of a note name says what read takes, the kinds, and recall
	_, err = toolOf(t, c, "read").Call(ctx, h.info("call-r1"), json.RawMessage(`{"ref":"world"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "read takes kind/name")
	assert.Contains(t, err.Error(), "sheet, lore, gm_lore")
	assert.NotContains(t, err.Error(), "recall", "no memory module here")
	withMem := scope
	withMem.Modules = map[string]json.RawMessage{"artifacts": scope.Modules["artifacts"], "memory": json.RawMessage(`{}`)}
	_, err = toolOf(t, f.m.For(withMem, raw), "read").Call(ctx, h.info("call-r2"), json.RawMessage(`{"ref":"secrets"}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "use recall")

	// no listed kinds, no docs: nothing
	bare := f.m.For(module.ActorScope{Session: scope.Session, Actor: "a9", Definition: "chronicler"}, raw)
	assert.Empty(t, bare.Tools())
	text, err = bare.Context(ctx)
	require.NoError(t, err)
	assert.Empty(t, text)
}

// The routes: the scope the request names, the caller's grants.
func TestRoutes(t *testing.T) {
	f := newFixture(t)
	raw, err := f.m.Declare(json.RawMessage(rpgDecl))
	require.NoError(t, err)
	serveAs := func(ctype, method, path, body string, c domain.Caller, scope domain.ModuleScope) *httptest.ResponseRecorder {
		t.Helper()
		p, _, _ := strings.Cut(path, "?")
		rt, vals, ok := module.Match(f.m, method, p)
		require.True(t, ok, path)
		w := httptest.NewRecorder()
		r := httptest.NewRequest(method, "/x"+path, strings.NewReader(body))
		if ctype != "" {
			r.Header.Set("Content-Type", ctype)
		}
		if err := module.Serve(w, r, rt, vals, module.Request{Scope: scope, Caller: c, Declared: raw}); err != nil {
			w.Code = 0
			_, _ = w.WriteString(domain.As(err).Code)
		}
		return w
	}
	serve := func(method, path, body string, c domain.Caller, scope domain.ModuleScope) *httptest.ResponseRecorder {
		t.Helper()
		return serveAs("", method, path, body, c, scope)
	}
	serveJSON := func(method, path, body string, c domain.Caller, scope domain.ModuleScope) *httptest.ResponseRecorder {
		t.Helper()
		return serveAs("application/json", method, path, body, c, scope)
	}
	gm := participant("gm-1", "p1", "gm", "artifacts.*").Edge
	bo := participant("bo", "p3", "player", playerGrants...).Edge
	w := serve(http.MethodPut, "/items/gm_lore/miller", "the miller is the wolf", gm, vale)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = serve(http.MethodPut, "/items/lore/mill", "an old mill", gm, vale)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = serve(http.MethodGet, "/items", "", bo, vale)
	require.Equal(t, http.StatusOK, w.Code)
	assert.NotContains(t, w.Body.String(), "gm_lore")
	assert.Contains(t, w.Body.String(), `"name":"mill"`)
	w = serve(http.MethodGet, "/items/gm_lore/miller", "", bo, vale)
	assert.Contains(t, w.Body.String(), "not_found")
	w = serve(http.MethodGet, "/items/lore/mill/versions", "", gm, vale)
	assert.Contains(t, w.Body.String(), `"created_by":"p1"`)
	w = serve(http.MethodPatch, "/items/lore/mill", `{"x":1}`, gm, vale)
	assert.Contains(t, w.Body.String(), "req.invalid", "a text kind takes no patch")
	w = serve(http.MethodPut, "/items/lore/mill", "x", bo, vale)
	assert.Contains(t, w.Body.String(), "auth.forbidden")
	w = serve(http.MethodPut, "/items/lore/tide", "15", gm, vale)
	require.Equal(t, http.StatusCreated, w.Code, "a plain body is text: the 2 characters")
	w = serveJSON(http.MethodPut, "/items/lore/tide3", `15`, gm, vale)
	assert.Contains(t, w.Body.String(), "req.invalid.artifact_content", "a JSON number for a text kind")
	w = serveJSON(http.MethodPut, "/items/lore/tide3", `"the halls flood at dusk"`, gm, vale)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	w = serve(http.MethodGet, "/search?q=wolf", "", bo, vale)
	assert.NotContains(t, w.Body.String(), "gm_lore")
}

// read takes a session artifact's ref too (art_…, what a user message's
// payload.artifacts names, model.md §2.2): a text blob's content is the
// model's this turn, a binary one is described, not shown; the journal
// keeps a placeholder. Another session's ref is not found.
func TestReadSessionBlobByRef(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.kernel.sessions["s1"] = domain.Session{ID: "s1", Definition: domain.Definition{App: "rpg", Partition: "vale", Release: "1.0.0"}, Status: domain.SessionRunning}
	raw, err := f.m.Declare(json.RawMessage(rpgDecl))
	require.NoError(t, err)
	scope := module.ActorScope{Session: module.SessionRef{ID: "s1", App: "rpg", Partition: "vale"}, Actor: "a1", Definition: "table", Kind: domain.DefinitionAgent,
		Modules: map[string]json.RawMessage{"artifacts": json.RawMessage(`{"kinds":["lore"]}`)}}
	c := f.m.For(scope, raw)
	brief, err := f.blobs.Put(ctx, "s1", "text/markdown", []byte("# Brief\nTwo sources agree."), "u1", time.Time{})
	require.NoError(t, err)
	photo, err := f.blobs.Put(ctx, "s1", "image/png", []byte{1, 2, 3}, "u1", time.Time{})
	require.NoError(t, err)
	other, err := f.blobs.Put(ctx, "s2", "text/plain", []byte("not yours"), "u1", time.Time{})
	require.NoError(t, err)

	h := &handle{}
	out, err := toolOf(t, c, "read").Call(ctx, h.info("call-1"), json.RawMessage(`{"ref":"`+brief.Ref+`"}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), "Two sources agree.")
	assert.Contains(t, string(out), `"mime":"text/markdown"`)
	assert.Contains(t, string(h.journal), `"kind":"blob"`, "the journal keeps a placeholder")
	assert.NotContains(t, string(h.journal), `"content"`, "a preview, never the content")

	out, err = toolOf(t, c, "read").Call(ctx, h.info("call-2"), json.RawMessage(`{"ref":"`+photo.Ref+`"}`))
	require.NoError(t, err)
	assert.Contains(t, string(out), `"bytes":3`)
	assert.NotContains(t, string(out), `"content"`, "a binary blob is described, not shown")

	_, err = toolOf(t, c, "read").Call(ctx, h.info("call-3"), json.RawMessage(`{"ref":"`+other.Ref+`"}`))
	require.Error(t, err, "another session's blob")
}

// A fork as of its position (asOf) gets each name as it was then: the
// newest version written at or before it (content too), a name created
// after is absent, one deleted after is live; an agent's own instance as
// well.
func TestForkAsOfThePosition(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	d := decl(t, f.m, rpgDecl)
	for _, id := range []string{"s1", "s4"} {
		f.kernel.sessions[id] = domain.Session{ID: id, Definition: domain.Definition{App: "rpg", Partition: "vale"}, Status: domain.SessionRunning}
	}
	s1 := domain.ModuleScope{App: "rpg", Session: "s1"}
	s4 := domain.ModuleScope{App: "rpg", Session: "s4"}
	write := func(acc artifacts.Access, w artifacts.Write) {
		t.Helper()
		_, err := f.m.Write(ctx, acc, w)
		require.NoError(t, err)
	}
	diarist := agentCaller("a1", "table", []string{"diary"}, []string{"diary"})
	write(at(d, operator, s1), artifacts.Write{Kind: "draft", Name: "plan", Content: []byte("to the mill")})
	write(at(d, operator, s1), artifacts.Write{Kind: "draft", Name: "doomed", Content: []byte("soon gone")})
	write(at(d, diarist, s1), artifacts.Write{Kind: "diary", Name: "day1", Content: []byte("rain")})
	asOf := f.clock.Now()
	write(at(d, operator, s1), artifacts.Write{Kind: "draft", Name: "plan", Content: []byte("to the inn")})
	write(at(d, operator, s1), artifacts.Write{Kind: "draft", Name: "later", Content: []byte("after the fork")})
	write(at(d, operator, s1), artifacts.Write{Kind: "draft", Name: "doomed", Delete: true})
	write(at(d, diarist, s1), artifacts.Write{Kind: "diary", Name: "day1", Content: []byte("sun")})

	ref := func(id string) module.SessionRef { return module.SessionRef{ID: id, App: "rpg", Partition: "vale"} }
	for range 2 {
		require.NoError(t, f.m.SessionForkedAs(ctx, ref("s1"), ref("s4"), 9, asOf, map[string]string{"a1": "b1"}))
	}
	v, data, err := f.m.Get(ctx, at(d, operator, s4), artifacts.Path{Kind: "draft", Name: "plan"}, "", true)
	require.NoError(t, err)
	assert.Equal(t, "to the mill", string(data), "the version written by the position")
	assert.Equal(t, 1, v.Version)
	_, _, err = f.m.Get(ctx, at(d, operator, s4), artifacts.Path{Kind: "draft", Name: "later"}, "", true)
	assert.True(t, domain.HasCode(err, "not_found.artifact"), "created after the position: absent: %v", err)
	_, data, err = f.m.Get(ctx, at(d, operator, s4), artifacts.Path{Kind: "draft", Name: "doomed"}, "", true)
	require.NoError(t, err, "deleted after the position: live in the fork")
	assert.Equal(t, "soon gone", string(data))
	renamed := agentCaller("b1", "table", []string{"diary"}, nil)
	renamed.Actor.Session = "s4"
	_, data, err = f.m.Get(ctx, at(d, renamed, s4), artifacts.Path{Kind: "diary", Name: "day1"}, "", true)
	require.NoError(t, err)
	assert.Equal(t, "rain", string(data), "the agent's own instance as of the position")
}
