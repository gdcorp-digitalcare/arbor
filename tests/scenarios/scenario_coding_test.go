package scenarios_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/providers"
	"github.com/loaapp/arbor/model/scripted"
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/usecase"
	"github.com/loaapp/workspace/engine"

	"github.com/loaapp/arbor/tooltest"
)

// Seed 22 (examples/seed/22-coding): told a test fails, the fixer spawns a
// workspace on the environment's alias (a bare remote the story makes),
// finds the function with ws_grep, reads it, edits it, commits, and pushes
// the branch once an operator approves; the pushed branch holds the fix.
// Then a fork with live tools re-opens the workspace at the recorded head.
// Last, asked to start the app, the fixer runs a dev server in the
// background, waits until it listens, and reads its page in the workspace's
// browser (a stand-in runtime that reads the page through the workspace's
// proxy, which admits the port the dev server bound); with no sandbox (the
// strategies have their own tests).

func seedCodingGit(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	bin := tooltest.Path(t, tooltest.Git)
	cmd := exec.Command(bin, args...)
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + cwd, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

func seedCodingRemote(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	remote := filepath.Join(root, "app.git")
	seedCodingGit(t, root, "init", "--bare", "-b", "main", remote)
	work := filepath.Join(root, "work")
	seedCodingGit(t, root, "clone", remote, work)
	require.NoError(t, os.WriteFile(filepath.Join(work, "calc.go"), []byte("package calc\n\n// Add sums two numbers.\nfunc Add(a, b int) int { return a - b }\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(work, "index.html"), []byte("<!doctype html><title>Calc</title><h1>Calc: 2 + 3 = 5</h1>\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(work, "calc_test.go"), []byte("package calc\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(2, 3) != 5 {\n\t\tt.Fatal(\"Add(2, 3) != 5\")\n\t}\n}\n"), 0o644))
	seedCodingGit(t, work, "add", "-A")
	seedCodingGit(t, work, "commit", "-m", "seed")
	seedCodingGit(t, work, "push", "origin", "HEAD:main")
	return remote
}

// factField is a fact's field as compact JSON ("" when it has none): the
// stores keep a payload as their own JSON (Postgres' jsonb spaces it).
func factField(payload json.RawMessage, key string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(payload, &m) != nil {
		return ""
	}
	var v any
	if json.Unmarshal(m[key], &v) != nil {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// seedCodingPatch is the extender's patch, Codex's grammar: Sub after Add,
// and its test.
const seedCodingPatch = "*** Begin Patch\n*** Update File: calc.go\n func Add(a, b int) int { return a - b }\n" +
	"+\n+// Sub subtracts b from a.\n+func Sub(a, b int) int { return a - b }\n*** End of File\n" +
	"*** Add File: sub_test.go\n+package calc\n+\n+import \"testing\"\n+\n+func TestSub(t *testing.T) {\n+\tif Sub(5, 3) != 2 {\n+\t\tt.Fatal(\"Sub(5, 3) != 2\")\n+\t}\n+}\n" +
	"*** End Patch\n"

var seedCodingPort = regexp.MustCompile(`"port":(\d+)`)

// seedCodingModel is the fixer's model, one step per call.
func seedCodingModel(req model.Request) scripted.Reply {
	if strings.Contains(scripted.LastUserText(req), "add Sub") {
		// the extender, on a GPT model: ws_patch in place of ws_edit and ws_write
		if !scripted.Offers(req, "ws_patch") || scripted.Offers(req, "ws_edit") || scripted.Offers(req, "ws_write") {
			return scripted.Text("wrong tools for " + req.Model)
		}
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "ext"}})
		case !scripted.CalledSinceUser(req, "ws_outline"):
			return scripted.Calls(scripted.Call{Name: "ws_outline", Args: map[string]any{}})
		case !scripted.CalledSinceUser(req, "ws_patch"):
			return scripted.Calls(scripted.Call{Name: "ws_patch", Args: map[string]any{"patch": seedCodingPatch}})
		case !scripted.CalledSinceUser(req, "ws_commit"):
			return scripted.Calls(scripted.Call{Name: "ws_commit", Args: map[string]any{"message": "add Sub"}})
		}
		return scripted.Text("added: " + scripted.LastOutput(req))
	}
	if strings.Contains(scripted.LastUserText(req), "start the app") {
		switch {
		case !scripted.CalledSinceUser(req, "ws_shell"):
			return scripted.Calls(scripted.Call{Name: "ws_shell", Args: map[string]any{"command": "python3 -u -m http.server 0 --bind 127.0.0.1", "background": true}})
		case !scripted.CalledSinceUser(req, "ws_process"):
			return scripted.Calls(scripted.Call{Name: "ws_process", Args: map[string]any{"action": "wait", "id": "p1", "until": "listening"}})
		case !scripted.CalledSinceUser(req, "ws_browser_navigate"):
			m := seedCodingPort.FindStringSubmatch(scripted.LastOutput(req))
			if m == nil {
				return scripted.Text("no port: " + scripted.LastOutput(req))
			}
			return scripted.Calls(scripted.Call{Name: "ws_browser_navigate", Args: map[string]any{"url": "http://localhost:" + m[1] + "/"}})
		case !scripted.CalledSinceUser(req, "ws_browser_snapshot"):
			return scripted.Calls(scripted.Call{Name: "ws_browser_snapshot", Args: map[string]any{}})
		}
		return scripted.Text("the page: " + scripted.LastOutput(req))
	}
	if strings.Contains(scripted.LastUserText(req), "status?") {
		if !scripted.CalledSinceUser(req, "ws_status") {
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{"workspace": "repo"}})
		}
		return scripted.Text("status: " + scripted.LastOutput(req))
	}
	switch {
	case !scripted.CalledSinceUser(req, "spawn"):
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
	case !scripted.CalledSinceUser(req, "ws_grep"):
		return scripted.Calls(scripted.Call{Name: "ws_grep", Args: map[string]any{"pattern": `func Add\(`, "mode": "content"}})
	case !scripted.CalledSinceUser(req, "ws_outline"):
		return scripted.Calls(scripted.Call{Name: "ws_outline", Args: map[string]any{"path": "calc.go"}})
	case !scripted.CalledSinceUser(req, "ws_read"):
		return scripted.Calls(scripted.Call{Name: "ws_read", Args: map[string]any{"path": "calc.go"}})
	case !scripted.CalledSinceUser(req, "ws_edit"):
		// one multi-edit: the fix and its comment, located against the file as read
		return scripted.Calls(scripted.Call{Name: "ws_edit", Args: map[string]any{"path": "calc.go", "edits": []map[string]any{
			{"old_string": "return a - b", "new_string": "return a + b"},
			{"old_string": "// Add sums two numbers.", "new_string": "// Add returns the sum of a and b."},
		}}})
	case !scripted.CalledSinceUser(req, "ws_commit"):
		return scripted.Calls(scripted.Call{Name: "ws_commit", Args: map[string]any{"message": "fix Add: it subtracted"}})
	case !scripted.CalledSinceUser(req, "ws_push"):
		return scripted.Calls(scripted.Call{Name: "ws_push", Args: map[string]any{}})
	}
	return scripted.Text("pushed: " + scripted.LastOutput(req))
}

