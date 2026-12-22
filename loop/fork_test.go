package loop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/store/memory"
)

// A forked session's tools (model.md §2.12 "Intercepts"): with no row, or
// a recorded one, a call the origin already made is answered from the
// origin's journal; a live row runs everything but a destructive tool; a
// stub row answers from its values. The model is never told it is in a
// fork; the audit and the ledger are.

// counter is a bundle tool that counts its executions and answers with the
// count, so a replayed answer is told apart from a live one.
func counter(name string, ann domain.ToolAnnotations, n *atomic.Int32) domain.LoopTool {
	return domain.LoopTool{Name: name, Parameters: json.RawMessage(`{"type":"object"}`), Annotations: ann,
		Call: func(_ context.Context, _ domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			v := n.Add(1)
			return json.RawMessage(`{"n":` + string(rune('0'+v)) + `}`), nil
		}}
}

// forkParams makes the harness's session a fork of itself (in place: the
// loop reads only the session's params and its own history).
func (h *harness) forkParams(fork string) {
	h.ses.Params = json.RawMessage(`{"fork":` + fork + `}`)
}

// replayParams makes the harness's session a fork of itself with a table of
// intercepts (fork "" : a fresh session with the table).
func (h *harness) replayParams(fork, intercepts string) {
	if fork == "" {
		h.ses.Params = json.RawMessage(`{"intercepts":` + intercepts + `}`)
		return
	}
	h.ses.Params = json.RawMessage(`{"fork":` + fork + `,"intercepts":` + intercepts + `}`)
}

func (h *harness) toolReq(due []domain.Message, tools ...domain.LoopTool) domain.LoopRequest {
	req := h.request(h.turn(due))
	req.Tools = tools
	return req
}

