package coding_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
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
	"github.com/loaapp/arbor/module/coding/host"
	"github.com/loaapp/arbor/module/coding/provision"
	"github.com/loaapp/workspace/engine"
)

// The processes of a workspace on a host: held waits answered by the node's
// poll of the daemon, over the stand-in daemon that runs real processes. A
// process is told when to move by named pipes in its tree, so a test never
// sleeps: opening a pipe blocks until the process has reached the other end.

// procReply is a reply of the process operation: the held flag and the held
// calls a notice answers.
type procReply struct {
	reply
	Held    bool `json:"held"`
	Answers []struct {
		Agent  string         `json:"agent"`
		CallID string         `json:"call_id"`
		Result map[string]any `json:"result"`
	} `json:"answers"`
}

func (r procReply) say() string {
	var s string
	_ = json.Unmarshal(r.Result["text"], &s)
	return s
}

func (h *hostWorld) proc(m *coding.Module, actor, call string, args map[string]any) procReply {
	h.t.Helper()
	raw, _ := json.Marshal(args)
	out, err := h.methods(m, actor)["process"](context.Background(), module.CallInfo{CallID: call, Session: hostRef, Actor: actor}, raw)
	require.NoError(h.t, err)
	var r procReply
	require.NoError(h.t, json.Unmarshal(out, &r), string(out))
	return r
}

// start runs script as a background process of the workspace and answers its id.
func (h *hostWorld) start(m *coding.Module, actor, script string, watch ...map[string]string) string {
	h.t.Helper()
	args := map[string]any{"command": script, "background": true}
	if len(watch) > 0 {
		args["watch"] = watch
	}
	// the engine waits a second for a background command's first output on
	// a timer the test holds: fired, the call answers
	h.d.MarkTimers()
	raw, _ := json.Marshal(args)
	type answer struct {
		out []byte
		err error
	}
	got := make(chan answer, 1)
	hostCalls++
	callID := fmt.Sprintf("s%d", hostCalls)
	go func() {
		out, err := h.methods(m, actor)["shell"](context.Background(), module.CallInfo{CallID: callID, Session: hostRef, Actor: actor}, raw)
		got <- answer{out, err}
	}()
	h.d.FireContaining(h.t, "bound")
	a := <-got
	require.NoError(h.t, a.err)
	var r reply
	require.NoError(h.t, json.Unmarshal(a.out, &r), string(a.out))
	require.Nil(h.t, r.Error, "%+v", r.Error)
	var id string
	require.NoError(h.t, json.Unmarshal(r.Result["process"], &id))
	return id
}

// pipes makes the named pipes in the workspace's tree.
func (h *hostWorld) pipes(names ...string) {
	h.t.Helper()
	for _, n := range names {
		require.NoError(h.t, syscall.Mkfifo(filepath.Join(h.d.Root(), n), 0o600))
	}
}

// within runs f and fails the test when it does not return in time (a hang guard).
func within(t *testing.T, what string, f func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); f() }()
	select {
	case <-done:
	case <-time.After(30 * time.Second):
		t.Fatalf("hung: %s", what)
	}
}

// tell sends the process one line on pipe and, when ack is not "", waits for it to answer on ack.
func (h *hostWorld) tell(pipe, ack string) {
	h.t.Helper()
	within(h.t, "tell "+pipe, func() {
		require.NoError(h.t, os.WriteFile(filepath.Join(h.d.Root(), pipe), []byte("x\n"), 0))
		if ack != "" {
			_, err := os.ReadFile(filepath.Join(h.d.Root(), ack))
			require.NoError(h.t, err)
		}
	})
}

// polls makes the clock pass what a poll waits for and polls the node.
func (h *hostWorld) poll(m *coding.Module) {
	h.t.Helper()
	h.clock.Advance(time.Minute)
	require.NoError(h.t, m.PollProcesses(context.Background()))
}

// notices are the process notices posted so far.
func (h *hostWorld) notices() []map[string]any {
	var out []map[string]any
	for _, p := range h.poster.seen() {
		if p["kind"] == "coding.process" {
			out = append(out, p)
		}
	}
	return out
}

func (h *hostWorld) toolCalls(tool string) int { return count(h.toolsCalled(), tool) }

const readyScript = `echo booting; read x < go; echo ready; echo ok > ack; read y < stop; echo bye`

