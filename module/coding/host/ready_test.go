package host_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/host"
	codingmem "github.com/loaapp/arbor/module/coding/store/memory"
	"github.com/loaapp/workspace/engine"
	"github.com/loaapp/workspace/engine/enginetest"
	"github.com/loaapp/workspace/engine/fault"
)

// readyRunner is a workspace whose processes carry no watches and whose output
// is read by a check, as a workspace on a host is.
type readyRunner struct {
	rows    []engine.ProcessView
	line    string
	matched bool
	checks  int
}

func (r *readyRunner) Do(context.Context, engine.Call, string, json.RawMessage) (engine.Reply, error) {
	return engine.Reply{}, fault.Invalid("not modelled")
}
func (r *readyRunner) Policy() engine.Policy { return engine.Policy{} }
func (r *readyRunner) Processes(context.Context) ([]engine.ProcessView, error) {
	return r.rows, nil
}
func (r *readyRunner) EventsAfter(context.Context, engine.Cursor, int) (engine.EventRead, error) {
	return engine.EventRead{}, nil
}
func (r *readyRunner) CheckOutput(_ context.Context, _ host.Wait) (string, bool, error) {
	r.checks++
	return r.line, r.matched, nil
}

func newReady(t *testing.T) (*host.Waits, *codingmem.Store) {
	t.Helper()
	store := codingmem.New()
	w, err := host.New(host.Deps{Store: store, Clock: enginetest.NewClock(t0), IDs: enginetest.NewIDs("id")})
	require.NoError(t, err)
	return w, store
}

// Ready judges the held waits as a notice would and answers none; a Runner
// that checks output decides an output wait from the check.
func TestReadyJudgesWaitsFromACheckOfTheOutput(t *testing.T) {
	ctx := context.Background()
	w, store := newReady(t)
	run := &readyRunner{rows: []engine.ProcessView{{ID: "p1", State: engine.ProcessRunning}, {ID: "p2", State: engine.ProcessExited}}}
	require.NoError(t, store.AddWait(ctx, host.Wait{ID: "w1", Actor: actor, Process: "p1", Until: engine.UntilOutput, Pattern: "ready", Agent: "a", Call: "c1", Deadline: t0.Add(time.Hour)}))
	require.NoError(t, store.AddWait(ctx, host.Wait{ID: "w2", Actor: actor, Process: "p2", Until: engine.UntilExit, Agent: "a", Call: "c2", Deadline: t0.Add(time.Hour)}))
	require.NoError(t, store.AddWait(ctx, host.Wait{ID: "w3", Actor: actor, Process: "p9", Until: engine.UntilExit, Agent: "a", Call: "c3", Deadline: t0.Add(time.Hour)}))
	require.NoError(t, store.AddWait(ctx, host.Wait{ID: "w4", Actor: actor, Process: "p1", Until: engine.UntilExit, Agent: "a", Call: "c4", Deadline: t0.Add(-time.Second)}))

	rd, err := w.Ready(ctx, run, actor)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"w2", "w3", "w4"}, rd.Answerable, "an ended process, a process that is gone and a deadline past; the pattern is not printed yet")
	assert.True(t, rd.Running)
	assert.Len(t, rd.Waits, 4)
	assert.Equal(t, 1, run.checks)

	run.line, run.matched = "ready", true
	rd, err = w.Ready(ctx, run, actor)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"w1", "w2", "w3", "w4"}, rd.Answerable)
	left, _ := store.ListWaits(ctx, actor)
	assert.Len(t, left, 4, "Ready answers and removes nothing")

	r, handled, err := w.Process(ctx, engine.Call{}, run, actor, session, json.RawMessage(`{"action":"notice"}`))
	require.NoError(t, err)
	require.True(t, handled)
	var line string
	for _, a := range r.Answers {
		if a.CallID == "c1" {
			var res struct {
				Line string `json:"line"`
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(a.Result, &res))
			line = res.Line
			assert.Equal(t, "process p1 printed: ready", res.Text)
		}
	}
	assert.Equal(t, "ready", line, "the notice answers the wait with the line the check found")
}

// The signature is what a notice shows of the processes, whatever their order.
func TestTheSignatureOfProcessesIsTheirStateInTheOrderOfTheirIds(t *testing.T) {
	two := 2
	a := []engine.ProcessView{{ID: "p2", State: engine.ProcessExited, Exit: &two}, {ID: "p1", State: engine.ProcessRunning, Ports: []int{3000, 80}}}
	b := []engine.ProcessView{a[1], a[0]}
	assert.Equal(t, host.Signature(a), host.Signature(b))
	assert.Equal(t, "p1|running||3000, 80;p2|exited|2|", host.Signature(a))
	c := []engine.ProcessView{a[0], {ID: "p1", State: engine.ProcessRunning}}
	assert.NotEqual(t, host.Signature(a), host.Signature(c), "a port opened is a change")
}
