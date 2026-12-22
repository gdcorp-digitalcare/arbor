package script_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// docs/2026-10-04-design-agent.md 3d: the kernel hands an agent the entry itself; the
// SDK's agent() presents a delivery to its hooks as before bindings, emits
// what it heard for its listeners, and skips afterTurn on a pass.

const heardApp = `import { actor, agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'narrate' }).hooks({
  beforeTurn: (ctx) => { ctx.emit('probe', { hook: 'beforeTurn', messages: ctx.messages.map((m) => ({ kind: m.kind, payload: m.payload })) }); },
  afterTurn: (ctx) => { ctx.emit('probe', { hook: 'afterTurn' }); },
});

const chronicler = actor('chronicler', { state: {} })
  .wiretap(table, { inbound: ['user_msg'], outbound: ['reply'] })
  .receive(() => {});

export default bundle({ app: 'tavern', roots: [table, chronicler], session: { exposed: [table, chronicler] } });
`

func newHeardApp(t *testing.T, loop *fakeLoop) *script.App {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(heardApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "tavern", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return app
}

func runTable(t *testing.T, app *script.App, batch ...domain.Message) domain.Step {
	t.Helper()
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "tavern", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "table-1", SessionID: "s1", DefinitionURN: "tavern:table:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 2}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: batch})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	return out
}

// The table emits each player's message it consumed as a heard entry for no
// participant, because the chronicler's .wiretap() asks for user_msg inbound.
func TestAnAgentEmitsWhatItHeard(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "The door creaks."}}
	app := newHeardApp(t, loop)
	say := msg(1, domain.KindUserMsg, `{"text":"I open the door"}`)
	say.Speaker = &domain.Speaker{Participant: "p1", Role: "player"} // the message's field: the payload keeps no copy
	out := runTable(t, app, say, msg(2, domain.KindClientEvent, `{"subtype":"rpg.roll"}`))
	var heard []domain.Send
	for _, s := range out.Send {
		if s.Type == domain.TypeHeard {
			heard = append(heard, s)
		}
	}
	require.Len(t, heard, 1, "only the declared kind")
	assert.Equal(t, domain.ToNoOne, heard[0].To, "for no participant")
	var h domain.HeardBody
	require.NoError(t, json.Unmarshal(heard[0].Body, &h))
	assert.Equal(t, "user_msg", h.Type)
	assert.JSONEq(t, `{"text":"I open the door"}`, string(h.Body))
	assert.Contains(t, string(h.Sender), `"p1"`, "the sender: the participant who said it")
}

// A delivery reaches the agent as the entry itself; its hooks and its loop
// read it as before bindings: a listener's delivery as a wiretap tap, a
// session fact as a client_event.
func TestAnAgentsHooksReadADeliveryAsBefore(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	app := newHeardApp(t, loop)
	tap := msg(1, "reply", `{"text":"hello"}`)
	tap.FromAgent = "front-1"
	tap.Via = &domain.Delivery{Binding: "b1", Made: domain.MadeByDefinition, Entry: domain.BoundOutbox, Pos: 7, SourceURN: "tavern:front:1"}
	fact := msg(2, domain.LedgerEventParticipantJoined, `{"participant":"p2"}`)
	fact.Via = &domain.Delivery{Binding: "b2", Made: domain.MadeByDefinition, Entry: domain.BoundEvent, Pos: 8}
	out := runTable(t, app, tap, fact)
	ps := probes(out)
	require.NotEmpty(t, ps)
	raw, err := json.Marshal(ps[0]["messages"])
	require.NoError(t, err)
	assert.JSONEq(t, `[{"kind":"wiretap","payload":{"source":"front-1","source_urn":"tavern:front:1","depth":0,"direction":"out","kind":"reply","pos":7,"payload":{"text":"hello"}}},
		{"kind":"client_event","payload":{"participant":"p2","type":"participant_joined"}}]`, string(raw))
	require.Len(t, loop.req.Messages, 2)
	assert.Equal(t, domain.KindWiretap, loop.req.Messages[0].Kind, "the loop is handed the batch as the hooks read it")
}

