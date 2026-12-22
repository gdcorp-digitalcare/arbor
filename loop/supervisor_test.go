package loop_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
)

// supervisorFixture is a session r1 in its own stores: the supervisor root (the
// harness agent), a front root, and a worker under front that parks.
type supervisorFixture struct {
	h      *harness
	coord  *memory.CoordinationStore
	arts   *memory.ArtifactStore
	mem    *memModules
	front  domain.Agent
	worker domain.Agent
}

// supervisorMemory is the app's memory declaration: the supervisor's notes are
// app notes (supervisor:<cause>:<n>), so the app allows the scope.
const supervisorMemory = `{"scopes":["app/all"]}`

func newSupervisorFixture(t *testing.T, mode domain.SupervisorMode) *supervisorFixture {
	t.Helper()
	ctx := context.Background()
	coord, arts := memory.NewCoordinationStore(), memory.NewArtifactStore()
	ses := domain.Session{
		ID:         "r1",
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: json.RawMessage(`{"supervisor":{"mode":"` + string(mode) + `"}}`)},
		Status:     domain.SessionRunning,
		CreatedAt:  t0,
	}
	supervisor := domain.Agent{ID: "rg", SessionID: "r1", DefinitionURN: "care:supervisor:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 2,
		Modules:       map[string]json.RawMessage{domain.ModuleSupervisor: json.RawMessage(`{}`)},
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	supervisor.Granted = domain.RootGrants(supervisor, domain.AgentDef{}) // the session's definition grants its supervisor @session
	front := domain.Agent{ID: "front", SessionID: "r1", DefinitionURN: "care:front:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`),
		Modules: map[string]json.RawMessage{}, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0}
	require.NoError(t, coord.CreateSession(ctx, ses, []domain.Agent{supervisor, front}, nil, nil))

	// front spawns the worker with an allowance, and the worker spends most of it, then parks
	c, ok, err := coord.ClaimAgent(ctx, front.ID, "n", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	worker := domain.Agent{ID: "worker", SessionID: "r1", ParentID: front.ID, DefinitionURN: "care:researcher:1", Status: domain.AgentInitializing,
		State: domain.UpdateAgentState(json.RawMessage(`{}`), func(s *domain.AgentState) { s.Summary = "Explain TTL" }), Caps: []domain.Cap{domain.AllowanceCap(1000)}, MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0, Name: "dns-ttl"}
	worker.Projection = domain.ProjectAgent(worker.State) // the spawn's: a read shows the summary
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: front.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(worker, domain.Message{ID: "b", SessionID: "r1", ToAgent: worker.ID, FromAgent: front.ID, Kind: domain.KindBoot,
		Payload: json.RawMessage(`{"task":"find the invoice"}`), DeliverAt: t0, CreatedAt: t0})}}}, t0))
	require.NoError(t, coord.ReleaseLease(ctx, front.ID, c.Agent.Epoch))
	cw, ok, err := coord.ClaimAgent(ctx, worker.ID, "n", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, coord, nil, domain.StepCommit{AgentID: worker.ID, Epoch: cw.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Notes: []domain.Note{{Type: domain.LoopNoteType(domain.LedgerEventModelFailure), Body: json.RawMessage(`{"reason":"no candidate served"}`)}}, Done: true, Consumed: []int64{cw.Due[0].Seq}, Status: domain.AgentParked, Meter: domain.ModelMeter(domain.Usage{}, domain.Cost{Priced: true, Total: 900}), Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: json.RawMessage(`{"reason":"crash","error":"tool exploded"}`)})}}}, t0))
	require.NoError(t, coord.ReleaseLease(ctx, worker.ID, cw.Agent.Epoch))
	x := domain.Exchange{V: 1, At: t0, SessionID: "r1", AgentID: worker.ID, Epoch: cw.Agent.Epoch, Purpose: "generate",
		Request: json.RawMessage(`{}`), Error: &domain.ExchangeError{Code: "internal.request_invalid", Reason: "tool schema rejected"}}
	raw, _ := json.Marshal(x)
	_, err = arts.Put(ctx, "r1", domain.ExchangeMIME, raw, "exchange", t0)
	require.NoError(t, err)

	var mem *memModules
	h := newHarness(t, func(c *loop.Config) {
		c.Steps, c.Agents, c.Ledger, c.Artifacts = coord, coord, coord, arts
	}, withMemory(t, &mem, supervisorMemory))
	h.ses, h.agent = ses, supervisor
	w, err := coord.GetAgent(ctx, worker.ID)
	require.NoError(t, err)
	f, err := coord.GetAgent(ctx, front.ID)
	require.NoError(t, err)
	return &supervisorFixture{h: h, coord: coord, arts: arts, mem: mem, front: f, worker: w}
}

