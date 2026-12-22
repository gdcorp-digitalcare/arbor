package coding_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/sandbox"
	"github.com/loaapp/workspace/engine/state"
)

// notices is the module's Poster: what the watcher posts to a workspace
// (a notice that its processes moved), each signalled on a channel.
type notices struct {
	mu   sync.Mutex
	got  []json.RawMessage
	sent chan string
}

func newNotices() *notices { return &notices{sent: make(chan string, 64)} }

func (n *notices) Post(_ context.Context, _ module.SessionRef, actor string, payload json.RawMessage) (int64, string, error) {
	n.mu.Lock()
	n.got = append(n.got, payload)
	n.mu.Unlock()
	n.sent <- actor
	return 1, "m1", nil
}

// next waits (a hang guard of 10s) for a notice to actor.
func (n *notices) next(t *testing.T, actor string) {
	t.Helper()
	guard := time.After(10 * time.Second)
	for {
		select {
		case a := <-n.sent:
			if a == actor {
				return
			}
		case <-guard:
			t.Fatalf("no notice was posted to %s", actor)
		}
	}
}

type procFixture struct {
	*shellFixture
	ts *timers
	n  *notices
	// lines is each line a foreground command wrote, as the module's capture
	// took it (Deps.Output): a test waits on one before it reads the capture
	lines chan string
}

func newProcFixture(t *testing.T) *procFixture {
	t.Helper()
	return newProcFixtureLogged(t, nil)
}

// newProcFixtureLogged is newProcFixture over a module that logs to logger
// (nil: the module's default).
func newProcFixtureLogged(t *testing.T, logger *slog.Logger) *procFixture {
	t.Helper()
	f := newShellFixture(t, nil, hosts{})
	ts, n := newTimers(), newNotices()
	lines := make(chan string, 256)
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: f.set, Git: f.m.Git(), Roots: []string{f.roots},
		Sandbox: f.m.Sandboxes(), Proxy: f.px, Runtime: shortTemp(t), PATH: "/usr/bin:/bin:/usr/sbin:/sbin", Blobs: memory.NewArtifactStore(),
		After: ts.after, Post: n, Node: "node-1", Actors: &actors{}, Logger: logger,
		Output: func(_, _ string, chunk []byte) {
			select {
			case lines <- string(chunk):
			default:
			}
		}})
	require.NoError(t, err)
	f.m = m
	t.Cleanup(func() { _, _ = m.Close(context.Background(), "p.bg", "the test ended") })
	return &procFixture{shellFixture: f, ts: ts, n: n, lines: lines}
}

// start starts a background command on the workspace p.bg and answers its
// process id, firing the first second's timer.
func (f *procFixture) start(t *testing.T, command string) (string, reply) {
	t.Helper()
	done := make(chan reply, 1)
	go func() { done <- f.call(t, "p.bg", "shell", map[string]any{"command": command, "background": true}) }()
	f.ts.fire(t, time.Second)
	r := <-done
	require.Nil(t, r.Error, "%+v", r.Error)
	return r.str(t, "process"), r
}

// noticeReply is what the workspace's step makes of a notice.
func (f *procFixture) notice(t *testing.T) noticeReply {
	t.Helper()
	ws := module.ActorScope{Session: f.ref, Actor: "p.bg", Definition: coding.Definition, Kind: domain.DefinitionActor}
	out, err := f.m.For(ws, nil).Methods()["process"](context.Background(), module.CallInfo{Session: f.ref, Actor: "p.bg"}, json.RawMessage(`{"action":"notice"}`))
	require.NoError(t, err)
	var r noticeReply
	require.NoError(t, json.Unmarshal(out, &r), string(out))
	return r
}

type noticeReply struct {
	Answers []struct {
		Agent  string          `json:"agent"`
		CallID string          `json:"call_id"`
		Result json.RawMessage `json:"result"`
	} `json:"answers"`
	Fact  *struct{ Kind string } `json:"fact"`
	State struct {
		Processes []engine.ProcessView `json:"processes"`
	} `json:"state"`
}

// keptProcess is a workspace's process as its engine's state keeps it on
// disk (the engine's state directory, processes/<id>/meta.json): what the
// engine wrote last, read beside the engine that holds it.
func keptProcess(f *gitFixture, actor, id string) (state.Process, error) {
	w, err := f.store.Get(context.Background(), actor)
	if err != nil {
		return state.Process{}, err
	}
	b, err := os.ReadFile(filepath.Join(w.StateDir, "processes", id, "meta.json"))
	if err != nil {
		return state.Process{}, err
	}
	var p state.Process
	return p, json.Unmarshal(b, &p)
}

