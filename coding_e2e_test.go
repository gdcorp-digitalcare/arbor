package arbor_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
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
	codingmod "github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"

	"github.com/loaapp/arbor/tooltest"
)

// codingGitBin is the node's git, or the test is skipped.
func codingGitBin(t *testing.T) string {
	t.Helper()
	return tooltest.Path(t, tooltest.Git)
}

// codingGit runs the test's own git (setup and checks).
func codingGit(t *testing.T, cwd string, args ...string) string {
	t.Helper()
	cmd := exec.Command(codingGitBin(t), args...)
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + cwd, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t"}
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

// codingRemote is a bare repository whose main holds a broken Add.
func codingRemote(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	remote := filepath.Join(root, "app.git")
	codingGit(t, root, "init", "--bare", "-b", "main", remote)
	seed := filepath.Join(root, "seed")
	codingGit(t, root, "clone", remote, seed)
	require.NoError(t, os.WriteFile(filepath.Join(seed, "calc.go"), []byte("package calc\n\n// Add sums two numbers.\nfunc Add(a, b int) int { return a - b }\n"), 0o644))
	codingGit(t, seed, "add", "-A")
	codingGit(t, seed, "commit", "-m", "seed")
	codingGit(t, seed, "push", "origin", "HEAD:main")
	return remote
}

const codingApp = `
import { agent, bundle, workspace } from '@arbor/sdk';

const fixer = agent('fixer', { instructions: 'You fix failing tests in the repository app.' })
  .subagents(workspace);

export default bundle({ app: 'coding-e2e', roots: [fixer], session: { exposed: [fixer] }, uses: { coding: {} } });
`

func codingNode(t *testing.T, respond scripted.Responder) (*arbortest.Node, string, string) {
	t.Helper()
	codingGitBin(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	n := arbortest.New(t, arbortest.WithResponder(respond), arbortest.WithConfig(func(c *arbor.Config) { c.CodingHome = home }))
	remote := codingRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(codingApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	return n, app, remote
}

// toolOutputs are the outputs the agent's model was handed, by tool.
func toolOutputs(reqs []model.Request) map[string][]string {
	names := map[string]string{}
	out := map[string][]string{}
	for _, req := range reqs {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCall {
				names[it.CallID] = it.Name
			}
		}
	}
	seen := map[string]bool{}
	for _, req := range reqs {
		for _, it := range req.Items {
			if it.Kind() == domain.ItemFunctionCallResult && !seen[it.CallID] {
				seen[it.CallID] = true
				out[names[it.CallID]] = append(out[names[it.CallID]], it.OutputText())
			}
		}
	}
	return out
}

// An agent's tool call reaches its workspace as a message and comes back
// as the call's result: the model spawns a workspace on the alias, asks
// its status, and reads the answer, which the workspace's own ledger
// records.
func TestCodingToolRoundTrip(t *testing.T) {
	n, app, _ := codingNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_status"):
			return scripted.Calls(scripted.Call{Name: "ws_status", Args: map[string]any{}})
		}
		return scripted.Text("status read")
	})
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "what is the state of the repository?", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	assert.Equal(t, []string{"status read"}, arbortest.Replies(r, root))

	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs["ws_status"], 1, arbortest.Dump(r))
	var status struct {
		Text   string `json:"text"`
		Branch string `json:"branch"`
	}
	require.NoError(t, json.Unmarshal([]byte(outs["ws_status"][0]), &status), outs["ws_status"][0])
	assert.Contains(t, status.Text, "the tree is clean")
	assert.True(t, strings.HasPrefix(status.Branch, "arbor/"), status.Branch)
	assert.True(t, strings.HasSuffix(status.Branch, "/repo"), status.Branch)

	// the workspace's projection shows the repository
	var ws domain.Agent
	for _, a := range r.Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") {
			ws = a
		}
	}
	require.NotEmpty(t, ws.ID, arbortest.Dump(r))
	shown := domain.ShownOf(ws.Projection)
	require.Contains(t, shown, "arbor.coding.workspace")
	assert.Contains(t, string(shown["arbor.coding.workspace"]), `"repo":"app"`)
	assert.True(t, arbortest.HasOutboxKind(r, ws.ID, "coding.open"), arbortest.Dump(r))
}

