package script_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// arbor:prompt reads the prompts the session pinned at creation: a lookup,
// synchronous, no grant needed (it reads the app's own pinned data).
func TestLoadPromptReadsThePinnedSnapshot(t *testing.T) {
	f := newFixture(t, nil)
	f.imports = []string{"arbor:prompt"}
	s := moduleStatus(t, f, requireBundle(`
		const { loadPrompt } = mods['arbor:prompt'];
		const out = { text: loadPrompt('dm_intro', { source: 'store' }) };
		try { loadPrompt('closing', { source: 'store' }); } catch (e) { out.missing = String(e); }
		try { loadPrompt('dm_intro', { source: 'file' }); } catch (e) { out.otherSource = String(e); }
		try { out.noSource = loadPrompt('dm_intro'); } catch (e) { out.noSource = String(e); }
		try { loadPrompt('dm_intro', { source: 'disk' }); } catch (e) { out.badSource = String(e); }
		try { loadPrompt(); } catch (e) { out.noId = String(e); }
		return out;
	`, "arbor:prompt"))
	assert.Equal(t, "You are the DM.", s["text"])
	assert.Contains(t, s["missing"], "prompt store:closing is not pinned for this session: declare it with .prompts('store:closing')")
	assert.Contains(t, s["otherSource"], "prompt file:dm_intro is not pinned", "the source is part of the key: no fallback between sources")
	assert.Equal(t, "You are the DM.", s["noSource"], "without a source: by the declared id (the shipped default or its override)")
	assert.Contains(t, s["badSource"], "TypeError")
	assert.Contains(t, s["noId"], "TypeError")
}

// A ref must agree with the bundle's declaration: a session pins one
// version per id, so asking for another is a mistake, not a fetch.
func TestLoadPromptRefAgreesWithTheDeclaration(t *testing.T) {
	f := newFixture(t, nil)
	f.imports = []string{"arbor:prompt"}
	manifest := `{"app": "care", "entry": "m", "roots": ["m"], "session": {"exposed": ["m"]}, "prompts": [{"id": "dm_intro", "source": "store", "ref": "stable"}],
	  "agents": {"m": {"modules": {"http": {"path": "/m", "audiences": ["anonymous"]}}}}}`
	app, err := f.loader.Load(json.RawMessage(manifest), []byte(requireBundle(`
		const { loadPrompt } = mods['arbor:prompt'];
		const out = { stable: loadPrompt('dm_intro', { source: 'store', ref: 'stable' }) };
		try { loadPrompt('dm_intro', { source: 'store', ref: 'canary' }); } catch (e) { out.other = String(e); }
		try { loadPrompt('dm_intro', { source: 'store', ref: 'Not A Ref' }); } catch (e) { out.bad = String(e); }
		return out;
	`, "arbor:prompt")))
	require.NoError(t, err)
	f.app = app
	agent := domain.Agent{ID: "m-1", SessionID: "s1", DefinitionURN: domain.DefinitionURN("care", "m", "1"), Status: domain.AgentRunning, State: json.RawMessage(`{}`)}
	out, err := f.step(t, agent, msg(1, domain.KindUserMsg, `{}`))
	require.NoError(t, err)
	require.Len(t, outboxOf(out), 1)
	var s map[string]any
	require.NoError(t, json.Unmarshal(outboxOf(out)[0].Payload, &s))
	assert.Equal(t, "You are the DM.", s["stable"])
	assert.Contains(t, s["other"], "prompt store:dm_intro is declared at stable, not canary")
	assert.Contains(t, s["bad"], "TypeError")
}

// While the build evaluates the bundle there is no session: a top-level
// loadPrompt fails the build with a message saying where to call it.
func TestLoadPromptAtTopLevelFailsTheBuild(t *testing.T) {
	f := newFixture(t, nil)
	_, err := script.ExtractManifest(context.Background(), f.loader, []byte(`var __arbor_app = (() => {
	  const p = require('arbor:prompt').loadPrompt('dm_intro', { source: 'store' });
	  return { default: { manifest() { return { p }; } } };
	})();`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "loadPrompt reads the session's pinned prompts: call it in a hook or a tool")
}
