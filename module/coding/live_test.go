package coding_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/gitws"
	"github.com/loaapp/workspace/engine/sandbox"
	"github.com/loaapp/workspace/engine/state"
	statefiles "github.com/loaapp/workspace/engine/state/files"
)

// The engine is one workspace's and keeps no record: the open's row, the
// trees and the engines' lives are the module's (live.go). These are what
// moved to Arbor with the engine's v0.3.0.

// A crash between a tree's placement and its row leaves a tree (and its
// branch) no row records: the next open removes the tree and places it
// again, never adopting what is there, and takes the branch, which holds
// nothing. A branch that holds work (it stands at another commit) is
// refused, saying what to do.
func TestAnOrphanTreeIsPlacedAgainNotAdopted(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	w, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err)

	// the row lost, the tree and its branch left, with a file the tree's own
	require.NoError(t, f.store.Delete(ctx, "p.a1"))
	require.NoError(t, os.WriteFile(filepath.Join(w.Clone, "left-behind.txt"), []byte("not the workspace's\n"), 0o644))
	again, err := f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err)
	assert.Equal(t, w.Clone, again.Clone)
	assert.Equal(t, w.Branch, again.Branch)
	assert.Equal(t, w.Base, again.Base, "placed afresh at the same commit")
	_, err = os.Stat(filepath.Join(again.Clone, "left-behind.txt"))
	assert.True(t, os.IsNotExist(err), "what was there is not adopted")
	_, err = os.Stat(filepath.Join(again.Clone, "calc.go"))
	require.NoError(t, err)
	assert.Equal(t, w.Branch, git(t, again.Clone, "rev-parse", "--abbrev-ref", "HEAD"))
	row, err := f.store.Get(ctx, "p.a1")
	require.NoError(t, err, "the placement is recorded")
	assert.Equal(t, again, row)

	// a tree left whose branch holds a commit: refused, and nothing recorded
	require.NoError(t, os.WriteFile(filepath.Join(again.Clone, "work.txt"), []byte("work\n"), 0o644))
	git(t, again.Clone, "add", "-A")
	git(t, again.Clone, "commit", "-m", "work")
	require.NoError(t, f.store.Delete(ctx, "p.a1"))
	_, err = f.m.Open(ctx, f.ref, "p.a1", coding.OpenInput{Repo: "app", Name: "repo"})
	assert.True(t, domain.HasCode(err, gitws.CodeBranchExists), "%v", err)
	assert.Contains(t, err.Error(), w.Branch)
	assert.Contains(t, err.Error(), "another commit")
	assert.Contains(t, err.Error(), "spawn it with { branch }")
	_, err = f.store.Get(ctx, "p.a1")
	assert.True(t, domain.HasCode(err, coding.CodeWorkspaceNotFound), "a refused open records nothing: %v", err)
}

// Two first operations on a workspace at once construct one engine: the
// second waits for the first's and uses it (a second engine would find the
// state's lock taken and refuse).
func TestTwoFirstOperationsConstructOneEngine(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	// the open's row is made without its engine: the open method's reply makes it
	_, err := f.m.Open(ctx, f.ref, "p.w1", coding.OpenInput{Repo: "app", Name: "repo"})
	require.NoError(t, err)
	var wg sync.WaitGroup
	got := make([]reply, 8)
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i] = call(t, f, "status", nil)
		}()
	}
	wg.Wait()
	for i, r := range got {
		require.Nil(t, r.Error, "call %d: %+v", i, r.Error)
		assert.Contains(t, r.text(t), "arbor/0b5c9e2a/repo")
	}
}

// After its close a workspace answers every operation with the closed
// refusal, and no engine is made for it again: its state is let go.
func TestAnOperationAfterTheCloseIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newGitFixture(t)
	open := call(t, f, "open", map[string]any{"repo": "app", "name": "repo"})
	require.Nil(t, open.Error, "%+v", open.Error)
	require.Nil(t, call(t, f, "status", nil).Error)
	closed := call(t, f, "close", map[string]any{"reason": "done"})
	require.Nil(t, closed.Error, "%+v", closed.Error)
	assert.Equal(t, "coding.close", closed.Fact.Kind)
	for _, op := range []string{"status", "read", "shell", "checkpoint"} {
		r := call(t, f, op, map[string]any{"path": "calc.go", "command": "true"})
		require.NotNil(t, r.Error, op)
		assert.Equal(t, coding.CodeClosed, r.Error.Code, op)
		assert.Contains(t, r.Error.Reason, "its actor ended", op)
	}
	w, err := f.store.Get(ctx, "p.w1")
	require.NoError(t, err)
	st, err := statefiles.Open(w.StateDir)
	require.NoError(t, err, "no engine holds the state any more")
	require.NoError(t, st.Close())
	again := call(t, f, "close", map[string]any{})
	require.Nil(t, again.Error, "a close made again is harmless: %+v", again.Error)
}