// An output wait on a process of a host is held as a local one is and answered
// by the poll: nothing is posted while the pattern has not been printed, one
// notice under an id of its own when it has, and the notice answers the held
// call with the line.
func TestAnOutputWaitOnAHostIsAnsweredByThePoll(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go", "ack", "stop")
	id := h.start(a, "p.w1", readyScript)

	r := h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "pattern": "^ready$", "timeout": 600,
		"call": map[string]any{"id": "c-1", "agent": "fixer"}})
	require.Nil(t, r.Error, "%+v", r.Error)
	require.True(t, r.Held, "the agent's call is held: %s", r.say())
	waits, _ := h.store.ListWaits(context.Background(), "p.w1")
	require.Len(t, waits, 1)

	h.poll(a)
	assert.Empty(t, h.notices(), "nothing was printed: nothing is posted")

	h.tell("go", "ack")
	h.poll(a)
	posted := h.notices()
	require.Len(t, posted, 1, "the printed line answers the wait")
	assert.Contains(t, posted[0]["id"], "process-notice:p.w1:")
	assert.Equal(t, "p.w1", posted[0]["actor"])

	n := h.proc(a, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.Nil(t, n.Error)
	require.Len(t, n.Answers, 1)
	assert.Equal(t, "c-1", n.Answers[0].CallID)
	assert.Equal(t, "fixer", n.Answers[0].Agent)
	assert.Equal(t, "ready", n.Answers[0].Result["line"])
	assert.Equal(t, "process "+id+" printed: ready", n.Answers[0].Result["text"])
	waits, _ = h.store.ListWaits(context.Background(), "p.w1")
	assert.Empty(t, waits, "an answered wait is removed")
}

// An exit wait is answered when the process ends, with its exit code, in the
// words a local wait uses.
func TestAnExitWaitOnAHostIsAnsweredWhenTheProcessEnds(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go; exit 3`)

	r := h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}})
	require.True(t, r.Held, r.say())
	h.poll(a)
	assert.Empty(t, h.notices())

	h.tell("go", "")
	// the clock moves only once the host shows the process over: a poll moves it a minute, and the wait's own timeout
	// is on that clock, so polls made while the process is still ending would pass it before the exit is seen
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	h.poll(a)
	n := h.proc(a, "p.w1", "n", map[string]any{"action": "notice"})
	require.Len(t, n.Answers, 1)
	assert.Equal(t, "c-1", n.Answers[0].CallID)
	assert.EqualValues(t, 3, n.Answers[0].Result["exit"])
	assert.Equal(t, "process "+id+" exited with exit code 3", strings.Split(n.Answers[0].Result["text"].(string), ";")[0])
}

// A workspace with no held wait and no process it watches costs no poll; one
// with a wait costs a bounded few, fewer as nothing changes.
func TestAnIdleWorkspaceOnAHostCostsNoPoll(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	before := len(h.d.Requests())
	for range 3 {
		h.poll(a)
	}
	assert.Equal(t, before, len(h.d.Requests()), "the daemon was not reached")
}

func TestThePollOfAWaitBacksOffWhileNothingChanges(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go; echo done`)
	r := h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}})
	require.True(t, r.Held)
	ctx := context.Background()
	lists := func() int { return h.toolCalls("process_list") }

	require.NoError(t, a.PollProcesses(ctx))
	first := lists()
	require.NoError(t, a.PollProcesses(ctx))
	assert.Equal(t, first, lists(), "a pass before the interval has passed reads nothing")

	every := coding.DefaultProcessPollEvery
	var gaps []time.Duration
	last := time.Duration(0)
	for elapsed := time.Duration(0); elapsed < 5*time.Minute && len(gaps) < 4; elapsed += time.Second {
		before := lists()
		h.clock.Advance(time.Second)
		require.NoError(t, a.PollProcesses(ctx))
		if lists() > before {
			gaps = append(gaps, elapsed-last)
			last = elapsed
		}
	}
	require.Len(t, gaps, 4)
	assert.GreaterOrEqual(t, gaps[1], every, "polls are no closer than the interval")
	assert.Greater(t, gaps[3], gaps[1], "and further apart as nothing changes: %v", gaps)
	assert.LessOrEqual(t, gaps[3], coding.MaxProcessPollEvery+time.Second)
}

