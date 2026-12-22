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

// A session's seed (params.seed, model.md §2.12 "Intercepts") seeds the
// sandbox's Math.random for its activations: two sessions under one seed
// draw alike, whatever the node's own source; without one, the node's.

const diceApp = `import { agent, bundle } from '@arbor/sdk';

const table = agent('table', { instructions: 'roll' })
  .tool({ name: 'roll', description: 'Rolls dice.', params: { type: 'object' }, handler: () => [Math.random(), Math.random()] });

export default bundle({ app: 'dice', roots: [table], session: { exposed: [table] } });
`

func rollUnder(t *testing.T, node domain.Random, params string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(diceApp), 0o644))
	sdk := buildtest.SDK(t)
	var rolled json.RawMessage
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		require.Len(t, req.Tools, 1)
		var err error
		rolled, err = req.Tools[0].Call(ctx, domain.NewToolCallRecorder("c1"), json.RawMessage(`{}`))
		require.NoError(t, err)
	}
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop, Random: node})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "dice", Manifest: res.Manifest, Artifact: res.Bundle})
	require.NoError(t, err)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "dice", Release: "1.0.0", Params: json.RawMessage(params)}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "t-1", SessionID: "s1", DefinitionURN: "dice:table:1", Status: domain.AgentRunning, Epoch: 1}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"roll"}`)}})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)
	require.NotEmpty(t, rolled)
	return string(rolled)
}

func TestASessionsSeedSeedsMathRandom(t *testing.T) {
	a := rollUnder(t, domain.SeededRandom(1), `{"seed":42}`)
	b := rollUnder(t, domain.SeededRandom(2), `{"seed":42}`)
	assert.Equal(t, a, b, "one seed, the same draws, whatever the node's source")
	assert.NotEqual(t, a, rollUnder(t, domain.SeededRandom(1), `{"seed":43}`))
	assert.Equal(t, rollUnder(t, domain.SeededRandom(1), `{}`), rollUnder(t, domain.SeededRandom(1), `{}`), "no seed: the node's source")
	assert.NotEqual(t, a, rollUnder(t, domain.SeededRandom(1), `{}`))
}