func scnSeedCoding(t *testing.T, boot booter) {
	remote := seedCodingRemote(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	browser := &pageReader{}
	// the extender's model speaks OpenAI's responses API with a GPT id: the
	// same scripted model behind it
	reg := providers.Default()
	gpt := scripted.New("responses", seedCodingModel)
	reg.Register(arbortest.ModelAPI, func(model.Endpoint) (model.Provider, error) {
		return scripted.New(arbortest.ModelAPI, seedCodingModel), nil
	})
	reg.Register("responses", func(model.Endpoint) (model.Provider, error) { return gpt, nil })
	n := boot(t, arbortest.WithResponder(seedCodingModel), arbortest.WithRealCodingTick(), arbortest.WithArborOptions(arbor.WithCodingBrowser(browser), arbor.WithProviders(reg)),
		arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome, c.CodingSandbox = home, []string{"none"} }))
	app := n.PublishDir("../../examples/seed/22-coding")
	settings, err := arbor.ReadSettingsFile("../../examples/seed/22-coding/settings.yaml")
	require.NoError(t, err)
	c, err := codingmod.ConfigOf(&settings, "")
	require.NoError(t, err)
	require.NotEmpty(t, c.Repos, "the seed's settings name its repository")
	settings.App = app
	c.Repos["app"] = codingmod.Repo{URL: remote, Push: codingmod.PushBranch}
	assert.Equal(t, "on", c.Browser, "the seed turns the browser on")
	c.Sandbox = codingmod.SandboxNone
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	settings = settings.WithSection(codingmod.Name, raw)
	// the extender on a GPT model, and no explicit coding.tool.patch: the
	// model's family offers ws_patch
	ext := settings.Actors["extender"]
	require.NotNil(t, ext.Sections, "the seed turns the extender's patch on")
	delete(ext.Sections, codingmod.Name)
	ext.Model = &domain.ModelConfig{API: "responses", Model: "gpt-5.1-codex", BaseURL: "http://scripted.invalid"}
	settings.Actors["extender"] = ext
	n.PutSettings(settings)

	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	sid := ses.Session.ID
	root := n.Say(sid, "fixer", "TestAdd fails: Add(2, 3) gives -1", cust)

	// the push waits for a person: the customer (who may post, in an app
	// that declares no roles) approves it
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			var w struct {
				Reason string `json:"reason"`
			}
			if e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting && json.Unmarshal(e.Payload, &w) == nil && w.Reason == string(domain.HoldApproval) {
				return true
			}
		}
		return false
	})
	code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/calls", cust.Token)
	require.Equal(t, http.StatusOK, code, body)
	var calls struct {
		Calls []struct {
			AgentID string `json:"agent_id"`
			CallID  string `json:"call_id"`
			Tool    string `json:"tool"`
			Reason  string `json:"reason"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &calls))
	var push []int
	for i, c := range calls.Calls {
		if c.Tool == "ws_push" {
			push = append(push, i)
		}
	}
	require.Len(t, push, 1, body)
	calls.Calls = calls.Calls[push[0]:]
	require.Equal(t, string(domain.HoldApproval), calls.Calls[0].Reason)
	assert.Empty(t, seedCodingGit(t, remote, "branch", "--list", "arbor/*"), "nothing is pushed before the approval")
	posted := arbortest.HTTPPost(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+calls.Calls[0].AgentID+"/calls/"+calls.Calls[0].CallID, `{"approved":true}`, cust.Token)
	require.Equal(t, http.StatusAccepted, posted.Code, posted.Body)

	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	reply := arbortest.Replies(r, root)[0]
	assert.Contains(t, reply, "pushed arbor/", reply)

	// the pushed branch holds the fix, committed as the session
	branches := seedCodingGit(t, remote, "branch", "--list", "arbor/*")
	require.NotEmpty(t, branches)
	branch := strings.TrimSpace(strings.TrimPrefix(branches, "*"))
	assert.True(t, strings.HasSuffix(branch, "/repo"), branch)
	assert.Contains(t, seedCodingGit(t, remote, "show", branch+":calc.go"), "return a + b")
	assert.Contains(t, seedCodingGit(t, remote, "show", branch+":calc.go"), "// Add returns the sum of a and b.", "the multi-edit's second edit")
	assert.Equal(t, "fix Add: it subtracted", seedCodingGit(t, remote, "log", "-1", "--format=%s", branch))
	assert.Contains(t, seedCodingGit(t, remote, "log", "-1", "--format=%an", branch), "Arbor session")

	// the record: every operation a fact of the workspace's steps
	var ws domain.Agent
	for _, a := range r.Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") {
			ws = a
		}
	}
	require.NotEmpty(t, ws.ID)
	for _, kind := range []string{engine.FactOpen, engine.FactRead, engine.FactEdit, engine.FactCommit, engine.FactPush} {
		assert.True(t, arbortest.HasOutboxKind(r, ws.ID, kind), "%s: %s", kind, arbortest.Dump(r))
	}
	head := seedCodingGit(t, remote, "rev-parse", branch)
	var multi bool
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == ws.ID && e.Kind == engine.FactEdit && factField(e.Payload, "edits") == `["applied","applied"]` {
			multi = true
		}
	}
	assert.True(t, multi, "the fixer's edit was one multi-edit, both applied: %s", arbortest.Dump(r))

	// the extender, on a GPT model, changes the code with one patch
	extRoot := n.Say(sid, "extender", "add Sub, with a test", cust)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, extRoot)) > 0 })
	extReply := arbortest.Replies(r, extRoot)[0]
	assert.Contains(t, extReply, "committed", extReply)
	var extWS domain.Agent
	for _, a := range r.Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") && a.ParentID == extRoot {
			extWS = a
		}
	}
	require.NotEmpty(t, extWS.ID, arbortest.Dump(r))
	patched := 0
	for _, e := range r.Entries {
		if e.Entry == "outbox" && e.FromAgent == extWS.ID && e.Kind == engine.FactEdit && factField(e.Payload, "via") == `"patch"` {
			patched++
		}
	}
	assert.Equal(t, 2, patched, "one coding.edit per file the patch changed: %s", arbortest.Dump(r))
	assert.True(t, arbortest.HasOutboxKind(r, extWS.ID, engine.FactCommit))
	assert.NotEmpty(t, gpt.Requests(), "the extender ran on the GPT-family API")

	// a fork with live tools re-opens the workspace at the recorded head
	at := r.Entries[len(r.Entries)-1].Pos
	for i := len(r.Entries) - 1; i >= 0; i-- {
		if r.Entries[i].ForkPoint {
			at = r.Entries[i].Pos
			break
		}
	}
	fork, err := arbortest.CallAs(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), n.App.ForkSession.Coord, sid, "", n.App.ForkSession.Do,
		usecase.ForkSessionCmd{At: at, Replay: true, Intercepts: []domain.Intercept{{Cutpoint: "model", Mode: domain.InterceptLive}, {Cutpoint: "tool", Mode: domain.InterceptLive}}})
	require.NoError(t, err)
	froot := fork.Agents[root]
	_, err = arbortest.CallAs(arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx), n.App.PostMessage.Coord, fork.Session.ID, "", n.App.PostMessage.Do,
		usecase.PostMessageCmd{AgentID: froot, Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"text":"status?"}`)})
	require.NoError(t, err)
	before := len(arbortest.Replies(n.Ledger(fork.Session.ID), froot))
	fr := n.WaitLedger(fork.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, froot)) > before })
	replies := arbortest.Replies(fr, froot)
	assert.Contains(t, replies[len(replies)-1], head[:12], "the fork's tree is at the pushed head")
	fw, err := n.App.Coding.Store().Get(n.Ctx, fork.Agents[ws.ID])
	require.NoError(t, err)
	assert.Equal(t, head, fw.Head)
	assert.NotEqual(t, branch, fw.Branch, "the fork works on a branch of its own")

	// the dev server and its page
	// without python3 the story's last part cannot run: a visible skip (its
	// earlier parts' results stand), or a failure where python3 is required
	tooltest.Path(t, tooltest.Python3)
	before = len(arbortest.Replies(n.Ledger(sid), root))
	n.Say(sid, "fixer", "start the app and tell me what its page shows", cust)
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > before })
	replies = arbortest.Replies(r, root)
	assert.Contains(t, replies[len(replies)-1], "Calc: 2 + 3 = 5", arbortest.Dump(r))
	assert.True(t, arbortest.HasOutboxKind(r, ws.ID, engine.FactProcess), arbortest.Dump(r))
	assert.True(t, arbortest.HasOutboxKind(r, ws.ID, codingmod.FactBrowser), arbortest.Dump(r))
	assert.Contains(t, browser.proxy(), "http://127.0.0.1:", "the browser's network is the workspace's proxy")
}