// A pass (the loop passed: a join or a held call not yet complete) is no
// turn of the agent's: afterTurn does not run, and nothing is said.
func TestAPassSkipsAfterTurn(t *testing.T) {
	loop := &fakeLoop{result: script.LoopResult{Passed: true}}
	app := newHeardApp(t, loop)
	out := runTable(t, app, msg(1, domain.KindChildReport, `{"text":"k1 done"}`))
	var hooks []any
	for _, p := range probes(out) {
		hooks = append(hooks, p["hook"])
	}
	assert.Equal(t, []any{"beforeTurn"}, hooks)
	assert.Empty(t, domain.SentOutbox(out.Send)[len(probes(out)):], "no reply")
}

// docs/2026-10-04-design-agent.md §4 3d (defect pass D3): the loop passes inside the
// SDK's receive, so the hooks before it (beforeTurn, the turn hooks) ran on
// a pass, and a beforeTurn that answered kept the batch from the loop: a
// held call's answer it carried was journaled and never applied. A pass is
// no turn of the agent's, as its users read the hooks: the host says so
// first (loop.passes, domain.TurnPasses) and none of a turn's hooks runs. A
// report hook runs on every report, a pass's too: a report arrived.
const passApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'narrate' }).hooks({
  report: (ctx) => { ctx.emit('probe', { hook: 'report' }); },
  beforeTurn: (ctx) => { ctx.emit('probe', { hook: 'beforeTurn' }); return ctx.answer('swallowed'); },
  turn: async (ctx, next) => { ctx.emit('probe', { hook: 'turn' }); return next(); },
  afterTurn: (ctx) => { ctx.emit('probe', { hook: 'afterTurn' }); },
});

export default bundle({ app: 'tavern', roots: [table], session: { exposed: [table] } });
`

func TestAPassRunsNoHookOfATurn(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(passApp), 0o644))
	sdk := buildtest.SDK(t)
	loop := &fakeLoop{result: script.LoopResult{Passed: true}}
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "tavern", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	run := func(state string, batch ...domain.Message) []any {
		t.Helper()
		ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "tavern", Release: "1.0.0"}, Status: domain.SessionRunning}
		row := domain.Agent{ID: "table-1", SessionID: "s1", DefinitionURN: "tavern:table:1", Status: domain.AgentRunning, State: json.RawMessage(state), Epoch: 2}
		turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: batch})
		require.NoError(t, err)
		out, err := turn.Step(context.Background(), nil)
		require.NoError(t, err)
		var hooks []any
		for _, p := range probes(out) {
			hooks = append(hooks, p["hook"])
		}
		return hooks
	}
	report := func(seq int64, from string) domain.Message {
		m := msg(seq, domain.KindChildReport, `{"text":"done"}`)
		m.FromAgent = from
		return m
	}
	joined := `{"arbor":{"join":{"id":"j1","children":["k1","k2"],"deadline":"2026-12-01T00:00:00Z"}}}`
	held := `{"arbor":{"held":{"calls":[{"call_id":"c1","tool":"roll","reason":"client"}]}}}`

	calls := loop.calls
	assert.Equal(t, []any{"report"}, run(joined, report(1, "k1")), "a report under a join that leaves k2 to report: a pass")
	assert.Equal(t, calls+1, loop.calls, "the loop consumed it")

	assert.Nil(t, run(held, msg(2, domain.KindUserMsg, `{"text":"meanwhile"}`)), "a message while a call is held: a pass")
	assert.Equal(t, calls+2, loop.calls, "the loop recorded it with the record")

	loop.result = script.LoopResult{Reply: "on we go"}
	assert.Equal(t, []any{"report", "beforeTurn", "afterTurn"}, run(joined, report(3, "k1"), report(4, "k2")), "the batch that completes the join is a turn")
	assert.Equal(t, []any{"beforeTurn", "afterTurn"}, run(held, msg(5, domain.KindClientEvent, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"n":4}}`)),
		"the answer that completes the record is a turn")
}

