package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/module/coding/storetest"
	"github.com/loaapp/workspace/engine"
)

// sendingCall is a tool call's handle that takes staged sends, as the
// loop's does.
type sendingCall struct {
	*domain.ToolCallRecorder
	sends []domain.Send
}

func (c *sendingCall) StageSend(s domain.Send) { c.sends = append(c.sends, s) }

type actors struct{ agents []domain.Agent }

func (a *actors) ListAgents(context.Context, string) ([]domain.Agent, error) { return a.agents, nil }

type answers struct {
	got []domain.AnswerInput
	err error
}

func (a *answers) Answer(_ context.Context, _ module.SessionRef, agent string, in domain.AnswerInput) error {
	if a.err != nil {
		return a.err
	}
	in.CallID = agent + "/" + in.CallID
	a.got = append(a.got, in)
	return nil
}

var listsWorkspace = map[string]json.RawMessage{domain.ModuleSubagents: json.RawMessage(`{"templates":[{"template":"workspace"}]}`)}

func agentScope() module.ActorScope {
	return module.ActorScope{Session: module.SessionRef{ID: "s1", App: "fixer"}, Actor: "s1.a1", Definition: "fixer", Kind: domain.DefinitionAgent, Modules: listsWorkspace}
}

func child(id, name string, status domain.AgentStatus) domain.Agent {
	return domain.Agent{ID: id, Name: name, ParentID: "s1.a1", DefinitionURN: "fixer:workspace:1", Status: status}
}

func newToolFixture(t *testing.T, kids ...domain.Agent) (*coding.Module, *actors) {
	t.Helper()
	f := newFixture(t)
	acts := &actors{agents: kids}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Actors: acts})
	require.NoError(t, err)
	return m, acts
}

func toolByName(t *testing.T, tools []module.Tool, name string) module.Tool {
	t.Helper()
	for _, x := range tools {
		if x.Name == name {
			return x
		}
	}
	t.Fatalf("no tool %s", name)
	return module.Tool{}
}

func TestAnAgentThatListsTheWorkspaceGetsTheTools(t *testing.T) {
	m, _ := newToolFixture(t)
	tools := m.For(agentScope(), nil).Tools()
	var names []string
	for _, x := range tools {
		names = append(names, x.Name)
		var schema struct {
			Properties map[string]json.RawMessage `json:"properties"`
		}
		require.NoError(t, json.Unmarshal(x.Parameters, &schema), x.Name)
		assert.Contains(t, schema.Properties, "workspace", x.Name)
		assert.NotEmpty(t, x.Description)
	}
	sort.Strings(names)
	assert.Equal(t, []string{"ws_checkout", "ws_commit", "ws_diff", "ws_edit", "ws_glob", "ws_grep", "ws_list", "ws_log", "ws_outline", "ws_process", "ws_push", "ws_read", "ws_shell", "ws_status", "ws_write"}, names)
	assert.True(t, toolByName(t, tools, "ws_outline").Annotations.ReadOnly)
	assert.True(t, toolByName(t, tools, "ws_read").Annotations.ReadOnly)
	assert.False(t, toolByName(t, tools, "ws_edit").Annotations.ReadOnly)
	assert.Contains(t, toolByName(t, tools, "ws_grep").Description, "RE2")

	other := agentScope()
	other.Modules = nil
	assert.Empty(t, m.For(other, nil).Tools(), "an agent that lists no workspace gets none")
	assert.Nil(t, m.For(agentScope(), nil).Methods(), "an agent has no methods: it sends to its workspace")
	ws := module.ActorScope{Session: agentScope().Session, Actor: "s1.w1", Definition: coding.Definition, Kind: domain.DefinitionActor}
	assert.Contains(t, m.For(ws, nil).Methods(), "edit", "the workspace has the methods")
	assert.Empty(t, m.For(ws, nil).Tools())
}

// Every tool the module gives is recorded: a workspace's effects are outside
// the session, so a fork answers its calls from the origin's record and never
// sends them to a fresh workspace.
func TestEveryToolTheModuleGivesIsRecorded(t *testing.T) {
	m, _ := newToolFixture(t)
	tools := m.For(agentScope(), nil).Tools()
	require.NotEmpty(t, tools)
	for _, x := range tools {
		assert.True(t, x.Recorded, x.Name)
	}
}

// ws_push is the one destructive tool: a push reaches the outside world, so
// a live fork refuses it unless an intercept row names it.
func TestOnlyThePushIsDestructive(t *testing.T) {
	m, _ := newToolFixture(t)
	for _, x := range m.For(agentScope(), nil).Tools() {
		assert.Equal(t, x.Name == "ws_push", x.Annotations.Destructive, x.Name)
	}
}

