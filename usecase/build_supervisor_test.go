package usecase_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/usecase"
)

// supervisorBuild is manifestJSON with a supervisor root and uses as given ("" for
// none).
func supervisorBuild(uses string) usecase.BuilderOutput {
	out := okOutput()
	m := strings.Replace(manifestJSON, `"roots": ["one", "two"]`, `"roots": ["one", "two", "supervisor"]`, 1)
	m = strings.Replace(m, `"agents": {`, `"agents": {
    "supervisor": {"instructions": "supervise", "modules": {"supervisor": {}, "wake": {"on": ["wiretap"]}}},`, 1)
	if uses != "" {
		m = strings.Replace(m, `"app": "care",`, `"app": "care", "uses": `+uses+`,`, 1)
	}
	out.Manifest = json.RawMessage(m)
	out.Diagnostics = nil
	return out
}

// The SDK's supervisor() writes its durable notes (supervisor.note) as app-wide
// notes of the memory module, at the scope app/all, which the bundle must
// declare: a bundle with a supervisor and no such scope is refused at build,
// the diagnostic naming the declaration to add, rather than failing on the
// supervisor's first note.
func TestBuild_ASupervisorWithoutTheAppNotesScopeIsRefused(t *testing.T) {
	for name, uses := range map[string]string{
		"no uses":            "",
		"no memory":          `{"artifacts": {}}`,
		"memory, no app/all": `{"memory": {"scopes": ["session/definition"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, build := buildEnv(t, &fakeBuilder{out: supervisorBuild(uses)})
			res, err := build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;"}, Publish: true, Dev: true})
			require.NoError(t, err)
			assert.False(t, res.OK, "refused")
			assert.Nil(t, res.Published, "nothing published")
			require.Len(t, res.Diagnostics, 1, "%+v", res.Diagnostics)
			d := res.Diagnostics[0]
			assert.Equal(t, "error", d.Severity)
			assert.Equal(t, usecase.CodeBuildSupervisorNotes, d.Code)
			assert.Contains(t, d.Message, `"supervisor"`, "names the supervisor")
			assert.Contains(t, d.Message, "uses: { memory: { scopes: ['app/all'] } }", "names the declaration to add")
		})
	}
	t.Run("declared", func(t *testing.T) {
		_, build := buildEnv(t, &fakeBuilder{out: supervisorBuild(`{"memory": {"scopes": ["session/definition", "app/all"]}}`)})
		res, err := build.Do(as(employee), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 1;"}})
		require.NoError(t, err)
		assert.True(t, res.OK, "%+v", res.Diagnostics)
	})
}
