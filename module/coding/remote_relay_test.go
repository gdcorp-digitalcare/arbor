package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	arbor "github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/daemontest"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/tooltest"
	"github.com/loaapp/arbor/usecase"
)

// The operations of a workspace on a host, through an agent's ws_ tools: a
// scripted model calls them one after another on a node whose workspace is
// on a stand-in daemon, and what it was handed back is what each test reads.

// relayStep is one ws_ tool call of the script.
type relayStep struct {
	tool string
	args map[string]any
}

func step(tool string, args map[string]any) relayStep { return relayStep{tool, args} }

type relayWorld struct {
	n     *arbortest.Node
	d     *daemontest.Daemon
	prov  *provision.Memory
	ses   domain.Session
	cust  arbortest.Caller
	app   string
	steps []relayStep
	mu    sync.Mutex
	reqs  []model.Request
}

type relayConfig struct {
	d        daemontest.Config
	settings string // the coding section
	opts     []arbortest.Option
}

// newRelayWorld is a node whose agent opens a workspace on a host and runs
// the steps in order. The host is ready when it returns and the first step has
// been queued.
func newRelayWorld(t *testing.T, cfg relayConfig, steps ...relayStep) *relayWorld {
	t.Helper()
	tooltest.Path(t, tooltest.Git)
	w := &relayWorld{steps: steps}
	clock := memory.NewClock(storetest.T0)
	w.prov = provision.NewMemory(clock)
	w.prov.RouteTo(func(provision.HostRef) string { return w.d.URL() })
	hosts := arbor.WithCodingHosts(arbor.CodingHosts{
		Provisioners:      map[string]provision.Provisioner{provision.MemoryBackend: w.prov},
		ProvisionDeadline: time.Hour,
		HostToken: func(context.Context, string, int) (string, string, error) {
			return hostToken, tokenHash(hostToken), nil
		},
	})
	// the process variables a section may read (--env-refs): heldSettings's repository auth
	envRefs := arbortest.WithConfig(func(c *arbor.Config) { c.EnvRefs = "RWS_GIT_TOKEN" })
	opts := append([]arbortest.Option{arbortest.WithArborOptions(hosts), arbortest.WithResponder(w.respond), envRefs}, cfg.opts...)
	w.n = arbortest.New(t, opts...)
	cfg.d.Token, cfg.d.Clock = hostToken, w.n.Clock // the daemon judges a credential's end by the node's clock
	w.d = daemontest.New(t, cfg.d)
	w.app = w.n.Publish(fstest.MapFS{"app.ts": {Data: []byte(actorApp)}})
	section := cfg.settings
	if section == "" {
		section = `{"repo":{"app":{"url":"https://git.example.test/app.git"}}}`
	}
	w.n.PutSettings(domain.AppSettings{App: w.app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(coding.Name, onTheMemoryBackend(t, section)))
	w.cust = w.n.Identity("cust", domain.AudienceCustomer)
	ses := w.n.OpenAs(w.cust, w.app, nil)
	w.ses = ses.Session
	w.n.Say(ses.Session.ID, "fixer", "look around", w.cust)
	return w
}

func (w *relayWorld) respond(req model.Request) scripted.Reply {
	w.mu.Lock()
	w.reqs = append(w.reqs, req)
	w.mu.Unlock()
	if !scripted.CalledSinceUser(req, "spawn") {
		return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
	}
	done := wsCalls(req)
	if len(done) < len(w.steps) {
		s := w.steps[len(done)]
		return scripted.Calls(scripted.Call{Name: s.tool, Args: s.args})
	}
	return scripted.Text("done")
}

// wsCalls are the ids of the ws_ calls a request carries, in order.
func wsCalls(req model.Request) []string {
	var ids []string
	seen := map[string]bool{}
	for _, it := range req.Items {
		if it.Kind() == domain.ItemFunctionCall && strings.HasPrefix(it.Name, "ws_") && !seen[it.CallID] {
			seen[it.CallID] = true
			ids = append(ids, it.CallID)
		}
	}
	return ids
}

// ready makes the host ready once the first call is queued.
func (w *relayWorld) ready(t *testing.T) {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if strings.Contains(a.DefinitionURN, ":workspace:") && strings.Contains(string(domain.ShownOf(a.Projection)["arbor.coding.workspace"]), `"waiting":1`) {
				return true
			}
		}
		return false
	})
	ctx := context.Background()
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
	w.d.Control().Advance()
	w.d.Control().Advance()
	w.n.Clock.Advance(10 * time.Second)
	require.NoError(t, w.n.App.Coding.Reconcile(ctx))
}

