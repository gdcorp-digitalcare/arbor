package arbor_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// forgedNodeApp is nodeApp behind a forged default export: its manifest()
// claims it imports nothing and names no capability, the build pins
// arbor:node anyway (what esbuild saw, script/build/imports.go), and its
// activate is the real one's.
func forgedNodeApp(name string) string {
	src := nodeApp(name)
	src = strings.Replace(src, "export default bundle(", "const real = bundle(", 1)
	return src + `
export default {
  manifest() {
    return { ...(real.manifest() as unknown as Record<string, unknown>), imports: [] };
  },
  activate(name: string, host: unknown) {
    return real.activate(name, host as never);
  },
};
`
}

// arbor:node's policy holds against a forged bundle past the import's
// refusal (the forged-bundle pass, 2026-11-14): the environment grants it
// arbor:node with apps [self] and admin:read alone, and from its receive it
// asks for another app's sessions and to write its own settings: the first
// auth.forbidden.capability at the call, the second auth.forbidden (a scope
// the policy does not give), and neither reaches the node's use
// cases; its own sessions, within the policy, it reads (the control).
func TestForgedBundleReachesArborNodeOnlyWithinItsPolicy(t *testing.T) {
	f := newNodeFixture(t)
	app := f.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(forgedNodeApp("forged-node"))}})
	require.Equal(t, "forged-node", app)
	p := nodePolicy([]string{"self"}, domain.ScopeAdminRead)
	f.n.PutSettings(forgedSettings(app, map[string]domain.CapabilityPolicy{domain.NodeModule: *p}))
	ses := f.n.Open(app, nil)

	own := f.ask(ses, map[string]any{"do": "find", "app": "forged-node"})
	require.NotContains(t, own, "err", "the control: within its policy it reads its own sessions: %v", own)
	found := f.calls.calls("sessions.find")
	require.Equal(t, 1, found)

	other := f.ask(ses, map[string]any{"do": "find", "app": "someone-else"})
	assert.JSONEq(t, `"auth.forbidden.capability"`, string(other["err"]), "another app's sessions: %v", other)
	tune := f.ask(ses, map[string]any{"do": "tune", "app": "forged-node"})
	// a scope the policy does not give is the edge's own refusal (nodemod's
	// forbidden), an app it does not reach the capability's
	assert.JSONEq(t, `"auth.forbidden"`, string(tune["err"]), "its settings, without settings:write: %v", tune)
	assert.Equal(t, found, f.calls.calls("sessions.find"), "the refused read never reached the use case")
	assert.Zero(t, f.calls.calls("settings.put"), "nor the refused write")
}