// Defect pass P2: a beforeTurn that answers the turn whose batch completes a
// held record kept the batch from the loop, so the answer was journaled and
// never applied. The SDK hands that batch to the loop to settle
// (LoopRequest.Settle, domain.TurnSettles) before the hook's answer stands
// as the reply; on any other batch the hook's answer still keeps the loop
// out.
func TestABeforeTurnAnswerSettlesTheHeldCallsFirst(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(passApp), 0o644))
	sdk := buildtest.SDK(t)
	loop := &fakeLoop{}
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "tavern", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	run := func(state string, batch ...domain.Message) domain.Step {
		t.Helper()
		ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "tavern", Release: "1.0.0"}, Status: domain.SessionRunning}
		row := domain.Agent{ID: "table-1", SessionID: "s1", DefinitionURN: "tavern:table:1", Status: domain.AgentRunning, State: json.RawMessage(state), Epoch: 2}
		turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: batch})
		require.NoError(t, err)
		out, err := turn.Step(context.Background(), nil)
		require.NoError(t, err)
		return out
	}
	held := `{"arbor":{"held":{"calls":[{"call_id":"c1","tool":"roll","reason":"client"}]}}}`
	answer := msg(1, domain.KindClientEvent, `{"subtype":"call_answer","call_id":"c1","kind":"result","result":{"n":4}}`)

	out := run(held, answer)
	require.Equal(t, 1, loop.calls, "the loop settles the held call")
	assert.True(t, loop.req.Settle, "asked to settle, not to run the turn")
	require.Len(t, loop.req.Messages, 1)
	assert.Equal(t, domain.KindClientEvent, loop.req.Messages[0].Kind, "with the answer")
	var replies []string
	for _, e := range outboxOf(out) {
		if e.Kind == "reply" {
			var p struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(e.Payload, &p)
			replies = append(replies, p.Text)
		}
	}
	assert.Equal(t, []string{"swallowed"}, replies, "the hook's answer is the reply")

	run(`{}`, msg(2, domain.KindUserMsg, `{"text":"hello"}`))
	assert.Equal(t, 1, loop.calls, "nothing held: the hook's answer keeps the loop out, as before")
}

// docs/2026-10-04-design-agent.md §4 3d (defect pass D3): heard entries were the SDK's
// agent's alone, so a .wiretap() asking for the inbound kinds of an actor()
// source delivered nothing inbound. An actor others listen to emits what it
// heard, as an agent does: each consumed message of a kind its listeners
// ask for, a heard entry for no participant.
const actorHeardApp = `import { actor, bundle } from '@arbor/sdk';

const front = actor('front', { state: {} }).receive(() => {});

const chronicler = actor('chronicler', { state: {} })
  .wiretap(front, { inbound: ['user_msg'] })
  .receive(() => {});

export default bundle({ app: 'tavern', roots: [front, chronicler], session: { exposed: [front, chronicler] } });
`

func TestAnActorEmitsWhatItHeard(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(actorHeardApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "tavern", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "tavern", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "front-1", SessionID: "s1", DefinitionURN: "tavern:front:1", Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 2}
	say := msg(1, domain.KindUserMsg, `{"text":"hello"}`)
	say.Speaker = &domain.Speaker{Participant: "p1", Role: "user"}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{say, msg(2, domain.KindClientEvent, `{"subtype":"x"}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	var heard []domain.Send
	for _, s := range out.Send {
		if s.Type == domain.TypeHeard {
			heard = append(heard, s)
		}
	}
	require.Len(t, heard, 1, "the kind its listener asks for, once")
	assert.Equal(t, domain.ToNoOne, heard[0].To)
	var h domain.HeardBody
	require.NoError(t, json.Unmarshal(heard[0].Body, &h))
	assert.Equal(t, "user_msg", h.Type)
	assert.JSONEq(t, `{"text":"hello"}`, string(h.Body))
	assert.Contains(t, string(h.Sender), `"p1"`)
}
