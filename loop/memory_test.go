package loop_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/module"
	memmod "github.com/loaapp/arbor/module/memory"
	memstore "github.com/loaapp/arbor/module/memory/store/memory"
	"github.com/loaapp/arbor/store/memory"
)

// The transcript index (model.md §9), and working memory: the memory
// module's notes as the loop reaches them.

func systemTexts(items []domain.Item) []string {
	var out []string
	for _, it := range items {
		if it.Kind() == domain.ItemMessage && it.Role == domain.RoleSystem {
			out = append(out, it.Text())
		}
	}
	return out
}

// outputOf is the text of the result answering the given call.
func outputOf(items []domain.Item, callID string) string {
	for _, it := range items {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == callID {
			return it.OutputText()
		}
	}
	return ""
}

func bigTool(name, text string) domain.LoopTool {
	return domain.LoopTool{Name: name, Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			raw, _ := json.Marshal(text)
			return raw, nil
		}}
}

// A large tool result is stored once as an artifact; the journal keeps a
// placeholder with the ref and a transcript-index key. The next activation
// lists the key in its transcript index, and recall(key) re-inlines the
// bytes for that activation only: the recall's own result is journaled as a
// placeholder pointing at the same artifact, and is not indexed again.
func TestLargeResultsBecomeArtifactsAndRecallBringsThemBack(t *testing.T) {
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	big := strings.Repeat("x", 5000)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "dump", `{}`)}}, {text: "read it"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"dump it"}`)}))
	req.Tools = []domain.LoopTool{bigTool("dump", big)}
	h.run(req)

	result := h.journaled()[2]
	var ph loop.Placeholder
	require.NoError(t, json.Unmarshal([]byte(result.OutputText()), &ph))
	assert.Equal(t, "tool_result", ph.Kind)
	assert.Equal(t, domain.ArtifactRef([]byte(big)), ph.Ref, "the bytes are an artifact")
	assert.Equal(t, "tr:dump:c1", ph.Key, "and recallable by key")
	art, err := arts.Stat(context.Background(), "s1", ph.Ref)
	require.NoError(t, err)
	assert.EqualValues(t, 5000, art.Bytes)
	assert.Equal(t, "a1", art.CreatedBy)
	assert.Empty(t, systemTexts(h.gw.requests()[0].Items), "nothing to recall yet on the first call")
	second := h.gw.requests()[1]
	assert.Contains(t, strings.Join(systemTexts(second.Items), "\n"), "tr:dump:c1", "the entry is listed as soon as it exists")

	// the next activation: the journal holds the placeholder, the index lists it
	var entries []json.RawMessage
	for _, c := range h.checkpoints {
		var items []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &items))
		entries = append(entries, items...)
	}
	h.commit(string(mustJSONT(t, entries)), true)
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "recall", `{"key":"tr:dump:c1"}`)}}, {text: "got it"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"what did it say?"}`)})))
	assert.Equal(t, "got it", res.Reply)
	first := h.gw.requests()[2]
	index := strings.Join(systemTexts(first.Items), "\n")
	assert.Contains(t, index, loop.MemoryHeader)
	assert.Contains(t, index, "tr:dump:c1")
	assert.Contains(t, index, "dump result, 5000 bytes")
	assert.Equal(t, 1, h.checkpoints[0].digest.Memory, "the digest counts the entries shown")
	for _, it := range first.Items {
		if it.Kind() == domain.ItemFunctionCallResult {
			assert.NotEqual(t, big, it.OutputText(), "the window holds the placeholder, not the bytes")
		}
	}
	after := h.gw.requests()[3]
	assert.Equal(t, big, outputOf(after.Items, "c2"), "recall re-inlined the bytes for this activation")
	items := h.journaled()
	var recalled loop.Placeholder
	require.NoError(t, json.Unmarshal([]byte(items[2].OutputText()), &recalled), "the recall's result is journaled as a placeholder")
	assert.Equal(t, "recall", recalled.Kind)
	assert.Equal(t, ph.Ref, recalled.Ref)
	assert.Empty(t, recalled.Key, "a recall is not itself an entry")
	assert.Equal(t, 1, h.checkpoints[len(h.checkpoints)-1].digest.Memory, "still one entry")

	// an unknown key is an error the model sees, naming what there is
	h.gw.plan = []reply{{calls: []domain.Item{call("c3", "recall", `{"key":"tr:nope"}`)}}, {text: "oh"}}
	h.checkpoints = nil
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{}`)})))
	out := h.journaled()[2].OutputText()
	assert.Contains(t, out, "no entry")
	assert.Contains(t, out, "tr:dump:c1")
}

// Without an artifact store a large result keeps only its preview, as
// before, and is not an entry: there is nothing to recall.
func TestWithoutArtifactsPlaceholdersAreNotRecallable(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "dump", `{}`)}}, {text: "ok"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{bigTool("dump", strings.Repeat("y", 5000))}
	h.run(req)
	var ph loop.Placeholder
	require.NoError(t, json.Unmarshal([]byte(h.journaled()[2].OutputText()), &ph))
	assert.Empty(t, ph.Ref)
	assert.Empty(t, ph.Key)
	assert.Empty(t, systemTexts(h.gw.requests()[1].Items))
	for _, tl := range h.gw.requests()[0].Tools {
		assert.NotEqual(t, "recall", tl.Name, "no recall tool without anything to recall")
	}
}

// memModules is the node's module wiring for the loop's tests: the memory
// module (module/memory, over its in-memory store) with one declaration,
// reached the way the root reaches it (loop.Modules).
type memModules struct {
	m         *memmod.Module
	store     *memstore.Store
	decl      module.Declared
	partition string
}

func newMemModules(t *testing.T, clock domain.Clock, decl string) *memModules {
	t.Helper()
	store := memstore.New()
	m := memmod.New(store, clock)
	d, err := m.Declare(json.RawMessage(decl))
	require.NoError(t, err)
	return &memModules{m: m, store: store, decl: d}
}

// declared is the pinned declaration, as a write is held to it.
func (x *memModules) declared(t *testing.T) memmod.Decl {
	t.Helper()
	d, err := memmod.Parse(x.decl)
	require.NoError(t, err)
	return d
}

func (x *memModules) scope(a domain.Agent) module.ActorScope {
	return module.ActorScope{Session: module.SessionRef{ID: a.SessionID, App: domain.AppOf(a), Partition: x.partition}, Actor: a.ID,
		Definition: domain.DefinitionName(a), Parent: a.ParentID, Kind: domain.DefinitionAgent}
}

func (x *memModules) Tools(_ context.Context, a domain.Agent, _ []string) ([]domain.LoopTool, error) {
	var out []domain.LoopTool
	for _, t := range x.m.For(x.scope(a), x.decl).Tools() {
		t := t
		out = append(out, domain.LoopTool{Name: t.Name, Description: t.Description, Parameters: t.Parameters, Annotations: t.Annotations,
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				return t.Call(ctx, module.CallInfo{CallID: call.ID(), Session: x.scope(a).Session, Actor: a.ID, Handle: call}, args)
			}})
	}
	return out, nil
}

func (x *memModules) Context(ctx context.Context, a domain.Agent) (string, error) {
	return x.m.For(x.scope(a), x.decl).Context(ctx)
}

func (x *memModules) CallMethod(ctx context.Context, a domain.Agent, name, method, callID string, args json.RawMessage) (json.RawMessage, error) {
	return x.m.For(x.scope(a), x.decl).Methods()[method](ctx, module.CallInfo{CallID: callID, Session: x.scope(a).Session, Actor: a.ID}, args)
}

// notes is every note in the store of app care.
func (x *memModules) notes(t *testing.T) []memmod.Note {
	t.Helper()
	ns, err := x.store.List(context.Background(), memmod.Filter{App: "care", Sessions: []string{"s1"}, AllPartitions: true, AppWide: true})
	require.NoError(t, err)
	return ns
}

// withMemory gives the harness's engine the memory module, declared decl.
func withMemory(t *testing.T, mods **memModules, decl string) func(*loop.Config) {
	return func(c *loop.Config) {
		*mods = newMemModules(t, c.Clock, decl)
		c.Modules = *mods
	}
}

// remember (the memory module's, for an app that declares it) keeps a note
// in the agent's working memory (session/actor). The note outlives the
// message window: it is the module's, not the transcript's, so a note
// remembered long ago is still in the tail's index and one recall away.
func TestRememberedNotesOutliveTheWindow(t *testing.T) {
	var mem *memModules
	h := newHarness(t, func(c *loop.Config) { c.Window = 3 }, withMemory(t, &mem, `{}`))
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "remember", `{"key":"pet","text":"a dog named Rex"}`)}}, {text: "noted"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"my dog is Rex"}`)})))
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1}`, h.journaled()[2].OutputText())
	assert.Contains(t, strings.Join(systemTexts(h.gw.requests()[1].Items), "\n"), "- pet — a dog named Rex", "indexed at once")

	// commit that epoch, then two chatty turns push it out of a 3-item window
	var entries []json.RawMessage
	for _, c := range h.checkpoints {
		var items []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &items))
		entries = append(entries, items...)
	}
	h.commit(string(mustJSONT(t, entries)), true)
	for i := 2; i <= 3; i++ {
		h.checkpoints = nil
		h.gw.plan = []reply{{text: "chat"}}
		h.run(h.request(h.turn([]domain.Message{h.msg(int64(i), domain.KindUserMsg, `{"text":"small talk"}`)})))
		h.commit(string(h.checkpoints[0].entries), true)
	}
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c9", "recall", `{"key":"fact:pet"}`)}}, {text: "Rex!"}}
	res := h.run(h.request(h.turn([]domain.Message{h.msg(4, domain.KindUserMsg, `{"text":"what is my dog called?"}`)})))
	assert.Equal(t, "Rex!", res.Reply)
	reqs := h.gw.requests()
	first := reqs[len(reqs)-2]
	for _, it := range first.Items {
		assert.NotEqual(t, "remember", it.Name, "the remember call fell out of the window")
	}
	tail := strings.Join(systemTexts(first.Items), "\n")
	assert.Contains(t, tail, memmod.IndexHeader+"\n- pet — a dog named Rex", "but the index still has it")
	assert.NotContains(t, tail, loop.MemoryHeader, "nothing in the transcript index: the note is not the transcript's")
	assert.Equal(t, "a dog named Rex", h.journaled()[2].OutputText(), "recall returns the note (an old fact: key too)")
	require.Len(t, mem.notes(t), 1)
	assert.Equal(t, "a1", mem.notes(t)[0].Owner, "the agent's own")

	// remember guards its input (the module's hygiene)
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c10", "remember", `{"key":"","text":"x"}`), call("c11", "remember", `{"key":"long","text":"`+strings.Repeat("z", 2000)+`"}`)}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(5, domain.KindUserMsg, `{}`)})))
	items := h.journaled()
	assert.Contains(t, items[3].OutputText(), "key is required")
	assert.Contains(t, items[4].OutputText(), "short")
}

// remember normalizes its key: lowercase, [a-z0-9_], at most 48 chars (model.md
// §9 "Memory hygiene" (a)).
func TestRememberNormalizesTheKey(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "remember", `{"key":"Fact:Pet","text":"a dog named Rex"}`)}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1}`, h.journaled()[2].OutputText(), "lowercased, the old fact: prefix dropped")

	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{
		call("c2", "remember", `{"key":"two words","text":"x"}`),
		call("c3", "remember", `{"key":"`+strings.Repeat("a", 49)+`","text":"x"}`),
	}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)})))
	items := h.journaled()
	assert.Contains(t, items[3].OutputText(), "snake_case key")
	assert.Contains(t, items[4].OutputText(), "snake_case key")
}