// codingShellNode is a coding node whose environment runs commands with no
// sandbox (the node lists none; the strategies have their own tests).
func codingShellNode(t *testing.T, respond scripted.Responder, opts ...arbortest.Option) (*arbortest.Node, string) {
	t.Helper()
	codingGitBin(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	// the workspace's processes end on the machine's own time, which only a tick of the wall notices
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(respond), arbortest.WithRealCodingTick(), arbortest.WithConfig(func(c *arbor.Config) {
		c.CodingHome, c.CodingSandbox = home, []string{"none"}
	})}, opts...)...)
	remote := codingRemote(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(codingApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer)}}}.
		WithSection(codingmod.Name, json.RawMessage(`{"sandbox":"none","repo":{"app":{"url":`+strconv.Quote(remote)+`}}}`)))
	return n, app
}

// A background process and the held wait end to end: the model starts a
// command in the background (answered at once with its id), waits until it
// exits (the call held while the workspace's watcher waits), and reads the
// exit code once the process ends; the workspace's projection shows the
// process, its ledger the coding.process facts.
func TestCodingABackgroundProcessAndTheHeldWait(t *testing.T) {
	heldWaitRun(t, false)
}

// The order a loaded runner produced (docs/flakes.md, 2026-11-15), forced: the
// workspace's notice step answers the held call while it runs (the answer is
// a recorded call of the step, posted at once) and commits its shown state
// when its turn ends (a step after the answer's), so the root can reply before
// the workspace's state shows the exit. The store holds the workspace's closing
// commit until the root's reply is in the ledger.
func TestCodingTheHeldWaitIsAnsweredBeforeTheWorkspaceShowsTheExit(t *testing.T) {
	heldWaitRun(t, true)
}

// stepHold is the kernel's store with the closing commit of one actor's turns
// held, once armed and the turn has answered a call, until the gate opens. A workspace's notice turn commits
// three steps: the process call (the exit, the answered waits), the answer
// call (posted to the asking agent as the step runs) and the turn's end,
// which commits the shown state (sdk/src/workspace.ts: notice).
type stepHold struct {
	domain.CoordinationStore
	actor    atomic.Value // string: the held actor's id, set when the hold is armed
	answered atomic.Bool  // the actor's turn has committed its answer call
	gate     chan struct{}
	once     sync.Once
}

func (s *stepHold) CommitStep(ctx context.Context, cm domain.StepCommit, now time.Time) error {
	if a, _ := s.actor.Load().(string); a != "" && cm.AgentID == a {
		if strings.Contains(string(cm.Out.Recorded), `"name":"coding.answer"`) {
			s.answered.Store(true)
		}
	}
	// the turn that answered ends in the commit held: a notice turn that
	// answered nothing commits as it goes
	if a, _ := s.actor.Load().(string); a != "" && cm.AgentID == a && cm.Out.Done && s.answered.Load() {
		select {
		case <-s.gate:
		case <-ctx.Done():
		}
	}
	return s.CoordinationStore.CommitStep(ctx, cm, now)
}

func (s *stepHold) open() { s.once.Do(func() { close(s.gate) }) }

// workspaceShown is the workspace actor's shown record in a ledger read.
func workspaceShown(r usecase.ReadLedgerResult) (domain.Agent, string) {
	for _, a := range r.Agents {
		if strings.Contains(a.DefinitionURN, ":workspace:") {
			return a, string(domain.ShownOf(a.Projection)["arbor.coding.workspace"])
		}
	}
	return domain.Agent{}, ""
}