// A row is polled under its lease: a node that holds it keeps the others off,
// and one whose lease lapsed is polled by another.
func TestARowIsPolledUnderItsLease(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go; echo done`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)

	held, err := h.store.Attend(ctx, "p.w1", "node-b", h.clock.Now(), h.clock.Now().Add(30*time.Second))
	require.NoError(t, err)
	require.True(t, held)
	before := h.toolCalls("process_list")
	h.clock.Advance(10 * time.Second)
	require.NoError(t, a.PollProcesses(ctx))
	assert.Equal(t, before, h.toolCalls("process_list"), "another node's lease keeps this one off")

	h.clock.Advance(time.Minute)
	require.NoError(t, a.PollProcesses(ctx))
	assert.Greater(t, h.toolCalls("process_list"), before, "a lapsed lease is polled")
	_ = b
	row := h.row("p.w1")
	assert.Empty(t, row.Host.AttendNode, "the lease is let go after the pass")
}

// Two nodes that see the same answered wait post under the same id, so the
// kernel lands one; a node that restarts finds the wait in the store and
// answers it from the output the daemon kept.
func TestTwoNodesPostTheSameNoticeUnderOneIdAndARestartLosesNothing(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	h.up(a, "p.w1")
	h.pipes("go", "ack", "stop")
	id := h.start(a, "p.w1", readyScript)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "pattern": "ready", "timeout": 600,
		"call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	h.poll(a)
	h.tell("go", "ack") // the line is printed while no node polls
	h.poll(b)           // node-b was never told of the process: it finds the wait in the store
	require.NoError(t, a.PollProcesses(ctx))
	posted := h.notices()
	require.Len(t, posted, 2, "each node posted once")
	assert.Equal(t, posted[0]["id"], posted[1]["id"], "under one id: the kernel lands one")

	// the notice runs on node-b: the wait is answered once and gone
	n := h.proc(b, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.Len(t, n.Answers, 1)
	again := h.proc(a, "p.w1", "n-2", map[string]any{"action": "notice"})
	assert.Empty(t, again.Answers, "an answered wait is not answered again")
	before := len(h.notices())
	h.poll(a)
	h.poll(b)
	for _, p := range h.notices()[before:] {
		assert.NotEqual(t, posted[0]["id"], p["id"], "nothing is said again of the answered wait")
	}
	_ = ctx
}

// A post that failed leaves the wait for the next pass: the notice is owed,
// never lost.
func TestAFailedPostOfANoticeIsMadeAgain(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go; echo done`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	h.poster.fail = assert.AnError
	h.poll(a)
	assert.Empty(t, h.notices(), "the post failed")
	waits, _ := h.store.ListWaits(context.Background(), "p.w1")
	assert.Len(t, waits, 1, "the wait is kept")
	h.poster.fail = nil
	h.poll(a)
	require.Len(t, h.notices(), 1)
}

// processEnded says the stand-in's process id is over, by asking it through the module.
func (h *hostWorld) processEnded(m *coding.Module, actor, id string) bool {
	vs, err := m.ListedProcesses(context.Background(), actor)
	if err != nil {
		return false
	}
	for _, v := range vs {
		if v.ID == id {
			return v.State != engine.ProcessRunning
		}
	}
	return false
}

// A wait past its deadline is timed out by the watcher, as a local one is.
func TestAWaitOnAHostTimesOutAtItsDeadline(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 5, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	require.NoError(t, a.Watch(context.Background()))
	assert.Empty(t, h.notices(), "not yet")
	h.clock.Advance(6 * time.Second)
	require.NoError(t, a.Watch(context.Background()))
	require.Len(t, h.notices(), 1)
	assert.Contains(t, h.notices()[0]["id"], "process-notice:p.w1:")
	n := h.proc(a, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.Len(t, n.Answers, 1)
	assert.Equal(t, true, n.Answers[0].Result["timed_out"])
	h.tell("go", "")
}

// answerLog is the module's Answerer: what a closed or lost workspace answers its held calls with.
type answerLog struct {
	mu  sync.Mutex
	got []domain.AnswerInput
}

func (l *answerLog) Answer(_ context.Context, _ module.SessionRef, _ string, in domain.AnswerInput) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.got = append(l.got, in)
	return nil
}

func (l *answerLog) texts() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, in := range l.got {
		var r struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(in.Result, &r)
		out = append(out, r.Text)
	}
	return out
}

func (h *hostWorld) nodeAnswering(name string, l *answerLog) *coding.Module {
	h.t.Helper()
	d := h.deps(name)
	d.Answer = l
	m, err := coding.New(d)
	require.NoError(h.t, err)
	m.OpenOn(provision.MemoryBackend)
	h.nodes[name] = m
	return m
}

// A held wait is answered when the workspace closes, with what a local close
// answers (the process killed), and when its host is lost, with the process
// lost and why.
func TestWaitsAreAnsweredAtACloseAndAtALostHost(t *testing.T) {
	ctx := context.Background()
	t.Run("a close", func(t *testing.T) {
		h := newHosts(t)
		log := &answerLog{}
		a := h.nodeAnswering("node-a", log)
		h.up(a, "p.w1")
		h.pipes("go")
		id := h.start(a, "p.w1", `read x < go`)
		require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
		_, err := a.Close(ctx, "p.w1", "done")
		require.NoError(t, err)
		require.Len(t, log.texts(), 1)
		assert.Contains(t, log.texts()[0], "process "+id+" killed")
		waits, _ := h.store.ListWaits(ctx, "p.w1")
		assert.Empty(t, waits)
	})
	t.Run("a lost host", func(t *testing.T) {
		h := newHosts(t)
		log := &answerLog{}
		a := h.nodeAnswering("node-a", log)
		w := h.up(a, "p.w1")
		h.pipes("go")
		id := h.start(a, "p.w1", `read x < go`)
		require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
		h.prov.Crash(provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}, 1)
		h.clock.Advance(2 * time.Hour)
		require.NoError(t, a.Reconcile(ctx))
		require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
		require.NoError(t, a.PollProcesses(ctx))
		require.Len(t, log.texts(), 1)
		assert.Contains(t, log.texts()[0], "process "+id+" was lost")
		waits, _ := h.store.ListWaits(ctx, "p.w1")
		assert.Empty(t, waits)
		require.NoError(t, a.PollProcesses(ctx))
		assert.Len(t, log.texts(), 1, "answered once")
	})
}