// recorded: the origin's call with the same name and arguments (JSON, key
// order and whitespace aside) answers the fork's call; the tool does not run.
// The replay is journaled as a normal result, with a fork_replayed event and
// a fork.recorded audit record.
func TestForkRecordedAnswersFromTheOrigin(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{"id":1,"full":true}`)}}, {text: "found"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"look up 1"}`)}, lookup))
	require.Equal(t, int32(1), n.Load())

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("c2", "crm_lookup", `{ "full": true, "id": 1 }`)}}, {text: "again"}}
	res := h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"look up 1 again"}`)}, lookup))

	assert.Equal(t, int32(1), n.Load(), "answered from the record, not run")
	assert.Equal(t, `{"n":1}`, outputOf(h.journaled(), "c2"))
	replayed := h.events(domain.LedgerEventForkReplayed)
	require.Len(t, replayed, 1)
	assert.JSONEq(t, `{"agent_id":"a1","tool":"crm_lookup","call_id":"c2","origin_call_id":"c1"}`, string(replayed[0].Payload))
	rec := audits(t, res, "fork.recorded")
	require.Len(t, rec, 1)
	assert.Equal(t, map[string]any{"event": "fork.recorded", "tool": "crm_lookup", "call_id": "c2", "origin_call_id": "c1"}, rec[0])
	for _, cp := range h.checkpoints {
		for _, e := range cp.events {
			if e.Kind == domain.LedgerEventForkReplayed {
				assert.Contains(t, string(cp.entries), `"callId":"c2"`, "the event commits with the result it explains")
			}
		}
	}
}

// Repeated identical calls replay in the origin's order (FIFO), within an
// activation and across activations; once the record is spent, a call that
// is not read-only fails with a result the model can adapt to.
func TestForkRecordedReplaysDuplicatesInOrder(t *testing.T) {
	h := newHarness(t)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	h.gw.plan = []reply{
		{calls: []domain.Item{call("c1", "crm_lookup", `{"id":1}`)}},
		{calls: []domain.Item{call("c2", "crm_lookup", `{"id":1}`)}},
		{calls: []domain.Item{call("c3", "crm_lookup", `{"id":1}`)}},
		{text: "three"},
	}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
	require.Equal(t, int32(3), n.Load())

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "crm_lookup", `{"id":1}`), call("f2", "crm_lookup", `{"id":1}`)}}, {text: "two"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, lookup))
	h.gw.plan = []reply{{calls: []domain.Item{call("f3", "crm_lookup", `{"id":1}`), call("f4", "crm_lookup", `{"id":1}`)}}, {text: "two more"}}
	h.run(h.toolReq([]domain.Message{h.msg(3, domain.KindUserMsg, `{}`)}, lookup))

	assert.Equal(t, int32(3), n.Load(), "nothing ran in the fork")
	assert.Equal(t, `{"n":3}`, outputOf(h.journaled(), "f3"), "the third record, after the first activation spent two")
	assert.Equal(t, `{"error":"no recorded result for this call in the origin; the fork runs tools in recorded mode"}`, outputOf(h.journaled(), "f4"))
	var origins []string
	for _, e := range eventsOfKind(h.coordEvents(t), domain.LedgerEventForkReplayed) {
		origins = append(origins, payloadOf[domain.ForkReplayedPayload](t, domain.LedgerEventInput{Payload: e.Payload}).OriginCallID)
	}
	assert.Equal(t, []string{"c1", "c2"}, origins, "the first activation replayed c1 then c2")
}

// A call the origin never made: a read-only tool runs live; any other fails
// with a result that says why, and the tool does not run. Different
// arguments are a different call.
func TestForkRecordedWithoutARecord(t *testing.T) {
	h := newHarness(t)
	var reads, writes atomic.Int32
	read := counter("kb_search", domain.ToolAnnotations{ReadOnly: true}, &reads)
	write := counter("crm_update", domain.ToolAnnotations{Idempotent: true}, &writes)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_update", `{"id":1}`)}}, {text: "ok"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, read, write))
	require.Equal(t, int32(1), writes.Load())

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "kb_search", `{"q":"x"}`), call("f2", "crm_update", `{"id":2}`)}}, {text: "ok"}}
	res := h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, read, write))

	assert.Equal(t, int32(1), reads.Load(), "read-only: live")
	assert.Equal(t, `{"n":1}`, outputOf(h.journaled(), "f1"))
	assert.Equal(t, int32(1), writes.Load(), "no record: not run")
	assert.Equal(t, `{"error":"no recorded result for this call in the origin; the fork runs tools in recorded mode"}`, outputOf(h.journaled(), "f2"))
	assert.Len(t, audits(t, res, "fork.unrecorded"), 1)
	assert.Empty(t, h.events(domain.LedgerEventForkReplayed))
}

// A client tool's call the origin's record does not hold is held for the
// client, as in a fresh session, never refused: the platform never runs a
// client tool, so recorded mode has nothing to keep from running, and the
// call's answer is the client's (in a replay, the origin's answer, fed by
// usecase.FeedReplay to the fork's call at its place). One the record holds
// is answered from it.
func TestForkRecordedHoldsAClientCallItHasNoRecordOf(t *testing.T) {
	h := newHarness(t)
	slot := slotTool(domain.ClientToolTo{}, 10*time.Minute)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "pick_delivery_slot", `{"day":"friday"}`)}}}
	res := h.run(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"deliver it"}`)}, slot))
	h.settle(res)
	h.gw.plan = []reply{{text: "friday"}}
	h.settle(h.run(h.toolReq([]domain.Message{callAnswer(h, 2, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"slot":"fri-09"},"by":"ada"}`)}, slot)))

	h.forkParams(`{"from":"s0","at":10}`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "pick_delivery_slot", `{"day":"friday"}`), call("f2", "pick_delivery_slot", `{"day":"monday"}`)}}}
	res = h.run(h.toolReq([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"again"}`)}, slot))

	assert.JSONEq(t, `{"slot":"fri-09"}`, outputOf(h.journaled(), "f1"), "the record answers the call it holds")
	assert.Empty(t, outputOf(h.journaled(), "f2"), "no result: held, not refused")
	assert.Empty(t, audits(t, res, "fork.unrecorded"))
	hs := heldOf(t, res)
	require.Len(t, hs.Calls, 1)
	assert.Equal(t, "f2", hs.Calls[0].CallID)
	assert.Equal(t, domain.HoldClient, hs.Calls[0].Reason)
	require.Len(t, outboxOf(res, domain.OutboxCallWaiting), 1)
}