// supervisorRequest is the supervisor's request: its .tools('supervisor.*') selector.
func (f *supervisorFixture) supervisorRequest() domain.LoopRequest {
	req := f.h.request(f.h.turn([]domain.Message{f.h.msg(1, domain.KindWiretap, `{"source":"worker","source_urn":"care:researcher:1","direction":"event","kind":"park","pos":9,"payload":{"reason":"crash"}}`)}))
	req.ToolSelectors = []string{"supervisor.*"}
	return req
}

func toolSet(names []string) map[string]bool {
	out := map[string]bool{}
	for _, n := range names {
		out[n] = true
	}
	return out
}

func TestSupervisorToolsPerMode(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	f.h.run(f.supervisorRequest())
	got := toolSet(f.h.toolNames(0))
	for _, n := range []string{loop.ToolSupervisorInspect, loop.ToolSupervisorNote, loop.ToolSupervisorDiagnosis} {
		assert.True(t, got[n], "observe offers %s", n)
	}
	for _, n := range []string{loop.ToolSupervisorSteer, loop.ToolSupervisorTerminate, loop.ToolSupervisorReply} {
		assert.False(t, got[n], "observe does not offer %s", n)
	}
	tail := strings.Join(systemTexts(f.h.gw.requests()[0].Items), "\n")
	assert.Contains(t, tail, loop.SupervisorObserveLine)
	assert.Contains(t, texts(f.h.gw.requests()[0].Items), "[event park: agent worker (researcher)] {\"reason\":\"crash\"}", "an event tap names the agent by id")

	f = newSupervisorFixture(t, domain.SupervisorHeal)
	f.h.run(f.supervisorRequest())
	got = toolSet(f.h.toolNames(0))
	for _, n := range []string{loop.ToolSupervisorInspect, loop.ToolSupervisorNote, loop.ToolSupervisorDiagnosis, loop.ToolSupervisorSteer, loop.ToolSupervisorTerminate, loop.ToolSupervisorReply} {
		assert.True(t, got[n], "heal offers %s", n)
	}
	assert.Contains(t, strings.Join(systemTexts(f.h.gw.requests()[0].Items), "\n"), loop.SupervisorHealLine)

	// no selector, or not the supervisor: nothing
	f = newSupervisorFixture(t, domain.SupervisorHeal)
	req := f.supervisorRequest()
	req.ToolSelectors = nil
	f.h.run(req)
	assert.False(t, toolSet(f.h.toolNames(0))[loop.ToolSupervisorInspect], "the supervisor.* selector is required")
	f = newSupervisorFixture(t, domain.SupervisorHeal)
	delete(f.h.agent.Modules, domain.ModuleSupervisor)
	f.h.run(f.supervisorRequest())
	assert.False(t, toolSet(f.h.toolNames(0))[loop.ToolSupervisorInspect], "the supervisor module is required")
	assert.NotContains(t, strings.Join(systemTexts(f.h.gw.requests()[0].Items), "\n"), "Your mode is")
}