// The process table, the listing and a kill on a host answer what a local
// place answers, and an unreachable host is an error, never an empty table.
func TestProcessesAndKillOnAHost(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	id := h.start(a, "p.w1", `exec sleep 300`)

	vs, err := a.ListedProcesses(context.Background(), "p.w1")
	require.NoError(t, err)
	require.Len(t, vs, 1)
	assert.Equal(t, id, vs[0].ID)
	assert.Equal(t, engine.ProcessRunning, vs[0].State)

	k := h.proc(a, "p.w1", "k-1", map[string]any{"action": "kill", "id": id})
	require.Nil(t, k.Error, "%+v", k.Error)
	assert.Contains(t, k.say(), "killed process "+id)
	within(t, "the process is gone", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})

	h.d.Down()
	_, err = a.ProcessTableOf(context.Background(), "p.w1")
	require.Error(t, err, "an unreachable host is never an empty table")
	assert.True(t, domain.IsRetryable(err))
	h.d.Up()
}

// A watch is named at the command's start; a wait by its name is a wait for
// its pattern. A name this node never saw is refused, with what to do.
func TestAWaitByTheNameOfAWatchOnAHost(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go", "ack", "stop")
	id := h.start(a, "p.w1", readyScript, map[string]string{"name": "up", "pattern": "^ready$"})

	r := h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "name": "up", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}})
	require.Nil(t, r.Error, "%+v", r.Error)
	require.True(t, r.Held, r.say())
	waits, _ := h.store.ListWaits(context.Background(), "p.w1")
	require.Len(t, waits, 1)
	assert.Equal(t, "^ready$", waits[0].Pattern, "the wait holds the watch's pattern")

	h.tell("go", "ack")
	within(t, "the watch matches", func() {
		for len(h.notices()) == 0 {
			h.poll(a)
		}
	})
	n := h.proc(a, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.Len(t, n.Answers, 1)
	assert.Equal(t, "ready", n.Answers[0].Result["line"])

	bad := h.proc(a, "p.w1", "c-2", map[string]any{"action": "wait", "id": id, "until": "output", "name": "nope", "call": map[string]any{"id": "c-2", "agent": "fixer"}})
	require.NotNil(t, bad.Error)
	assert.Equal(t, "not_found.watch", bad.Error.Code)
	assert.Contains(t, bad.Error.Reason, "pattern")
	h.tell("stop", "")
}

// A node that restarts finds the waits in the store and answers them from the
// output the host kept, and does not answer an answered wait again.
func TestARestartedNodeResumesTheWaitsItFindsInTheStore(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go", "ack", "stop")
	id := h.start(a, "p.w1", readyScript)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "pattern": "^ready$", "timeout": 600,
		"call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	for range 3 {
		h.poll(a) // the first lines are read, no match: node-a's cursor moves on
	}
	h.tell("go", "ack") // the line arrives while node-a is down

	restarted, err := coding.New(h.deps("node-a"))
	require.NoError(t, err)
	restarted.OpenOn(provision.MemoryBackend)
	h.poll(restarted)
	require.Len(t, h.notices(), 1, "the new node found the wait and the line")
	n := h.proc(restarted, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.Len(t, n.Answers, 1)
	assert.Equal(t, "ready", n.Answers[0].Result["line"])

	again, err := coding.New(h.deps("node-a"))
	require.NoError(t, err)
	again.OpenOn(provision.MemoryBackend)
	before := len(h.notices())
	h.poll(again)
	h.poll(again)
	for _, p := range h.notices()[before:] {
		n := h.proc(again, "p.w1", "n-2", map[string]any{"action": "notice"})
		assert.Empty(t, n.Answers, "an answered wait is not answered again (notice %v)", p["id"])
	}
	waits, _ := h.store.ListWaits(ctx, "p.w1")
	assert.Empty(t, waits)
	h.tell("stop", "")
}

// A host that does not answer holds only its own read: another's is made and
// its notice posted meanwhile.
func TestAHostThatDoesNotAnswerDelaysNoOtherHost(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.up(a, "p.w2")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	for _, actor := range []string{"p.w1", "p.w2"} {
		require.True(t, h.proc(a, actor, "c-"+actor, map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 600,
			"call": map[string]any{"id": "c-" + actor, "agent": "fixer"}}).Held)
	}
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	posted := make(chan struct{}, 4)
	h.poster.onPost = func() { posted <- struct{}{} }
	hold := h.d.HoldNext("process_list")
	h.clock.Advance(time.Minute)
	done := make(chan error, 1)
	go func() { done <- a.PollProcesses(context.Background()) }()
	hold.Wait(t)
	within(t, "the other host's notice", func() { <-posted })
	assert.Len(t, h.notices(), 1, "one host answered while the other's read is held")
	hold.Release()
	require.NoError(t, <-done)
	assert.Len(t, h.notices(), 2)
}

