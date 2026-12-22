package coding_test

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine/sandbox"
)

// fakeBrowser is a browser runtime that runs nothing: it keeps the command
// the module would start and answers each call as told.
type fakeBrowser struct {
	mu     sync.Mutex
	cmds   []*exec.Cmd
	calls  []string
	args   []json.RawMessage
	answer func(tool string) (coding.BrowserResult, error)
	closed int
}

func (b *fakeBrowser) Argv() []string     { return []string{"/opt/node", "/opt/pw/cli.js"} }
func (b *fakeBrowser) Readable() []string { return []string{"/opt/pw"} }
func (b *fakeBrowser) Writable() []string { return nil }
func (b *fakeBrowser) Env() map[string]string {
	return map[string]string{"PLAYWRIGHT_BROWSERS_PATH": "/opt/browsers"}
}
func (b *fakeBrowser) Connect(_ context.Context, cmd *exec.Cmd) (coding.BrowserSession, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cmds = append(b.cmds, cmd)
	return &fakeSession{b: b}, nil
}

type fakeSession struct{ b *fakeBrowser }

func (s *fakeSession) Call(_ context.Context, tool string, args json.RawMessage) (coding.BrowserResult, error) {
	s.b.mu.Lock()
	s.b.calls = append(s.b.calls, tool)
	s.b.args = append(s.b.args, args)
	s.b.mu.Unlock()
	return s.b.answer(tool)
}

func (s *fakeSession) Close() error {
	s.b.mu.Lock()
	s.b.closed++
	s.b.mu.Unlock()
	return nil
}

func newBrowserFixture(t *testing.T, b coding.Browser) *shellFixture {
	t.Helper()
	f := newShellFixture(t, nil, hosts{})
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: f.m.Sandboxes(), Proxy: f.px, Runtime: shortTemp(t), PATH: "/usr/bin:/bin", Blobs: memory.NewArtifactStore(), Browser: b,
		Actors: &actors{}})
	require.NoError(t, err)
	f.m = m
	return f
}

// The browser's operations reach the workspace's playwright-mcp server,
// started on the first one under the workspace's sandbox with the proxy as
// its network, loopback through it, a profile under the workspace's temp;
// only each tool's own arguments are passed on.
func TestTheBrowserRunsInTheWorkspace(t *testing.T) {
	b := &fakeBrowser{answer: func(tool string) (coding.BrowserResult, error) {
		return coding.BrowserResult{Text: "- heading \"Counter\" [ref=e1]"}, nil
	}}
	f := newBrowserFixture(t, b)
	f.set.s.Browser = "on"
	for _, strategy := range strategies(t) {
		if strategy != sandbox.None {
			f.set.s.Sandbox = strategy
		}
	}
	openShell(t, f, "p.b", f.set.s.Sandbox)
	r := f.call(t, "p.b", "browser", map[string]any{"tool": "navigate", "url": "http://localhost:5173/", "filename": "/etc/x"})
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Contains(t, r.text(t), "Counter")
	assert.Equal(t, "coding.browser", r.Fact.Kind)
	require.Len(t, b.cmds, 1)
	argv := strings.Join(b.cmds[0].Args, " ")
	assert.Contains(t, argv, "/opt/pw/cli.js --headless --user-data-dir")
	assert.Contains(t, argv, "--proxy-server http://127.0.0.1:")
	assert.Contains(t, argv, "--proxy-bypass <-loopback>")
	if f.set.s.Sandbox == sandbox.Seatbelt {
		assert.Contains(t, b.cmds[0].Path, "sandbox-exec", "under the sandbox")
	}
	assert.Contains(t, b.cmds[0].Env, "PLAYWRIGHT_BROWSERS_PATH=/opt/browsers")
	assert.JSONEq(t, `{"url":"http://localhost:5173/"}`, string(b.args[0]), "no file name reaches the server")

	f.call(t, "p.b", "browser", map[string]any{"tool": "console"})
	assert.Len(t, b.cmds, 1, "one server per workspace")
	assert.JSONEq(t, `{"level":"info"}`, string(b.args[1]))
	bad := f.call(t, "p.b", "browser", map[string]any{"tool": "evaluate"})
	require.NotNil(t, bad.Error)

	_, err := f.m.Close(context.Background(), "p.b", "done")
	require.NoError(t, err)
	assert.Equal(t, 1, b.closed, "the server ends with the workspace")
}

