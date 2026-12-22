package arbor_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"

	"github.com/loaapp/arbor/tooltest"
)

// lastOutput is the newest output of a tool in the request.
func lastOutput(req model.Request, tool string) string {
	names := map[string]string{}
	out := ""
	for _, it := range req.Items {
		switch it.Kind() {
		case domain.ItemFunctionCall:
			names[it.CallID] = it.Name
		case domain.ItemFunctionCallResult:
			if names[it.CallID] == tool {
				out = it.OutputText()
			}
		}
	}
	return out
}

var portRE = regexp.MustCompile(`"port":(\d+)`)

// devServerResponder is the model of the dev-server story: spawn a
// workspace, start a server in the background, wait until it listens, open
// its page, read it.
func devServerResponder(server string, shots bool) scripted.Responder {
	return func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_shell"):
			return scripted.Calls(scripted.Call{Name: "ws_shell", Args: map[string]any{"command": server, "background": true}})
		case !scripted.CalledSinceUser(req, "ws_process"):
			return scripted.Calls(scripted.Call{Name: "ws_process", Args: map[string]any{"action": "wait", "id": "p1", "until": "listening", "timeout": 60}})
		case !scripted.CalledSinceUser(req, "ws_browser_navigate"):
			m := portRE.FindStringSubmatch(lastOutput(req, "ws_process"))
			if m == nil {
				return scripted.Text("the server never listened: " + lastOutput(req, "ws_process"))
			}
			return scripted.Calls(scripted.Call{Name: "ws_browser_navigate", Args: map[string]any{"url": "http://localhost:" + m[1] + "/"}})
		case !scripted.CalledSinceUser(req, "ws_browser_snapshot"):
			return scripted.Calls(scripted.Call{Name: "ws_browser_snapshot", Args: map[string]any{}})
		case shots && !scripted.CalledSinceUser(req, "ws_browser_screenshot"):
			return scripted.Calls(scripted.Call{Name: "ws_browser_screenshot", Args: map[string]any{}})
		}
		return scripted.Text("I read the page")
	}
}

// codingWebRemote is a remote whose main holds a page to serve.
func codingWebRemote(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	remote := filepath.Join(root, "web.git")
	codingGit(t, root, "init", "--bare", "-b", "main", remote)
	seed := filepath.Join(root, "seed")
	codingGit(t, root, "clone", remote, seed)
	require.NoError(t, os.WriteFile(filepath.Join(seed, "index.html"), []byte("<!doctype html><title>Counter</title><h1>Counter</h1><button>Add one</button>\n"), 0o644))
	codingGit(t, seed, "add", "-A")
	codingGit(t, seed, "commit", "-m", "seed")
	codingGit(t, seed, "push", "origin", "HEAD:main")
	return remote
}

