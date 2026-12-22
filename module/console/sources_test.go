package console_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/console"
	"github.com/loaapp/arbor/module/moduletest"
)

// fakeSources is the Sources interface over one node's builds, recording
// what each call was given and the identity it carried.
type fakeSources struct {
	seen    []domain.Identity
	writes  []map[string]string
	entries []string
	notes   []string
	newest  map[string]string // the newest build's files; nil: no build
}

func (f *fakeSources) saw(ctx context.Context) { f.seen = append(f.seen, domain.IdentityFrom(ctx)) }

func (f *fakeSources) Apps(ctx context.Context) (json.RawMessage, error) {
	f.saw(ctx)
	return json.RawMessage(`{"apps":[{"app":"notes","latest_release":0,"latest_revision":0,"saved_only":true}]}`), nil
}

func (f *fakeSources) Read(ctx context.Context, app string) (json.RawMessage, error) {
	f.saw(ctx)
	if f.newest == nil {
		return nil, domain.NotFound("build", app)
	}
	return json.Marshal(map[string]any{"entry": "app.ts", "files": f.newest, "digest": "sha256-x", "created_at": "2026-10-07T00:00:00Z"})
}

func (f *fakeSources) Write(ctx context.Context, app, entry string, files map[string]string) (json.RawMessage, error) {
	f.saw(ctx)
	f.writes, f.entries = append(f.writes, files), append(f.entries, entry)
	f.newest = files
	return json.RawMessage(`{"digest":"sha256-x","ok":true,"diagnostics":[]}`), nil
}

func (f *fakeSources) Check(ctx context.Context, app string) (json.RawMessage, error) {
	f.saw(ctx)
	return json.RawMessage(`{"digest":"sha256-x","ok":true,"diagnostics":[]}`), nil
}

func (f *fakeSources) Release(ctx context.Context, app, version, note string) (json.RawMessage, error) {
	f.saw(ctx)
	f.notes = append(f.notes, note)
	return json.RawMessage(`{"release":"1.0.0","digest":"sha256-x"}`), nil
}

func (f *fakeSources) Example(ctx context.Context, name string) (json.RawMessage, error) {
	f.saw(ctx)
	return json.Marshal(map[string]string{"name": name})
}

func (f *fakeSources) Guide(ctx context.Context, section string) (json.RawMessage, error) {
	f.saw(ctx)
	return json.Marshal(map[string]string{"section": section})
}

func sourcesModule(s *fakeSources) *console.Module {
	f := &fakeNode{live: json.RawMessage(`{"app":"shop"}`)}
	return console.New(console.Deps{Sheets: f, Drafts: f, Prompts: f, Revisions: revisions{f}, Stats: f, Sources: s})
}

func TestTheModuleWithSourcesRunsTheModuleChecks(t *testing.T) {
	moduletest.Run(t, sourcesModule(&fakeSources{}), moduletest.Spec{Declaration: json.RawMessage(`{}`)})
}

// The source tools are the brief's, each told to a model: what it returns,
// that a write is a build and never a release, that release is code only.
func TestTheSourceTools(t *testing.T) {
	m := sourcesModule(&fakeSources{})
	want := map[string]bool{
		console.ToolListApps: true, console.ToolReadSources: true, console.ToolWriteSources: false, console.ToolCheckBuild: true,
		console.ToolRelease: false, console.ToolReadExample: true, console.ToolReadGuide: true,
	}
	for name, reads := range want {
		tl := tool(t, m, name)
		assert.Equal(t, reads, tl.Annotations.ReadOnly, "%s reads only: %v", name, reads)
		assert.Contains(t, tl.Description, "Returns", "%s says what it returns", name)
		var s map[string]any
		require.NoError(t, json.Unmarshal(tl.Parameters, &s), name)
		assert.Equal(t, "object", s["type"], name)
	}
	assert.Contains(t, tool(t, m, console.ToolWriteSources).Description, "never a release")
	assert.Contains(t, tool(t, m, console.ToolRelease).Description, "build step")
	assert.True(t, tool(t, m, console.ToolWriteSources).Annotations.Idempotent, "a write of the same files is the same build")
}