// remember refuses a near-copy of the conversation: the model must remember
// a fact, not echo what was just said (model.md §9 "Memory hygiene" (c)).
// The check is the loop's (it has the conversation), around the module's
// tool.
func TestRememberRefusesConversationEcho(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "remember", `{"key":"note","text":"please call me back before five pm today"}`)}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"please call me back before five pm today"}`)})))
	assert.Contains(t, h.journaled()[2].OutputText(), "never remember your own conversation")
	assert.Empty(t, mem.notes(t), "nothing written")

	// a fact that merely overlaps a little is fine
	h.checkpoints = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "remember", `{"key":"pet","text":"a dog named Rex"}`)}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"my dog is Rex and he is good"}`)})))
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1}`, h.journaled()[2].OutputText())
}

// remember refuses secret-looking values: API-key-shaped tokens, long
// base64/hex runs, Luhn-valid card numbers (model.md §9 "Memory hygiene"
// (d)). It reads the text, never the key: a key named password is not a
// reason to refuse (the module's TestRememberChecksWhatIsRememberedNotItsKey).
func TestRememberRefusesSecretLookingValues(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	calls := []domain.Item{
		call("c1", "remember", `{"key":"password","text":"dGhpcyBpcyBhIHZlcnkgbG9uZyBzZWNyZXQgdmFsdWU="}`),
		call("c2", "remember", `{"key":"token","text":"sk-ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567890"}`),
		call("c3", "remember", `{"key":"aws","text":"AKIAIOSFODNN7EXAMPLE"}`),
		call("c4", "remember", `{"key":"card","text":"4111111111111111"}`),
		call("c5", "remember", `{"key":"hex","text":"a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4"}`),
	}
	h.gw.plan = []reply{{calls: calls}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	items := h.journaled()
	for _, c := range calls {
		assert.Contains(t, outputOf(items, c.CallID), "never remember credentials or card numbers", c.CallID)
	}
	assert.Empty(t, mem.notes(t))
}

// Writing an existing key replaces it: one note, a new version, one line
// in the index (model.md §9 "Memory hygiene" (e)).
func TestRememberSupersedes(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "remember", `{"key":"pet","text":"a dog named Rex"}`)}},
		{calls: []domain.Item{call("c2", "remember", `{"key":"pet","text":"a cat named Rex"}`)}},
		{text: "ok"},
	}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	ns := mem.notes(t)
	require.Len(t, ns, 1)
	assert.Equal(t, "a cat named Rex", ns[0].Text)
	assert.EqualValues(t, 2, ns[0].Version)
	assert.Equal(t, "c2", ns[0].CallID)
	index := strings.Join(systemTexts(h.gw.requests()[len(h.gw.requests())-1].Items), "\n")
	assert.Contains(t, index, "- pet — a cat named Rex")
	assert.Equal(t, 1, strings.Count(index, "- pet"), "replaced, not accumulated")
	assert.Empty(t, h.events("memory_write"), "the ledger records no memory events: the module keeps its own")
}

// A crash between the module's write and the step's commit: the resumed
// turn runs the (idempotent) remember again with the same call id, and the
// module applies it once: one note, one version.
func TestRememberIsIdempotentOnARetriedStep(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	h.gw.plan = []reply{{calls: []domain.Item{call("k1", "remember", `{"key":"pet","text":"a dog named Rex"}`)}}, {text: "noted"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"my dog is Rex"}`)})))
	require.Len(t, mem.notes(t), 1, "written before the crash")
	tc := h.crashAfter(1) // only the response with the call was committed
	h.gw.plan = []reply{{text: "noted"}}
	res := h.run(h.request(tc))
	assert.Equal(t, "noted", res.Reply)
	assert.JSONEq(t, `{"remembered":true,"key":"pet","scope":"session/actor","version":1}`, h.resultOf("k1"), "the same result")
	ns := mem.notes(t)
	require.Len(t, ns, 1, "one note")
	assert.EqualValues(t, 1, ns[0].Version, "one version")
}

