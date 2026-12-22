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

// Waiting for several things is the behavior's (docs/2026-10-04-design-agent.md
// decision 1), written with actor() as plainly as with the loop: the boss
// spawns two diggers, keeps whom it waits for in its state, and answers once
// both reports have arrived, whatever batches they came in.
const waitApp = `import { actor, bundle } from '@arbor/sdk';

const digger = actor('digger', {
  receive(ctx, batch) {
    for (const m of batch) if (m.type === 'boot') ctx.emit('reply', { text: 'dug' });
  },
});

const boss = actor('boss', {
  state: { waiting: [] as string[], found: [] as string[] },
  receive(ctx, batch) {
    for (const m of batch) {
      if (m.type === 'user_msg' && (m.body as { text: string }).text === 'dig both') {
        ctx.state.waiting = [ctx.spawn(digger, { task: 'north' }).id, ctx.spawn(digger, { task: 'south' }).id];
      }
      if (m.type === 'child_report' && ctx.state.waiting.includes(m.from)) {
        ctx.state.waiting = ctx.state.waiting.filter((id) => id !== m.from);
        ctx.state.found.push(m.from);
      }
    }
    if (ctx.state.found.length > 0 && ctx.state.waiting.length === 0) {
      ctx.emit('reply', { text: 'both dug: ' + ctx.state.found.length });
      ctx.state.found = [];
    }
    // what it shows of itself: its projection (the state stays its own)
    if (ctx.state.waiting.length > 0) return { status: 'waiting on ' + ctx.state.waiting.length };
  },
}).subagents(digger);

export default bundle({ app: 'dig', roots: [boss], session: { exposed: [boss] } });
`

func TestAPlainActorWaitsOnTwoChildren(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(waitApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "dig", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)

	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "dig", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "boss-1", SessionID: "s1", DefinitionURN: "dig:boss:1", Status: domain.AgentRunning, State: json.RawMessage(`{"waiting":[],"found":[]}`), Epoch: 1}
	step := func(batch ...domain.Message) domain.Step {
		t.Helper()
		turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: batch})
		require.NoError(t, err)
		out, err := turn.Step(context.Background(), nil)
		require.NoError(t, err)
		if out.State != nil {
			row.State = out.State
		}
		row.Epoch++
		return out
	}
	replies := func(out domain.Step) []string {
		var texts []string
		for _, e := range outboxOf(out) {
			if e.Kind == "reply" {
				var p struct {
					Text string `json:"text"`
				}
				_ = json.Unmarshal(e.Payload, &p)
				texts = append(texts, p.Text)
			}
		}
		return texts
	}
	report := func(seq int64, from string) domain.Message {
		m := msg(seq, domain.KindChildReport, `{"text":"dug"}`)
		m.FromAgent = from
		m.Via = &domain.Delivery{Made: domain.MadeBySpawn, Entry: domain.BoundOutbox}
		return m
	}

	out := step(msg(1, domain.KindUserMsg, `{"text":"dig both"}`))
	spawns := spawnsOf(out)
	require.Len(t, spawns, 2)
	north, south := string(spawns[0].To), string(spawns[1].To)

	assert.JSONEq(t, `{"status":"waiting on 2"}`, string(out.Projection), "what receive returns is its projection")
	out = step(report(2, north))
	assert.Empty(t, replies(out), "one report of two: it waits")
	assert.JSONEq(t, `{"status":"waiting on 1"}`, string(out.Projection))
	assert.JSONEq(t, `{"waiting":["`+south+`"],"found":["`+north+`"]}`, string(row.State))

	out = step(msg(3, domain.KindUserMsg, `{"text":"still there?"}`), report(4, south))
	assert.Equal(t, []string{"both dug: 2"}, replies(out), "the second report completes the wait")
	assert.Nil(t, out.Projection, "returning nothing keeps the previous projection")

	// both together: one batch, one answer
	out = step(msg(5, domain.KindUserMsg, `{"text":"dig both"}`))
	spawns = spawnsOf(out)
	require.Len(t, spawns, 2)
	out = step(report(6, string(spawns[1].To)), report(7, string(spawns[0].To)))
	assert.Equal(t, []string{"both dug: 2"}, replies(out))
}
