package host_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/host"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/enginetest"
	"github.com/loaapp/workspace/engine/fault"
	"github.com/loaapp/workspace/engine/sandbox"
	"github.com/loaapp/workspace/engine/state"
)

// The waits around a real engine: a workspace placed by the engine's own
// fixture (enginetest: its state in memory, the test's clock and ids, a
// real git over a bare remote), commands under no sandbox. The engine's
// first-output timer fires at once, every other timer never: the watcher
// does not run, and the test drives what it would do.

const actor = "s1.ws"

// t0 is the fixture's clock.
var t0 = time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC)

var session = host.SessionRef{ID: "s1", App: "fixer"}

type fixture struct {
	e     *engine.Engine
	sp    *enginetest.Space
	w     *host.Waits
	waits *codingmem.Store
	clock *enginetest.Clock
	posts chan string
}

// atOnce fires the first-output timer (a second) at once; every other
// timer is never due.
func atOnce(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	if d == time.Second {
		ch <- t0
	}
	return ch
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	fx := enginetest.NewFixture(t)
	clock := enginetest.NewClock(t0)
	probes := sandbox.Detect(context.Background(), sandbox.DetectOptions{GOOS: runtime.GOOS, Temp: t.TempDir()})
	f := &fixture{waits: codingmem.New(), clock: clock, posts: make(chan string, 64)}
	ids := enginetest.NewIDs("id")
	fx.Config = engine.Config{Clock: clock, IDs: ids, After: atOnce,
		Sandbox: sandbox.NewNode(probes, []string{sandbox.None}, nil), PATH: "/usr/bin:/bin:/usr/sbin:/sbin",
		Events: func(ctx context.Context, _ uint64) error {
			return f.w.Wake(ctx, f.e, session, actor, f.post)
		}}
	fx.Policy = engine.Policy{Sandbox: sandbox.None}
	var err error
	f.w, err = host.New(host.Deps{Store: f.waits, Clock: clock, IDs: ids})
	require.NoError(t, err)
	f.sp, err = fx.Open(t, "repo", enginetest.Open{})
	require.NoError(t, err)
	f.e = f.sp.Engine
	return f
}

// row is the process id as the engine's state keeps it.
func (f *fixture) row(t *testing.T, id string) state.Process {
	t.Helper()
	p, err := f.sp.State.GetProcess(context.Background(), id)
	require.NoError(t, err)
	return p
}

// post is the embedder's post of a notice: each signalled on a channel.
func (f *fixture) post(_ context.Context, _ host.SessionRef, a string) error {
	f.posts <- a
	return nil
}

// posted waits (a hang guard of 10s) for a notice to the workspace.
func (f *fixture) posted(t *testing.T) {
	t.Helper()
	select {
	case a := <-f.posts:
		require.Equal(t, actor, a)
	case <-time.After(10 * time.Second):
		t.Fatal("no notice was posted")
	}
}

// quiet says no notice is waiting to be read.
func (f *fixture) quiet(t *testing.T) {
	t.Helper()
	select {
	case <-f.posts:
		t.Fatal("a notice was posted")
	default:
	}
}

func call(id string) engine.Call {
	return engine.Call{ID: id}
}

// start runs command in the background and answers its process id.
func (f *fixture) start(t *testing.T, command string) string {
	t.Helper()
	r, err := f.e.Do(context.Background(), call("start"), engine.OpShell, mustJSON(map[string]any{"command": command, "background": true}))
	require.NoError(t, err)
	require.Nil(t, r.Error, "%+v", r.Error)
	var res struct {
		Process string `json:"process"`
	}
	require.NoError(t, json.Unmarshal(r.Result, &res))
	return res.Process
}

// touch makes the file a command waits for in the clone.
func (f *fixture) touch(t *testing.T, name string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(f.sp.Root, name), nil, 0o644))
}

// process makes the process operation through the waits; a wait carries
// the agent's call c1.
func (f *fixture) process(t *testing.T, args map[string]any) (host.Reply, bool) {
	t.Helper()
	r, handled, err := f.w.Process(context.Background(), call("x"), f.e, actor, session, mustJSON(args))
	require.NoError(t, err)
	return r, handled
}

func (f *fixture) wait(t *testing.T, args map[string]any) host.Reply {
	t.Helper()
	args["action"], args["call"] = "wait", map[string]any{"id": "c1", "agent": "s1.agent"}
	r, handled := f.process(t, args)
	require.True(t, handled)
	require.Nil(t, r.Error, "%+v", r.Error)
	return r
}