// A process the node saw start is watched with no wait held: the actor is told
// once when it ends, and then the workspace costs no poll again.
func TestARunningProcessIsWatchedUntilItEndsAndThenCostsNothing(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)

	h.poll(a)
	assert.Empty(t, h.notices(), "what the actor was shown has not changed")
	assert.Positive(t, h.toolCalls("process_list"), "the running process is read")

	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	h.poll(a)
	require.Len(t, h.notices(), 1, "the actor is told it ended")
	n := h.proc(a, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.NotNil(t, n.Fact)
	assert.Equal(t, "coding.process", n.Fact.Kind)

	before := len(h.d.Requests())
	h.poll(a)
	h.poll(a)
	assert.Equal(t, before, len(h.d.Requests()), "nothing runs and nobody waits: no poll")
}

func writeFifo(path string) error {
	return os.WriteFile(path, []byte("x\n"), 0)
}

func readFifo(path string) error {
	_, err := os.ReadFile(path)
	return err
}

// A notice nobody acted on is told again, under another id after a minute
// (never lost to the kernel's absorbing the first), under the same within it.
func TestAWaitThatStaysAnswerableIsToldAgainAfterAMinute(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 3600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	ctx := context.Background()
	h.clock.Advance(time.Second)
	require.NoError(t, a.PollProcesses(ctx))
	h.clock.Advance(3 * time.Second)
	require.NoError(t, a.PollProcesses(ctx))
	posted := h.notices()
	require.Len(t, posted, 2)
	assert.Equal(t, posted[0]["id"], posted[1]["id"], "within the minute: one message")
	h.clock.Advance(time.Minute)
	require.NoError(t, a.PollProcesses(ctx))
	posted = h.notices()
	require.Len(t, posted, 3)
	assert.NotEqual(t, posted[1]["id"], posted[2]["id"], "a minute on: told again")
}

// ---- review round: hung hosts, the lease, restarts, backoff -----------------------------------------

// two waiting workspaces on hosts that share the stand-in, the wait on p1 of each held.
func (h *hostWorld) twoWaiting(a *coding.Module) (id string) {
	h.t.Helper()
	h.up(a, "p.w1")
	h.up(a, "p.w2")
	h.pipes("go")
	id = h.start(a, "p.w1", `read x < go`)
	for _, actor := range []string{"p.w1", "p.w2"} {
		require.True(h.t, h.proc(a, actor, "c-"+actor, map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 3600,
			"call": map[string]any{"id": "c-" + actor, "agent": "fixer"}}).Held)
	}
	return id
}

// A host that does not answer is skipped by the ticks that follow, and the
// others are read on time meanwhile: a new wait on a healthy host is answered
// within one poll interval of the hang.
func TestAHostThatHangsDelaysNoLaterTickOfAnyOtherHost(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	id := h.twoWaiting(a)
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	posted := make(chan map[string]any, 8)
	h.poster.onPost = func() {}
	hold := h.d.HoldNext("process_list")
	h.clock.Advance(time.Minute)
	started := time.Now()
	wait, err := a.PollTick(ctx)
	require.NoError(t, err)
	assert.Less(t, time.Since(started), 4*time.Second, "the tick starts the reads and does not wait for the one that hangs")
	hold.Wait(t)
	within(t, "the healthy host's notice", func() {
		for len(h.notices()) == 0 {
		}
	})
	healthy := h.notices()[0]["actor"].(string)
	held := "p.w1"
	if healthy == "p.w1" {
		held = "p.w2"
	}
	_ = posted

	// the healthy host gets another wait, on a process that ends: it is read
	// on the next tick although the other host's read is still hanging
	h.pipes("go2")
	id2 := h.start(a, healthy, `read x < go2`)
	require.True(t, h.proc(a, healthy, "c2", map[string]any{"action": "wait", "id": id2, "until": "exit", "timeout": 3600, "call": map[string]any{"id": "c2", "agent": "fixer"}}).Held)
	h.tell("go2", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, healthy, id2) {
		}
	})
	before := len(h.notices())
	h.clock.Advance(coding.DefaultProcessPollEvery + time.Second)
	wait2, err := a.PollTick(ctx)
	require.NoError(t, err)
	wait2()
	assert.Greater(t, len(h.notices()), before, "the healthy host was read on time, the hanging one still hanging")
	for _, n := range h.notices()[before:] {
		assert.Equal(t, healthy, n["actor"], "not the host that is held (%s)", held)
	}
	hold.Release()
	wait()
}