// A tool's call stages the operation's send to the workspace, with the
// call's id and the agent and no token, and holds itself correlated to the
// workspace it sent to.
func TestAToolCallSendsToTheWorkspaceAndHolds(t *testing.T) {
	ctx := context.Background()
	m, _ := newToolFixture(t, child("s1.w1", "repo", domain.AgentRunning), child("s1.w0", "old", domain.AgentClosed))
	tool := toolByName(t, m.For(agentScope(), nil).Tools(), "ws_edit")
	h := &sendingCall{ToolCallRecorder: domain.NewToolCallRecorder("call-7")}
	_, err := tool.Call(ctx, module.CallInfo{CallID: "call-7", Session: agentScope().Session, Actor: "s1.a1", Handle: h},
		json.RawMessage(`{"path":"calc.go","old_string":"a - b","new_string":"a + b"}`))
	hold, ok := domain.AsHold(err)
	require.True(t, ok, "%v", err)
	assert.Equal(t, domain.HoldExternal, hold.Reason)
	assert.Equal(t, "s1.w1", hold.Correlation, "the hold names the workspace asked")
	assert.Empty(t, h.Token(), "no completion token is drawn")
	assert.Equal(t, coding.OpTimeout, hold.Timeout)
	require.Len(t, h.sends, 1)
	s := h.sends[0]
	assert.Equal(t, domain.ActorAddress("s1.w1"), s.To, "the one open workspace")
	assert.Equal(t, "edit", s.Type)
	assert.JSONEq(t, `{"path":"calc.go","old_string":"a - b","new_string":"a + b","call":{"id":"call-7","agent":"s1.a1"}}`, string(s.Body))
}

func TestToolsNameTheirWorkspace(t *testing.T) {
	ctx := context.Background()
	m, acts := newToolFixture(t)
	call := func(args string) (*sendingCall, error) {
		h := &sendingCall{ToolCallRecorder: domain.NewToolCallRecorder("c")}
		_, err := toolByName(t, m.For(agentScope(), nil).Tools(), "ws_status").Call(ctx,
			module.CallInfo{CallID: "c", Session: agentScope().Session, Actor: "s1.a1", Handle: h}, json.RawMessage(args))
		return h, err
	}
	_, err := call(`{}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no workspace is open", "the error says how to open one")
	assert.Contains(t, err.Error(), "template workspace")

	acts.agents = []domain.Agent{child("s1.w1", "api", domain.AgentRunning), child("s1.w2", "web", domain.AgentRunning)}
	_, err = call(`{}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "api, web")
	h, err := call(`{"workspace":"web"}`)
	_, held := domain.AsHold(err)
	require.True(t, held, "%v", err)
	assert.Equal(t, domain.ActorAddress("s1.w2"), h.sends[0].To)
	assert.JSONEq(t, `{"call":{"id":"c","agent":"s1.a1"}}`, string(h.sends[0].Body), "the workspace argument is not the operation's")
	_, err = call(`{"workspace":"nope"}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"nope"`)

	acts.agents = append(acts.agents, domain.Agent{ID: "s1.x", Name: "x", ParentID: "s1.other", DefinitionURN: "fixer:workspace:1", Status: domain.AgentRunning},
		domain.Agent{ID: "s1.y", Name: "y", ParentID: "s1.a1", DefinitionURN: "fixer:helper:1", Status: domain.AgentRunning})
	_, err = call(`{"workspace":"x"}`)
	assert.Error(t, err, "another agent's workspace is not this agent's")
	_, err = call(`{"workspace":"y"}`)
	assert.Error(t, err, "a child that is no workspace")
}

// A push asks a person first; the approved call sends. On an opened
// workspace: since Arbor's push guard fails closed (push_guard.go), a
// workspace with no row is refused before any approval.
func TestPushNeedsApproval(t *testing.T) {
	f := newPushFixture(t)
	f.workspaceCommit(t, "one.txt")
	hold, h, err := f.pushAs(t, "p", `{}`, "")
	require.NoError(t, err)
	require.NotNil(t, hold)
	assert.Equal(t, domain.HoldApproval, hold.Reason)
	assert.Contains(t, hold.Prompt, "repo")
	assert.Empty(t, h.sends, "nothing is sent before the approval")

	hold, h, err = f.pushAs(t, "p", `{}`, "ops")
	require.NoError(t, err)
	require.NotNil(t, hold)
	assert.Equal(t, domain.HoldExternal, hold.Reason)
	require.Len(t, h.sends, 1)
	assert.Equal(t, "push", h.sends[0].Type)
}