// outputs waits for every step to be answered and returns the answers in order.
func (w *relayWorld) outputs(t *testing.T) []string {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool { return len(w.answers()) >= len(w.steps) })
	w.n.WaitQuiet(w.ses.ID)
	return w.answers()
}

func (w *relayWorld) answers() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var order []string
	out := map[string]string{}
	for _, req := range w.reqs {
		for _, id := range wsCalls(req) {
			if _, seen := out[id]; !seen {
				out[id] = ""
				order = append(order, id)
			}
		}
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult {
				if _, ok := out[it.CallID]; ok {
					out[it.CallID] = it.OutputText()
				}
			}
		}
	}
	var res []string
	for _, id := range order {
		if out[id] == "" {
			break
		}
		res = append(res, out[id])
	}
	return res
}

// run is a world that has run its steps.
func runRelay(t *testing.T, cfg relayConfig, steps ...relayStep) (*relayWorld, []string) {
	t.Helper()
	w := newRelayWorld(t, cfg, steps...)
	w.ready(t)
	return w, w.outputs(t)
}

func TestARemoteWorkspaceReadsWritesAndEditsFiles(t *testing.T) {
	w, out := runRelay(t, relayConfig{},
		step("ws_read", map[string]any{"path": "calc.go"}),
		step("ws_edit", map[string]any{"path": "calc.go", "old_string": "a - b", "new_string": "a + b"}),
		step("ws_write", map[string]any{"path": "notes/one.txt", "content": "one\n"}),
		step("ws_list", map[string]any{}),
		step("ws_glob", map[string]any{"pattern": "**/*.txt"}),
		step("ws_grep", map[string]any{"pattern": "a \\+ b", "mode": "content"}),
		step("ws_outline", map[string]any{"path": "calc.go"}),
		step("ws_status", map[string]any{}),
		step("ws_diff", map[string]any{}),
	)
	require.Len(t, out, 9)
	assert.Contains(t, out[0], "func Add")
	assert.Contains(t, out[1], "a + b")
	assert.Contains(t, out[3], "calc.go")
	assert.Contains(t, out[4], "one.txt")
	assert.Contains(t, out[5], "calc.go")
	assert.Contains(t, out[6], "Add")
	assert.Contains(t, out[7], "calc.go")
	assert.Contains(t, out[8], "a + b")
	for i, o := range out {
		assert.NotContains(t, o, "internal.", "step %d: %s", i, o)
	}
	assert.Equal(t, "package calc\n\nfunc Add(a, b int) int { return a + b }\n", readFile(t, w.d.Root(), "calc.go"))
}

func TestARemoteWorkspacePatchesCommitsAndLogs(t *testing.T) {
	patch := "*** Begin Patch\n*** Add File: hello.txt\n+hello\n*** End Patch"
	w, out := runRelay(t, relayConfig{settings: `{"repo":{"app":{"url":"https://git.example.test/app.git"}},"tool":{"patch":{"enabled":true}}}`},
		step("ws_patch", map[string]any{"patch": patch}),
		step("ws_commit", map[string]any{"message": "add hello"}),
		step("ws_log", map[string]any{}),
		step("ws_status", map[string]any{}),
	)
	require.Len(t, out, 4)
	assert.Contains(t, out[0], "hello.txt")
	assert.Contains(t, out[1], "committed")
	assert.Contains(t, out[2], "add hello")
	assert.Contains(t, out[3], "clean")
	assert.Contains(t, w.d.Git("log", "-1", "--format=%s"), "add hello")
	rows, err := w.n.App.Coding.Store().List(context.Background(), w.ses.ID)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, strings.TrimSpace(w.d.Git("rev-parse", "HEAD")), rows[0].Head, "the row follows the head the host's commit made")
}