// A background command (docs/2026-11-09-design-coding-tools.md §2.8) answers at once
// with its id and its first second of output and lives on; list shows it,
// output reads its tail, kill ends its group; the workspace's projection
// carries the processes; its exit is a notice the workspace's next step
// makes a fact of.
func TestABackgroundProcessLivesOnUntilKilled(t *testing.T) {
	f := newProcFixture(t)
	openShell(t, f.shellFixture, "p.bg", sandbox.None)
	id, r := f.start(t, "echo booting; echo ready; sleep 60")
	assert.Equal(t, "p1", id)
	assert.Equal(t, "coding.process", r.Fact.Kind)
	require.Len(t, r.State.Processes, 1)
	assert.Equal(t, engine.ProcessRunning, r.State.Processes[0].State)

	list := f.call(t, "p.bg", "process", map[string]any{"action": "list"})
	require.Nil(t, list.Error)
	assert.Contains(t, list.text(t), "p1")
	assert.Contains(t, list.text(t), "sleep 60")

	// the output reaches the capture as the process writes it: read until it is there
	guard := time.After(10 * time.Second)
	for {
		out := f.call(t, "p.bg", "process", map[string]any{"action": "output", "id": "p1"})
		require.Nil(t, out.Error, "%+v", out.Error)
		if strings.Contains(out.text(t), "ready") {
			assert.Contains(t, out.text(t), "booting")
			break
		}
		select {
		case <-guard:
			t.Fatalf("the output never showed: %s", out.text(t))
		default:
			runtime.Gosched()
		}
	}

	kill := f.call(t, "p.bg", "process", map[string]any{"action": "kill", "id": "p1"})
	require.Nil(t, kill.Error, "%+v", kill.Error)
	f.n.next(t, "p.bg")
	n := f.notice(t)
	require.NotNil(t, n.Fact)
	require.Len(t, n.State.Processes, 1)
	assert.Equal(t, engine.ProcessKilled, n.State.Processes[0].State)
	row, err := keptProcess(f.gitFixture, "p.bg", "p1")
	require.NoError(t, err)
	assert.Equal(t, engine.ProcessKilled, row.State)
	gone(t, row.PID)

	_, r2 := f.start(t, "echo quick")
	f.n.next(t, "p.bg")
	f.notice(t)
	row, err = keptProcess(f.gitFixture, "p.bg", r2.str(t, "process"))
	require.NoError(t, err)
	assert.Equal(t, engine.ProcessExited, row.State)
	assert.Zero(t, row.Exit)
}

// The agent's tool for processes.
func TestTheProcessToolSaysWhatItIs(t *testing.T) {
	m, _ := newToolFixture(t)
	tool := toolByName(t, m.For(agentScope(), nil).Tools(), "ws_process")
	for _, s := range []string{"list", "output", "kill", "wait", "listening"} {
		assert.Contains(t, tool.Description, s)
	}
	assert.True(t, strings.Contains(string(tool.Parameters), `"until"`))
}

// A workspace whose engine cannot end a process inside its close's bound
// (the engine answers *engine.Unfinished) keeps its runtime directory, for
// the next start's sweep, and logs what was left by kind, process and pid.
// The process's output pipe is held by a child that left the group and
// carries no workspace marker, so neither the group kill nor the engine's
// look for detached processes ends it, and the monitor's grace on the pipe
// is a timer the test never fires: the process's end is never recorded
// while the bound's timer is fired at once.
func TestAnUnfinishedCloseKeepsTheRuntimeDirectoryAndLogsWhatWasLeft(t *testing.T) {
	logs := &logLines{}
	f := newProcFixtureLogged(t, slog.New(slog.NewJSONHandler(logs, nil)))
	openShell(t, f.shellFixture, "p.bg", sandbox.None)
	pidFile := filepath.Join(shortTemp(t), "child.pid")
	// the child runs without the marker (on Linux the close's look ends a
	// marked one before it arms the bound) and writes its own pid once it has
	// left the group (a pid the shell wrote from $! is known before setsid,
	// and a bound fired then kills the child with the group), renamed into
	// place so it is read whole: issue 705
	id, _ := f.start(t, `env -u `+engine.MarkVar+` perl -MPOSIX -e 'POSIX::setsid(); open my $f, ">", "$ARGV[0].tmp" or die; print $f $$; close $f; rename "$ARGV[0].tmp", $ARGV[0] or die; exec "sleep", "300"' `+pidFile+` & sleep 300`)
	// the child that left the group is the test's to end, by its pid alone
	var child int
	for guard := time.After(10 * time.Second); child == 0; {
		if b, err := os.ReadFile(pidFile); err == nil {
			child, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		select {
		case <-guard:
			t.Fatal("the command never wrote its child's pid")
		default:
			runtime.Gosched()
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	dir := filepath.Join(f.m.RuntimeRoot(), coding.RuntimeKey("p.bg"))
	_, err := os.Stat(dir)
	require.NoError(t, err, "a live workspace has its runtime directory")

	closed := make(chan error, 1)
	go func() {
		_, err := f.m.Close(context.Background(), "p.bg", "the test closes it")
		closed <- err
	}()
	f.ts.fire(t, engine.CloseBound)
	select {
	case err := <-closed:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("the close never answered")
	}

	require.NoError(t, syscall.Kill(child, 0), "the child that left the group outlives the close")
	lines := logs.matching(t, "coding: a workspace's engine closed with something not ended")
	require.Len(t, lines, 1)
	assert.Equal(t, "p.bg", lines[0]["workspace"])
	assert.Equal(t, "process", lines[0]["what"])
	assert.Equal(t, id, lines[0]["process"])
	pid, _ := lines[0]["pid"].(float64)
	require.NotZero(t, pid)
	assert.NotContains(t, lines[0], "command", "no command line goes in the log")
	_, err = os.Stat(dir)
	assert.NoError(t, err, "the runtime directory stays for the next start's sweep")
}