// The browser for real (docs/2026-11-09-design-coding-tools.md §5): the agent starts a
// dev server in the background, waits until it listens, opens its page in
// the workspace's playwright-mcp under the machine's sandbox, and reads the
// page's snapshot. It runs where ARBOR_TEST_CODING_BROWSER names an
// installed runtime (the --coding-browser command; PLAYWRIGHT_BROWSERS_PATH
// where its browsers are) and python3 serves the page; it skips, saying
// so, elsewhere (the plumbing has its own tests over a fake runtime). Under
// bubblewrap the commands reach the proxy through the helper, the arbor
// binary ARBOR_TEST_CODING_HELPER names (this test binary is none).
func TestCodingTheBrowserForReal(t *testing.T) {
	browser := os.Getenv("ARBOR_TEST_CODING_BROWSER")
	if browser == "" {
		t.Skip("ARBOR_TEST_CODING_BROWSER is not set: name an installed playwright-mcp (\"node .../@playwright/mcp/cli.js\") to run the browser for real")
	}
	py := tooltest.Path(t, tooltest.Python3) // the dev server is python's http.server
	codingGitBin(t)
	sandbox := os.Getenv("ARBOR_TEST_CODING_SANDBOX")
	if sandbox == "" {
		sandbox = "none"
		if runtime.GOOS == "darwin" {
			sandbox = "seatbelt"
		}
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithResponder(devServerResponder(py+" -u -m http.server 0 --bind 127.0.0.1", true)), arbortest.WithConfig(func(c *arbor.Config) {
		c.CodingHome, c.CodingSandbox, c.CodingBrowser = home, []string{"seatbelt", "bubblewrap", "none"}, browser
		if h := os.Getenv("ARBOR_TEST_CODING_HELPER"); h != "" {
			c.CodingHelper = []string{h, "sandbox-helper"}
		}
	}))
	remote := codingWebRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(codingApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"sandbox":`+strconv.Quote(sandbox)+`,"browser":"on","repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "start the app and read its page", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	outs := toolOutputs(n.Model.Requests())
	require.Equal(t, []string{"I read the page"}, arbortest.Replies(r, root), "%v\n%s", outs, arbortest.Dump(r))
	require.Len(t, outs["ws_browser_snapshot"], 1)
	assert.Contains(t, strings.Join(outs["ws_browser_snapshot"], ""), "Counter", "navigate: %v", outs["ws_browser_navigate"])

	// the screenshot: kept, and handed to the model as an image
	require.Len(t, outs["ws_browser_screenshot"], 1)
	assert.Contains(t, outs["ws_browser_screenshot"][0], "the screenshot is kept as")
	reqs := n.Model.Requests()
	last := reqs[len(reqs)-1]
	var image bool
	for _, it := range last.Items {
		if parts, ok := it.OutputImages(); ok {
			for _, p := range parts {
				image = image || (p.Type == domain.PartInputImage && strings.HasPrefix(string(p.Image), `"data:image/`))
			}
		}
	}
	assert.True(t, image, "the model was handed the screenshot")
}

// failingBrowser is a browser runtime whose server is a script that prints
// a secret's value to its stderr and exits non-zero: a server that never
// starts, having said something it should not.
type failingBrowser struct{ secret string }

func (b failingBrowser) Argv() []string {
	return []string{"/bin/sh", "-c", "echo 'a page printed " + b.secret + "' >&2; exit 3"}
}
func (failingBrowser) Readable() []string     { return nil }
func (failingBrowser) Writable() []string     { return nil }
func (failingBrowser) Env() map[string]string { return nil }
func (failingBrowser) Connect(_ context.Context, cmd *exec.Cmd) (codingmod.BrowserSession, error) {
	if err := cmd.Run(); err != nil {
		return nil, domain.Unavailable("mcp: connect to the server", err)
	}
	return nil, domain.Unavailable("mcp: connect to the server", errors.New("the stand-in never serves"))
}

// A browser that does not start leaves nothing it said in the session: not
// in the tool's output the model reads, not in a ledger row, not in a log
// line, though the workspace exposes a secret and the server printed it.
func TestCodingAFailedBrowserStartKeepsNoSecret(t *testing.T) {
	const secret = "tok-ledger-5d1e8b2a90"
	respond := func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_browser_navigate"):
			return scripted.Calls(scripted.Call{Name: "ws_browser_navigate", Args: map[string]any{"url": "http://localhost:1/"}})
		}
		return scripted.Text("the browser did not start")
	}
	codingGitBin(t)
	// a node that allows none holds no coding.env secret (the node rule), so
	// this one allows only the OS's strategies and the workspace runs confined
	strategy := "seatbelt"
	var helper []string
	if runtime.GOOS != "darwin" {
		// bubblewrap reaches the proxy through the helper, the arbor binary
		// ARBOR_TEST_CODING_HELPER names (this test binary is none): the same
		// rule TestCodingTheBrowserForReal follows
		h := os.Getenv("ARBOR_TEST_CODING_HELPER")
		if _, err := exec.LookPath("bwrap"); err != nil || h == "" {
			t.Skip("bubblewrap needs bwrap on the PATH and ARBOR_TEST_CODING_HELPER naming an arbor binary (CI's root shards export it)")
		}
		strategy, helper = "bubblewrap", []string{h, "sandbox-helper"}
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithResponder(respond),
		arbortest.WithConfig(func(c *arbor.Config) {
			c.CodingHome, c.CodingSandbox, c.CodingHelper = home, []string{"seatbelt", "bubblewrap"}, helper
		}),
		arbortest.WithArborOptions(arbor.WithCodingBrowser(failingBrowser{secret: secret}), arbor.WithSecretResolver(staticSecrets{"tok": secret})))
	remote := codingRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(codingApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"sandbox":`+strconv.Quote(strategy)+`,"browser":"on","env":{"TOKEN":"secret:tok"},"repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "open the page", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs["ws_browser_navigate"], 1, "%v\n%s", outs, arbortest.Dump(r))
	nav := outs["ws_browser_navigate"][0]
	assert.Contains(t, nav, "the workspace's browser did not start", nav)
	assert.Contains(t, nav, "exit status 3", "the failure's kind")
	assert.NotContains(t, nav, secret, "the tool's output")
	assert.NotContains(t, nav, "a page printed", "nothing the server said")

	ledger, err := json.Marshal(n.WaitQuiet(ses.Session.ID))
	require.NoError(t, err)
	assert.Contains(t, string(ledger), "did not start", "the failure is in the ledger")
	assert.NotContains(t, string(ledger), secret, "a ledger row")
	logs, err := json.Marshal(n.App.Telemetry.Store().Logs(telemetry.Query{}))
	require.NoError(t, err)
	assert.NotContains(t, string(logs), secret, "a log line")
	assert.NotContains(t, string(logs), "a page printed", "nothing the server said, in any log line")
	assert.Contains(t, string(logs), "the workspace's browser did not start", "the failure is logged, by its kind")
}