// Without the memory module there is no remember tool.
func TestRememberNeedsTheMemoryModule(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "hi"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	for _, tl := range h.gw.requests()[0].Tools {
		assert.NotEqual(t, "remember", tl.Name)
		assert.NotEqual(t, "forget", tl.Name)
	}
}

// One recall answers both: a key of the transcript index is the loop's
// (it reads the artifact), any other the module's.
func TestOneRecallForTheTranscriptAndTheNotes(t *testing.T) {
	var mem *memModules
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts }, withMemory(t, &mem, `{}`))
	big := strings.Repeat("x", 5000)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "dump", `{}`), call("c2", "remember", `{"key":"pet","text":"a cat named Rex"}`)}},
		{calls: []domain.Item{call("c3", "recall", `{"key":"tr:dump:c1"}`), call("c4", "recall", `{"key":"pet"}`), call("c5", "recall", `{"key":"nope"}`)}},
		{text: "ok"},
	}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"dump it"}`)}))
	req.Tools = []domain.LoopTool{bigTool("dump", big)}
	h.run(req)
	last := h.gw.requests()[len(h.gw.requests())-1]
	assert.Equal(t, big, outputOf(last.Items, "c3"), "the transcript's")
	assert.Equal(t, "a cat named Rex", outputOf(last.Items, "c4"), "the module's")
	assert.Contains(t, outputOf(last.Items, "c5"), "no note", "an unknown key is the module's to refuse")
	var recalls int
	for _, tl := range h.gw.requests()[0].Tools {
		if tl.Name == "recall" {
			recalls++
			assert.Contains(t, tl.Description, "span:eA-eB#pos")
		}
	}
	assert.Equal(t, 1, recalls, "one recall, offered at once: the module's notes are something to recall")
	tail := strings.Join(systemTexts(last.Items), "\n")
	assert.Contains(t, tail, loop.MemoryHeader, "the transcript index")
	assert.Contains(t, tail, memmod.IndexHeader+"\n- pet — a cat named Rex", "and the module's")
}

// The tail (the module's Context): a declared note is pushed in full, every
// other note the agent sees is indexed; what the agent may not see is
// neither.
func TestDeclaredNotesArePushedOthersIndexed(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{"notes":{"house_style":{"across":"app"},"tone":{"among":"subtree"}},"scopes":["session/all"]}`))
	ctx := context.Background()
	op := memmod.Viewer{App: "care", Session: "s1", Operator: true, By: "operator:ann"}
	d := mem.declared(t)
	_, err := mem.m.Write(ctx, op, d, "", memmod.Op{Key: "house_style", Text: "be brief", Scope: "app/all"})
	require.NoError(t, err)
	_, err = mem.m.Write(ctx, op, d, "", memmod.Op{Key: "lead", Text: "the docks", Description: "where to look", Scope: "session/all"})
	require.NoError(t, err)
	_, err = mem.m.Write(ctx, op, d, "", memmod.Op{Key: "secret", Text: "someone else's", Scope: "session/actor", Owner: "a2"})
	require.NoError(t, err)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "remember", `{"key":"tone","text":"warm"}`)}}, {text: "ok"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	tail := strings.Join(systemTexts(h.gw.requests()[1].Items), "\n")
	assert.Contains(t, tail, "Notes (app):\n- house_style: be brief", "pushed")
	assert.Contains(t, tail, "Notes (shared with your parent and siblings):\n- tone: warm", "a declared key the agent wrote, at its declared scope")
	assert.Contains(t, tail, "- lead (session/all) — where to look", "an undeclared note is indexed by key and description")
	assert.NotContains(t, tail, "the docks", "its text a recall away")
	assert.NotContains(t, tail, "secret", "another agent's working memory is not this one's")
	assert.Equal(t, 0, h.checkpoints[len(h.checkpoints)-1].digest.Memory, "the digest counts the transcript index only")
	assert.True(t, h.checkpoints[len(h.checkpoints)-1].digest.Notes, "and says the tail had the modules' text")
}