// pageReader is a browser runtime that runs no browser: navigate reads the
// page through the proxy the module handed the browser's command, snapshot
// answers what it read.
type pageReader struct {
	mu    sync.Mutex
	via   string
	pages map[string]string
}

func (b *pageReader) Argv() []string         { return []string{"/bin/true"} }
func (b *pageReader) Readable() []string     { return nil }
func (b *pageReader) Writable() []string     { return nil }
func (b *pageReader) Env() map[string]string { return nil }

func (b *pageReader) proxy() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.via
}

func (b *pageReader) Connect(_ context.Context, cmd *exec.Cmd) (codingmod.BrowserSession, error) {
	var via string
	for _, e := range cmd.Env {
		if v, ok := strings.CutPrefix(e, "HTTP_PROXY="); ok {
			via = v
		}
	}
	for i, a := range cmd.Args {
		if a == "--proxy-server" && i+1 < len(cmd.Args) {
			via = cmd.Args[i+1]
		}
	}
	b.mu.Lock()
	b.via = via
	b.mu.Unlock()
	u, err := url.Parse(via)
	if err != nil {
		return nil, err
	}
	return &pageSession{client: &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(u)}, Timeout: 30 * time.Second}}, nil
}

type pageSession struct {
	client *http.Client
	last   string
}

func (s *pageSession) Call(ctx context.Context, tool string, args json.RawMessage) (codingmod.BrowserResult, error) {
	switch tool {
	case "browser_navigate":
		var a struct{ URL string }
		_ = json.Unmarshal(args, &a)
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
		resp, err := s.client.Do(req)
		if err != nil {
			return codingmod.BrowserResult{Text: err.Error(), IsError: true}, nil
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		s.last = string(b)
		return codingmod.BrowserResult{Text: fmt.Sprintf("navigated to %s (%d)", a.URL, resp.StatusCode)}, nil
	case "browser_snapshot":
		return codingmod.BrowserResult{Text: s.last}, nil
	}
	return codingmod.BrowserResult{Text: "unknown tool " + tool, IsError: true}, nil
}

func (s *pageSession) Close() error { return nil }