// live: every tool runs, except a destructive one, which refuses (a
// guardrail_block with rule fork_live once the host promotes the audit).
func TestForkLiveRefusesDestructiveTools(t *testing.T) {
	h := newHarness(t)
	var looks, deletes atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &looks)
	del := counter("crm_delete", domain.ToolAnnotations{Destructive: true}, &deletes)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{"id":1}`)}}, {text: "ok"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup, del))

	h.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool","mode":"live"}]`)
	h.gw.plan = []reply{{calls: []domain.Item{call("f1", "crm_lookup", `{"id":1}`), call("f2", "crm_delete", `{"id":1}`)}}, {text: "ok"}}
	res := h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, lookup, del))

	assert.Equal(t, int32(2), looks.Load(), "live runs even a call the origin made")
	assert.Equal(t, `{"n":2}`, outputOf(h.journaled(), "f1"))
	assert.Equal(t, int32(0), deletes.Load())
	assert.Equal(t, `{"error":"destructive tools do not run in a fork"}`, outputOf(h.journaled(), "f2"))
	blocks := audits(t, res, "guardrail.block")
	require.Len(t, blocks, 1)
	assert.Equal(t, "fork_live", blocks[0]["rule"])
	assert.Equal(t, "crm_delete", blocks[0]["tool"])
	assert.Empty(t, h.events(domain.LedgerEventForkReplayed))
}

// stub: a stubbed tool answers every call with its stub; a tool without a
// row follows recorded. Platform tools (remember) are the fork's own and run.
func TestForkStubbedAnswersFromTheStubs(t *testing.T) {
	var mem *memModules
	h := newHarness(t, withMemory(t, &mem, `{}`))
	var looks, sends atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &looks)
	send := counter("email_send", domain.ToolAnnotations{}, &sends)
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{"id":1}`)}}, {text: "ok"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup, send))

	h.replayParams(`{"from":"s0","at":10}`, `[{"cutpoint":"tool:email_send","mode":"stub","values":[{"sent":true,"id":"stub"}]}]`)
	h.gw.plan = []reply{{calls: []domain.Item{
		call("f1", "email_send", `{"to":"a@b.c"}`), call("f2", "email_send", `{"to":"d@e.f"}`),
		call("f3", "crm_lookup", `{"id":1}`), call("f4", "crm_lookup", `{"id":9}`),
		call("f5", "remember", `{"key":"pet","text":"a dog named Rex"}`),
	}}, {text: "ok"}}
	res := h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, lookup, send))

	assert.Equal(t, int32(0), sends.Load())
	assert.JSONEq(t, `{"sent":true,"id":"stub"}`, outputOf(h.journaled(), "f1"))
	assert.JSONEq(t, `{"sent":true,"id":"stub"}`, outputOf(h.journaled(), "f2"), "every call of the tool")
	assert.Len(t, audits(t, res, "intercept.stub"), 2)
	assert.Equal(t, int32(1), looks.Load())
	assert.Equal(t, `{"n":1}`, outputOf(h.journaled(), "f3"), "no stub: recorded")
	assert.Contains(t, outputOf(h.journaled(), "f4"), "no recorded result")
	assert.Len(t, mem.notes(t), 1, "remember ran: platform tools are the fork's own")
}

// The model is never told it is in a fork: the fork's request is the one the
// same session would have sent unforked.
func TestForkIsInvisibleToTheModel(t *testing.T) {
	run := func(params string) []byte {
		h := newHarness(t)
		var n atomic.Int32
		lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
		h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{"id":1}`)}}, {text: "ok"}}
		h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, lookup))
		h.ses.Params = json.RawMessage(params)
		h.gw.plan = []reply{{calls: []domain.Item{call("c2", "crm_lookup", `{"id":1}`)}}, {text: "ok"}}
		h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, lookup))
		reqs := h.gw.requests()
		all, err := json.Marshal(reqs)
		require.NoError(t, err)
		assert.NotContains(t, strings.ToLower(string(all)), "fork", params)
		assert.NotContains(t, strings.ToLower(string(all)), "recorded", params)
		first, err := json.Marshal(reqs[len(reqs)-2])
		require.NoError(t, err)
		return first
	}
	plain := run(`{}`)
	for _, mode := range []string{"recorded", "live", "stub"} {
		row := `{"cutpoint":"tool:crm_lookup","mode":"` + mode + `"` + map[bool]string{true: `,"values":[{"n":7}]`}[mode == "stub"] + `}`
		forked := run(`{"fork":{"from":"s0","at":10},"intercepts":[` + row + `]}`)
		assert.Equal(t, string(plain), string(forked), "the activation's first request: %s", mode)
	}
}

