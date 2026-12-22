package coding_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/sandbox"
)

// browserSecret is the value of the secret the workspace exposes to its
// commands as TOKEN: distinctive, so a byte of it anywhere is found.
const browserSecret = "tok-browser-7f3a9c41e2"

// scriptBrowser is a browser runtime whose server is a shell script: its
// Connect runs the command the module built to its end, a failure when it
// exits non-zero (as tools/mcp answers a server that never spoke).
type scriptBrowser struct {
	script string
	mu     sync.Mutex
	cmds   []*exec.Cmd
}

func (b *scriptBrowser) Argv() []string     { return []string{"/bin/sh", "-c", b.script} }
func (b *scriptBrowser) Readable() []string { return nil }
func (b *scriptBrowser) Writable() []string { return nil }
func (b *scriptBrowser) Env() map[string]string {
	return map[string]string{"PLAYWRIGHT_BROWSERS_PATH": "/opt/browsers"}
}
func (b *scriptBrowser) Connect(_ context.Context, cmd *exec.Cmd) (coding.BrowserSession, error) {
	b.mu.Lock()
	b.cmds = append(b.cmds, cmd)
	b.mu.Unlock()
	if err := cmd.Run(); err != nil {
		return nil, domain.Unavailable("mcp: connect to the server", err)
	}
	return &fakeSession{b: &fakeBrowser{answer: func(string) (coding.BrowserResult, error) {
		return coding.BrowserResult{Text: "ok"}, nil
	}}}, nil
}

// lockedBuffer is a log the module writes from more than one goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// newSecretBrowserFixture is a browser fixture whose workspaces expose the
// secret as TOKEN, its runtime directory and its log the test's to read.
func newSecretBrowserFixture(t *testing.T, b coding.Browser) (*shellFixture, string, *lockedBuffer) {
	t.Helper()
	f := newShellFixtureAllowing(t, secretsMap{"tok": browserSecret}, hosts{}, sandbox.Seatbelt, sandbox.Bubblewrap) // a node that allows none holds no coding.env secret
	runtime, logged := shortTemp(t), &lockedBuffer{}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: f.m.Sandboxes(), Proxy: f.px, Runtime: runtime, PATH: "/usr/bin:/bin", Blobs: memory.NewArtifactStore(), Browser: b,
		Actors: &actors{}, Secrets: f.secrets.resolve, Logger: slog.New(slog.NewTextHandler(logged, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	require.NoError(t, err)
	f.m = m
	f.set.s.Browser = "on"
	f.set.s.Env = map[string]string{"TOKEN": "secret:tok", "MODE": "test"}
	return f, runtime, logged
}

// filesHolding are the files under dir whose bytes hold s.
func filesHolding(t *testing.T, dir, s string) []string {
	t.Helper()
	var out []string
	require.NoError(t, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if b, rerr := os.ReadFile(path); rerr == nil && bytes.Contains(b, []byte(s)) {
			out = append(out, path)
		}
		return nil
	}))
	return out
}

// The browser's process is given only what a browser needs (its PATH,
// HOME and TMPDIR, the proxy's variables, the runtime's own), never the
// secrets the workspace exposes to the agent's commands: the browser runs
// pages, and a page may print anything.
func TestTheBrowsersProcessHoldsNoExposedSecret(t *testing.T) {
	b := &scriptBrowser{}
	f, _, _ := newSecretBrowserFixture(t, b)
	openShell(t, f, "p.env", confinedStrategy(t))
	// the node is confined (it holds a secret), so the browser may write
	// only in the workspace's clone
	ws, err := f.store.Get(context.Background(), "p.env")
	require.NoError(t, err)
	dump := filepath.Join(ws.Clone, "env.txt")
	b.script = "env > '" + dump + "'; env >&2"
	// the agent's own commands still see it
	sh := f.call(t, "p.env", "shell", map[string]any{"command": `test "$TOKEN" = "` + browserSecret + `" && echo seen`})
	require.Nil(t, sh.Error, "%+v", sh.Error)
	assert.Equal(t, "seen\n", sh.str(t, "output"))

	r := f.call(t, "p.env", "browser", map[string]any{"tool": "snapshot"})
	require.Nil(t, r.Error, "%+v", r.Error)
	got, err := os.ReadFile(dump)
	require.NoError(t, err)
	env := map[string]string{}
	for _, line := range strings.Split(string(got), "\n") {
		if name, value, ok := strings.Cut(line, "="); ok {
			env[name] = value
		}
	}
	for name, value := range env {
		assert.NotContains(t, value, browserSecret, "the secret's value, in %s", name)
	}
	for _, name := range []string{"TOKEN", "MODE"} {
		assert.NotContains(t, env, name, "a coding.env variable is the commands', not the browser's")
	}
	for name, prefix := range map[string]string{"PATH": "/usr/bin:/bin", "HOME": "/", "TMPDIR": "/", "HTTP_PROXY": "http://127.0.0.1:",
		"HTTPS_PROXY": "http://127.0.0.1:", "PLAYWRIGHT_BROWSERS_PATH": "/opt/browsers", "TERM": "dumb", "NO_COLOR": "1"} {
		if assert.Contains(t, env, name, "what the browser needs") {
			assert.True(t, strings.HasPrefix(env[name], prefix), "%s=%s, wanted %s…", name, env[name], prefix)
		}
	}
	allowed := map[string]bool{"PATH": true, "HOME": true, "TMPDIR": true, "LANG": true, "TERM": true, "NO_COLOR": true, "PLAYWRIGHT_BROWSERS_PATH": true,
		// the shell that runs the stand-in's env sets these itself (and bubblewrap PWD too)
		"PWD": true, "SHLVL": true, "_": true}
	for name := range env {
		assert.True(t, allowed[name] || engine.EnvReserved(name), "%s is on no allow-list", name)
	}
	require.Len(t, b.cmds, 1)
	assert.NotContains(t, strings.Join(b.cmds[0].Env, "\n"), browserSecret)
}