func (f *fixture) notice(t *testing.T) host.Reply {
	t.Helper()
	r, handled := f.process(t, map[string]any{"action": "notice"})
	require.True(t, handled)
	require.Nil(t, r.Error, "%+v", r.Error)
	return r
}

func result(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out), string(raw))
	return out
}

// answer is the one answer of a notice, to c1.
func answer(t *testing.T, r host.Reply) map[string]any {
	t.Helper()
	require.Len(t, r.Answers, 1, "%+v", r)
	assert.Equal(t, "c1", r.Answers[0].CallID)
	assert.Equal(t, "s1.agent", r.Answers[0].Agent)
	return result(t, r.Answers[0].Result)
}

func (f *fixture) held(t *testing.T) []host.Wait {
	t.Helper()
	ws, err := f.waits.ListWaits(context.Background(), actor)
	require.NoError(t, err)
	return ws
}

// until waits for cond (a hang guard of 10s), yielding between asks.
func until(t *testing.T, cond func() bool) {
	t.Helper()
	guard := time.After(10 * time.Second)
	for !cond() {
		select {
		case <-guard:
			t.Fatal("the condition never held")
		default:
			runtime.Gosched()
		}
	}
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

// A wait until exit holds the agent's call; the end of the process is a
// notice, and the notice answers the call with the exit code and removes
// the wait.
func TestAWaitUntilExitIsAnsweredByTheNotice(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "while [ ! -e go ]; do sleep 0.05; done; exit 3")
	f.quiet(t)
	r := f.wait(t, map[string]any{"id": id, "until": "exit", "timeout": 30})
	assert.True(t, r.Held)
	assert.Equal(t, "waiting for process "+id+" until exit", result(t, r.Result)["text"])
	require.Len(t, f.held(t), 1)
	assert.Equal(t, t0.Add(30*time.Second), f.held(t)[0].Deadline)

	f.touch(t, "go")
	f.posted(t)
	n := f.notice(t)
	a := answer(t, n)
	assert.Equal(t, float64(3), a["exit"])
	assert.Equal(t, engine.ProcessExited, a["state"])
	assert.Equal(t, "process "+id+" exited with exit code 3", a["text"])
	assert.Empty(t, f.held(t), "the answered wait is gone")
	require.NotNil(t, n.Fact)
	assert.Equal(t, engine.FactProcess, n.Fact.Kind)
	require.Len(t, n.State.Processes, 1)
	assert.Equal(t, engine.ProcessExited, n.State.Processes[0].State)

	// nothing moved since: the next notice answers nothing and says nothing
	again := f.notice(t)
	assert.Empty(t, again.Answers)
	assert.Nil(t, again.Fact, "a fact only for what moved")
	assert.Equal(t, float64(0), result(t, again.Result)["answered"])
}

// A wait whose condition holds is answered at once, holding nothing; a
// wait with no agent's call to hold is refused.
func TestAWaitThatHoldsAnswersAtOnce(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "exit 4")
	until(t, func() bool {
		row, err := f.sp.State.GetProcess(context.Background(), id)
		return err == nil && row.Ended()
	})
	r := f.wait(t, map[string]any{"id": id, "until": "exit"})
	assert.False(t, r.Held)
	assert.Equal(t, float64(4), result(t, r.Result)["exit"])
	assert.Empty(t, f.held(t))

	long := f.start(t, "while [ ! -e go ]; do sleep 0.05; done")
	_, _, err := f.w.Process(context.Background(), call("x"), f.e, actor, session, mustJSON(map[string]any{"action": "wait", "id": long, "until": "exit"}))
	assert.True(t, strings.Contains(err.Error(), "wait holds an agent's call"), "%v", err)
	assert.Empty(t, f.held(t))
}

// A wait until listening holds until the process's row has a port (the
// watcher's), and answers the port.
func TestAWaitUntilListeningAnswersThePort(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "while [ ! -e go ]; do sleep 0.05; done")
	r := f.wait(t, map[string]any{"id": id, "until": "listening"})
	require.True(t, r.Held)
	row := f.row(t, id)
	row.Ports = []int{5173}
	require.NoError(t, f.sp.State.SaveProcess(context.Background(), row))
	a := answer(t, f.notice(t))
	assert.Equal(t, float64(5173), a["port"])
	assert.Equal(t, "process "+id+" is listening on port 5173 (http://localhost:5173)", a["text"])
}