// heldWaitRun is the held wait's story; forced holds the workspace's commit
// of the notice step until the root's reply is in the ledger.
func heldWaitRun(t *testing.T, forced bool) {
	var hold *stepHold
	var opts []arbortest.Option
	if forced {
		hold = &stepHold{CoordinationStore: memory.NewCoordinationStore(), gate: make(chan struct{})}
		t.Cleanup(hold.open)
		opts = append(opts, arbortest.WithArborOptions(arbor.WithStores(hold, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil)))
	}
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_shell"):
			return scripted.Calls(scripted.Call{Name: "ws_shell", Args: map[string]any{"command": "echo building; while [ ! -e go ]; do sleep 0.05; done; echo done; exit 3", "background": true}})
		case !scripted.CalledSinceUser(req, "ws_process"):
			return scripted.Calls(scripted.Call{Name: "ws_process", Args: map[string]any{"action": "wait", "id": "p1", "until": "exit"}})
		}
		return scripted.Text("the build ended")
	}, opts...)
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "build it", cust)

	// the wait is held: find the clone and let the process end
	var clone, wsActor string
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		ws, err := n.App.Coding.Store().List(t.Context(), ses.Session.ID)
		require.NoError(t, err)
		if len(ws) == 0 {
			return false
		}
		rows, err := n.App.Coding.Processes(t.Context(), ws[0].Actor)
		require.NoError(t, err)
		waits, err := n.App.Coding.WaitStore().ListWaits(t.Context(), ws[0].Actor)
		require.NoError(t, err)
		if len(rows) == 1 && len(waits) == 1 {
			clone, wsActor = ws[0].Clone, ws[0].Actor
			return true
		}
		return false
	})
	if forced {
		hold.actor.Store(wsActor)
	}
	require.NoError(t, os.WriteFile(filepath.Join(clone, "go"), nil, 0o644))
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	assert.Equal(t, []string{"the build ended"}, arbortest.Replies(r, root))
	if forced {
		// the answer is in, the workspace's step is not: its state still shows the run
		_, shown := workspaceShown(r)
		assert.Contains(t, shown, `"state":"running"`)
		hold.open()
	}
	// the workspace's own step commits the exit it answered with, a step of its
	// own after the root's reply may be in: wait for what is asserted on
	r = n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool {
		_, shown := workspaceShown(r)
		return strings.Contains(shown, `"state":"exited"`)
	})

	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs["ws_shell"], 1, arbortest.Dump(r))
	assert.Contains(t, outs["ws_shell"][0], `"process":"p1"`)
	require.Len(t, outs["ws_process"], 1, arbortest.Dump(r))
	var waited struct {
		Exit int    `json:"exit"`
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal([]byte(outs["ws_process"][0]), &waited), outs["ws_process"][0])
	assert.Equal(t, 3, waited.Exit)

	ws, shown := workspaceShown(r)
	assert.Contains(t, shown, `"id":"p1"`)
	assert.Contains(t, shown, `"state":"exited"`)
	assert.True(t, arbortest.HasOutboxKind(r, ws.ID, "coding.process"), arbortest.Dump(r))
}

// app.guardrails and per_turn_cap apply to the workspace's tools as to any:
// a cap of one ws_shell a turn blocks the second of one response's two, a
// block rule every ws_push.
func TestCodingToolsKeepTheGuardrails(t *testing.T) {
	n, app := codingShellNode(t, func(req model.Request) scripted.Reply {
		switch {
		case !scripted.CalledSinceUser(req, "spawn"):
			return scripted.Calls(scripted.Call{Name: "spawn", Args: map[string]any{"template": "workspace", "task": "app", "name": "repo"}})
		case !scripted.CalledSinceUser(req, "ws_shell"):
			return scripted.Calls(scripted.Call{Name: "ws_shell", Args: map[string]any{"command": "echo one"}}, scripted.Call{Name: "ws_shell", Args: map[string]any{"command": "echo two"}})
		case !scripted.CalledSinceUser(req, "ws_push"):
			return scripted.Calls(scripted.Call{Name: "ws_push", Args: map[string]any{}})
		}
		return scripted.Text("done")
	})
	s, err := n.App.GetAppSettings.Do(domain.WithIdentity(t.Context(), domain.ServiceIdentity("ci")), app)
	require.NoError(t, err)
	s.Guardrails = &domain.GuardrailsConfig{PerTurnCap: map[string]int{"ws_shell": 1},
		Rules: []domain.GuardrailRule{{Match: "ws_push", Action: domain.GuardBlock, Reason: "pushes go through CI here"}}}
	n.PutSettings(s)
	cust := n.Identity("cust", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	root := n.Say(ses.Session.ID, "fixer", "run things", cust)
	r := n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, root)) > 0 })
	outs := toolOutputs(n.Model.Requests())
	require.Len(t, outs["ws_shell"], 2, arbortest.Dump(r))
	joined := strings.Join(outs["ws_shell"], "\n")
	assert.Contains(t, joined, "one")
	assert.Contains(t, joined, "blocked", "the cap of one a turn")
	assert.NotContains(t, joined, "two\\n", "the second never ran")
	require.Len(t, outs["ws_push"], 1)
	assert.Contains(t, outs["ws_push"][0], "pushes go through CI here")
}