// Every source call reaches the node as the call's identity, with what the
// model gave it; entry defaults to app.ts.
func TestTheSourceToolsRunAsTheCallsIdentity(t *testing.T) {
	s := &fakeSources{}
	m := sourcesModule(s)
	calls := []struct{ name, args string }{
		{console.ToolListApps, `{}`},
		{console.ToolWriteSources, `{"app":"notes","files":{"app.ts":"x","README.md":"# Notes"}}`},
		{console.ToolReadSources, `{"app":"notes"}`},
		{console.ToolCheckBuild, `{"app":"notes"}`},
		{console.ToolRelease, `{"app":"notes","note":"first"}`},
		{console.ToolReadExample, `{"name":"10-prompts"}`},
		{console.ToolReadGuide, `{"section":"Prompts"}`},
	}
	for _, c := range calls {
		s.seen = nil
		_, err := callTool(t, m, c.name, c.args)
		require.NoError(t, err, c.name)
		require.Len(t, s.seen, 1, c.name)
		assert.Equal(t, operator, s.seen[0], c.name)
	}
	assert.Equal(t, []map[string]string{{"app.ts": "x", "README.md": "# Notes"}}, s.writes)
	assert.Equal(t, []string{"app.ts"}, s.entries, "entry defaults to app.ts")
	assert.Equal(t, []string{"first"}, s.notes)

	out, err := callTool(t, m, console.ToolReadSources, `{"app":"notes"}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"app.ts": "x", "README.md": "# Notes"}, out["files"])
	out, err = callTool(t, m, console.ToolReadGuide, `{}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"section": ""}, out, "no section is the list")
	out, err = callTool(t, m, console.ToolReadExample, `{}`)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"name": ""}, out, "no name is the list")
}

// write_sources takes the files as a map, or as the list of {path, text}
// a model writes as often; an entry it names is passed on. A write with no
// files, a file that is not text, or no app is refused before the node is
// reached.
func TestWriteSourcesReadsTheShapesAModelWrites(t *testing.T) {
	s := &fakeSources{}
	m := sourcesModule(s)
	_, err := callTool(t, m, console.ToolWriteSources, `{"app":"notes","entry":"main.ts","files":[{"path":"main.ts","text":"x"},{"path":"prompts/a.md","content":"A"}]}`)
	require.NoError(t, err)
	assert.Equal(t, []map[string]string{{"main.ts": "x", "prompts/a.md": "A"}}, s.writes)
	assert.Equal(t, []string{"main.ts"}, s.entries)

	for _, bad := range []string{
		`{"app":"notes"}`, `{"app":"notes","files":{}}`, `{"app":"notes","files":{"app.ts":1}}`,
		`{"files":{"app.ts":"x"}}`, `{"app":"notes","files":[{"text":"x"}]}`, `{"app":"notes","files":{"app.ts":"x"},"publish":true}`,
	} {
		_, err := callTool(t, m, console.ToolWriteSources, bad)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", bad, err)
	}
	assert.Len(t, s.writes, 1, "nothing refused reached the node")

	for name, args := range map[string]string{console.ToolReadSources: `{}`, console.ToolCheckBuild: `{}`, console.ToolRelease: `{"note":"n"}`} {
		_, err := callTool(t, m, name, args)
		assert.True(t, domain.HasCode(err, "req.invalid"), "%s: %v", name, err)
	}
}

// A node's refusal and not-found are the tool's.
func TestTheSourceToolsAnswerTheNodesErrors(t *testing.T) {
	m := sourcesModule(&fakeSources{})
	_, err := callTool(t, m, console.ToolReadSources, `{"app":"none"}`)
	assert.True(t, domain.HasCode(err, "not_found.build"), "%v", err)
}

func TestANodeWithoutSourcesAnswersUnavailable(t *testing.T) {
	m := console.New(console.Deps{})
	for name, args := range map[string]string{
		console.ToolListApps: `{}`, console.ToolReadSources: `{"app":"a"}`, console.ToolWriteSources: `{"app":"a","files":{"app.ts":"x"}}`,
		console.ToolCheckBuild: `{"app":"a"}`, console.ToolRelease: `{"app":"a","note":"n"}`, console.ToolReadExample: `{}`, console.ToolReadGuide: `{}`,
	} {
		_, err := tool(t, m, name).Call(context.Background(), module.CallInfo{CallID: "c", Identity: operator}, json.RawMessage(args))
		assert.True(t, domain.HasCode(err, console.CodeUnavailable), "%s: %v", name, err)
	}
}