// A host that fails is not read again at once: the backoff is longer than the
// bound of a read, so the lease is free between reads and the host's sweep gets
// its turn; and the sweep still marks the host lost while its waits are polled.
func TestAFailingHostIsReadLessOftenAndTheSweepStillMarksItLost(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 3600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)

	h.d.Down()
	h.clock.Advance(time.Minute)
	require.NoError(t, a.PollProcesses(ctx))
	h.d.Up()
	reads := h.toolCalls("process_list")
	h.clock.Advance(10 * time.Second)
	require.NoError(t, a.PollProcesses(ctx))
	assert.Equal(t, reads, h.toolCalls("process_list"), "a failed host is not asked again within the time a read may take")
	assert.Empty(t, h.row("p.w1").Host.AttendNode, "and the lease is free")

	// the host dies while its waits are polled: the other node's sweep marks it lost
	w := h.row("p.w1")
	h.prov.Crash(provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}, 1)
	require.NoError(t, a.MakeDue(ctx, "p.w1"))
	h.d.Down()
	h.clock.Advance(time.Minute)
	require.NoError(t, a.PollProcesses(ctx))
	require.NoError(t, b.Reconcile(ctx))
	assert.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	h.d.Up()
	h.tell("go", "")
}

// A restart with a running process nobody waits on: the node finds it at its
// start, and the actor is told once when it ends.
func TestARestartedNodeWatchesTheRunningProcessesItFinds(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)

	restarted, err := coding.New(h.deps("node-a"))
	require.NoError(t, err)
	restarted.OpenOn(provision.MemoryBackend)
	restarted.Recover(ctx)
	h.poll(restarted)
	assert.Empty(t, h.notices(), "the running process is found, nothing is said of it")
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(restarted, "p.w1", id) {
		}
	})
	h.poll(restarted)
	require.Len(t, h.notices(), 1, "told once that it ended")
	h.poll(restarted)
	h.poll(restarted)
	assert.Len(t, h.notices(), 1)
}

// What a local output wait does with text printed before it was asked for: it
// matches it (the engine reads the lines printed once), so a wait asked for
// after the line is answered at once, and none is held.
func TestAnOutputWaitMatchesWhatWasPrintedBeforeItWasAsked(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go", "ack", "stop")
	id := h.start(a, "p.w1", readyScript)
	h.tell("go", "ack")
	// the line is printed; the wait is asked only once the host's capture holds it (the real event,
	// read through the output action, not a count of polls and not a clock moved to make it so), so
	// the wait is answered at once and none is held
	within(t, "the line is kept", func() {
		for !strings.Contains(h.proc(a, "p.w1", "o", map[string]any{"action": "output", "id": id}).say(), "ready") {
			runtime.Gosched()
		}
	})
	r := h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "pattern": "^ready$", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}})
	require.False(t, r.Held, "a line already printed answers the wait at once: %q", r.say())
	assert.Contains(t, r.say(), "printed: ready")
	waits, err := h.store.ListWaits(context.Background(), "p.w1")
	require.NoError(t, err)
	assert.Empty(t, waits, "none is held")
	h.tell("stop", "")
}

// A wait asked for while the workspace is read at its longest interval is read
// soon, not at the end of the backoff.
func TestANewWaitIsReadPromptly(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go", "go2")
	h.start(a, "p.w1", `read x < go`) // a watched process, no wait
	for range 6 {
		h.clock.Advance(20 * time.Second)
		require.NoError(t, a.PollProcesses(ctx))
	}
	id2 := h.start(a, "p.w1", `read x < go2`)
	require.True(t, h.proc(a, "p.w1", "c2", map[string]any{"action": "wait", "id": id2, "until": "exit", "timeout": 3600, "call": map[string]any{"id": "c2", "agent": "fixer"}}).Held)
	before := h.toolCalls("process_list")
	h.clock.Advance(coding.DefaultProcessPollEvery)
	require.NoError(t, a.PollProcesses(ctx))
	assert.Greater(t, h.toolCalls("process_list"), before, "read within one base interval of the wait")
	h.tell("go", "")
	h.tell("go2", "")
}

// A watch added to a running process by name is waited on by that name, as a
// local one is.
func TestAWatchAddedByNameIsWaitedOnByName(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go", "ack", "stop")
	id := h.start(a, "p.w1", readyScript)
	w := h.proc(a, "p.w1", "w-1", map[string]any{"action": "watch", "id": id, "name": "up", "pattern": "^ready$"})
	require.Nil(t, w.Error, "%+v", w.Error)
	r := h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "name": "up", "timeout": 600, "call": map[string]any{"id": "c-1", "agent": "fixer"}})
	require.Nil(t, r.Error, "%+v", r.Error)
	require.True(t, r.Held)
	h.tell("go", "ack")
	h.tell("stop", "")
}

