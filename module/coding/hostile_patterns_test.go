package coding_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/files"
	"github.com/loaapp/workspace/engine/sandbox"
)

// The name from the workspace module's sandbox-escape report: a double quote
// ends a pattern in a Seatbelt profile and a brace group writes a rule of
// its own, which let a confined command write outside its workspace.
const hostilePattern = `x" {begin {allow file-write-data file-write-create file-write-unlink} "y"} "x`

// A pattern or a host with a double quote or a control character is refused
// where the document is written, on its field and saying why, never echoing
// the value; a legitimate brace group is kept.
func TestSettingsRefuseAHostilePatternOrHost(t *testing.T) {
	assert.Empty(t, codingShape(t, &coding.Config{Paths: &coding.Paths{DenyRead: []string{"{a,b}.secret", "secrets/**", "*.pem"}},
		Network: &coding.Network{Allow: []string{"proxy.golang.org", "*.example.test"}}}))
	got := codingShape(t, &coding.Config{
		Paths:   &coding.Paths{DenyRead: []string{"ok", hostilePattern, "tab\there", "bell\x07", "del\x7f"}},
		Network: &coding.Network{Allow: []string{`evil".test`, "ok.test", "nl\n.test"}}})
	assert.Equal(t, []string{"coding.network.allow.0:format.host", "coding.network.allow.2:format.host",
		"coding.paths.deny_read.1:format", "coding.paths.deny_read.2:format", "coding.paths.deny_read.3:format", "coding.paths.deny_read.4:format"}, got)
}

// The engine's v0.13.3 refusals reach the settings write through the same
// check: a glob class holding a bracket, a backslash or a group opener, a
// POSIX class, a pattern ending in an odd backslash; and a local clone's path
// with a quote or a control character.
func TestSettingsRefuseWhatTheSandboxReadsTwoWays(t *testing.T) {
	assert.Empty(t, codingShape(t, &coding.Config{Paths: &coding.Paths{DenyRead: []string{"[0-9]*.key", "[a-zA-Z]x", `a\\`, "{a,b}[xy]"}}}))
	got := codingShape(t, &coding.Config{Paths: &coding.Paths{DenyRead: []string{"a[]]", "a[[]", `a[\]`, "a[(?:x]", "[[:digit:]]"}}})
	assert.Equal(t, []string{"coding.paths.deny_read.0:format", "coding.paths.deny_read.1:format", "coding.paths.deny_read.2:format",
		"coding.paths.deny_read.3:format", "coding.paths.deny_read.4:format"}, got)
	// a pattern ending in an odd backslash is no input of the engine's pattern
	// check (the sandbox's own refusal is of the profile's text, which a glob
	// never ends in a bare backslash): taken at the write, as by the engine
	assert.Empty(t, codingShape(t, &coding.Config{Paths: &coding.Paths{DenyRead: []string{`a\`}}}))
	assert.Empty(t, codingShape(t, &coding.Config{Workspace: &coding.WorkspaceSection{Local: "/Users/me/app"}}))
	assert.Equal(t, []string{"coding.workspace.local:format.path"},
		codingShape(t, &coding.Config{Workspace: &coding.WorkspaceSection{Local: "/Users/me/ap\"p"}}))
	assert.Equal(t, []string{"coding.workspace.local:format.path"},
		codingShape(t, &coding.Config{Workspace: &coding.WorkspaceSection{Local: "/Users/me/app\n"}}))
	assert.Equal(t, []string{"coding.workspace.local:format.path"},
		codingShape(t, &coding.Config{Workspace: &coding.WorkspaceSection{Local: `/Users/me/app\x`}}), "a backslash passed the write and failed at the open")
}

// The two cannot drift: what the settings refuse is what the engine's policy
// refuses, and what Arbor's own protected names say passes both.
func TestTheSettingsCheckIsTheEnginesOwn(t *testing.T) {
	for _, x := range []string{hostilePattern, `a"b`, "a\nb"} {
		assert.NotEmpty(t, files.PatternFault(x))
		assert.Error(t, engine.Policy{DenyRead: []string{x}}.Validate(), x)
	}
	for name := range coding.ProtectedNames() {
		assert.Empty(t, files.PatternFault(name), name)
	}
}

// A workspace row whose stored policy holds such a pattern (a row written
// before the check) fails every call readably: the engine refuses it, no
// command runs, and none runs unconfined.
func TestARowWithAHostilePatternNeverRuns(t *testing.T) {
	ctx := context.Background()
	for i, strategy := range strategies(t) {
		t.Run(strategy, func(t *testing.T) {
			f := newShellFixture(t, nil, hosts{})
			actor := "p.s" + string(rune('0'+i))
			openShell(t, f, actor, strategy)
			w, err := f.store.Get(ctx, actor)
			require.NoError(t, err)
			pol := coding.PolicyOf(w)
			pol.DenyRead = []string{hostilePattern}
			raw, err := json.Marshal(pol)
			require.NoError(t, err)
			bad := w
			bad.Actor, bad.Policy, bad.StateDir = "p.hostile", raw, realDir(t)
			_, _, err = f.store.Create(ctx, bad)
			require.NoError(t, err)

			marker := filepath.Join(realDir(t), "ran")
			r := f.call(t, "p.hostile", "shell", map[string]any{"command": "touch " + marker})
			require.NotNil(t, r.Error, "the engine refuses the policy")
			assert.True(t, strings.HasPrefix(r.Error.Code, "req.invalid"), r.Error.Code)
			assert.NotContains(t, r.Error.Reason, "begin", "the pattern is not echoed")
			_, err = os.Stat(marker)
			assert.True(t, os.IsNotExist(err), "no command ran")
		})
	}
}

// On Seatbelt, end to end: a workspace whose deny_read is the hostile name
// cannot be opened, and with a legitimate brace-group pattern a confined
// command cannot write outside the workspace.
func TestAHostilePatternCannotWidenTheSeatbeltSandbox(t *testing.T) {
	needs(t, sandbox.Seatbelt, "the profile is written from the policy's patterns")
	f := newShellFixture(t, nil, hosts{})
	f.set.s.Paths = &coding.Paths{DenyRead: []string{hostilePattern}}
	f.set.s.Sandbox = sandbox.Seatbelt
	r := f.call(t, "p.s0", "open", map[string]any{"repo": "app", "name": "hostile"})
	require.NotNil(t, r.Error, "the workspace is not opened")
	assert.True(t, strings.HasPrefix(r.Error.Code, "req.invalid"), r.Error.Code)

	f.set.s.Paths = &coding.Paths{DenyRead: []string{"{a,b}.secret"}}
	openShell(t, f, "p.s1", sandbox.Seatbelt)
	outside := filepath.Join(realDir(t), "outside")
	w, err := f.store.Get(context.Background(), "p.s1")
	require.NoError(t, err)
	r = f.call(t, "p.s1", "shell", map[string]any{"command": "echo x > " + outside})
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.NotEqual(t, 0, r.num(t, "exit"), "the write outside is refused")
	_, err = os.Stat(outside)
	assert.True(t, os.IsNotExist(err), "nothing was written outside the workspace")
	r = f.call(t, "p.s1", "shell", map[string]any{"command": "echo ok > inside.txt"})
	require.Nil(t, r.Error)
	assert.Equal(t, 0, r.num(t, "exit"))
	_, err = os.Stat(filepath.Join(w.Clone, "inside.txt"))
	assert.NoError(t, err)
}