func TestSupervisorInspectShowsTheEvidenceInWords(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	f.h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolSupervisorInspect, `{"agent_id":"worker"}`), call("c2", loop.ToolSupervisorInspect, `{"agent_id":"front"}`),
		call("c3", loop.ToolSupervisorInspect, `{"agent_id":"nobody"}`)}}, {text: "ok"}}
	f.h.run(f.supervisorRequest())
	items := f.h.journaled()
	out := outputOf(items, "c1")
	var got map[string]any
	require.NoError(t, json.Unmarshal([]byte(out), &got), out)
	assert.Equal(t, "worker", got["agent_id"])
	assert.Equal(t, "researcher", got["template"])
	assert.Equal(t, "front", got["parent_id"])
	assert.Equal(t, "parked", got["status"])
	assert.Equal(t, "dns-ttl", got["name"], "what it was for (§7.3a)")
	assert.Equal(t, "Explain TTL", got["summary"])
	assert.Equal(t, "spent most of its allowance", got["allowance"])
	parked := got["parked"].(map[string]any)
	assert.Equal(t, "crash", parked["reason"])
	assert.Equal(t, "tool exploded", parked["error"])
	x := got["last_exchange"].(map[string]any)
	assert.Equal(t, map[string]any{"code": "internal.request_invalid", "reason": "tool schema rejected"}, x["error"])
	recent := got["recent"].([]any)
	var kinds []string
	for _, r := range recent {
		kinds = append(kinds, r.(map[string]any)["entry"].(string)+":"+str(r.(map[string]any)["kind"]))
	}
	assert.Contains(t, kinds, "event:park")
	assert.Contains(t, kinds, "processed:boot")
	var notes []any // the loop's notes on the worker's step: the supervisor reads them by type
	for _, r := range recent {
		if n, ok := r.(map[string]any)["notes"].([]any); ok {
			for _, x := range n {
				if x.(map[string]any)["type"] != domain.NoteActivity { // every step's own (domain.NoteActivity), not the loop's
					notes = append(notes, x)
				}
			}
		}
	}
	require.Len(t, notes, 1)
	assert.Equal(t, "loop.model_failure", notes[0].(map[string]any)["type"])
	assert.NotContains(t, out, "micros", "no budget numbers (§10.3)")
	assert.NotContains(t, out, "900")
	assert.NotContains(t, out, "1000")

	front := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(outputOf(items, "c2")), &front))
	assert.Equal(t, true, front["root"])
	assert.Nil(t, front["parked"])
	children := front["children"].([]any)
	require.Len(t, children, 1)
	assert.Equal(t, map[string]any{"agent_id": "worker", "template": "researcher", "status": "parked", "parked": true, "turns": float64(1)}, children[0])

	assert.Contains(t, outputOf(items, "c3"), `not an agent of this session`)
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func TestSupervisorDiagnosisAndNote(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	f.h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", loop.ToolSupervisorDiagnosis, `{"agent_id":"worker","summary":"the tool schema was rejected","cause":"bundle_bug","action":"fix the tool schema"}`),
		call("c2", loop.ToolSupervisorNote, `{"cause":"bundle_bug","text":"researcher parks when the invoice tool schema changes"}`),
		call("c3", loop.ToolSupervisorNote, `{"cause":"bundle_bug","text":"and a second pattern"}`),
	}}, {text: "ok"}}
	f.h.run(f.supervisorRequest())
	evs := f.h.events(domain.LedgerEventSupervisorDiagnosis)
	require.Len(t, evs, 1)
	assert.JSONEq(t, `{"agent_id":"worker","summary":"the tool schema was rejected","cause":"bundle_bug","action":"fix the tool schema","by":"rg"}`, string(evs[0].Payload))

	notes := f.mem.notes(t)
	require.Len(t, notes, 2, "two calls in one response take two numbers")
	assert.ElementsMatch(t, []string{"supervisor:bundle_bug:1", "supervisor:bundle_bug:2"}, []string{notes[0].Key, notes[1].Key})
	for _, n := range notes {
		assert.Equal(t, "app/all", n.Scope().String(), "every session of the app reads them")
		assert.Equal(t, "rg", n.By, "the module's record of who wrote")
	}
}

func TestSupervisorSteerReachesAnyAgentOfTheSession(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorHeal)
	f.h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolSupervisorSteer, `{"agent_id":"front","text":"re-spawn the researcher with the invoice id only"}`)}}, {text: "ok"}}
	res := f.h.runAll(f.supervisorRequest())
	require.Len(t, messagesOf(res.Send), 1)
	m := messagesOf(res.Send)[0]
	assert.Equal(t, "front", m.ToAgent, "front is another root: not the supervisor's parent, child or peer")
	assert.Equal(t, domain.KindPeerMsg, m.Kind)
	assert.JSONEq(t, `{"text":"re-spawn the researcher with the invoice id only","from":"supervisor"}`, string(m.Payload))
	acts := f.h.events(domain.LedgerEventSupervisorAction)
	require.Len(t, acts, 1)
	assert.JSONEq(t, `{"action":"steer","agent_id":"front","text":"re-spawn the researcher with the invoice id only","by":"rg"}`, string(acts[0].Payload))

	// and the store takes it: the supervisor may address front
	supervisor, err := f.coord.GetAgent(context.Background(), "rg")
	require.NoError(t, err)
	assert.True(t, domain.Holds(supervisor, f.front))
}

