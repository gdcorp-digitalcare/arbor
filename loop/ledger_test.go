package loop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// State transitions are ledger events (model.md §2): the offered tool set
// and an extension's own state change outside the transcript, and the
// ledger records each change with the step that made it. (Notes are the
// memory module's, which keeps its own store.)

// events are the captured checkpoints' ledger events of kind ("" = all),
// in commit order.
// events is what the checkpoints recorded of kind ("" every kind): the
// facts they emitted and the loop's notes, each note as the fact of its
// kind (domain.LoopEntries).
func (h *harness) events(kind string) []domain.LedgerEventInput {
	var out []domain.LedgerEventInput
	for _, c := range h.checkpoints {
		for _, e := range append(append([]domain.LedgerEventInput(nil), c.events...), notedFacts(c.notes)...) {
			if kind == "" || e.Kind == kind {
				out = append(out, e)
			}
		}
	}
	return out
}

// notedFacts is the loop's notes as the facts of their kinds; the emitted
// copy of a kind that is also emitted is in the events already.
func notedFacts(notes []domain.Note) []domain.LedgerEventInput {
	var out []domain.LedgerEventInput
	for _, n := range notes {
		kind, ok := domain.LoopNoteKind(n.Type)
		if !ok {
			continue
		}
		if _, emitted := domain.IsLoopKind(kind); emitted {
			continue
		}
		out = append(out, domain.LedgerEventInput{Kind: kind, Payload: n.Body})
	}
	return out
}

// runAndCommit runs one activation and commits what it checkpointed as one
// epoch of the journal, step by step (entries, cost, digest, events), the
// result's leftover events with the last step, as the runtime would; then
// the agent moves to its next epoch.
func (h *harness) runAndCommit(req domain.LoopRequest) domain.LoopResult {
	h.t.Helper()
	res := h.run(req)
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	for i, cp := range h.checkpoints {
		last := i == len(h.checkpoints)-1
		events, notes := cp.events, cp.notes
		if last && !cp.final { // a final commit's events are the result's already
			events = append(append([]domain.LedgerEventInput(nil), events...), domain.SentEvents(res.Send)...)
			notes = append(append([]domain.Note(nil), notes...), res.Notes...)
		}
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: i + 1, Node: "n", Out: domain.Step{Recorded: cp.entries, Notes: notes, Meter: cp.meter, Send: domain.EventSends(events), Done: last}}, t0))
	}
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch = c.Agent.Epoch + 1
	h.checkpoints = nil
	return res
}

func payloadOf[T any](t *testing.T, e domain.LedgerEventInput) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(e.Payload, &v), string(e.Payload))
	return v
}