// Nothing the browser says is kept on disk under the workspace's runtime
// directory: its stderr is a bounded tail in memory, for a start that
// fails.
func TestTheBrowsersWordsAreNotKeptOnDisk(t *testing.T) {
	b := &scriptBrowser{script: "env >&2; echo 'a page printed " + browserSecret + "' >&2"}
	f, runtime, _ := newSecretBrowserFixture(t, b)
	openShell(t, f, "p.disk", confinedStrategy(t))
	r := f.call(t, "p.disk", "browser", map[string]any{"tool": "snapshot"})
	require.Nil(t, r.Error, "%+v", r.Error)
	assert.Empty(t, filesHolding(t, runtime, browserSecret), "a file under the runtime directory holding the secret")
	assert.Empty(t, filesHolding(t, runtime, "PLAYWRIGHT_BROWSERS_PATH"), "a file under the runtime directory holding the browser's words")
}

// A browser that does not start is refused in fixed words and the
// failure's kind: nothing it said reaches the reply (and so the ledger),
// and the log line says the failure's kind and code alone.
func TestABrowserThatDoesNotStartSaysNothingOfItsOutput(t *testing.T) {
	b := &scriptBrowser{script: "echo 'a page printed " + browserSecret + "' >&2; exit 3"}
	f, runtime, logged := newSecretBrowserFixture(t, b)
	openShell(t, f, "p.fail", confinedStrategy(t))
	r := f.call(t, "p.fail", "browser", map[string]any{"tool": "navigate", "url": "http://localhost:1/"})
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeBrowserUnavailable, r.Error.Code)
	assert.Contains(t, r.Error.Reason, "the workspace's browser did not start")
	assert.Contains(t, r.Error.Reason, "exit status 3", "the failure's kind")
	raw, err := json.Marshal(r)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), browserSecret, "the reply: its reason and details")
	assert.NotContains(t, string(raw), "a page printed", "nothing the browser said")
	assert.NotContains(t, logged.String(), browserSecret, "a log line")
	assert.NotContains(t, logged.String(), "a page printed", "nothing the browser said, redacted or not, in a log line")
	assert.NotContains(t, logged.String(), "coding.env.TOKEN", "not even a redacted tail")
	assert.Contains(t, logged.String(), "failure=\"exit status 3\"", "the log line has the kind")
	assert.Contains(t, logged.String(), "code=unavailable", "and the error's code")
	assert.NotContains(t, r.Error.Reason, "log", "the reason points at no log")
	assert.Empty(t, filesHolding(t, runtime, browserSecret), "a file under the runtime directory")
}

// missingBrowser is a runtime that knows before the start that its
// browsers are not installed (the root's reads its browsers directory).
type missingBrowser struct{ scriptBrowser }

func (b *missingBrowser) Connect(context.Context, *exec.Cmd) (coding.BrowserSession, error) {
	return nil, domain.New(coding.CodeBrowsersMissing, "the browsers directory holds no Chromium")
}

// Browsers that are not installed are their own kind, in fixed words with
// the operator's next step: an exit status would say nothing.
func TestBrowsersNotInstalledSayWhatToRun(t *testing.T) {
	f, _, logged := newSecretBrowserFixture(t, &missingBrowser{})
	openShell(t, f, "p.miss", confinedStrategy(t))
	r := f.call(t, "p.miss", "browser", map[string]any{"tool": "snapshot"})
	require.NotNil(t, r.Error)
	assert.Equal(t, coding.CodeBrowserUnavailable, r.Error.Code)
	assert.Equal(t, "the workspace's browser did not start (unavailable.browser_missing): the browsers are not installed on this node: its operator installs Playwright's Chromium where PLAYWRIGHT_BROWSERS_PATH names (npx playwright install chromium)", r.Error.Reason)
	assert.Contains(t, logged.String(), "code=unavailable.browser_missing")
}

// confinedStrategy is the first OS sandbox this machine has: the secret
// fixtures' node allows no none (it holds a coding.env secret), so their
// workspaces run confined; a machine with none skips the test.
func confinedStrategy(t *testing.T) string {
	t.Helper()
	all := strategies(t)
	if len(all) < 2 {
		t.Skip("no OS sandbox on this machine")
	}
	return all[1]
}