func TestSupervisorTerminateOnlyAParkedAgent(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorHeal)
	f.h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", loop.ToolSupervisorTerminate, `{"agent_id":"front","reason":"x"}`),
		call("c2", loop.ToolSupervisorTerminate, `{"agent_id":"worker","reason":"its tool cannot recover"}`),
	}}, {text: "ok"}}
	res := f.h.runAll(f.supervisorRequest())
	items := f.h.journaled()
	assert.Contains(t, outputOf(items, "c1"), "is not parked")
	assert.Equal(t, []string{"worker"}, terminatesOf(res.Send))
	assert.Equal(t, []string{"worker"}, f.h.checkpointOf("c2").terminate, "the subtree closes with the call's result")
	acts := f.h.events(domain.LedgerEventSupervisorAction)
	require.Len(t, acts, 1)
	assert.JSONEq(t, `{"action":"terminate","agent_id":"worker","reason":"its tool cannot recover","by":"rg"}`, string(acts[0].Payload))
}

func TestSupervisorReplyOnlyForAParkedRoot(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorHeal)
	f.h.gw.plan = []reply{{calls: []domain.Item{
		call("c1", loop.ToolSupervisorReply, `{"agent_id":"worker","text":"x"}`),
		call("c2", loop.ToolSupervisorReply, `{"agent_id":"front","text":"x"}`),
	}}, {text: "ok"}}
	res := f.h.run(f.supervisorRequest())
	items := f.h.journaled()
	assert.Contains(t, outputOf(items, "c1"), "not a root")
	assert.Contains(t, outputOf(items, "c2"), "not parked")
	assert.Empty(t, domain.SentOutbox(res.Send))

	// park front, then the supervisor answers for it, twice: entries of front's outbox, in call order
	ctx := context.Background()
	c, _, err := f.coord.ClaimAgent(ctx, "front", "n", time.Minute, t0)
	require.NoError(t, err)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: "front", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true, Consumed: seqsOf(c.Due), Status: domain.AgentParked, Send: []domain.Send{domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: json.RawMessage(`{"reason":"crash","error":"x","step":1}`)})}}}, t0))
	f.h.gw.plan = []reply{{calls: []domain.Item{
		call("c3", loop.ToolSupervisorReply, `{"agent_id":"front","text":"Sorry, something went wrong on our side; a person will follow up."}`),
		call("c4", loop.ToolSupervisorReply, `{"agent_id":"front","text":"Still here."}`),
	}}, {text: "ok"}}
	res = f.h.run(f.supervisorRequest())
	require.Len(t, domain.SentOutbox(res.Send), 2)
	for _, e := range domain.SentOutbox(res.Send) {
		assert.Equal(t, "front", e.AgentID, "on the root's outbox")
		assert.Equal(t, "reply", e.Kind)
	}
	assert.JSONEq(t, `{"text":"Sorry, something went wrong on our side; a person will follow up.","by":"supervisor"}`, string(domain.SentOutbox(res.Send)[0].Payload))
	assert.JSONEq(t, `{"text":"Still here.","by":"supervisor"}`, string(domain.SentOutbox(res.Send)[1].Payload))
	assert.Len(t, f.h.events(domain.LedgerEventSupervisorAction), 2)
}

func seqsOf(ms []domain.Message) []int64 {
	out := make([]int64, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Seq)
	}
	return out
}

// Found by the soak rerun (2026-10-02): after supervisor.diagnosis the observe
// supervisor made a third call for a closing text nobody reads. The diagnosis
// is the turn's answer: it ends the turn in both modes (heal acts first).
func TestSupervisorDiagnosisEndsTheTurn(t *testing.T) {
	for _, mode := range []domain.SupervisorMode{domain.SupervisorObserve, domain.SupervisorHeal} {
		t.Run(string(mode), func(t *testing.T) {
			f := newSupervisorFixture(t, mode)
			f.h.gw.plan = []reply{
				{calls: []domain.Item{call("c1", loop.ToolSupervisorInspect, `{"agent_id":"worker"}`)}},
				{calls: []domain.Item{call("c2", loop.ToolSupervisorDiagnosis, `{"agent_id":"worker","summary":"schema rejected","cause":"bundle_bug","action":"fix the schema"}`)}},
				{text: "Diagnosis recorded."},
			}
			res := f.h.run(f.supervisorRequest())
			assert.Len(t, f.h.gw.requests(), 2, "no call after the diagnosis")
			assert.Equal(t, "", res.Reply)
			assert.Len(t, f.h.events(domain.LedgerEventSupervisorDiagnosis), 1)
			for _, tl := range f.h.gw.requests()[0].Tools {
				if tl.Name == loop.ToolSupervisorDiagnosis {
					assert.Contains(t, tl.Description, "ends your turn")
				}
			}
		})
	}
}

