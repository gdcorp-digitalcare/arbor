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

// skillsApp has a narrator with one base tool, two skills (combat carries
// attack and the base tool roll; travel carries journey), and reference
// search over docs/rules.
const skillsApp = `import { agent, bundle, fromPrompt, skill } from '@arbor/sdk';

const tool = (name: string) => ({ name, description: 'The ' + name + ' tool.', params: { type: 'object' as const }, handler: () => ({ ran: name }) });
const roll = tool('roll');
const combat = skill('combat', { description: 'Fights', prompt: fromPrompt('combat-rules'), tools: [tool('attack'), roll] });
const travel = skill('travel', { description: 'Journeys', prompt: fromPrompt('travel-rules'), tools: [tool('journey')] });

const narrator = agent('narrator', { instructions: 'Narrate.' })
  .tool(roll)
  .skills([combat, { skill: travel, loaded: true }], { maxLoaded: 2 })
  .docs({ search: true, paths: ['docs/rules/**'] });

export default bundle({ app: 'tale', roots: [narrator], session: { exposed: [narrator] }, uses: { artifacts: {} } });
`

// The host hands the loop the agent's skills, resolved: the pinned prompt
// text (a settings override reads as the override), each skill's own tools
// apart from the base list (a tool also in the base list stays base), the
// bound, and the reference library narrowed to the agent's paths, built
// once per bundle.
func TestHostResolvesSkillsAndTheDocLibrary(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"app.ts": skillsApp, "prompts/combat-rules.md": "Fight fair.\n", "prompts/travel-rules.md": "Walk on.\n",
		"docs/rules/combat.md": "# Combat\n\n## Initiative\n\nHighest goes first.\n", "docs/lore.md": "# Lore\n\nInitiative of old kings.\n",
	} {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644))
	}
	sdk := buildtest.SDK(t)
	var err error
	loop := &fakeLoop{result: script.LoopResult{Reply: "ok"}}
	var ran json.RawMessage
	loop.onRun = func(ctx context.Context, req script.LoopRequest) {
		for _, sk := range req.Skills {
			if sk.Name == "travel" {
				ran, err = sk.Tools[0].Call(ctx, domain.NewToolCallRecorder("call-1"), json.RawMessage(`{}`))
				require.NoError(t, err)
			}
		}
	}
	loader, err := script.NewLoader(script.Options{Clock: memory.NewClock(t0), IDs: memory.NewIDGen("id"), Loop: loop})
	require.NoError(t, err)
	res, err := build.Build(context.Background(), loader, build.Options{Dir: dir, SDK: sdk})
	require.NoError(t, err, "%+v", res.Diagnostics)
	app, err := loader.LoadCode(context.Background(), domain.Code{App: "tale", Manifest: res.Manifest, Artifact: res.Bundle, SourceMap: res.SourceMap})
	require.NoError(t, err)

	params := json.RawMessage(`{"prompts":{
	  "file:combat-rules":{"from":"file:prompts/combat-rules.md","text":"Fight fair.\n"},
	  "file:travel-rules":{"version":2,"from":"store:travel-rules@latest","text":"Walk on, briskly."}}}`)
	ses := domain.Session{ID: "s1", Definition: domain.Definition{App: "tale", Release: "1.0.0", Params: params}, Status: domain.SessionRunning}
	ag := domain.Agent{ID: "n-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("tale", "narrator", "1"), Modules: app.Manifest.Agents["narrator"].Modules,
		Status: domain.AgentRunning, State: json.RawMessage(`{}`), Epoch: 1}
	turn, err := app.Receive(context.Background(), domain.Activation{Session: ses, Agent: ag, Batch: []domain.Message{msg(1, domain.KindUserMsg, `{"text":"hi"}`)}})
	require.NoError(t, err)
	_, err = turn.Step(context.Background(), nil)
	require.NoError(t, err)

	req := loop.req
	var base []string
	for _, tl := range req.Tools {
		base = append(base, tl.Name)
	}
	assert.Equal(t, []string{"roll"}, base, "skill-only tools are not base tools")
	require.Len(t, req.Skills, 2)
	assert.Equal(t, "combat", req.Skills[0].Name)
	assert.Equal(t, "Fights", req.Skills[0].Description)
	assert.Equal(t, "Fight fair.\n", req.Skills[0].Prompt)
	assert.False(t, req.Skills[0].Loaded)
	require.Len(t, req.Skills[0].Tools, 1, "roll is a base tool, not the skill's")
	assert.Equal(t, "attack", req.Skills[0].Tools[0].Name)
	assert.Equal(t, "travel", req.Skills[1].Name)
	assert.Equal(t, "Walk on, briskly.", req.Skills[1].Prompt, "the settings override is what the session pinned")
	assert.True(t, req.Skills[1].Loaded)
	assert.Equal(t, 2, req.MaxSkills)
	assert.JSONEq(t, `{"ran":"journey"}`, string(ran), "a skill tool runs its handler")

	// the reference files are the artifacts module's now (search and read are its tools)
}