// ---- the oracle on a fork ----------------------------------------------------

// committed is one activation as the store committed it.
type committed struct {
	epoch   int64
	commits []domain.StepCommit
}

// runAndKeep is runAndCommit that keeps what it committed, so a test can
// fork by copying it.
func (h *harness) runAndKeep(req domain.LoopRequest) committed {
	h.t.Helper()
	res := h.run(req)
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, h.agent.ID, "n", time.Minute, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	out := committed{epoch: c.Agent.Epoch}
	for i, cp := range h.checkpoints {
		last := i == len(h.checkpoints)-1
		events := cp.events
		if last {
			events = append(append([]domain.LedgerEventInput(nil), events...), domain.SentEvents(res.Send)...)
		}
		sc := domain.StepCommit{AgentID: h.agent.ID, Epoch: c.Agent.Epoch, Step: i + 1, Node: "n", Out: domain.Step{Recorded: cp.entries, Meter: cp.meter, Send: domain.EventSends(events), Done: last}}
		require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, nil, sc, t0))
		out.commits = append(out.commits, sc)
	}
	require.NoError(h.t, h.coord.ReleaseLease(ctx, h.agent.ID, c.Agent.Epoch))
	h.agent.Epoch = c.Agent.Epoch + 1
	h.checkpoints = nil
	return out
}

