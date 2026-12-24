package scenarios_test

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	codingmod "github.com/loaapp/arbor/module/coding"
)

// A settings write whose coding section holds a pattern the sandbox would
// read as a rule of its own (a quote and a brace group), or a path with a
// control character, is refused whole as req.invalid naming the field, and
// the app keeps the settings it had.
func scnASettingsWriteWithAHostilePatternIsRefused(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(joinApp)}})
	fields := func(err error) []string {
		var out []string
		if e := domain.As(err); e != nil {
			for _, d := range e.Details {
				out = append(out, d.Field)
			}
		}
		return out
	}
	put := func(c codingmod.Config) error {
		raw, err := json.Marshal(c)
		require.NoError(t, err)
		return n.App.PutSettings(n.Ctx, domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceEmployee)}}}.WithSection(codingmod.Name, raw))
	}
	err0 := put(codingmod.Config{Paths: &codingmod.Paths{DenyRead: []string{"{a,b}.secret"}}})
	if e := domain.As(err0); e != nil {
		require.NoError(t, err0, "a legitimate brace group is kept: %v", e.Details)
	}
	require.NoError(t, err0, "a legitimate brace group is kept")

	err := put(codingmod.Config{Paths: &codingmod.Paths{DenyRead: []string{`x" {begin {allow file-write-data} "y"} "x`}}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, fields(err), "coding.paths.deny_read.0")
	assert.NotContains(t, err.Error(), "begin", "the pattern is not echoed")

	err = put(codingmod.Config{Workspace: &codingmod.WorkspaceSection{Local: "/work/app\nx"}})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	assert.Contains(t, fields(err), "coding.workspace.local")
}