// A wait until a line matches: the engine is asked to watch the pattern,
// the line printed after the wait is a notice, and the notice answers it.
func TestAWaitUntilOutputAnswersTheLine(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "echo booting; while [ ! -e go ]; do sleep 0.05; done; echo ready on 5173; while [ ! -e stop ]; do sleep 0.05; done")
	r := f.wait(t, map[string]any{"id": id, "until": "output", "pattern": `ready on \d+`})
	require.True(t, r.Held)
	row := f.row(t, id)
	require.Len(t, row.Watches, 1, "the engine watches the pattern")
	assert.Equal(t, `ready on \d+`, row.Watches[0].Pattern)

	f.touch(t, "go")
	f.posted(t)
	a := answer(t, f.notice(t))
	assert.Equal(t, "ready on 5173", a["line"])
	assert.Equal(t, "process "+id+" printed: ready on 5173", a["text"])
	assert.Empty(t, f.held(t))
}

// A line the process printed before the wait answers it at once.
func TestALinePrintedBeforeTheWaitAnswersAtOnce(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "echo ready on 5173; while [ ! -e stop ]; do sleep 0.05; done")
	until(t, func() bool {
		r, err := f.e.Do(context.Background(), call("out"), engine.OpProcess, mustJSON(map[string]any{"action": "output", "id": id}))
		return err == nil && strings.Contains(string(r.Result), "ready on 5173")
	})
	r := f.wait(t, map[string]any{"id": id, "until": "output", "pattern": `ready on \d+`})
	assert.False(t, r.Held)
	assert.Equal(t, "ready on 5173", result(t, r.Result)["line"])
	assert.Empty(t, f.held(t))
}

// A process that ends before its condition answers the wait with its end.
func TestAProcessThatEndsFirstAnswersTheWait(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "while [ ! -e go ]; do sleep 0.05; done; exit 2")
	require.True(t, f.wait(t, map[string]any{"id": id, "until": "listening"}).Held)
	f.touch(t, "go")
	f.posted(t)
	a := answer(t, f.notice(t))
	assert.Equal(t, float64(2), a["exit"])
	assert.Equal(t, "process "+id+" exited with exit code 2, before it was listening", a["text"])
}

// A wait past its deadline: the tick tells the workspace once, and the
// notice answers the call timed out; the process runs on.
func TestAWaitPastItsDeadlineTimesOut(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "while [ ! -e go ]; do sleep 0.05; done")
	require.True(t, f.wait(t, map[string]any{"id": id, "until": "exit", "timeout": 5}).Held)
	due, err := f.w.Due(context.Background())
	require.NoError(t, err)
	assert.Empty(t, due, "not yet")
	require.NoError(t, f.w.Tick(context.Background(), f.post))
	f.quiet(t)

	f.clock.Advance(5 * time.Second)
	due, err = f.w.Due(context.Background())
	require.NoError(t, err)
	require.Len(t, due, 1)
	require.NoError(t, f.w.Tick(context.Background(), f.post))
	f.posted(t)
	require.NoError(t, f.w.Tick(context.Background(), f.post))
	f.quiet(t) // once until a notice reads it
	a := answer(t, f.notice(t))
	assert.Equal(t, true, a["timed_out"])
	assert.Equal(t, engine.ProcessRunning, a["state"])
	assert.Empty(t, f.held(t))
}

// A timeout is the asked one, the default, held to the ceilings.
func TestAWaitsTimeoutIsHeldToTheCeiling(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "while [ ! -e go ]; do sleep 0.05; done")
	f.wait(t, map[string]any{"id": id, "until": "exit"})
	f.wait(t, map[string]any{"id": id, "until": "exit", "timeout": 3600})
	ws := f.held(t)
	require.Len(t, ws, 2)
	assert.Equal(t, t0.Add(host.DefaultWaitTimeout), ws[0].Deadline)
	assert.Equal(t, t0.Add(engine.DefaultMaxTimeout), ws[1].Deadline)
}