func TestContextNamesTheRepositories(t *testing.T) {
	f := newGitFixture(t)
	f.set.s.Workspace = &coding.WorkspaceSection{Local: "/x"}
	text, err := f.m.For(agentScope(), nil).Context(context.Background())
	require.NoError(t, err)
	assert.Contains(t, text, "Repositories: app.")
	assert.Contains(t, text, "the task local")
	other := agentScope()
	other.Modules = nil
	text, err = f.m.For(other, nil).Context(context.Background())
	require.NoError(t, err)
	assert.Empty(t, text)
}

// ---- the methods, end to end on a real clone ----------------------------------------------------

type reply struct {
	Result map[string]json.RawMessage `json:"result"`
	Error  *engine.ReplyError         `json:"error"`
	Fact   *struct {
		Kind string                     `json:"kind"`
		Body map[string]json.RawMessage `json:"body"`
	} `json:"fact"`
	Facts []struct {
		Kind string                     `json:"kind"`
		Body map[string]json.RawMessage `json:"body"`
	} `json:"facts"`
	State engine.StateDelta `json:"state"`
}

func (r reply) text(t *testing.T) string {
	t.Helper()
	var s string
	require.NoError(t, json.Unmarshal(r.Result["text"], &s))
	return s
}

var callIDs atomic.Int64