// claimFork builds a session that only claims to be a fork: params.fork
// naming the origin, the origin's steps and ledger events copied under a new
// agent id, epochs kept, but no fork event on the origin (ForkSession
// writes one). It returns the session and its agent.
func (h *harness) claimFork(sessionID, agentID string, history []committed) (domain.Session, domain.Agent) {
	h.t.Helper()
	ctx := context.Background()
	ses := h.ses
	ses.ID = sessionID
	ses.Params = json.RawMessage(`{"fork":{"from":"` + h.ses.ID + `","at":1000}}`)
	a := h.agent
	a.ID, a.SessionID = agentID, sessionID
	a.Epoch = history[0].epoch - 1
	require.NoError(h.t, h.coord.CreateSession(ctx, ses, []domain.Agent{a}, nil, nil))
	rename := func(raw json.RawMessage) json.RawMessage {
		return bytes.ReplaceAll(raw, []byte(`"`+h.agent.ID+`"`), []byte(`"`+agentID+`"`))
	}
	for _, act := range history {
		c, ok, err := h.coord.ClaimAgent(ctx, agentID, "n", time.Minute, t0)
		require.NoError(h.t, err)
		require.True(h.t, ok)
		require.Equal(h.t, act.epoch, c.Agent.Epoch, "epochs are kept")
		for _, sc := range act.commits {
			sc.AgentID = agentID
			sends := make([]domain.Send, len(sc.Out.Send))
			for i, s := range sc.Out.Send {
				if s.To == domain.ToNoOne {
					s.Body = rename(s.Body)
				}
				sends[i] = s
			}
			sc.Out.Send = sends
			require.NoError(h.t, coordtest.CommitStamped(ctx, h.coord, nil, sc, t0))
		}
		require.NoError(h.t, h.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
		a.Epoch = c.Agent.Epoch + 1
	}
	return ses, a
}

// forkSession forks the harness's session through its last ledger row with
// the store's ForkSession, and returns the fork's session and its agent as
// the next claim makes it, carrying the modules the harness put on the turn.
func (h *harness) forkSession(newID, agentID string) (domain.Session, domain.Agent) {
	h.t.Helper()
	ctx := context.Background()
	rows, err := h.coord.LedgerSince(ctx, h.ses.ID, 0, 10000)
	require.NoError(h.t, err)
	at := rows[len(rows)-1].Pos
	ses, err := h.coord.ForkSession(ctx, domain.ForkCmd{From: h.ses.ID, At: at, NewID: newID, AgentIDs: map[string]string{h.agent.ID: agentID}, By: "operator",
		Params: json.RawMessage(`{"fork":{"from":"` + h.ses.ID + `","at":` + strconv.FormatInt(at, 10) + `}}`)}, t0)
	require.NoError(h.t, err)
	a, err := h.coord.GetAgent(ctx, agentID)
	require.NoError(h.t, err)
	a.Epoch++ // as the claim makes it
	require.Equal(h.t, h.agent.Epoch, a.Epoch, "the fork's next epoch is the origin's")
	// the harness sets the origin's modules on its turn, not on its row
	a.Modules = h.agent.Modules
	return ses, a
}

// The oracle on a fork (model.md §20): an origin runs several activations
// (a tool call, a remembered fact, a note); a fork taken after them, given
// the inbox the origin's next activation had and the origin's notes as the
// memory module copied them (SessionForkedAs), sends the origin's request
// at that point byte for byte, from a cold ephemeral store; and the tool
// call the model makes again is answered from the record, not run.
func TestForkReplaysTheOriginExactly(t *testing.T) {
	rec := &exchanges{}
	arts := memory.NewArtifactStore()
	var mem *memModules
	h := newHarness(t, func(c *loop.Config) { c.Exchanges = rec; c.Window = 6; c.Artifacts = arts }, withMemory(t, &mem, `{"notes":{"tone":{}}}`))
	h.agent.Modules[domain.ModuleContext] = json.RawMessage(`{"no_compaction":true}`)
	var n atomic.Int32
	lookup := counter("crm_lookup", domain.ToolAnnotations{}, &n)
	big := strings.Repeat("y", 5000)
	dump := bigTool("crm_dump", big)

	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_lookup", `{"id":1}`), call("c2", "remember", `{"key":"pet","text":"a dog named Rex"}`)}}, {text: "noted"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{"text":"my dog is Rex; look me up"}`)}, lookup, dump))
	h.gw.plan = []reply{{calls: []domain.Item{call("c3", "remember", `{"key":"tone","text":"brisk"}`), call("c4", "crm_dump", `{}`)}}, {text: "ok"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{"text":"be brisk; dump my file"}`)}, lookup, dump))
	h.gw.plan = []reply{{text: "chat"}}
	h.runAndCommit(h.toolReq([]domain.Message{h.msg(3, domain.KindUserMsg, `{"text":"small talk"}`)}, lookup, dump))
	require.Equal(t, int32(1), n.Load())

	// the origin's next activation, recorded: it looks the customer up again
	inbox := []domain.Message{h.msg(4, domain.KindUserMsg, `{"text":"what is on my account?"}`)}
	next := []reply{{calls: []domain.Item{call("c5", "crm_lookup", `{"id":1}`)}}, {text: "your account"}}
	h.gw.plan = next
	rec.got = nil
	h.run(h.toolReq(inbox, lookup, dump))
	require.Len(t, rec.got, 2)
	origin := rec.got
	require.Equal(t, int32(2), n.Load(), "the origin ran it")
	require.Contains(t, string(origin[0].Request), "pet — a dog named Rex")
	require.Contains(t, string(origin[0].Request), "tone: brisk")
	h.checkpoints = nil

	// the fork: the store's ForkSession through the third activation (the
	// origin's last ledger row), under new ids, run by an engine on a cold
	// ephemeral store
	ctx := context.Background()
	fses, fagent := h.forkSession("s2", "f1")
	require.NoError(t, mem.m.SessionForkedAs(ctx, module.SessionRef{ID: "s1", App: "care"}, module.SessionRef{ID: fses.ID, App: "care"}, 0, time.Time{}, map[string]string{"a1": fagent.ID}))
	fresh := memory.NewEphemeralStore()
	forked, err := loop.New(loop.Config{Generator: h.gw, Steps: h.coord, ActorLedgers: h.coord, Agents: h.coord, Ledger: h.coord, Modules: mem,
		ContextCache: fresh, Artifacts: arts, Clock: h.clock, IDs: memory.NewIDGen("id"), Timers: timers{}, CallTimers: heldTimers{}, Exchanges: rec, Window: 6, DemoTools: true,
		Base: domain.ModelConfig{Model: "base-model", API: "chat", BaseURL: "http://base/v1"}})
	require.NoError(t, err)
	h.ses, h.agent = fses, fagent
	h.gw.plan = next
	rec.got = nil
	req := h.toolReq(inbox, lookup, dump)
	res, err := forked.Run(ctx, req)
	require.NoError(t, err)

	require.Len(t, rec.got, 2)
	assert.Equal(t, string(origin[0].Request), string(rec.got[0].Request), "the fork's first request is the origin's, byte for byte")
	assert.Equal(t, int32(2), n.Load(), "the repeated call was answered from the record")
	assert.Equal(t, `{"n":1}`, outputOf(h.journaled(), "c5"))
	assert.Len(t, audits(t, res, "fork.recorded"), 1)
	// the second request differs from the origin's only by the replayed result
	assert.Equal(t, strings.Replace(string(origin[1].Request), `{\"n\":2}`, `{\"n\":1}`, 1), string(rec.got[1].Request))
}

// spyArtifacts records every home a read goes to.
type spyArtifacts struct {
	*memory.ArtifactStore
	mu    sync.Mutex
	homes map[string]bool
}

func (s *spyArtifacts) note(home string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.homes == nil {
		s.homes = map[string]bool{}
	}
	s.homes[home] = true
}

func (s *spyArtifacts) Get(ctx context.Context, home, ref string) (domain.Artifact, []byte, error) {
	s.note(home)
	return s.ArtifactStore.Get(ctx, home, ref)
}

func (s *spyArtifacts) Stat(ctx context.Context, home, ref string) (domain.Artifact, error) {
	s.note(home)
	return s.ArtifactStore.Stat(ctx, home, ref)
}

// copyOwned is what ForkSession does when it makes a fork (F-5): the
// artifacts the origin's steps name are copied into the fork's home. The
// harness forks through the kernel's store alone, so it does the copy.
func copyOwned(t *testing.T, arts *memory.ArtifactStore, origin, fork string) {
	t.Helper()
	listed, err := arts.List(context.Background(), origin)
	require.NoError(t, err)
	for _, a := range listed {
		require.NoError(t, arts.Copy(context.Background(), origin, fork, a.Ref))
	}
}

// A fork owns the artifacts its origin's steps name (F-5): a large result
// the origin stored is copied into the fork's home when the fork is made, a
// recall in the fork reads it there, and a replayed call whose record is a
// placeholder answers with the stored bytes, with no read of the origin's
// home at all. A session whose params only claim a fork (no fork event on
// the origin) reads nothing of the origin's.
func TestAForkReadsItsOwnArtifactsAndNeverTheOrigins(t *testing.T) {
	arts := &spyArtifacts{ArtifactStore: memory.NewArtifactStore()}
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	big := strings.Repeat("z", 5000)
	var n atomic.Int32
	dump := counter("crm_dump", domain.ToolAnnotations{}, &n)
	dump.Call = func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
		n.Add(1)
		return json.Marshal(big)
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_dump", `{}`)}}, {text: "ok"}}
	history := []committed{h.runAndKeep(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, dump))}
	listed, err := arts.List(context.Background(), "s1")
	require.NoError(t, err)
	require.Len(t, listed, 1, "the origin stored the result")
	origin, originAgent := h.ses, h.agent

	// a session that only claims to be a fork
	h.ses, h.agent = h.claimFork("s3", "g1", history)
	h.gw.plan = []reply{{calls: []domain.Item{call("g1c", "recall", `{"key":"tr:crm_dump:c1"}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, dump))
	assert.Contains(t, outputOf(h.journaled(), "g1c"), "not_found")
	h.checkpoints = nil

	// a fork
	h.ses, h.agent = origin, originAgent
	h.ses, h.agent = h.forkSession("s2", "f1")
	copyOwned(t, arts.ArtifactStore, "s1", "s2")
	arts.homes = nil
	h.gw.plan = []reply{{calls: []domain.Item{call("f1c", "recall", `{"key":"tr:crm_dump:c1"}`), call("f2c", "crm_dump", `{}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, dump))

	assert.Equal(t, int32(1), n.Load())
	reqs := h.gw.requests()
	last := reqs[len(reqs)-1]
	assert.Equal(t, big, outputOf(last.Items, "f1c"), "recall read the origin's artifact")
	assert.Equal(t, big, outputOf(last.Items, "f2c"), "the replay answered with the stored bytes")
	assert.Len(t, h.events(domain.LedgerEventForkReplayed), 1)
	assert.Equal(t, map[string]bool{"s2": true}, arts.homes, "every read was of the fork's own home")
}

// A running fork keeps reading its artifacts after the origin is archived
// and purged (F-5): they are its own, and its origin's home is gone.
func TestAForkReadsItsArtifactsAfterTheOriginIsPurged(t *testing.T) {
	ctx := context.Background()
	arts := memory.NewArtifactStore()
	h := newHarness(t, func(c *loop.Config) { c.Artifacts = arts })
	big := strings.Repeat("z", 5000)
	var n atomic.Int32
	dump := counter("crm_dump", domain.ToolAnnotations{}, &n)
	dump.Call = func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
		n.Add(1)
		return json.Marshal(big)
	}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "crm_dump", `{}`)}}, {text: "ok"}}
	h.runAndKeep(h.toolReq([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, dump))
	origin, originAgent := h.ses, h.agent

	fork, forkAgent := h.forkSession("s2", "f1")
	require.NotNil(t, fork.ForkedFrom)
	copyOwned(t, arts, "s1", "s2")
	// the origin closes and is archived: its rows leave the kernel's tables
	_, err := h.coord.KillSubtree(ctx, originAgent.ID, t0)
	require.NoError(t, err)
	snap, err := domain.SessionSnapshotOf(ctx, h.coord, domain.SnapshotQuery{SessionIDs: []string{origin.ID}})
	require.NoError(t, err)
	require.Equal(t, domain.SessionClosed, snap.Session.Status)
	require.NoError(t, h.coord.ArchiveSession(ctx, origin.ID, domain.SessionArchive{Ref: "art_archive", Head: snap.Head, At: t0}))
	evs, err := h.coord.LedgerEvents(ctx, origin.ID, []string{domain.LedgerEventFork}, 0, 0)
	require.NoError(t, err)
	require.Empty(t, evs, "the origin's fork fact went with its rows")
	_, err = arts.DeleteSession(ctx, origin.ID)
	require.NoError(t, err)

	h.ses, h.agent = fork, forkAgent
	h.gw.plan = []reply{{calls: []domain.Item{call("f1c", "recall", `{"key":"tr:crm_dump:c1"}`)}}, {text: "ok"}}
	h.run(h.toolReq([]domain.Message{h.msg(2, domain.KindUserMsg, `{}`)}, dump))
	reqs := h.gw.requests()
	got := outputOf(reqs[len(reqs)-1].Items, "f1c")
	assert.True(t, got == big, "recall read the fork's own copy past the origin's purge: %.200s", got)
}