// A screenshot is kept under coding.Home(app) and answered as parts: its
// text and the image by its handle (the loop shows it to a model that sees
// images).
func TestAScreenshotIsAnImagePart(t *testing.T) {
	b := &fakeBrowser{answer: func(tool string) (coding.BrowserResult, error) {
		return coding.BrowserResult{Text: "took it", Images: []coding.BrowserImage{{MIME: "image/png", Data: []byte("\x89PNG")}}}, nil
	}}
	f := newBrowserFixture(t, b)
	f.set.s.Browser = "on"
	openShell(t, f, "p.s", sandbox.None)
	r := f.call(t, "p.s", "browser", map[string]any{"tool": "screenshot", "fullPage": true})
	require.Nil(t, r.Error, "%+v", r.Error)
	var parts []domain.Part
	require.NoError(t, json.Unmarshal(r.Result["parts"], &parts))
	require.Len(t, parts, 2)
	assert.Equal(t, domain.PartInputText, parts[0].Type)
	assert.Equal(t, domain.PartInputImage, parts[1].Type)
	var img struct{ Artifact, Scope, Mime string }
	require.NoError(t, json.Unmarshal(parts[1].Image, &img))
	assert.Equal(t, coding.Home(f.ref.App), img.Scope)
	assert.Equal(t, "image/png", img.Mime)
	assert.Contains(t, parts[0].Text, img.Artifact)
	assert.JSONEq(t, `{"scale":"css","fullPage":true}`, string(b.args[0]))
	assert.Contains(t, string(r.Fact.Body["screenshot"]), img.Artifact)
}

// The browser is refused, saying why, where the environment keeps it off
// or the node has none; a server that fails is started again on the next
// call. The tools are offered only where it can run.
func TestTheBrowserIsRefusedWhereItCannotRun(t *testing.T) {
	fail := true
	b := &fakeBrowser{answer: func(string) (coding.BrowserResult, error) {
		if fail {
			fail = false
			return coding.BrowserResult{}, errors.New("broken pipe")
		}
		return coding.BrowserResult{Text: "ok"}, nil
	}}
	f := newBrowserFixture(t, b)
	openShell(t, f, "p.off", sandbox.None)
	r := f.call(t, "p.off", "browser", map[string]any{"tool": "snapshot"})
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeBrowserUnavailable, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "coding.browser is off")

	f.set.s.Browser = "on"
	openShell(t, f, "p.on", sandbox.None)
	r = f.call(t, "p.on", "browser", map[string]any{"tool": "snapshot"})
	require.NotNil(t, r.Error)
	assert.Contains(t, r.Error.Reason, "broken pipe")
	r = f.call(t, "p.on", "browser", map[string]any{"tool": "snapshot"})
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Len(t, b.cmds, 2, "started again")

	none := newBrowserFixture(t, nil)
	none.set.s.Browser = "on"
	openShell(t, none, "p.n", sandbox.None)
	r = none.call(t, "p.n", "browser", map[string]any{"tool": "snapshot"})
	require.NotNil(t, r.Error)
	assert.Contains(t, r.Error.Reason, "--coding-browser")

	names := func(m *coding.Module) []string {
		var out []string
		for _, x := range m.For(agentScope(), nil).Tools() {
			if strings.HasPrefix(x.Name, coding.BrowserToolPrefix) {
				out = append(out, x.Name)
			}
		}
		return out
	}
	assert.Contains(t, names(f.m), "ws_browser_navigate")
	assert.Contains(t, names(f.m), "ws_browser_screenshot")
	assert.Len(t, names(f.m), 9)
	assert.Empty(t, names(none.m), "no runtime, no tools")
	f.set.s.Browser = "off"
	assert.Empty(t, names(f.m), "off, no tools")
}