func call(t *testing.T, f *gitFixture, method string, args any) reply {
	t.Helper()
	ws := module.ActorScope{Session: f.ref, Actor: "p.w1", Definition: coding.Definition, Kind: domain.DefinitionActor}
	raw, _ := json.Marshal(args)
	// each call its own id, as each recorded call has (a provider answers a repeated id with its first answer)
	out, err := f.m.For(ws, nil).Methods()[method](context.Background(), module.CallInfo{CallID: fmt.Sprintf("x%d", callIDs.Add(1)), Session: f.ref, Actor: "p.w1"}, raw)
	require.NoError(t, err, method)
	var r reply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

func TestTheOperationsOnAClone(t *testing.T) {
	f := newGitFixture(t)
	open := call(t, f, "open", map[string]any{"repo": "app", "name": "repo"})
	require.Nil(t, open.Error)
	assert.Equal(t, "coding.open", open.Fact.Kind)
	assert.Equal(t, "arbor/0b5c9e2a/repo", open.State.Branch)
	base := open.State.Head

	// the grep finds the function, the read shows it and its hash
	grep := call(t, f, "grep", map[string]any{"pattern": `func Add`, "mode": "content"})
	require.Nil(t, grep.Error)
	assert.Contains(t, grep.text(t), "calc.go:3:")
	read := call(t, f, "read", map[string]any{"path": "calc.go"})
	require.Nil(t, read.Error)
	assert.Contains(t, read.text(t), "3: func Add(a, b int) int { return a - b }")
	hash := read.State.Shown["calc.go"]
	require.NotEmpty(t, hash)
	assert.Equal(t, "coding.read", read.Fact.Kind)

	// the edit without the hash is refused; with it, it lands
	unread := call(t, f, "edit", map[string]any{"path": "calc.go", "old_string": "a - b", "new_string": "a + b"})
	require.NotNil(t, unread.Error)
	assert.Equal(t, "conflict.unread_overwrite", unread.Error.Code)
	edit := call(t, f, "edit", map[string]any{"path": "calc.go", "old_string": "a - b", "new_string": "a + b", "shown": hash})
	require.Nil(t, edit.Error, "%+v", edit.Error)
	assert.Equal(t, "coding.edit", edit.Fact.Kind)
	assert.Contains(t, string(edit.Fact.Body["diff"]), "+func Add(a, b int) int { return a + b }")
	assert.JSONEq(t, `1`, string(edit.Fact.Body["added"]), "the diff's lines added and removed, counted on the whole diff")
	assert.JSONEq(t, `1`, string(edit.Fact.Body["removed"]))
	assert.JSONEq(t, string(mustRaw(hash)), string(edit.Fact.Body["before"]))
	assert.True(t, *edit.State.Dirty)
	after := edit.State.Shown["calc.go"]
	assert.NotEqual(t, hash, after)

	// a write of a new file, the status, the diff
	write := call(t, f, "write", map[string]any{"path": "calc_test.go", "content": "package calc\n"})
	require.Nil(t, write.Error)
	status := call(t, f, "status", nil)
	assert.Contains(t, status.text(t), "modified calc.go")
	assert.Contains(t, status.text(t), "untracked calc_test.go")
	diff := call(t, f, "diff", nil)
	assert.Contains(t, diff.text(t), "+func Add(a, b int) int { return a + b }")

	// the commit, the log
	commit := call(t, f, "commit", map[string]any{"message": "fix Add"})
	require.Nil(t, commit.Error)
	assert.Equal(t, "coding.commit", commit.Fact.Kind)
	assert.False(t, *commit.State.Dirty)
	head := commit.State.Head
	log := call(t, f, "log", map[string]any{"limit": 5})
	assert.Contains(t, log.text(t), "fix Add")
	w, err := f.store.Get(context.Background(), "p.w1")
	require.NoError(t, err)
	assert.Equal(t, head, w.Head, "the row follows the head")

	// the push lands the branch on the remote
	push := call(t, f, "push", nil)
	require.Nil(t, push.Error, "%+v", push.Error)
	assert.Equal(t, "coding.push", push.Fact.Kind)
	assert.Equal(t, head, git(t, f.remote, "rev-parse", "refs/heads/arbor/0b5c9e2a/repo"))

	// a checkout back to the base forgets what was shown
	require.NoError(t, os.WriteFile(filepath.Join(w.Clone, "scratch.txt"), []byte("wip\n"), 0o644))
	co := call(t, f, "checkout", map[string]any{"ref": base})
	require.Nil(t, co.Error)
	assert.True(t, co.State.ClearShown)
	assert.Equal(t, base, co.State.Head)
	assert.NotEmpty(t, co.Fact.Body["checkpoint"], "the dirty tree was committed first")
	b, err := os.ReadFile(filepath.Join(w.Clone, "calc.go"))
	require.NoError(t, err)
	assert.Contains(t, string(b), "a - b")

	// refusals are replies, never method errors
	miss := call(t, f, "read", map[string]any{"path": "nope.go"})
	require.NotNil(t, miss.Error)
	assert.Equal(t, "not_found.file", miss.Error.Code)
	out := call(t, f, "read", map[string]any{"path": "../../etc/passwd"})
	require.NotNil(t, out.Error)
	assert.True(t, strings.HasPrefix(out.Error.Code, "req.invalid.path"), out.Error.Code)
	for _, p := range []string{".git", ".github/workflows/ci.yml", ".env", "arbor.yaml", ".arbor/agent.md", "sub/arbor.yaml"} {
		protected := call(t, f, "write", map[string]any{"path": p, "content": "x"})
		require.NotNil(t, protected.Error, p)
		assert.True(t, strings.HasPrefix(protected.Error.Code, "auth.forbidden"), "%s: %s", p, protected.Error.Code)
	}

	// the final close checkpoints and closes
	require.NoError(t, os.WriteFile(filepath.Join(w.Clone, "late.txt"), []byte("late\n"), 0o644))
	closed := call(t, f, "close", map[string]any{})
	require.Nil(t, closed.Error)
	assert.NotEmpty(t, closed.Fact.Body["checkpoint"])
	gone := call(t, f, "status", nil)
	require.NotNil(t, gone.Error)
	assert.Equal(t, engine.CodeClosed, gone.Error.Code)
}

// heldBy is an agent whose state holds external calls, each correlated to
// the workspace it was sent to.
func heldBy(id string, calls map[string]string) domain.Agent {
	h := domain.HoldState{}
	for callID, ws := range calls {
		h.Calls = append(h.Calls, domain.HeldCall{CallID: callID, Tool: "ws_status", Reason: domain.HoldExternal, Correlation: ws})
	}
	return domain.Agent{ID: id, State: domain.WithHeld(json.RawMessage(`{}`), &h)}
}

// The answer goes to the asking agent as the coding service, with no token,
// and only from the workspace the held call was sent to: another workspace,
// or a call nobody holds, is refused and nothing is posted. An answer that
// meets no waiting call any more is no failure.
func TestAnswer(t *testing.T) {
	f := newGitFixture(t)
	ans := &answers{}
	acts := &actors{agents: []domain.Agent{heldBy("p.a1", map[string]string{"c1": "p.w1", "c2": "p.w1", "c3": "p.w1", "c9": "p.w2"})}}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Answer: ans, Actors: acts})
	require.NoError(t, err)
	f.m = m
	r := call(t, f, "answer", map[string]any{"agent": "p.a1", "call_id": "c1", "result": map[string]any{"text": "ok"}})
	require.Nil(t, r.Error)
	require.Len(t, ans.got, 1)
	assert.Equal(t, "p.a1/c1", ans.got[0].CallID)
	assert.Empty(t, ans.got[0].Token, "no token travels")
	assert.JSONEq(t, `{"text":"ok"}`, string(ans.got[0].Result))

	r = call(t, f, "answer", map[string]any{"agent": "p.a1", "call_id": "c2", "error": "the file is gone"})
	require.Nil(t, r.Error)
	require.Len(t, ans.got, 2)
	require.NotNil(t, ans.got[1].Error)
	assert.Equal(t, "the file is gone", *ans.got[1].Error)

	// p.w1 answering the call sent to p.w2: refused, nothing posted
	r = call(t, f, "answer", map[string]any{"agent": "p.a1", "call_id": "c9", "result": map[string]any{"text": "forged"}})
	require.NotNil(t, r.Error)
	assert.Equal(t, "auth.forbidden", r.Error.Code)
	assert.Contains(t, r.Error.Reason, "was not asked")
	r = call(t, f, "answer", map[string]any{"agent": "p.a1", "call_id": "nope", "result": map[string]any{}})
	require.NotNil(t, r.Error, "a call nobody holds")
	assert.Equal(t, "auth.forbidden", r.Error.Code)
	r = call(t, f, "answer", map[string]any{"agent": "p.other", "call_id": "c1", "result": map[string]any{}})
	require.NotNil(t, r.Error, "another agent's call")
	assert.Len(t, ans.got, 2)

	ans.err = domain.Conflict(domain.CodeNoPendingCall, "not waiting")
	r = call(t, f, "answer", map[string]any{"agent": "p.a1", "call_id": "c3", "result": map[string]any{}})
	require.Nil(t, r.Error, "an answer nobody waits on is settled")
	assert.JSONEq(t, `false`, string(r.Result["answered"]))
}

