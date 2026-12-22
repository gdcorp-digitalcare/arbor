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

// Principals in code (docs/2026-11-10-design-connections.md §1): .principal() on a
// definition, ctx.principal, and ctx.spawn's for.

const principalApp = `import { actor, agent, bundle } from '@arbor/sdk';

const worker = actor('worker', { receive() {} });

const desk = actor('desk', {
  async receive(ctx, batch) {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      switch ((m.body as { text: string }).text) {
        case 'who': ctx.emit('who', { principal: ctx.principal }); break;
        case 'pay': await ctx.call('pay', () => 1); break;
        case 'inherit': ctx.spawn(worker, {}, { name: 'w1' }); break;
        case 'app': ctx.spawn(worker, {}, { name: 'w2', for: 'app' }); break;
        case 'other': ctx.spawn(worker, {}, { name: 'w3', for: 'p2' }); break;
        case 'absent':
          try { ctx.spawn(worker, {}, { name: 'w4', for: 'p9' }); } catch (e) { ctx.emit('refused', { message: String((e as Error).message) }); }
          break;
      }
    }
  },
}).subagents(worker).principal('opener');

const front = agent('front', { instructions: 'help' }).subagents(worker).hooks({
  beforeTurn: (ctx) => {
    ctx.emit('probe', { principal: ctx.principal });
    ctx.spawn(worker, {}, { name: 'h1', for: 'p1' });
  },
});

export default bundle({ app: 'desk', roots: [desk, front], session: { exposed: [desk, front] } });
`

func newPrincipalApp(t *testing.T) *script.App {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(principalApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: &fakeLoop{result: script.LoopResult{Reply: "on it"}}})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%v", res.Diagnostics)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "desk", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return app
}

func principalSession() domain.Session {
	return domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning,
		Participants: []domain.Participant{{ID: "p1", Role: "user", Subject: "cust-1"}, {ID: "p2", Role: "user", Subject: "cust-2"}}}
}

func principalRow(app *script.App, name string, p domain.ActorPrincipal) domain.Agent {
	return domain.Agent{ID: name + "-1", SessionID: "s1", DefinitionURN: "desk:" + name + ":1", Status: domain.AgentRunning,
		Modules: app.Manifest.Agents[name].Modules, State: json.RawMessage(`{}`), Epoch: 1, Principal: p}
}

func runPrincipal(t *testing.T, app *script.App, row domain.Agent, text string) domain.Step {
	t.Helper()
	turn, err := app.Receive(context.Background(), domain.Activation{Session: principalSession(), Agent: row, Batch: []domain.Message{say(1, text)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	return out
}

func outboxPayload(t *testing.T, out domain.Step, kind string) map[string]any {
	t.Helper()
	for _, e := range outboxOf(out) {
		if e.Kind == kind {
			var p map[string]any
			require.NoError(t, json.Unmarshal(e.Payload, &p))
			return p
		}
	}
	require.Failf(t, "no outbox entry", "%s", kind)
	return nil
}

func TestTheManifestCarriesThePrincipalDeclaration(t *testing.T) {
	app := newPrincipalApp(t)
	assert.Equal(t, "opener", app.Manifest.Agents["desk"].Principal)
	assert.Equal(t, "", app.Manifest.Agents["front"].Principal, "the default is not written")
}

func TestCtxPrincipalIsTheRows(t *testing.T) {
	app := newPrincipalApp(t)
	out := runPrincipal(t, app, principalRow(app, "desk", domain.ParticipantPrincipal("p1")), "who")
	assert.Equal(t, map[string]any{"kind": "participant", "participant": "p1"}, outboxPayload(t, out, "who")["principal"])
	out = runPrincipal(t, app, principalRow(app, "desk", domain.AppPrincipal()), "who")
	assert.Equal(t, map[string]any{"kind": "app"}, outboxPayload(t, out, "who")["principal"])
	out = runPrincipal(t, app, principalRow(app, "desk", domain.ActorPrincipal{}), "who")
	assert.Equal(t, map[string]any{"kind": "app"}, outboxPayload(t, out, "who")["principal"], "the zero value reads as the app")
}

func TestASpawnsForDecidesTheChildsPrincipal(t *testing.T) {
	app := newPrincipalApp(t)
	bound := principalRow(app, "desk", domain.ParticipantPrincipal("p1"))
	child := func(text string) domain.Agent {
		spawns := domain.SentSpawns(runPrincipal(t, app, bound, text).Send)
		require.Len(t, spawns, 1, text)
		return spawns[0].Spawn.Agent
	}
	assert.Equal(t, domain.ParticipantPrincipal("p1"), child("inherit").Principal, "a child inherits")
	assert.Equal(t, domain.AppPrincipal(), child("app").Principal, "for: 'app' drops it")
	assert.Equal(t, domain.ParticipantPrincipal("p2"), child("other").Principal, "for: <participant> binds it to another member")

	out := runPrincipal(t, app, bound, "absent")
	assert.Empty(t, domain.SentSpawns(out.Send), "a for naming nobody spawns nothing")
	assert.Contains(t, outboxPayload(t, out, "refused")["message"], "names no present participant")
}

func TestAnAgentsHooksReadThePrincipalAndSpawnFor(t *testing.T) {
	app := newPrincipalApp(t)
	out := runPrincipal(t, app, principalRow(app, "front", domain.AppPrincipal()), "hi")
	assert.Equal(t, map[string]any{"kind": "app"}, outboxPayload(t, out, "probe")["principal"])
	spawns := domain.SentSpawns(out.Send)
	require.Len(t, spawns, 1)
	assert.Equal(t, domain.ParticipantPrincipal("p1"), spawns[0].Spawn.Agent.Principal)
}

// A recorded call of an actor acting for a participant carries acted_for,
// the participant's subject; an app-principal actor's carries none.
func TestARecordedCallCarriesActedFor(t *testing.T) {
	app := newPrincipalApp(t)
	entries := func(p domain.ActorPrincipal) []map[string]any {
		var es []map[string]any
		require.NoError(t, json.Unmarshal(runPrincipal(t, app, principalRow(app, "desk", p), "pay").Recorded, &es))
		return es
	}
	var call map[string]any
	for _, e := range entries(domain.ParticipantPrincipal("p2")) {
		if e["role"] == "call" {
			call = e
		}
	}
	require.NotNil(t, call)
	assert.Equal(t, "cust-2", call["acted_for"])
	for _, e := range entries(domain.AppPrincipal()) {
		_, has := e["acted_for"]
		assert.False(t, has)
	}
}
