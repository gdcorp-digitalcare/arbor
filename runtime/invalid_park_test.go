package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A crash whose error is a req.invalid domain error that is not retryable
// (the bundle's own fault: an actor with no receive, a module it does not
// declare) fails the same way on every run. Under the retry policy it parks
// on the first crash, reason invalid, with no marker and no retry wake, and
// the park and its error entry carry the crash's code and reason.
func TestAnInvalidErrorParksOnTheFirstCrash(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	cause := fmtWrap(domain.NoReceive("front"))
	h.beh.set(func(b *fakeBehavior) { b.fail = cause })
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "parked on the first crash").Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "no crash marker: the park is the turn's only step")
	assert.Equal(t, []int64{seq}, st[0].Processed)
	assert.Empty(t, h.turnCrashedRows(f.session.ID))
	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "invalid", p.Reason)
	require.NotNil(t, p.Crash)
	assert.Equal(t, domain.CrashCause{Code: domain.CodeNoReceive, Reason: domain.NoReceive("front").Reason}, *p.Crash)
	ev := h.errorEvent(f)
	assert.Equal(t, map[string]any{"code": domain.CodeNoReceive, "reason": domain.NoReceive("front").Reason}, ev["crash"], "the error entry says it too")
	assert.Equal(t, 0, h.retryState(f.root.ID), "no retry wake")
	assert.Equal(t, 0, h.agent(f.root.ID).FailedTurns)
}

// fmtWrap wraps err as the script host does ("script: activate ...: %w"):
// the code is read through domain.As, not off the outermost error.
func fmtWrap(err error) error { return wrapped{"script: activate desk:front:1", err} }

type wrapped struct {
	prefix string
	err    error
}

func (w wrapped) Error() string { return w.prefix + ": " + w.err.Error() }
func (w wrapped) Unwrap() error { return w.err }

// The same code marked retryable is retried: only a req.invalid error that
// says it is not retryable parks at once.
func TestARetryableInvalidErrorIsRetried(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":3}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = domain.Invalid("try again").WithRetryable(true) })
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "a crash marker, retried").Outcome)
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Crash)
	assert.Equal(t, domain.CrashCause{Code: domain.CodeInvalidParams, Reason: "try again"}, *rows[0].Crash, "the marker keeps the crash, bounded, as its own key")
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)
}

// A plain error (no code) keeps its retries, and the max_retries park that
// ends them carries the last crash: its code when it had one (none here)
// and its error, one line, bounded.
func TestAMaxRetriesParkCarriesTheLastCrash(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":1}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	long := "boom " + strings.Repeat("x", 2*domain.CrashReasonMax) + "\n    at receive (app.ts:3:9)"
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New(long) })
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "a plain error is retried").Outcome)
	h.node.Kick()
	assert.Equal(t, exitParked, recv(t, h.turnEnds, "max_retries").Outcome)

	p, ok := h.parkRecord(f.root.ID)
	require.True(t, ok)
	assert.Equal(t, "max_retries", p.Reason)
	require.NotNil(t, p.Crash)
	assert.Empty(t, p.Crash.Code, "a plain error has no code")
	assert.True(t, strings.HasPrefix(p.Crash.Reason, "boom xxx"), p.Crash.Reason)
	assert.LessOrEqual(t, len(p.Crash.Reason), domain.CrashReasonMax, "bounded")
	assert.NotContains(t, p.Crash.Reason, "app.ts", "no stack")
	ev := h.errorEvent(f)
	crash, _ := ev["crash"].(map[string]any)
	assert.Equal(t, p.Crash.Reason, crash["reason"], "the error entry carries the same crash")

	// the park reads the marker's crash key, not its error text
	rows := h.turnCrashedRows(f.session.ID)
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].Crash)
	assert.Equal(t, *rows[0].Crash, *p.Crash, "the max_retries park's crash is the marker's")
	assert.Nil(t, lastCrash(&domain.TurnCrashedPayload{Error: "req.invalid.module: text only"}), "no crash key, no crash: the text is never parsed")
}

// A crash past the pool ends the turn final with no turn_crashed marker,
// and a final turn zeroes FailedTurns: the two crashes under the pool are
// two markers counted on the resumes, the third run's crash, past it, is
// the budget's end, and nothing of the earlier count survives it. A
// session's pool is pinned at its open, so nothing within the session lets
// the actor run a crash with its retries again; the next message's crash
// (on_exhausted: finish takes it) ends the same way, uncounted, and the
// stored count stays zero.
func TestABudgetEndWritesNoMarkerAndZeroesFailedTurns(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"retry","maxRetries":10}`)
	f := h.createForestWith(forestOpts{modules: mods, params: raw(`{"budget":{"session_micros":250}}`)})
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) {
		b.before = func(ctx context.Context, tc domain.Activation, step int) error {
			// a model call's spend, committed, then a failure after it
			if err := tc.Checkpoint(ctx, domain.Step{Recorded: raw(`[{"role":"call"}]`), Meter: domain.Meter{domain.CounterCostMicros: 100}}, domain.CheckpointOpts{Call: true}); err != nil {
				return err
			}
			return errors.New("boom after the call")
		}
	})
	h.post(f, "go", h.clock.Now())
	for i := 1; i <= 2; i++ {
		recv(t, h.beh.started, "a run under the pool")
		recv(t, h.beh.steps, "its step")
		assert.Equal(t, ended(domain.TurnEndCrash), recv(t, h.turnEnds, "retried").Outcome, "run %d", i)
		// asserted the retry at once (K-40: a repeated crash waits its backoff)
		h.advanceToNotBefore(f.session.ID, f.root.ID)
		h.node.Kick()
	}
	third := recv(t, h.beh.started, "the run that crosses the pool")
	assert.Equal(t, 2, third.Agent.FailedTurns, "two markers, counted on the resumes")
	recv(t, h.beh.steps, "its step")
	assert.Equal(t, turnExit{Final: true, Reason: reasonBudgetExhausted}, recv(t, h.turnEnds, "the budget's end").Outcome)

	assert.Len(t, h.turnCrashedRows(f.session.ID), 2, "the budget's end writes no marker")
	st := h.steps(f.root.ID, third.Agent.Epoch)
	require.NotEmpty(t, st)
	last := st[len(st)-1]
	assert.True(t, last.Final)
	assert.NotContains(t, h.sentTypes(last), domain.LedgerEventTurnCrashed, "the final step carries no crash fact the count reads")
	assert.Zero(t, h.agent(f.root.ID).FailedTurns, "a final turn zeroes the count")

	// the next message: its crash is the budget's end at once, uncounted
	h.post(f, "again", h.clock.Now())
	next := recv(t, h.beh.started, "the next message's run")
	assert.Zero(t, next.Agent.FailedTurns, "it starts from zero")
	recv(t, h.beh.steps, "its step")
	assert.Equal(t, turnExit{Final: true, Reason: reasonBudgetExhausted}, recv(t, h.turnEnds, "the budget's end again").Outcome)
	assert.Len(t, h.turnCrashedRows(f.session.ID), 2, "still no marker")
	assert.Zero(t, h.agent(f.root.ID).FailedTurns)
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status)
}