// What the workspace's ledger shows of the asking call ({id, agent}) answers
// nothing: a participant holding it, with no token to give, may not answer
// the agent's external hold; only a privileged caller (the coding service)
// may.
func TestTheLedgerHoldsNoAnswerToTheCall(t *testing.T) {
	agent := heldBy("p.a1", map[string]string{"c1": "p.w1"})
	s := domain.Session{ID: "p.s1", App: "fixer"}
	reader := domain.SessionCaller(domain.Identity{Subject: "cust", Audience: "customer"}, s)
	_, err := domain.CheckCallAnswer(agent, reader, domain.AnswerInput{CallID: "c1", Result: json.RawMessage(`{"text":"forged"}`)})
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "%v", err)
	svc := domain.SessionCaller(domain.ServiceIdentity(coding.Name), s)
	_, err = domain.CheckCallAnswer(agent, svc, domain.AnswerInput{CallID: "c1", Result: json.RawMessage(`{"text":"ok"}`)})
	assert.NoError(t, err, "the coding service answers with no token")
}

func mustRaw(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

type posts struct{ got []string }

func (p *posts) Post(_ context.Context, s module.SessionRef, actor string, payload json.RawMessage) (int64, string, error) {
	p.got = append(p.got, s.ID+"/"+actor+" "+string(payload))
	return 7, "m-7", nil
}

// The operator's route posts an operation to a workspace of the session it
// names, and nothing else.
func TestTheOperatorsRoute(t *testing.T) {
	f := newFixture(t)
	p := &posts{}
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Post: p})
	require.NoError(t, err)
	_, _, err = f.store.Create(context.Background(), storetest.Sample("s1.w", "s1"))
	require.NoError(t, err)
	var route module.Route
	for _, rt := range m.Routes() {
		if rt.Method == http.MethodPost {
			route = rt
		}
	}
	require.Equal(t, coding.ActionWrite, route.Action)
	serve := func(session, actor, body string) (*httptest.ResponseRecorder, error) {
		r := httptest.NewRequest(http.MethodPost, "/workspaces/"+actor+"/ops", strings.NewReader(body))
		r.SetPathValue("actor", actor)
		w := httptest.NewRecorder()
		return w, route.Handler(w, r, module.Request{Scope: domain.ModuleScope{App: "fixer", Session: session}})
	}
	w, err := serve("s1", "s1.w", `{"kind":"log","limit":3}`)
	require.NoError(t, err)
	assert.Equal(t, http.StatusAccepted, w.Code)
	assert.JSONEq(t, `{"message_id":"m-7","seq":7}`, w.Body.String())
	require.Len(t, p.got, 1)
	assert.Contains(t, p.got[0], `s1/s1.w {"kind":"log","limit":3}`)
	_, err = serve("s1", "s1.w", `{"kind":"write","path":"x","content":"y"}`)
	assert.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	_, err = serve("s2", "s1.w", `{"kind":"status"}`)
	assert.True(t, domain.HasCode(err, "not_found"), "another session's workspace: %v", err)
	assert.Len(t, p.got, 1)
}
