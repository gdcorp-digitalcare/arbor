package coding_test

import (
	"context"
	"encoding/json"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/usecase"
)

// The processes of a workspace on a host through an agent's ws_ tools, on a
// node whose workspace is on the stand-in daemon, which runs real processes.
// The node's own loop does not run: the test makes each pass of the poll and
// moves the clock, and a process is told when to move by named pipes in its
// tree, so nothing sleeps.

func (w *relayWorld) pipes(t *testing.T, names ...string) {
	t.Helper()
	for _, n := range names {
		require.NoError(t, syscall.Mkfifo(w.d.Root()+"/"+n, 0o600))
	}
}

// answered waits until the agent has been answered n times.
func (w *relayWorld) answered(t *testing.T, n int) []string {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool { return len(w.answers()) >= n })
	return w.answers()
}

// heldWaits are the waits the node holds now.
func (w *relayWorld) heldWaits(t *testing.T) []string {
	t.Helper()
	waits, err := w.n.App.Coding.WaitStore().DueWaits(context.Background(), w.n.Clock.Now().Add(24*365*time.Hour))
	require.NoError(t, err)
	var out []string
	for _, wt := range waits {
		out = append(out, wt.Actor)
	}
	return out
}

// started has the workspace ready and its first command (a background one)
// answered, and the session at rest with its next call held.
func (w *relayWorld) started(t *testing.T) {
	t.Helper()
	w.ready(t)
	w.d.FireContaining(t, "bound") // the engine's wait for a background command's first output
	w.answered(t, 1)
	w.n.WaitQuiet(w.ses.ID)
}

// pollUntil makes the node's pass, due now, and blocks until the agent has been
// answered n times. The node's own loop runs beside the test and reads the hosts
// too (a read in flight when a pass is asked for makes the asked pass skip that
// host, and its end sets the next read a backoff away), so one asked pass is not
// owed to answer: a pass is asked again, due again, each time the harness's wait
// for the answer is given a chance, until the answer is there. The condition is
// the answer, the bound is the harness's own hang guard, and the injected clock
// is never moved: it also runs the deadlines of the agent's held call and of
// the waits. Callers first wait for the host to show what the answer is made of
// (captured, ended, or a lost host).
func (w *relayWorld) pollUntil(t *testing.T, n int) []string {
	t.Helper()
	w.n.WaitLedger(w.ses.ID, func(usecase.ReadLedgerResult) bool {
		if len(w.answers()) >= n {
			return true
		}
		w.n.App.Coding.PollDueNow()
		require.NoError(t, w.n.App.Coding.PollProcesses(context.Background()))
		return false
	})
	return w.answers()
}

// outputOf is what the host kept of the process's output now.
func (w *relayWorld) outputOf(t *testing.T, id string) string {
	t.Helper()
	held := w.heldWaits(t)
	require.NotEmpty(t, held)
	r, err := w.n.App.Coding.OperateOf(context.Background(), held[0], "process", mustJSON(map[string]any{"action": "output", "id": id}))
	require.NoError(t, err)
	return string(r.Result)
}

// captured waits until the host shows the process has printed what, the event a
// pass that is to answer an output wait depends on.
func (w *relayWorld) captured(t *testing.T, id, what string) {
	t.Helper()
	within(t, "the host keeps the output "+what, func() {
		for !strings.Contains(w.outputOf(t, id), what) {
		}
	})
}

// ended waits until the host shows the process has ended.
func (w *relayWorld) ended(t *testing.T, id string) {
	t.Helper()
	within(t, "the host shows the process ended", func() {
		for {
			held := w.heldWaits(t)
			if len(held) == 0 {
				return
			}
			r, err := w.n.App.Coding.OperateOf(context.Background(), held[0], "process", mustJSON(map[string]any{"action": "list"}))
			require.NoError(t, err)
			if strings.Contains(string(r.Result), id+" exited") {
				return
			}
		}
	})
}

func (w *relayWorld) tell(t *testing.T, pipe, ack string) {
	t.Helper()
	within(t, "tell "+pipe, func() {
		require.NoError(t, writeFifo(w.d.Root()+"/"+pipe))
		if ack != "" {
			require.NoError(t, readFifo(w.d.Root()+"/"+ack))
		}
	})
}

func mustJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return raw
}

func shellStep(script string) relayStep {
	return step("ws_shell", map[string]any{"command": script, "background": true})
}

func waitStep(until string, extra map[string]any) relayStep {
	args := map[string]any{"action": "wait", "id": "p1", "until": until, "timeout": 600}
	for k, v := range extra {
		args[k] = v
	}
	return step("ws_process", args)
}