// A node that starts again brings back the engine of a workspace whose
// state records a running process: the process is marked lost (the node
// that ran it stopped), the workspace is told at the first watch, and its
// notice answers the agent's call held on it.
func TestARestartMarksTheRunningProcessLostAndAnswersTheWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newShellFixture(t, nil, hosts{})
	ts, n := newTimers(), newNotices()
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: f.m.Sandboxes(), Proxy: f.px, Runtime: shortTemp(t), PATH: "/usr/bin:/bin:/usr/sbin:/sbin",
		After: ts.after, Post: n, Node: "node-1", Actors: &actors{}})
	require.NoError(t, err)
	f.set.s.Sandbox = sandbox.None
	w, err := m.Open(ctx, f.ref, "p.bg", coding.OpenInput{Repo: "app", Name: "bg"})
	require.NoError(t, err)
	assert.Equal(t, "node-1", w.Node, "the row says which node holds the tree")

	// what a node that stopped while a process ran leaves: the state says
	// running, and an agent's call waits on it
	st, err := statefiles.Open(w.StateDir)
	require.NoError(t, err)
	_, _, err = st.CreateProcess(ctx, state.Process{ID: "p1", Command: "npm run dev", State: state.Running, StartedAt: f.clock.Now()})
	require.NoError(t, err)
	require.NoError(t, st.Close())
	require.Equal(t, engine.Peek{Running: true}, engine.PeekRunning(w.StateDir))
	require.NoError(t, f.store.AddWait(ctx, host.Wait{ID: "w1", Actor: "p.bg", Session: f.ref.ID, Process: "p1", Until: engine.UntilExit,
		Agent: "p.a1", Call: "c7", Deadline: f.clock.Now().Add(time.Hour)}))

	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	ts.fire(t, coding.DefaultWatchEvery)
	n.next(t, "p.bg")

	ws := module.ActorScope{Session: f.ref, Actor: "p.bg", Definition: coding.Definition, Kind: domain.DefinitionActor}
	out, err := m.For(ws, nil).Methods()["process"](ctx, module.CallInfo{Session: f.ref, Actor: "p.bg"}, json.RawMessage(`{"action":"notice"}`))
	require.NoError(t, err)
	var r noticeReply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	require.Len(t, r.Answers, 1, string(out))
	assert.Equal(t, "c7", r.Answers[0].CallID)
	var res map[string]any
	require.NoError(t, json.Unmarshal(r.Answers[0].Result, &res))
	assert.Equal(t, engine.ProcessLost, res["state"])
	assert.Equal(t, "process p1 was lost (the node restarted while it ran)", res["text"])
	require.Len(t, r.State.Processes, 1)
	assert.Equal(t, engine.ProcessLost, r.State.Processes[0].State)
	waits, err := f.store.ListWaits(ctx, "p.bg")
	require.NoError(t, err)
	assert.Empty(t, waits, "the answered wait is gone")

	cancel()
	<-done
	assert.Equal(t, engine.Peek{}, engine.PeekRunning(w.StateDir), "the stop left nothing running")
	row, err := f.store.Get(context.Background(), "p.bg")
	require.NoError(t, err)
	assert.Equal(t, coding.StateOpen, row.State, "a stop leaves the row open")
}