// A failed read is logged as a warning once, not at every tick of its backoff.
func TestAFailingHostIsWarnedOfOnce(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 3600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	h.d.Down()
	for range 5 {
		h.clock.Advance(2 * time.Minute)
		require.NoError(t, a.PollProcesses(ctx))
	}
	h.d.Up()
	warns := 0
	for _, line := range strings.Split(h.logs.String(), "\n") {
		if strings.Contains(line, `"level":"WARN"`) && strings.Contains(line, "processes could not be read") {
			warns++
		}
	}
	assert.Equal(t, 1, warns)
	h.tell("go", "")
}

// ---- two nodes, really interleaved ------------------------------------------------------------------------

// Node A is in the middle of its read when node B comes to the same row: B is
// kept off by A's lease, reads nothing and posts nothing; A posts once.
func TestANodeInTheMiddleOfItsReadKeepsTheOtherOffTheRow(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	id := h.twoWaitingOne(a)
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	hold := h.d.HoldNext("process_list")
	h.clock.Advance(time.Minute)
	wait, err := a.PollTick(ctx)
	require.NoError(t, err)
	hold.Wait(t)
	reads := h.toolCalls("process_list")
	require.NoError(t, b.PollProcesses(ctx))
	assert.Equal(t, reads, h.toolCalls("process_list"), "B did not read: A holds the row")
	assert.Empty(t, h.notices())
	hold.Release()
	wait()
	assert.Len(t, h.notices(), 1)
}

// A's lease lapses in the middle of its read and B takes the row and posts;
// A's late post carries the same id, so the kernel lands one message.
func TestALeaseThatLapsesMidReadGivesTwoPostsOfOneId(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a, b := h.node("node-a"), h.node("node-b")
	id := h.twoWaitingOne(a)
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	hold := h.d.HoldNext("process_list")
	h.clock.Advance(time.Second)
	wait, err := a.PollTick(ctx)
	require.NoError(t, err)
	hold.Wait(t)
	h.clock.Advance(31 * time.Second) // the lease (30s) lapses; still the same minute
	require.NoError(t, b.PollProcesses(ctx))
	require.Len(t, h.notices(), 1)
	hold.Release()
	wait()
	posted := h.notices()
	require.Len(t, posted, 2)
	assert.Equal(t, posted[0]["id"], posted[1]["id"])
}