// A workspace that closes answers every wait on it from the rows its end
// left, and keeps none.
func TestAClosingWorkspaceAnswersItsWaits(t *testing.T) {
	f := newFixture(t)
	id := f.start(t, "while [ ! -e go ]; do sleep 0.05; done")
	require.True(t, f.wait(t, map[string]any{"id": id, "until": "listening"}).Held)
	require.NoError(t, f.e.Close(context.Background(), "the workspace ended"))
	answers, err := f.w.Ended(context.Background(), actor, func(ctx context.Context) ([]engine.ProcessView, error) {
		rows, err := f.sp.State.ListProcesses(ctx)
		vs := make([]engine.ProcessView, 0, len(rows))
		for _, r := range rows {
			vs = append(vs, engine.ViewOf(r))
		}
		return vs, err
	})
	require.NoError(t, err)
	require.Len(t, answers, 1)
	assert.Equal(t, "c1", answers[0].CallID)
	a := result(t, answers[0].Result)
	assert.Equal(t, engine.ProcessKilled, a["state"])
	assert.Contains(t, a["text"], "before it was listening")
	assert.Empty(t, f.held(t))
}

// Every other action is the engine's.
func TestOtherActionsAreTheEngines(t *testing.T) {
	f := newFixture(t)
	for _, action := range []string{"list", "output", "kill", "watch", ""} {
		_, handled := f.process(t, map[string]any{"action": action, "id": "p1"})
		assert.False(t, handled, action)
	}
}

// The shell's asker: a participant's command runs under its key only when
// they confirmed it, an agent's when a person approved it, anyone else's
// always; asker and confirm never reach the engine; a participant's held
// command is refused as theirs to confirm.
func TestTheShellsApproval(t *testing.T) {
	key := engine.ApprovalKey("git push origin main")
	ask, plain := host.AskedShell(json.RawMessage(`{"command":"git push origin main","asker":"participant","cwd":"x"}`))
	assert.JSONEq(t, `{"command":"git push origin main","cwd":"x"}`, string(plain))
	got, err := ask.Approved(nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	ask, plain = host.AskedShell(json.RawMessage(`{"command":"git push origin main","asker":"participant","confirm":true}`))
	assert.JSONEq(t, `{"command":"git push origin main"}`, string(plain))
	got, _ = ask.Approved(nil)
	assert.Equal(t, key, got)

	agent, _ := host.AskedShell(json.RawMessage(`{"command":"git push origin main","call":{"id":"c1","agent":"a1"}}`))
	got, _ = agent.Approved(func(string) (bool, error) { return false, nil })
	assert.Empty(t, got, "an agent's command nobody approved")
	got, _ = agent.Approved(func(k string) (bool, error) { return k == key, nil })
	assert.Equal(t, key, got)

	plainActor, raw := host.AskedShell(json.RawMessage(`{"command":"git push origin main"}`))
	assert.JSONEq(t, `{"command":"git push origin main"}`, string(raw))
	got, _ = plainActor.Approved(func(string) (bool, error) { return false, nil })
	assert.Equal(t, key, got, "never asked")

	refused := engine.Reply{Error: &engine.ReplyError{Code: engine.CodeNeedsApproval, Reason: "x",
		Details: []fault.Detail{{Field: "command", Code: engine.DetailApprovalReason, Message: "it pushes"}}}}
	r := ask.Confirmation(refused)
	require.NotNil(t, r.Error)
	assert.Equal(t, host.CodeConfirm, r.Error.Code)
	assert.Equal(t, "this command needs your confirmation: it pushes; post it again with confirm: true (or as `$! <command>`)", r.Error.Reason)
	assert.Equal(t, engine.CodeNeedsApproval, agent.Confirmation(refused).Error.Code, "only a participant is asked to confirm")
}

// A commit refused because git left named files unstaged (conflict.git_not_staged)
// tells the agent the call to make next in the words of its tools, and keeps its code and
// its not_staged_path details.
func TestAnUnstagedCommitNamesTheToolToCallNext(t *testing.T) {
	r := engine.Reply{Error: &engine.ReplyError{
		Code:    "conflict.git_not_staged",
		Reason:  "nothing was committed: git did not stage these files under the named paths: a.txt. Commit again naming each file itself (paths), or without paths to commit everything",
		Details: []fault.Detail{{Code: "not_staged_path", Value: "a.txt"}},
	}}
	got := host.Guide(engine.OpCommit, r)
	assert.Contains(t, got.Error.Reason, "Call ws_commit again with each unstaged file itself in paths")
	assert.Equal(t, "conflict.git_not_staged", got.Error.Code)
	assert.Equal(t, r.Error.Details, got.Error.Details)
}