// The engine says what it kept and leaves the call that reads it to the
// tool layer: the module names the agent's tool.
func TestTheModuleNamesTheCallThatReadsWhatTheEngineKept(t *testing.T) {
	shell := host.Guide(engine.OpShell, engine.Reply{Result: mustRaw(map[string]any{
		"text": "a\n[exit code 0]\n[the whole output (120000 characters) is kept as 0123456789abcdef0123456789abcdef]\n", "output_ref": "0123456789abcdef0123456789abcdef"})})
	var res map[string]any
	require.NoError(t, json.Unmarshal(shell.Result, &res))
	assert.Equal(t, "a\n[exit code 0]\n[the whole output (120000 characters) is stored: read it with ws_read path=\"artifact:0123456789abcdef0123456789abcdef\"]\n", res["text"])
	assert.Equal(t, "0123456789abcdef0123456789abcdef", res["output_ref"])

	wait := host.Guide(engine.OpProcess, engine.Reply{Result: mustRaw(map[string]any{
		"id": "p2", "state": "exited", "exit": 0, "output_bytes": 42, "text": "process p2 exited with exit code 0; its output is kept (42 bytes)"})})
	require.NoError(t, json.Unmarshal(wait.Result, &res))
	assert.Equal(t, `process p2 exited with exit code 0; its output is kept (42 bytes): read it with ws_process action="output" id="p2"`, res["text"])

	started := host.Guide(engine.OpShell, engine.Reply{Result: mustRaw(map[string]any{
		"text": "booting\n; it runs on: ask whether it is ready with the process operation, {action: \"wait\", id: \"p1\", until: \"listening\" | \"exit\" | \"output\"}"})})
	require.NoError(t, json.Unmarshal(started.Result, &res))
	assert.Equal(t, "booting\n; it runs on: ask whether it is ready with ws_process {action: \"wait\", id: \"p1\", until: \"listening\" | \"exit\" | \"output\"}", res["text"])
	for engineSays, toolSays := range map[string]string{
		"this workspace runs 8 background processes already, its limit of 8: kill one first (the process operation, action kill)": "this workspace runs 8 background processes already, its limit of 8: kill one (ws_process kill) first",
		"name the process: id (the process operation, action list, gives them)":                                                   "name the process: id (from ws_process list)",
		"cwd src does not exist in the workspace; list the directory above it to see what is there":                               "cwd src does not exist in the workspace; check it with ws_list",
	} {
		r := host.Guide(engine.OpProcess, engine.Reply{Error: &engine.ReplyError{Code: "req.invalid", Reason: engineSays}})
		assert.Equal(t, toolSays, r.Error.Reason)
	}

	plain := engine.Reply{Result: mustRaw(map[string]any{"text": "[exit code 0]\n"})}
	assert.Equal(t, plain, host.Guide(engine.OpShell, plain), "nothing kept: unchanged")
}

// listed is the session's workspaces as the module's listing serves them.
func listed(t *testing.T, m *coding.Module, ref module.SessionRef) []coding.WorkspaceJSON {
	t.Helper()
	var route module.Route
	for _, rt := range m.Routes() {
		if rt.Method == http.MethodGet && rt.Path == "/workspaces" {
			route = rt
		}
	}
	require.NotNil(t, route.Handler)
	w := httptest.NewRecorder()
	require.NoError(t, route.Handler(w, httptest.NewRequest(http.MethodGet, "/workspaces", nil), module.Request{Scope: domain.ModuleScope{App: ref.App, Session: ref.ID}}))
	var body struct {
		Items []coding.WorkspaceJSON `json:"items"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Items
}

// A closed workspace's processes are still listed, from what its state
// keeps, until it is pruned: its state goes with its tree.
func TestAClosedWorkspaceListsItsProcessesUntilPruned(t *testing.T) {
	ctx := context.Background()
	f := newProcFixture(t)
	openShell(t, f.shellFixture, "p.bg", sandbox.None)
	id, _ := f.start(t, "echo quick")
	f.n.next(t, "p.bg")
	_, err := f.m.Close(ctx, "p.bg", "done")
	require.NoError(t, err)

	items := listed(t, f.m, f.ref)
	require.Len(t, items, 1)
	assert.Equal(t, coding.StateClosed, items[0].State)
	require.Len(t, items[0].Processes, 1, "the closed workspace's process, from its state")
	p := items[0].Processes[0]
	assert.Equal(t, id, p.ID)
	assert.Equal(t, engine.ProcessExited, p.State)
	require.NotNil(t, p.Exit)
	assert.Zero(t, *p.Exit)

	f.clock.Advance(8 * 24 * time.Hour)
	n, err := f.m.Prune(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	items = listed(t, f.m, f.ref)
	require.Len(t, items, 1)
	assert.Equal(t, coding.StatePruned, items[0].State)
	assert.Empty(t, items[0].Processes, "pruned: its state went with its tree")
}
