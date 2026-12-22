package script_test

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
	"github.com/loaapp/arbor/script/build"
	"github.com/loaapp/arbor/script/build/buildtest"
	"github.com/loaapp/arbor/store/memory"
)

// throwerApp's beforeTurn throws on line 6.
const throwerApp = `import { agent, bundle } from '@arbor/sdk';

const thrower = agent('thrower').hooks({
  beforeTurn: () => {
    const n = 1;
    throw new Error('boom ' + n);
  },
});

export default bundle({ app: 'maps', roots: [thrower], session: { exposed: [thrower] } });
`

// A hook that throws in a version stored with its source map reports the
// TypeScript position (app.ts:6) with the bundle's own kept in parentheses;
// without the map the same error reads in bundle.js positions only.
func TestHookErrorStackReadsInSourcePositions(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.ts"), []byte(throwerApp), 0o644))
	sdk := buildtest.SDK(t)
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err)
	require.NotEmpty(t, res.SourceMap)

	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "maps", Release: "1.0.0"}, Status: domain.SessionRunning}
	row := domain.Agent{ID: "t-1", SessionID: "s1", DefinitionURN: "maps:thrower:1", Status: domain.AgentRunning}
	fail := func(app *script.App) error {
		t.Helper()
		turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: row, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"hi"}`)}})
		require.NoError(t, err)
		_, err = turn.Step(context.Background(), nil)
		require.Error(t, err)
		return err
	}

	app, err := loader.LoadCode(context.Background(), domain.Code{App: "maps", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)
	text := fail(app).Error()
	t.Log(text)
	assert.Contains(t, text, "receive: ")
	assert.Contains(t, text, "boom 1")
	assert.Regexp(t, regexp.MustCompile(`at beforeTurn \(app\.ts:6:\d+\) \(bundle\.js:\d+:\d+(\(\d+\))?\)`), text, "the throw's line in app.ts, the bundle's position kept")

	plain, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id")})
	require.NoError(t, err)
	app, err = plain.Load(res.Manifest, res.Bundle)
	require.NoError(t, err)
	text = fail(app).Error()
	assert.Contains(t, text, "bundle.js")
	assert.NotContains(t, text, "app.ts", "no map, no source positions")
}