func TestARemoteWorkspaceRunsAShell(t *testing.T) {
	_, out := runRelay(t, relayConfig{},
		step("ws_shell", map[string]any{"command": "echo hello from the host; exit 0"}),
	)
	require.Len(t, out, 1)
	assert.Contains(t, out[0], "hello from the host")
}

func readFile(t *testing.T, root, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, name))
	require.NoError(t, err)
	return string(b)
}

// approve answers the held call of the tool once it is waiting for a person: the customer decides.
func (w *relayWorld) approve(t *testing.T, tool string, yes bool) string {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(r usecase.ReadLedgerResult) bool {
		for _, e := range r.Entries {
			var p struct {
				Reason string `json:"reason"`
			}
			if e.Entry == "outbox" && e.Kind == domain.OutboxCallWaiting && json.Unmarshal(e.Payload, &p) == nil && p.Reason == string(domain.HoldApproval) {
				return true
			}
		}
		return false
	})
	code, body := arbortest.HTTPGet(t, w.n, "/v1/apps/"+w.app+"/sessions/"+w.ses.ID+"/calls", w.cust.Token)
	require.Equal(t, http.StatusOK, code, body)
	var calls struct {
		Calls []struct {
			AgentID string `json:"agent_id"`
			CallID  string `json:"call_id"`
			Tool    string `json:"tool"`
			Reason  string `json:"reason"`
			Prompt  string `json:"prompt"`
		} `json:"calls"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &calls))
	for _, c := range calls.Calls {
		if c.Tool == tool && c.Reason == string(domain.HoldApproval) {
			posted := arbortest.HTTPPost(t, w.n, "/v1/apps/"+w.app+"/sessions/"+w.ses.ID+"/agents/"+c.AgentID+"/calls/"+c.CallID, fmt.Sprintf(`{"approved":%v}`, yes), w.cust.Token)
			require.Equal(t, http.StatusAccepted, posted.Code, posted.Body)
			return body
		}
	}
	t.Fatalf("no %s waits for an approval: %s", tool, body)
	return ""
}

const heldSettings = `{"repo":{"app":{"url":"https://git.example.test/app.git","auth":"${RWS_GIT_TOKEN}"}},"approve":["echo held*"]}`

// A command the rules hold waits for a person on the node: nothing is sent to the host before the
// answer, and a refusal sends nothing at all.
func TestAHeldShellCommandWaitsForAPersonBeforeItIsSentToTheHost(t *testing.T) {
	t.Setenv("RWS_GIT_TOKEN", daemontest.MadeUpGitToken)
	for _, yes := range []bool{true, false} {
		t.Run(fmt.Sprintf("approved=%v", yes), func(t *testing.T) {
			// the first call makes the workspace's row exist, which the agent's hold reads the rules from: without
			// it an agent's first ws_shell can reach the workspace before its row, and is then not held (a race
			// of the workspace's open that local workspaces have too; the engine's second judgement refuses it)
			w := newRelayWorld(t, relayConfig{settings: heldSettings}, step("ws_status", nil), step("ws_shell", map[string]any{"command": "echo held one"}))
			w.ready(t)
			w.approve(t, "ws_shell", yes)
			out := w.outputs(t)
			require.Len(t, out, 2)
			if yes {
				assert.Contains(t, out[1], "held one")
				assert.Equal(t, 1, count(toolCalls(w.d), "shell"))
			} else {
				assert.NotContains(t, out[1], "held one")
				assert.Zero(t, count(toolCalls(w.d), "shell"), "the host was never sent it: %v", toolCalls(w.d))
			}
		})
	}
}

// A push is approved by a person who is told the branch and the commit and no path; once approved it is
// sent with the credential the node resolved, and the token is in nothing the agent, the record or the
// model saw.
func TestAPushThroughTheAgentsToolsIsApprovedThenSentWithTheCredential(t *testing.T) {
	t.Setenv("RWS_GIT_TOKEN", daemontest.MadeUpGitToken)
	w := newRelayWorld(t, relayConfig{settings: heldSettings},
		step("ws_write", map[string]any{"path": "plans/secret-plans.txt", "content": "x\n"}),
		step("ws_commit", map[string]any{"message": "plans"}),
		step("ws_push", map[string]any{}),
	)
	w.ready(t)
	body := w.approve(t, "ws_push", true)
	assert.Contains(t, body, "does not say what the push sends")
	assert.NotContains(t, body, "secret-plans.txt", "the prompt names no path")
	out := w.outputs(t)
	require.Len(t, out, 3)
	assert.Contains(t, out[2], "pushed")

	branch := strings.TrimSpace(w.d.RemoteGit("branch", "--list", "arbor/*"))
	require.NotEmpty(t, branch)
	assert.Contains(t, w.d.RemoteGit("show", strings.TrimPrefix(branch, "* ")+":plans/secret-plans.txt"), "x")

	r := w.n.WaitQuiet(w.ses.ID)
	assert.NotContains(t, arbortest.Dump(r), daemontest.MadeUpGitToken, "the record")
	for _, o := range out {
		assert.NotContains(t, o, daemontest.MadeUpGitToken)
	}
	for _, req := range w.requests() {
		assert.NotContains(t, fmt.Sprint(req), daemontest.MadeUpGitToken, "what the model was handed")
	}

	// no span and no log the node recorded carries the credential or a call's _meta
	store := w.n.App.Telemetry.Store()
	require.NotNil(t, store)
	spans, logs := store.Spans(telemetry.Query{}), store.Logs(telemetry.Query{})
	require.NotEmpty(t, spans)
	for _, sp := range spans {
		seen := fmt.Sprint(sp.Name, sp.StatusMessage, sp.Attributes)
		assert.NotContains(t, seen, daemontest.MadeUpGitToken, "span %s", sp.Name)
		assert.NotContains(t, seen, "run.loa.workspace/credential", "span %s", sp.Name)
	}
	for _, l := range logs {
		seen := fmt.Sprint(l.Body, l.Attributes)
		assert.NotContains(t, seen, daemontest.MadeUpGitToken)
		assert.NotContains(t, seen, "run.loa.workspace/credential")
	}
}

func (w *relayWorld) requests() []model.Request {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]model.Request(nil), w.reqs...)
}

// What an agent reads when the host cannot do what a local workspace can.
func TestWhatARemoteWorkspaceCannotDoIsSaidInTheAgentsWords(t *testing.T) {
	big := strings.Repeat("0123456789abcdef", 4096+16) // past 64 KiB
	w := newRelayWorld(t, relayConfig{},
		step("ws_write", map[string]any{"path": "big.txt", "content": big}),
		step("ws_read", map[string]any{"path": "blob.bin"}),
		step("ws_read", map[string]any{"path": "pic.png"}),
		step("ws_read", map[string]any{"path": "calc.go"}),
		step("ws_write", map[string]any{"path": "calc.go", "content": "package calc\n"}),
	)
	w.ready(t)
	// the files the host holds that a read refuses or shows as an image
	require.NoError(t, os.WriteFile(filepath.Join(w.d.Root(), "blob.bin"), []byte{0, 1, 2, 0, 255, 254, 0, 0, 1}, 0o644))
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x02\x00\x00\x00\x90wS\xde\x00\x00\x00\x0cIDATx\x9cc\xf8\xff\xff?\x00\x05\xfe\x02\xfe\xdc\xccY\xe7\x00\x00\x00\x00IEND\xaeB`\x82")
	require.NoError(t, os.WriteFile(filepath.Join(w.d.Root(), "pic.png"), png, 0o644))
	out := w.outputs(t)
	require.Len(t, out, 5)
	assert.Contains(t, out[0], "req.too_large")
	assert.Contains(t, out[0], "65536", "the write limit is said with its number")
	assert.Contains(t, out[0], "ws_edit", "and the tool that adds the rest is the agent's")
	assert.Contains(t, out[1], "binary file")
	assert.Contains(t, out[1], "ws_shell")
	assert.Contains(t, out[2], "image")
	assert.Contains(t, out[2], "ws_shell")
	assert.Contains(t, out[3], "func Add", "a text file is read")
	assert.Contains(t, out[4], "wrote calc.go", "and one the agent read is overwritten")
}