func (h *hostWorld) twoWaitingOne(a *coding.Module) string {
	h.t.Helper()
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	require.True(h.t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 3600, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	return id
}

// ---- second re-check: the bound on reads, the lease of one node's two passes -----------------------------------

// gateDaemon counts the calls in flight and holds each until the gate opens.
type gateDaemon struct {
	rwsDaemon
	g *gate
}

type gate struct {
	mu      sync.Mutex
	in, max int
	full    chan struct{}
	open    chan struct{}
	limit   int
	once    sync.Once
}

func (d gateDaemon) Call(ctx context.Context, tool string, args json.RawMessage, meta map[string]json.RawMessage) (coding.DaemonResult, error) {
	d.g.mu.Lock()
	d.g.in++
	d.g.max = max(d.g.max, d.g.in)
	if d.g.in == d.g.limit {
		d.g.once.Do(func() { close(d.g.full) })
	}
	d.g.mu.Unlock()
	<-d.g.open
	defer func() { d.g.mu.Lock(); d.g.in--; d.g.mu.Unlock() }()
	return d.rwsDaemon.Call(ctx, tool, args, meta)
}

// Forty hosts are due at once, as they are at a node's start: no more than
// sixteen are being read at any moment, and the rest are read by later ticks.
func TestNoMoreThanSixteenHostsAreBeingReadAtOnce(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	g := &gate{full: make(chan struct{}), open: make(chan struct{}), limit: 16}
	d := h.deps("node-a")
	dial := d.Dial
	d.Dial = func(ctx context.Context, to coding.DaemonAddress) (coding.Daemon, error) {
		inner, err := dial(ctx, to)
		if err != nil {
			return nil, err
		}
		return gateDaemon{inner.(rwsDaemon), g}, nil
	}
	a, err := coding.New(d)
	require.NoError(t, err)
	a.OpenOn(provision.MemoryBackend)
	h.d.Ready()
	for i := range 40 {
		actor := fmt.Sprintf("p.w%02d", i)
		w := h.open(a, actor)
		to := w.Host
		to.State, to.Endpoint, to.ID, to.ReadyShown = coding.HostOpen, h.d.URL(), "x"+actor, true
		_, swapped, err := h.store.SetHost(ctx, actor, w.Host.Version, to)
		require.NoError(t, err)
		require.True(t, swapped)
		require.NoError(t, h.store.AddWait(ctx, host.Wait{ID: "w" + actor, Actor: actor, Session: hostRef.ID, Process: "p1", Until: "exit", Agent: "fixer", Call: "c" + actor, Deadline: h.clock.Now().Add(time.Hour)}))
	}
	h.clock.Advance(time.Second)
	wait, err := a.PollTick(ctx)
	require.NoError(t, err)
	within(t, "sixteen reads in flight", func() { <-g.full })
	h.clock.Advance(time.Second)
	wait2, err := a.PollTick(ctx) // nothing more is started while sixteen are being read
	require.NoError(t, err)
	close(g.open)
	wait()
	wait2()
	for range 8 {
		h.clock.Advance(20 * time.Second)
		require.NoError(t, a.PollProcesses(ctx))
	}
	seen := map[string]bool{}
	for _, n := range h.notices() {
		seen[n["actor"].(string)] = true
	}
	assert.Len(t, seen, 40, "every host was read in the end")
	g.mu.Lock()
	defer g.mu.Unlock()
	assert.LessOrEqual(t, g.max, 16)
}

// The poll and the sweep of one node hold the row under names of their own: each
// keeps the other off it, and a release by one never frees the other's hold.
func TestThePollAndTheSweepOfOneNodeKeepEachOtherOffTheRow(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	a := h.node("node-a")
	h.twoWaitingOne(a)
	require.NoError(t, a.MakeDue(ctx, "p.w1"))
	hold := h.d.HoldNext("process_list")
	h.clock.Advance(time.Minute)
	wait, err := a.PollTick(ctx)
	require.NoError(t, err)
	hold.Wait(t)
	looks := h.prov.Calls(provision.OpStatus)
	require.NoError(t, a.Reconcile(ctx))
	assert.Equal(t, looks, h.prov.Calls(provision.OpStatus), "the sweep is kept off the row the poll holds")
	require.NoError(t, h.store.Release(ctx, "p.w1", "node-a"))
	assert.Equal(t, "node-a#poll", h.row("p.w1").Host.AttendNode, "the sweep's release leaves the poll's hold")
	hold.Release()
	wait()
	assert.Empty(t, h.row("p.w1").Host.AttendNode)

	// and the other way round
	h.clock.Advance(time.Minute)
	held, err := h.store.Attend(ctx, "p.w1", "node-a", h.clock.Now(), h.clock.Now().Add(30*time.Second))
	require.NoError(t, err)
	require.True(t, held)
	reads := h.toolCalls("process_list")
	require.NoError(t, a.PollProcesses(ctx))
	assert.Equal(t, reads, h.toolCalls("process_list"), "the poll is kept off the row the sweep holds")
	require.NoError(t, h.store.Release(ctx, "p.w1", "node-a#poll"))
	assert.Equal(t, "node-a", h.row("p.w1").Host.AttendNode, "the poll's release leaves the sweep's hold")
}

// A last line with no newline is not matched, as a local engine's wait reads
// whole lines only: the wait is not answered by it, ended process or not.
func TestAWaitDoesNotMatchALastLineWithNoNewline(t *testing.T) {
	h := newHosts(t)
	a := h.node("node-a")
	h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go; printf done`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "output", "pattern": "^done$", "timeout": 600,
		"call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	h.tell("go", "")
	within(t, "the process ends", func() {
		for !h.processEnded(a, "p.w1", id) {
		}
	})
	h.poll(a)
	n := h.proc(a, "p.w1", "n-1", map[string]any{"action": "notice"})
	require.Len(t, n.Answers, 1, "answered because the process ended, not by a match")
	assert.Nil(t, n.Answers[0].Result["line"])
	assert.Contains(t, n.Answers[0].Result["text"], "before it was printing a match")
}

// A host that is lost wins over a deadline: the wait's deadline has passed too
// when the pass answers, and the answer is that the process was lost, as a local
// workspace whose engine died answers.
func TestALostHostWinsOverTheDeadlineOfAWait(t *testing.T) {
	ctx := context.Background()
	h := newHosts(t)
	log := &answerLog{}
	a := h.nodeAnswering("node-a", log)
	w := h.up(a, "p.w1")
	h.pipes("go")
	id := h.start(a, "p.w1", `read x < go`)
	require.True(t, h.proc(a, "p.w1", "c-1", map[string]any{"action": "wait", "id": id, "until": "exit", "timeout": 5, "call": map[string]any{"id": "c-1", "agent": "fixer"}}).Held)
	h.prov.Crash(provision.HostRef{Backend: w.Host.Backend, ID: w.Host.ID}, 1)
	require.NoError(t, a.MakeDue(ctx, "p.w1"))
	require.NoError(t, a.Reconcile(ctx))
	require.Equal(t, coding.HostLost, h.row("p.w1").Host.State)
	h.clock.Advance(time.Minute)     // the deadline passed as well
	require.NoError(t, a.Watch(ctx)) // the deadline's notice finds the host not open
	require.NoError(t, a.PollProcesses(ctx))
	require.Len(t, log.texts(), 1)
	assert.Contains(t, log.texts()[0], "was lost")
	assert.NotContains(t, log.texts()[0], "timeout")
	h.tell("go", "")
}