// A provider park within lifetime.retry_wakes leaves the agent running with
// a retry wake pending: inspect reads that off the ledger (the park event's
// retry decision, and a retry wake with no processed row), not the state.
func TestSupervisorInspectShowsAPendingRetry(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	ctx := context.Background()
	c, _, err := f.coord.ClaimAgent(ctx, "front", "n", time.Minute, t0)
	require.NoError(t, err)
	due := t0.Add(time.Minute)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: "front", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: "retry-1", SessionID: "r1", ToAgent: "front", FromAgent: "front", Kind: domain.KindWake,
		Payload: json.RawMessage(`{"kind":"retry","attempt":1,"reason":"crash","backoff":"1m0s","error":"503"}`), DeliverAt: due, CreatedAt: t0}), domain.EventSend(domain.LedgerEventInput{Kind: domain.LedgerEventPark, Payload: json.RawMessage(`{"reason":"crash","error":"503","step":1,"retry_attempt":1,"retry_at":"` + due.Format(time.RFC3339) + `"}`)})}}}, t0))
	require.NoError(t, f.coord.ReleaseLease(ctx, "front", c.Agent.Epoch))

	f.h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolSupervisorInspect, `{"agent_id":"front"}`)}}, {text: "ok"}}
	f.h.run(f.supervisorRequest())
	got := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(outputOf(f.h.journaled(), "c1")), &got))
	assert.Equal(t, "running", got["status"])
	assert.Nil(t, got["parked"])
	assert.Equal(t, map[string]any{"attempt": float64(1), "reason": "crash"}, got["retrying"])
}

// An agent that closed its inbox shows its control to the supervisor: the roles
// it refuses, why, since when and what the door turned away; an agent with
// the default (open) shows no block.
func TestSupervisorInspectShowsTheInboxControl(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	ctx := context.Background()
	c, _, err := f.coord.ClaimAgent(ctx, "front", "n", time.Minute, t0)
	require.NoError(t, err)
	st := domain.UpdateAgentState(c.Agent.State, func(s *domain.AgentState) {
		s.Inbox = &domain.InboxState{Refuse: []string{"customer"}, Reason: "waiting on legal", Message: "back soon", At: t0, By: domain.InboxBySelf,
			Refused: &domain.InboxRefusals{Count: 3, Role: "customer", At: t0}}
	})
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: "front", Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true, State: st}}, t0))
	require.NoError(t, f.coord.ReleaseLease(ctx, "front", c.Agent.Epoch))

	f.h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolSupervisorInspect, `{"agent_id":"front"}`), call("c2", loop.ToolSupervisorInspect, `{"agent_id":"worker"}`)}}, {text: "ok"}}
	f.h.run(f.supervisorRequest())
	items := f.h.journaled()
	got := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(outputOf(items, "c1")), &got))
	ic, ok := got["inbox_control"].(map[string]any)
	require.True(t, ok, "%v", got)
	assert.Equal(t, []any{"customer"}, ic["refuses"])
	assert.Equal(t, "waiting on legal", ic["reason"])
	assert.Equal(t, "self", ic["by"])
	assert.Contains(t, ic["since"], "ago")
	refused := ic["refused"].(map[string]any)
	assert.Equal(t, float64(3), refused["count"])
	assert.Equal(t, "customer", refused["last_role"])

	open := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(outputOf(items, "c2")), &open))
	assert.NotContains(t, open, "inbox_control", "the default, an open inbox, shows no block")
}