// Found by the soak rerun (2026-10-02): recall was never called; the model
// guessed a code and a time window the summary had paraphrased away. The
// index header and recall's description say what each kind of key holds
// and when to recall before answering (model.md §9).
//
// recall is withheld with nothing to recall (found 2026-10-02: offering it
// on an empty index invites a call that learns nothing), so this seeds one
// entry first.
func TestRecallIsDescribedAsTheWayToEarlierWords(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = memory.NewArtifactStore() })
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "dump", `{}`)}}, {text: "noted"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{bigTool("dump", strings.Repeat("x", 5000))}
	h.run(req)
	var entries []json.RawMessage
	for _, c := range h.checkpoints {
		var items []json.RawMessage
		require.NoError(t, json.Unmarshal(c.entries, &items))
		entries = append(entries, items...)
	}
	h.commit(string(mustJSONT(t, entries)), true)
	h.checkpoints = nil

	h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)})))
	var desc string
	for _, tl := range h.gw.requests()[len(h.gw.requests())-1].Tools {
		if tl.Name == "recall" {
			desc = tl.Description
		}
	}
	require.NotEmpty(t, desc, "recall is offered once there is something to recall")
	for _, want := range []string{"span:eA-eB#pos", "verbatim", "tr:", "before answering", "never guess"} {
		assert.Contains(t, desc, want)
		assert.Contains(t, loop.MemoryHeader, want)
	}
	assert.Contains(t, loop.MemoryHeader, "When an answer depends on something said before the summary, call recall(key) before answering; never guess a reference, code, time window, name or number you cannot see.")
	assert.LessOrEqual(t, strings.Count(loop.MemoryHeader, "\n"), 3, "four lines at most")
}

