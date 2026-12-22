package usecase_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An app's sources come from any file tree (a go:embed, a test's
// map): the same files travel as from a directory, and the entry must be
// among them.
func TestCollectBundleSourcesFS(t *testing.T) {
	fsys := fstest.MapFS{
		"app.ts":                  {Data: []byte("export default 1")},
		"lib/util.ts":             {Data: []byte("export const x = 1")},
		"README.md":               {Data: []byte("# app")},
		"prompts/narrator.md":     {Data: []byte("You narrate.")},
		"prompts/deep/skip.md":    {Data: []byte("no")},
		"settings.yaml":           {Data: []byte("app: x")},
		"node_modules/dep/dep.ts": {Data: []byte("no")},
		"dist/out.ts":             {Data: []byte("no")},
		".cache/x.ts":             {Data: []byte("no")},
	}
	src, err := usecase.CollectBundleSourcesFS(fsys, "")
	require.NoError(t, err)
	assert.Equal(t, "app.ts", src.Entry)
	keys := make([]string, 0, len(src.Files))
	for k := range src.Files {
		keys = append(keys, k)
	}
	assert.ElementsMatch(t, []string{"app.ts", "lib/util.ts", "README.md", "prompts/narrator.md"}, keys)
	assert.Equal(t, "export const x = 1", src.Files["lib/util.ts"])

	_, err = usecase.CollectBundleSourcesFS(fsys, "main.ts")
	assert.True(t, domain.HasCode(err, "req.invalid"), err)
}

// arbor.yaml at the root carries the deploy's defaults: its defaults key as
// JSON, {} when it sets none; it does not travel with the build, and a
// settings.yaml beside the app is no longer read.
func TestCollectBundleSourcesReadsTheDefaults(t *testing.T) {
	fsys := fstest.MapFS{
		"app.ts": {Data: []byte("export default 1")},
		"arbor.yaml": {Data: []byte(`name: care
defaults:
  roles: {user: [employee]}
  budget: { session_micros: 5 }
`)},
		"settings.yaml": {Data: []byte(`app: care
vars: {A: b}`)},
	}
	src, err := usecase.CollectBundleSourcesFS(fsys, "")
	require.NoError(t, err)
	assert.JSONEq(t, `{"roles":{"user":["employee"]},"budget":{"session_micros":5}}`, string(src.Defaults))
	assert.NotContains(t, src.Files, "arbor.yaml")

	fsys["arbor.yaml"] = &fstest.MapFile{Data: []byte(`name: care
`)}
	src, err = usecase.CollectBundleSourcesFS(fsys, "")
	require.NoError(t, err)
	assert.JSONEq(t, `{}`, string(src.Defaults), "an arbor.yaml without defaults clears them")

	fsys["arbor.yaml"] = &fstest.MapFile{Data: []byte(`defaults: [1, 2]
`)}
	_, err = usecase.CollectBundleSourcesFS(fsys, "")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	fsys["arbor.yaml"] = &fstest.MapFile{Data: []byte(`defaults: {
`)}
	_, err = usecase.CollectBundleSourcesFS(fsys, "")
	assert.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
}

// arbor.yaml's scope is the npm scope of the app's package
// (docs/2026-10-10-design-application.md §8): "" when it names none (the build's
// default, @arbor); one that is not an npm scope is refused here, before
// anything builds.
func TestCollectBundleSourcesReadsTheScope(t *testing.T) {
	fsys := fstest.MapFS{
		"app.ts":     {Data: []byte("export default 1")},
		"arbor.yaml": {Data: []byte("name: care\nscope: \"@acme\"\n")},
	}
	src, err := usecase.CollectBundleSourcesFS(fsys, "")
	require.NoError(t, err)
	assert.Equal(t, "@acme", src.Scope)

	fsys["arbor.yaml"] = &fstest.MapFile{Data: []byte("name: care\n")}
	src, err = usecase.CollectBundleSourcesFS(fsys, "")
	require.NoError(t, err)
	assert.Empty(t, src.Scope)

	fsys["arbor.yaml"] = &fstest.MapFile{Data: []byte("scope: acme\n")}
	_, err = usecase.CollectBundleSourcesFS(fsys, "")
	require.True(t, domain.HasCode(err, domain.CodeInvalidParams), "%v", err)
	assert.Equal(t, "arbor.yaml.scope", domain.As(err).Details[0].Field)
}