// No participant's subject or audience reaches any model: the supervisor's
// inspect tool answers its model with the agent's recent ledger rows, and a
// participant fact the agent was delivered (its message row) or journaled
// (the user item of its step) reads as its sentence there, never its subject
// or audience. The ledger keeps the payload as it is.
func TestSupervisorInspectShowsAParticipantFactAsASentence(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	ctx := context.Background()
	payload := json.RawMessage(`{"participant":"p2","role":"staff","subject":"sub-secret","audience":"aud-secret","name":"Richard"}`)
	// the front is delivered the fact (sent to itself here: no store row says who sent a binding's), then journals it
	c, ok, err := f.coord.ClaimAgent(ctx, f.front.ID, "n", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: f.front.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: json.RawMessage(`[]`), Done: true,
		Send: []domain.Send{domain.MessageSend(domain.Message{ID: "pj", SessionID: "r1", ToAgent: f.front.ID, FromAgent: f.front.ID, Kind: domain.LedgerEventParticipantJoined,
			Payload: payload, DeliverAt: t0, CreatedAt: t0})}}}, t0))
	require.NoError(t, f.coord.ReleaseLease(ctx, f.front.ID, c.Agent.Epoch))
	c, ok, err = f.coord.ClaimAgent(ctx, f.front.ID, "n", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEmpty(t, c.Due)
	item := domain.UserText(`{"type":"participant_joined","participant":"p2","role":"staff","subject":"sub-secret","audience":"aud-secret","name":"Richard"}`)
	item.Arbor = &domain.ItemMeta{Kind: string(domain.KindClientEvent)}
	recorded, err := json.Marshal([]domain.Item{item})
	require.NoError(t, err)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: f.front.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: recorded, Done: true, Consumed: []int64{c.Due[0].Seq}}}, t0))
	require.NoError(t, f.coord.ReleaseLease(ctx, f.front.ID, c.Agent.Epoch))

	f.h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolSupervisorInspect, `{"agent_id":"front"}`)}}, {text: "ok"}}
	f.h.run(f.supervisorRequest())
	out := outputOf(f.h.journaled(), "c1")
	assert.NotContains(t, out, "sub-secret")
	assert.NotContains(t, out, "aud-secret")
	assert.Contains(t, out, "staff Richard joined")
	for _, r := range f.h.gw.requests() {
		for _, it := range r.Items {
			assert.NotContains(t, it.Text(), "sub-secret")
			assert.NotContains(t, it.Text(), "aud-secret")
		}
	}
}

// A provider's own tool's blocks (a server tool's use and result, kept whole
// in the step's items) reach the supervisor's model as a plain sentence, never
// as the provider's block with its encrypted content.
func TestSupervisorInspectShowsAServerToolAsASentence(t *testing.T) {
	f := newSupervisorFixture(t, domain.SupervisorObserve)
	ctx := context.Background()
	c, ok, err := f.coord.ClaimAgent(ctx, f.front.ID, "n", time.Minute, t0)
	require.NoError(t, err)
	require.True(t, ok)
	stamp := func(raw string) json.RawMessage {
		b, _ := json.Marshal(map[string]any{"provider": "anthropic", "model": "m", "raw": json.RawMessage(raw)})
		return b
	}
	recorded, err := json.Marshal([]domain.Item{
		{Type: "server_tool_use", ID: "s1", ProviderData: stamp(`{"type":"server_tool_use","id":"s1","name":"web_search","input":{"query":"market hours"}}`)},
		{Type: "web_search_tool_result", ProviderData: stamp(`{"type":"web_search_tool_result","tool_use_id":"s1","content":[{"type":"web_search_result","url":"https://a.test","encrypted_content":"ENCRYPTEDBLOB"}]}`)},
		domain.AssistantText("It opens at nine."),
	})
	require.NoError(t, err)
	require.NoError(t, coordtest.CommitStamped(ctx, f.coord, c.Due, domain.StepCommit{AgentID: f.front.ID, Epoch: c.Agent.Epoch, Step: 1, Out: domain.Step{Recorded: recorded, Done: true}}, t0))
	require.NoError(t, f.coord.ReleaseLease(ctx, f.front.ID, c.Agent.Epoch))

	f.h.gw.plan = []reply{{calls: []domain.Item{call("c1", loop.ToolSupervisorInspect, `{"agent_id":"front"}`)}}, {text: "ok"}}
	f.h.run(f.supervisorRequest())
	out := outputOf(f.h.journaled(), "c1")
	assert.Contains(t, out, "searched the web for")
	assert.Contains(t, out, "market hours")
	assert.Contains(t, out, "1 results")
	assert.NotContains(t, out, "ENCRYPTEDBLOB")
	assert.NotContains(t, out, "providerData")
}