// tools_changed: the first activation announces every tool; an activation
// offered the same set says nothing; one offered a new tool (a mutable label
// adds set_label) names just that one. The event commits with the model
// call whose digest carries the new tools hash.
func TestToolsChangedWhenTheOfferedSetChanges(t *testing.T) {
	h := newHarness(t)
	h.gw.plan = []reply{{text: "one"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
	changed := h.events(domain.LedgerEventToolsChanged)
	require.Len(t, changed, 1, "the first activation announces the set")
	first := payloadOf[domain.ToolsChangedPayload](t, changed[0])
	d := h.checkpoints[0].digest
	assert.Equal(t, "a1", first.AgentID)
	assert.Equal(t, d.ToolsHash, first.Hash)
	assert.Len(t, first.Added, len(d.Tools), "every tool is added")
	assert.Empty(t, first.Removed)
	assert.Equal(t, d.Tools[0], first.Added[0].Name)
	assert.Equal(t, d.ToolSchemas[0], first.Added[0].SchemaHash)
	assert.Len(t, first.Added[0].SchemaHash, 16)
	assert.Equal(t, []domain.LedgerEventInput{changed[0]}, notedFacts(h.checkpoints[0].notes), "with the model call that saw the set: the loop's note")
	assert.Empty(t, h.checkpoints[0].events, "a note only: nothing outside hears it")
	h.runAndCommitCaptured()

	// unchanged: nothing
	h.gw.plan = []reply{{text: "two"}}
	h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)})))
	assert.Len(t, eventsOfKind(h.coordEvents(t), domain.LedgerEventToolsChanged), 1, "the same set is not announced again")

	// a mutable label: set_label appears
	h.agent.Modules["labels"] = json.RawMessage(`{"keys":{"stage":{"type":"string","mutable":true}}}`)
	h.gw.plan = []reply{{text: "three"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{}`)})))
	changed = h.events(domain.LedgerEventToolsChanged)
	require.Len(t, changed, 1)
	p := payloadOf[domain.ToolsChangedPayload](t, changed[0])
	require.Len(t, p.Added, 1)
	assert.Equal(t, "set_label", p.Added[0].Name)
	assert.Empty(t, p.Removed)
	assert.JSONEq(t, `[]`, string(mustJSONT(t, p.Removed)))
	h.runAndCommitCaptured()

	// and once it is gone again, it is removed
	delete(h.agent.Modules, "labels")
	h.gw.plan = []reply{{text: "four"}}
	h.run(h.request(h.turn([]domain.Message{h.msg(4, domain.KindUserMsg, `{}`)})))
	changed = h.events(domain.LedgerEventToolsChanged)
	require.Len(t, changed, 1)
	p = payloadOf[domain.ToolsChangedPayload](t, changed[0])
	assert.Empty(t, p.Added)
	assert.Equal(t, []string{"set_label"}, p.Removed)
}

// runAndCommitCaptured commits the checkpoints an earlier h.run captured.
func (h *harness) runAndCommitCaptured() {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, "a1", "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	for i, cp := range h.checkpoints {
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: "a1", Epoch: c.Agent.Epoch, Step: i + 1, Node: "n", Out: domain.Step{Recorded: cp.entries, Notes: cp.notes, Meter: cp.meter, Send: domain.EventSends(cp.events), Done: i == len(h.checkpoints)-1}}, t0))
	}
	require.NoError(h.t, h.coord.ReleaseLease(ctx, "a1", c.Agent.Epoch))
	h.agent.Epoch = c.Agent.Epoch + 1
	h.checkpoints = nil
}

// coordEvents is everything the session's steps recorded as committed: its
// ledger events, and each step's loop notes as an entry of its kind.
func (h *harness) coordEvents(t *testing.T) []domain.LedgerEntry {
	t.Helper()
	evs, err := domain.SessionEvents(context.Background(), h.coord, "s1", nil)
	require.NoError(t, err)
	all, err := h.coord.LedgerSince(context.Background(), "s1", 0, 0)
	require.NoError(t, err)
	for _, e := range all {
		if e.Step == nil {
			continue
		}
		for _, f := range notedFacts(e.Step.Notes) {
			evs = append(evs, domain.LedgerEntry{Pos: e.Pos, Entry: "note", Kind: f.Kind, FromAgent: e.Step.AgentID, Payload: f.Payload, Epoch: e.Step.Epoch})
		}
	}
	return evs
}

func eventsOfKind(evs []domain.LedgerEntry, kind string) []domain.LedgerEntry {
	var out []domain.LedgerEntry
	for _, e := range evs {
		if e.Kind == kind {
			out = append(out, e)
		}
	}
	return out
}

// An extension records its own state transitions through its call's handle
// (domain.ToolCall.RecordEvent). Each call's events commit with
// that call's result, in call order even when the calls finish out of order;
// a malformed kind is refused (the tool hears it, the loop logs it) and
// never committed.
func TestExtensionEventsLandWithTheirCallInCallOrder(t *testing.T) {
	var logs bytes.Buffer
	h := newHarness(t, func(c *loop.Config) { c.Logger = slog.New(slog.NewTextHandler(&logs, nil)) })
	bFinished := make(chan struct{})
	var refusal error
	var mu sync.Mutex
	slow := domain.LoopTool{Name: "ext_a", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			<-bFinished // finishes after ext_b
			if err := call.RecordEvent("tldr.toolset_loaded", json.RawMessage(`{"toolset":"dns"}`)); err != nil {
				return nil, err
			}
			err := call.RecordEvent("Not A Kind", json.RawMessage(`{}`))
			mu.Lock()
			refusal = err
			mu.Unlock()
			return json.RawMessage(`{"ok":true}`), nil
		}}
	fast := domain.LoopTool{Name: "ext_b", Parameters: json.RawMessage(`{"type":"object"}`), Annotations: domain.ToolAnnotations{ReadOnly: true},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			defer close(bFinished)
			if err := call.RecordEvent("tldr.cache_warmed", json.RawMessage(`{"n":1}`)); err != nil {
				return nil, err
			}
			return json.RawMessage(`{"ok":true}`), call.RecordEvent("tldr.cache_warmed", json.RawMessage(`{"n":2}`))
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "ext_a", `{}`), call("c2", "ext_b", `{}`)}}, {text: "done"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{slow, fast}
	h.run(req)

	var ext []string
	for _, e := range h.events("") {
		if domain.ValidEventKind(e.Kind) {
			ext = append(ext, e.Kind+string(e.Payload))
		}
		assert.NotEqual(t, "Not A Kind", e.Kind, "a refused event is never committed")
	}
	assert.Equal(t, []string{`tldr.toolset_loaded{"toolset":"dns"}`, `tldr.cache_warmed{"n":1}`, `tldr.cache_warmed{"n":2}`}, ext, "in call order")
	// each call's events ride the checkpoint of its own result
	for _, c := range h.checkpoints {
		for _, e := range c.events {
			switch e.Kind {
			case "tldr.toolset_loaded":
				assert.Contains(t, string(c.entries), `"callId":"c1"`)
			case "tldr.cache_warmed":
				assert.Contains(t, string(c.entries), `"callId":"c2"`)
			}
		}
	}
	mu.Lock()
	assert.True(t, domain.HasCode(refusal, "req.invalid"), "the tool hears the refusal: %v", refusal)
	mu.Unlock()
	assert.Contains(t, logs.String(), "tool event refused")
	assert.Contains(t, logs.String(), "ext_a")
}

// The oracle (model.md §20): the ledger (with the memory module's own
// store, which the ledger no longer rebuilds) reproduces the model's
// request exactly. An activation with a remembered note and a declared
// note is recorded as an exchange; the same activation (same inbox, same
// history) runs again on a fresh ephemeral store (no context cache), and
// the request it sends is byte for byte the recorded one.
func TestLedgerRebuildsTheRequestExactly(t *testing.T) {
	rec := &exchanges{}
	var mem *memModules
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = rec; c.Window = 4 }, withMemory(t, &mem, `{"notes":{"tone":{}}}`))
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"no_compaction":true}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "remember", `{"key":"pet","text":"a dog named Rex"}`), call("c2", "remember", `{"key":"tone","text":"calm"}`)}}, {text: "noted"}}
	h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"my dog is Rex"}`)})))
	h.gw.plan = []reply{{calls: []domain.Item{call("c3", "remember", `{"key":"car","text":"a red Volvo"}`), call("c4", "remember", `{"key":"tone","text":"brisk"}`)}}, {text: "ok"}}
	h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"what else should you know? be brisk"}`)})))
	h.gw.plan = []reply{{text: "chat"}}
	h.runAndCommit(h.request(h.turn([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"small talk"}`)})))

	// the activation under test, recorded
	inbox := []domain.Message{h.msg(4, domain.KindUserMsg, `{"text":"what do I drive?"}`)}
	h.gw.plan = []reply{{text: "a red Volvo"}}
	rec.got = nil
	h.run(h.request(h.turn(inbox)))
	require.Len(t, rec.got, 1)
	recorded := rec.got[0].Request
	require.Contains(t, string(recorded), "car — a red Volvo")
	require.Contains(t, string(recorded), "tone: brisk")

	// a fresh ephemeral store: nothing cached
	ctx := context.Background()
	fresh := memory.NewEphemeralStore()
	replay, err := loop.New(loop.Config{Generator: h.gw, Steps: h.coord, ActorLedgers: h.coord, Ledger: h.coord, Modules: mem, ContextCache: fresh, Clock: h.clock,
		IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, Exchanges: rec, Window: 4, DemoTools: true,
		Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
	require.NoError(t, err)
	h.gw.plan = []reply{{text: "a red Volvo"}}
	rec.got = nil
	h.checkpoints = nil
	_, err = replay.Run(ctx, h.request(h.turn(inbox)))
	require.NoError(t, err)
	require.Len(t, rec.got, 1)
	assert.JSONEq(t, string(recorded), string(rec.got[0].Request), "the ledger rebuilds the request exactly")
	assert.Equal(t, string(recorded), string(rec.got[0].Request))
}

// A recorded note never changes what the model is sent (docs/2026-10-04-design-agent.md
// decision 3): the same history, committed once with notes beside its items
// and once without, rebuilds the same request byte for byte.
func TestANoteDoesNotChangeTheRequest(t *testing.T) {
	request := func(withNotes bool) string {
		rec := &exchanges{}
		h := newHarness(t, func(c *loop.Config) { c.Exchanges = rec })
		h.gw.plan = []reply{{calls: []domain.Item{call("c1", "x.get", `{"key":"ana"}`)}}, {text: "noted"}}
		h.run(h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"how is Ana?"}`)})))
		if withNotes {
			for i := range h.checkpoints {
				h.checkpoints[i].notes = append(h.checkpoints[i].notes,
					domain.Note{Type: domain.LoopNoteType(domain.LedgerEventCompacted), Body: json.RawMessage(`{"summary":"x"}`)},
					domain.Note{Type: "app.whatever", Body: json.RawMessage(`{"text":"never read by the model"}`)})
			}
		}
		h.runAndCommitCaptured()
		h.gw.plan = []reply{{text: "fine"}}
		rec.got = nil
		h.run(h.request(h.turn([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"and now?"}`)})))
		require.Len(t, rec.got, 1)
		return string(rec.got[0].Request)
	}
	without, with := request(false), request(true)
	assert.NotContains(t, with, "never read by the model")
	assert.Equal(t, without, with, "the notes are not the model's")
}