// Nothing to recall yet: the tool is withheld rather than offered as a dead
// end (found 2026-10-02).
func TestRecallIsWithheldWithNothingToRecall(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = memory.NewArtifactStore() })
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	for _, tl := range h.gw.requests()[0].Tools {
		assert.NotEqual(t, "recall", tl.Name, "nothing has been indexed yet")
	}
}

// The "I'll remember" trap (§1, found 2026-10-02): an agent with no
// remember tool must not imply it has memory beyond this conversation. It
// piggybacks on the memory block when there is one, else on the
// instructions, rather than becoming an item of its own (so it does not
// shift every turn's item sequence).
func TestNoMemoryDisclaimerWhenRememberIsOff(t *testing.T) {
	h := newHarness(t)
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.Contains(t, h.gw.requests()[0].Instructions, loop.NoMemoryDisclaimer)
	assert.Empty(t, systemTexts(h.gw.requests()[0].Items), "not an item of its own")
}

func TestNoMemoryDisclaimerWhenRememberIsOn(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	assert.NotContains(t, h.gw.requests()[0].Instructions, loop.NoMemoryDisclaimer)
}

// With a memory block already on the tail, the disclaimer rides inside it
// (still one item, not two).
func TestNoMemoryDisclaimerRidesTheMemoryBlockWhenThereIsOne(t *testing.T) {
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = memory.NewArtifactStore() })
	big := strings.Repeat("x", 5000)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "dump", `{}`)}}, {text: "ok"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"dump it"}`)}))
	req.Tools = []domain.LoopTool{bigTool("dump", big)}
	h.run(req)
	tail := strings.Join(systemTexts(h.gw.requests()[1].Items), "\n")
	assert.Contains(t, tail, "tr:dump:c1", "the memory block")
	assert.Contains(t, tail, loop.NoMemoryDisclaimer, "riding the same tail")
	assert.NotContains(t, h.gw.requests()[1].Instructions, loop.NoMemoryDisclaimer, "not duplicated onto instructions")
}
