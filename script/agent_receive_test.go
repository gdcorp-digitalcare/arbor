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

// An agent runs through one receive like any actor (docs/2026-10-04-design-agent.md
// 3a): the SDK's agent() reads its lifecycle off the batch. These run the
// real SDK.

const lifecycleApp = `import { agent, bundle } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'help' }).hooks({
  boot: (ctx) => { ctx.emit('probe', { hook: 'boot', n: ctx.messages.length }); },
  beforeTurn: (ctx) => { ctx.emit('probe', { hook: 'beforeTurn', kinds: ctx.messages.map((m) => m.kind) }); },
  terminate: (ctx) => { ctx.emit('probe', { hook: 'terminate', n: ctx.messages.length }); },
});

export default bundle({ app: 'desk', roots: [desk], session: { exposed: [desk] } });
`

type sdkAgent struct {
	app  *script.App
	loop *fakeLoop
}

func newSDKAgent(t *testing.T) *sdkAgent {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(lifecycleApp), 0o644))
	sdk := buildtest.SDK(t)
	loop := &fakeLoop{result: script.LoopResult{Reply: "on it"}}
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "desk", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	return &sdkAgent{app: app, loop: loop}
}

func (s *sdkAgent) row(status domain.AgentStatus) domain.Agent {
	return domain.Agent{ID: "desk-1", SessionID: "s1", DefinitionURN: "desk:desk:1", Status: status, State: json.RawMessage(`{}`), Epoch: 2}
}

func probes(out domain.Step) []map[string]any {
	var ps []map[string]any
	for _, e := range outboxOf(out) {
		if e.Kind == "probe" {
			var p map[string]any
			_ = json.Unmarshal(e.Payload, &p)
			ps = append(ps, p)
		}
	}
	return ps
}

// A batch holding the boot runs the boot hooks and commits running; one
// holding a terminate commits closing, then runs the terminate hooks over
// the batch and commits closed. No phase crosses the host boundary.
func TestAnAgentsBootAndTerminateRunThroughItsReceive(t *testing.T) {
	s := newSDKAgent(t)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning}

	turn, err := s.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: s.row(domain.AgentInitializing),
		Batch: []domain.Message{msg(1, domain.KindBoot, `{}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.True(t, out.Done)
	assert.Equal(t, domain.AgentRunning, out.Status)
	assert.Equal(t, []map[string]any{{"hook": "boot", "n": float64(1)}}, probes(out))
	assert.Zero(t, s.loop.calls, "a boot without a task is not a turn")
	assert.Equal(t, []map[string]any{{"role": "user", "kind": "boot", "seq": float64(1), "payload": map[string]any{}}, {"role": "hook", "name": "boot"}}, entries(t, out),
		"the boot is journaled ahead of its hook")

	turn, err = s.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: s.row(domain.AgentRunning),
		Batch: []domain.Message{msg(2, domain.KindTerminate, `{}`)}})
	require.NoError(t, err)
	closing, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.False(t, closing.Done)
	assert.Equal(t, domain.AgentClosing, closing.Status)
	assert.Empty(t, probes(closing), "the lifecycle's step: the receive has not run")
	closed, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.True(t, closed.Done)
	assert.Equal(t, domain.AgentClosed, closed.Status)
	assert.Equal(t, []map[string]any{{"hook": "terminate", "n": float64(1)}}, probes(closed))
	assert.Zero(t, s.loop.calls, "a terminate is not a turn")
}

// A boot that carries a task (a spawned child's) is also the agent's first
// turn: the boot hooks, then the loop over the boot.
func TestAnAgentsTaskedBootIsItsFirstTurn(t *testing.T) {
	s := newSDKAgent(t)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning}
	turn, err := s.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: s.row(domain.AgentInitializing),
		Batch: []domain.Message{msg(1, domain.KindBoot, `{"task":"dig"}`)}})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, out.Status)
	assert.Equal(t, 1, s.loop.calls)
	require.Len(t, s.loop.req.Messages, 1)
	assert.Equal(t, domain.KindBoot, s.loop.req.Messages[0].Kind)
	assert.Equal(t, []map[string]any{{"hook": "boot", "n": float64(1)}, {"hook": "beforeTurn", "kinds": []any{"boot"}}}, probes(out))
}

// A turn that resumes one the previous claim left unfinished reads it from
// the ledger (domain.UnfinishedTurn, no Activation.Resume): the messages it
// had consumed come back marked resumed, so the lifecycle still reads them
// (a resumed tasked boot runs its boot hooks again) while the loop, which
// continues from its journal, is not handed them again.
func TestAResumedAgentTurnReadsItsUnfinishedTurnFromTheLedger(t *testing.T) {
	s := newSDKAgent(t)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "desk", Release: "1.0.0"}, Status: domain.SessionRunning}
	boot := msg(7, domain.KindBoot, `{"task":"dig"}`)
	ledger := &sliceLedger{entries: []domain.ActorEntry{
		{Index: 1, Kind: domain.ActorReceived, Entry: "processed", Type: string(domain.KindBoot), Seq: 7, Body: boot.Payload, At: t0, Epoch: 1, Step: 1},
		{Index: 2, Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: json.RawMessage(`[{"type":"function_call","callId":"k"}]`), At: t0, Epoch: 1, Step: 1},
	}}
	turn, err := s.app.Receive(context.Background(), domain.Activation{Session: ses, Agent: s.row(domain.AgentInitializing), Ledger: ledger})
	require.NoError(t, err)
	out, err := turn.Step(context.Background(), nil)
	require.NoError(t, err)
	assert.Equal(t, domain.AgentRunning, out.Status)
	assert.Equal(t, 1, s.loop.calls, "the loop continues the unfinished turn")
	assert.Empty(t, s.loop.req.Messages, "and is not handed what it already journaled")
	assert.Equal(t, []map[string]any{{"hook": "boot", "n": float64(0)}, {"hook": "beforeTurn", "kinds": []any{}}}, probes(out),
		"the resumed boot runs the boot hooks again")
	for _, e := range entries(t, out) {
		assert.NotEqual(t, "user", e["role"], "nothing resumed is journaled twice")
	}
}