func TestAnAgentWaitsForOutputAndExitOfAProcessOnAHostThroughItsTools(t *testing.T) {
	w := newRelayWorld(t, relayConfig{},
		shellStep(readyScript),
		waitStep("output", map[string]any{"pattern": "^ready$"}),
		step("ws_process", map[string]any{"action": "output", "id": "p1"}),
		waitStep("exit", nil),
		step("ws_process", map[string]any{"action": "list"}))
	w.ready(t)
	w.pipes(t, "go", "ack", "stop")
	w.d.FireContaining(t, "bound")
	w.answered(t, 1)
	w.n.WaitQuiet(w.ses.ID)
	require.Len(t, w.heldWaits(t), 1, "the wait for the output is held")

	w.tell(t, "go", "ack")
	w.captured(t, "p1", "ready")
	got := w.pollUntil(t, 3)
	assert.Contains(t, got[1], "process p1 printed: ready")
	assert.Contains(t, got[2], "booting")
	assert.Contains(t, got[2], "ready", "the output is paged as a local one is")

	w.n.WaitQuiet(w.ses.ID)
	require.Len(t, w.heldWaits(t), 1, "then the wait for the exit")
	w.tell(t, "stop", "")
	w.ended(t, "p1")
	out := w.pollUntil(t, 5)
	assert.Contains(t, out[3], "process p1 exited with exit code 0")
	assert.Contains(t, out[3], "its output is kept", "and says how to read what it printed")
	assert.Contains(t, out[3], "read it with ws_process")
	assert.Contains(t, out[4], "p1")
	assert.Contains(t, out[4], "exited")
	assert.Empty(t, w.heldWaits(t))
}

func TestAWaitOnAHostThatTimesOutIsAnsweredByTheWatcher(t *testing.T) {
	w := newRelayWorld(t, relayConfig{}, shellStep(`read x < go`), waitStep("exit", map[string]any{"timeout": 5}))
	w.ready(t)
	w.pipes(t, "go")
	w.d.FireContaining(t, "bound")
	w.answered(t, 1)
	w.n.WaitQuiet(w.ses.ID)
	require.Len(t, w.heldWaits(t), 1)

	w.n.Clock.Advance(6 * time.Second)
	require.NoError(t, w.n.App.Coding.Watch(context.Background()))
	out := w.answered(t, 2)
	assert.Contains(t, out[1], "still running after the wait's timeout")
	w.tell(t, "go", "")
}

func TestAWaitOnAHostIsAnsweredByTheClose(t *testing.T) {
	w := newRelayWorld(t, relayConfig{}, shellStep(`read x < go`), waitStep("exit", nil))
	w.ready(t)
	w.pipes(t, "go")
	w.d.FireContaining(t, "bound")
	w.answered(t, 1)
	w.n.WaitQuiet(w.ses.ID)
	held := w.heldWaits(t)
	require.Len(t, held, 1)

	_, err := w.n.App.Coding.Close(context.Background(), held[0], "done")
	require.NoError(t, err)
	out := w.answered(t, 2)
	assert.Contains(t, out[1], "process p1 killed")
	assert.Empty(t, w.heldWaits(t))
}

func TestAWaitOnAHostIsAnsweredWhenTheHostIsLost(t *testing.T) {
	w := newRelayWorld(t, relayConfig{}, shellStep(`read x < go`), waitStep("exit", nil))
	w.ready(t)
	w.pipes(t, "go")
	w.d.FireContaining(t, "bound")
	w.answered(t, 1)
	w.n.WaitQuiet(w.ses.ID)
	held := w.heldWaits(t)
	require.Len(t, held, 1)

	hosts, err := w.prov.List(context.Background())
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	w.prov.Crash(hosts[0].Ref, 1)
	require.NoError(t, w.n.App.Coding.MakeDue(context.Background(), held[0]))
	require.NoError(t, w.n.App.Coding.Reconcile(context.Background()))
	out := w.pollUntil(t, 2)
	assert.Contains(t, out[1], "process p1 was lost")
	assert.Contains(t, out[1], "host was lost")
}

func TestAWaitOnAHostSurvivesTheNodeForgettingEverythingItKept(t *testing.T) {
	w := newRelayWorld(t, relayConfig{}, shellStep(readyScript), waitStep("output", map[string]any{"pattern": "^ready$"}))
	w.ready(t)
	w.pipes(t, "go", "ack", "stop")
	w.d.FireContaining(t, "bound")
	w.answered(t, 1)
	w.n.WaitQuiet(w.ses.ID)
	require.NoError(t, w.n.App.Coding.PollProcesses(context.Background()))
	w.tell(t, "go", "ack") // printed while the node is down
	w.captured(t, "p1", "ready")
	w.n.App.Coding.ForgetProcessMemory()
	out := w.pollUntil(t, 2)
	assert.Contains(t, out[1], "process p1 printed: ready")
	w.tell(t, "stop", "")
}

func TestAKillOnAHostEndsTheProcessAndTheListingSaysSo(t *testing.T) {
	w := newRelayWorld(t, relayConfig{}, shellStep(`exec sleep 300`),
		step("ws_process", map[string]any{"action": "kill", "id": "p1"}),
		step("ws_process", map[string]any{"action": "list"}))
	w.ready(t)
	w.d.FireContaining(t, "bound")
	out := w.outputs(t)
	require.Len(t, out, 3)
	assert.Contains(t, out[1], "killed process p1")
	assert.True(t, strings.Contains(out[2], "killed") || strings.Contains(out[2], "exited"), out[2])
}
