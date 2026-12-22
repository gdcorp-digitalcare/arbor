package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/loop"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/telemetry"
)

// Retry on a tool (tasks item 9, docs/2026-10-04-design-agent.md "Retry on a tool"):
// attempts happen inside the one recorded call, before the step commits;
// the call's result carries them; a span per attempt; never an event per
// attempt.

// clockTimers moves the injected clock instead of sleeping: a wait of at
// most auto advances the clock to its end and fires every timer then due;
// a longer one (the retry's deadline) waits for the clock to pass it. It
// keeps the waits it advanced through.
type clockTimers struct {
	clock *memory.Clock
	auto  time.Duration
	mu    sync.Mutex
	waits []time.Duration
	armed []armedTimer
}

type armedTimer struct {
	at time.Time
	ch chan time.Time
}

func (c *clockTimers) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	c.armed = append(c.armed, armedTimer{at: c.clock.Now().Add(d), ch: ch})
	if d <= c.auto {
		c.waits = append(c.waits, d)
		c.mu.Unlock()
		c.advance(d)
		return ch
	}
	c.mu.Unlock()
	return ch
}

// advance moves the clock by d and fires every timer due.
func (c *clockTimers) advance(d time.Duration) {
	c.clock.Advance(d)
	now := c.clock.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	keep := c.armed[:0]
	for _, t := range c.armed {
		if t.at.After(now) {
			keep = append(keep, t)
			continue
		}
		t.ch <- now
	}
	c.armed = keep
}

func (c *clockTimers) waited() []time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]time.Duration(nil), c.waits...)
}

func retryHarness(t *testing.T, mod ...func(*loop.Config)) (*harness, *clockTimers) {
	t.Helper()
	var tm *clockTimers
	h := newHarness(t, append([]func(*loop.Config){func(c *loop.Config) {
		tm = &clockTimers{clock: c.Clock.(*memory.Clock), auto: domain.ToolRetryHeartbeat}
		c.Timers = tm
	}}, mod...)...)
	return h, tm
}

// flaky fails with errs in turn (nil succeeds), recording an event and
// taking took on the clock each attempt.
func flaky(h *harness, retry *domain.ToolRetry, took time.Duration, errs ...error) (domain.LoopTool, *int) {
	n := 0
	return domain.LoopTool{Name: "fetch", Parameters: json.RawMessage(`{"type":"object"}`), Retry: retry,
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			n++
			h.clock.Advance(took)
			_ = call.RecordEvent("ext.fetched", json.RawMessage(`{"attempt":`+strconv.Itoa(n)+`}`))
			if n <= len(errs) && errs[n-1] != nil {
				return nil, errs[n-1]
			}
			return json.RawMessage(`{"ok":true}`), nil
		}}, &n
}

func resultOf(t *testing.T, h *harness, id string) domain.Item {
	t.Helper()
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult && it.CallID == id {
			return it
		}
	}
	t.Fatalf("no result for %s", id)
	return domain.Item{}
}

func runOneCall(h *harness, tool domain.LoopTool, mod ...func(*domain.Activation)) domain.LoopResult {
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", tool.Name, `{}`)}}, {text: "done"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}, mod...))
	req.Tools = []domain.LoopTool{tool}
	return h.run(req)
}

func timeout() error {
	return domain.New("unavailable.http_timeout", "the call did not finish within its timeout").WithRetryable(true)
}

// A retryable failure runs the tool again after the backoff, waited on the
// engine's timers; the attempt that succeeds is the result, and the
// result's item carries every attempt with its time, duration and error.
// One recorded call: one result, one commit, the last attempt's events.
func TestARetryableFailureIsTriedAgainInsideTheOneCall(t *testing.T) {
	h, tm := retryHarness(t, func(c *loop.Config) { c.Random = domain.SeededRandom(7) })
	retry := &domain.ToolRetry{Attempts: 4, Backoff: domain.ToolBackoff{Initial: domain.Duration(time.Second), Factor: 2}}
	tool, n := flaky(h, retry, 100*time.Millisecond, timeout(), timeout())
	runOneCall(h, tool)

	assert.Equal(t, 3, *n)
	w := tm.waited()
	require.Len(t, w, 2)
	assert.Equal(t, jitteredWaits(7, time.Second, 2*time.Second), w, "the jittered backoff, on the timers")
	res := resultOf(t, h, "c1")
	assert.JSONEq(t, `{"ok":true}`, res.OutputText())
	require.NotNil(t, res.Arbor)
	at := t0
	assert.Equal(t, []domain.ToolAttempt{
		{N: 1, At: at, DurationMS: 100, Code: "unavailable.http_timeout", Reason: "the call did not finish within its timeout", Retryable: true},
		{N: 2, At: at.Add(100*time.Millisecond + w[0]), DurationMS: 100, Code: "unavailable.http_timeout", Reason: "the call did not finish within its timeout", Retryable: true},
		{N: 3, At: at.Add(200*time.Millisecond + w[0] + w[1]), DurationMS: 100},
	}, res.Arbor.Attempts)

	c := h.checkpointOf("c1")
	require.Len(t, c.calls(), 1)
	assert.Len(t, c.calls()[0].Attempts, 3, "the ledger view's call reads them")
	results := 0
	for _, it := range h.journaled() {
		if it.Kind() == domain.ItemFunctionCallResult {
			results++
		}
	}
	assert.Equal(t, 1, results, "one recorded call")
	require.Len(t, c.events, 1, "never an event per attempt: the last attempt's own")
	assert.JSONEq(t, `{"attempt":3}`, string(c.events[0].Payload))
}

// A failure that is not retryable (a plain error, or a domain.Error that
// does not say it may succeed later) fails the call at once.
func TestANonRetryableFailureFailsTheCallAtOnce(t *testing.T) {
	for name, err := range map[string]error{
		"plain":         errors.New("boom"),
		"not retryable": domain.Invalid("bad id"),
	} {
		t.Run(name, func(t *testing.T) {
			h, tm := retryHarness(t)
			tool, n := flaky(h, &domain.ToolRetry{Attempts: 3}, 0, err)
			runOneCall(h, tool)
			assert.Equal(t, 1, *n)
			assert.Empty(t, tm.waited())
			res := resultOf(t, h, "c1")
			assert.Contains(t, res.OutputText(), "error")
			assert.Nil(t, res.Arbor.Attempts, "one attempt: nothing to show under the call")
		})
	}
}

// Without a declared retry a retryable failure is the result, as before.
func TestNoRetryDeclaredMeansOneAttempt(t *testing.T) {
	h, tm := retryHarness(t)
	tool, n := flaky(h, nil, 0, timeout())
	runOneCall(h, tool)
	assert.Equal(t, 1, *n)
	assert.Empty(t, tm.waited())
	assert.Nil(t, resultOf(t, h, "c1").Arbor.Attempts)
}

// When every attempt fails, the call's error is the last one and the
// attempts are still recorded.
func TestEveryAttemptFailedIsTheLastErrorWithTheAttempts(t *testing.T) {
	h, _ := retryHarness(t)
	last := domain.New("unavailable.http_connect", "refused").WithRetryable(true)
	tool, n := flaky(h, &domain.ToolRetry{Attempts: 3}, 0, timeout(), timeout(), last)
	runOneCall(h, tool)
	assert.Equal(t, 3, *n)
	res := resultOf(t, h, "c1")
	assert.Contains(t, res.OutputText(), "unavailable.http_connect: refused")
	require.Len(t, res.Arbor.Attempts, 3)
	assert.Equal(t, "unavailable.http_connect", res.Arbor.Attempts[2].Code)
}

// The deadline bounds every attempt together: an attempt that would begin
// past it is not made.
func TestTheDeadlineStopsTheAttemptsThatWouldBeginPastIt(t *testing.T) {
	h, tm := retryHarness(t, func(c *loop.Config) { c.Random = domain.SeededRandom(7) })
	// the second wait is 20s to 40s whatever the draw, so the third attempt
	// would begin past the deadline
	retry := &domain.ToolRetry{Attempts: 5, Backoff: domain.ToolBackoff{Initial: domain.Duration(10 * time.Second), Factor: 4}, Deadline: domain.Duration(25 * time.Second)}
	tool, n := flaky(h, retry, 0, timeout(), timeout(), timeout())
	runOneCall(h, tool)
	assert.Equal(t, 2, *n, "the third would begin 30s in, past the 25s deadline")
	assert.Equal(t, jitteredWaits(7, 10*time.Second), tm.waited(), "and is not waited for")
	res := resultOf(t, h, "c1")
	assert.Contains(t, res.OutputText(), "unavailable.http_timeout")
	assert.Len(t, res.Arbor.Attempts, 2)
}

// The deadline is a context deadline across the attempts: an attempt still
// running when it passes is cancelled, and the call fails with
// unavailable.tool_deadline (a result the model reads, not the turn's
// failure).
func TestTheDeadlineCancelsTheAttemptInFlight(t *testing.T) {
	h, tm := retryHarness(t)
	retry := &domain.ToolRetry{Attempts: 3, Deadline: domain.Duration(30 * time.Second)}
	n := 0
	tool := domain.LoopTool{Name: "slow", Parameters: json.RawMessage(`{"type":"object"}`), Retry: retry,
		Call: func(ctx context.Context, _ domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			n++
			if n == 1 {
				return nil, timeout()
			}
			tm.advance(time.Minute) // the second attempt hangs past the deadline
			<-ctx.Done()
			return nil, ctx.Err()
		}}
	res := runOneCall(h, tool)
	assert.Equal(t, domain.ExitCompleted, res.Exit, "the turn goes on")
	assert.Equal(t, 2, n)
	out := resultOf(t, h, "c1")
	assert.Contains(t, out.OutputText(), domain.CodeToolDeadline)
	require.Len(t, out.Arbor.Attempts, 2)
	assert.Equal(t, domain.CodeToolDeadline, out.Arbor.Attempts[1].Code)
}

// A backoff longer than the heartbeat is waited in pieces, telling the
// stall watchdog between them that the turn is busy.
func TestALongBackoffKeepsTheTurnAlive(t *testing.T) {
	h, tm := retryHarness(t, func(c *loop.Config) { c.Random = domain.SeededRandom(7) })
	active := 0
	var mu sync.Mutex
	retry := &domain.ToolRetry{Attempts: 2, Backoff: domain.ToolBackoff{Initial: domain.Duration(25 * time.Second)}}
	tool, n := flaky(h, retry, 0, timeout())
	runOneCall(h, tool, func(a *domain.Activation) {
		a.Activity = func() { mu.Lock(); active++; mu.Unlock() }
	})
	assert.Equal(t, 2, *n)
	var pieces []time.Duration
	for left := jitteredWaits(7, 25*time.Second)[0]; left > 0; left -= domain.ToolRetryHeartbeat {
		pieces = append(pieces, min(left, domain.ToolRetryHeartbeat))
	}
	assert.Equal(t, pieces, tm.waited(), "the jittered wait, in pieces")
	mu.Lock()
	defer mu.Unlock()
	assert.GreaterOrEqual(t, active, len(pieces)+2, "a stamp per piece of the wait, beside the call's own")
}

// The progress a tool reports reaches the live stream across its attempts,
// coalesced by one interval for the whole call.
func TestProgressCarriesAcrossAttempts(t *testing.T) {
	h, _ := retryHarness(t)
	n := 0
	tool := domain.LoopTool{Name: "fetch", Parameters: json.RawMessage(`{"type":"object"}`), Retry: &domain.ToolRetry{Attempts: 2},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			n++
			call.Progress("attempt " + strconv.Itoa(n))
			if n == 1 {
				return nil, timeout()
			}
			return json.RawMessage(`{}`), nil
		}}
	runOneCall(h, tool)
	h.mu.Lock()
	defer h.mu.Unlock()
	require.Len(t, h.progress, 2)
	assert.Equal(t, "attempt 2", h.progress[1].Text)
}

// A span per attempt, under the call's span, with its number and error.
func TestASpanPerAttempt(t *testing.T) {
	var sp *spans
	h, _ := retryHarness(t, func(c *loop.Config) { sp = tracing(c) })
	tool, _ := flaky(h, &domain.ToolRetry{Attempts: 3}, 0, timeout())
	runOneCall(h, tool)

	calls := sp.store.Spans(telemetry.Query{NamePrefix: "arbor.tool.call"})
	require.Len(t, calls, 1)
	attempts := sp.store.Spans(telemetry.Query{NamePrefix: telemetry.SpanToolAttempt})
	require.Len(t, attempts, 2)
	byN := map[string]telemetry.Span{}
	for _, s := range attempts {
		assert.Equal(t, calls[0].SpanID, s.ParentID)
		assert.Equal(t, "fetch", s.Attr(telemetry.KeyToolName))
		assert.Equal(t, "c1", s.Attr(telemetry.KeyToolCallID))
		assert.Equal(t, "s1", s.Attr(telemetry.KeySessionID))
		byN[s.Attr(telemetry.KeyToolAttempt)] = s
	}
	assert.Equal(t, "unavailable.http_timeout", byN["1"].Attr(telemetry.KeyErrorType))
	assert.Equal(t, "Error", byN["1"].Status)
	assert.Empty(t, byN["2"].Attr(telemetry.KeyErrorType))
}

// The attempts are inside the call, before anything commits: a turn cut
// while it waits between them journals nothing of the call, so a re-run
// makes the call again from its first attempt (crash-safety is the one
// recorded call's).
func TestATurnCutBetweenAttemptsJournalsNothingOfTheCall(t *testing.T) {
	h, _ := retryHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	tool := domain.LoopTool{Name: "fetch", Parameters: json.RawMessage(`{"type":"object"}`), Retry: &domain.ToolRetry{Attempts: 3},
		Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
			cancel() // the turn is cut (a crash, a shutdown) before the backoff
			return nil, timeout()
		}}
	h.gw.plan = []reply{{calls: []domain.Item{call("c1", "fetch", `{}`)}}, {text: "done"}}
	req := h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)}))
	req.Tools = []domain.LoopTool{tool}
	_, err := h.engine.Run(ctx, req)
	require.Error(t, err)
	for _, it := range h.journaled() {
		assert.NotEqual(t, domain.ItemFunctionCallResult, it.Kind(), "no result of the call was journaled")
	}
}

// What a failed attempt did through its handle is dropped with it when the
// call is tried again: its change to the agent's state (a module's key)
// and the placeholder it set for the journal are undone before the next
// attempt runs, which reads the state as it was; and the code it was
// handed to hears that the attempt was dropped (domain.DroppableCall), so
// it can undo what it staged elsewhere. The attempt that is the call's is
// never dropped.
func TestAFailedAttemptsStateAndJournalAreDropped(t *testing.T) {
	h, _ := retryHarness(t)
	var seen []string
	dropped := map[int]int{}
	n := 0
	tool := domain.LoopTool{Name: "fetch", Parameters: json.RawMessage(`{"type":"object"}`), Retry: &domain.ToolRetry{Attempts: 3},
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			n++
			attempt := n
			sc := call.(domain.StepCall)
			call.(domain.DroppableCall).OnDropped(func() { dropped[attempt]++ })
			seen = append(seen, string(sc.State("ext")))
			require.NoError(t, sc.UpdateState("ext", func(cur json.RawMessage) (json.RawMessage, error) {
				var v struct{ N int }
				_ = json.Unmarshal(cur, &v)
				return json.RawMessage(`{"N":` + strconv.Itoa(v.N+1) + `}`), nil
			}))
			if attempt == 1 {
				sc.JournalAs(json.RawMessage(`{"placeholder":1}`))
				return nil, timeout()
			}
			return json.RawMessage(`{"ok":true}`), nil
		}}
	res := runOneCall(h, tool)

	assert.Equal(t, 2, n)
	assert.Equal(t, []string{"", ""}, seen, "the second attempt reads the state as the first found it")
	assert.JSONEq(t, `{"N":1}`, string(stateKey(t, res.State, "ext")), "one change, the second attempt's")
	assert.JSONEq(t, `{"ok":true}`, h.resultOf("c1"), "the first attempt's placeholder went with it")
	assert.Equal(t, map[int]int{1: 1}, dropped, "the first attempt is dropped once, the second never")
}

// A call's result item says how long the call took in all, on the
// loop's clock (domain.ItemMeta.DurationMS): one attempt's time, or every
// attempt's with the backoffs between them; none for a call that took no
// time on that clock.
func TestACallsResultSaysHowLongItTook(t *testing.T) {
	h, _ := retryHarness(t)
	tool, _ := flaky(h, nil, 250*time.Millisecond)
	runOneCall(h, tool)
	res := resultOf(t, h, "c1")
	require.NotNil(t, res.Arbor)
	assert.EqualValues(t, 250, res.Arbor.DurationMS)

	h, _ = retryHarness(t, func(c *loop.Config) { c.Random = domain.SeededRandom(7) })
	retry := &domain.ToolRetry{Attempts: 2, Backoff: domain.ToolBackoff{Initial: domain.Duration(time.Second), Factor: 2}}
	tool, _ = flaky(h, retry, 100*time.Millisecond, timeout())
	runOneCall(h, tool)
	assert.EqualValues(t, 200+jitteredWaits(7, time.Second)[0].Milliseconds(), resultOf(t, h, "c1").Arbor.DurationMS, "both attempts and the backoff between them")

	h, _ = retryHarness(t)
	tool, _ = flaky(h, nil, 0)
	runOneCall(h, tool)
	if a := resultOf(t, h, "c1").Arbor; a != nil {
		assert.Zero(t, a.DurationMS)
	}
}

// jitteredWaits are the waits equal jitter gives for bases under a seed:
// half of each and a draw of the rest, in order.
func jitteredWaits(seed uint64, bases ...time.Duration) []time.Duration {
	rnd := domain.SeededRandom(seed)
	var out []time.Duration
	for _, b := range bases {
		out = append(out, b/2+time.Duration(rnd.Intn(int(b-b/2)+1)))
	}
	return out
}

// The backoff has equal jitter, drawn from the node's injected randomness:
// each wait is in [base/2, base], the same seed waits the same, another
// seed waits differently.
func TestTheBackoffIsJitteredFromTheInjectedRandom(t *testing.T) {
	waits := func(seed uint64) []time.Duration {
		h, tm := retryHarness(t, func(c *loop.Config) { c.Random = domain.SeededRandom(seed) })
		retry := &domain.ToolRetry{Attempts: 4, Backoff: domain.ToolBackoff{Initial: domain.Duration(time.Second), Factor: 2}}
		tool, _ := flaky(h, retry, 0, timeout(), timeout())
		runOneCall(h, tool)
		return tm.waited()
	}
	a := waits(1)
	require.Len(t, a, 2)
	assert.Equal(t, jitteredWaits(1, time.Second, 2*time.Second), a)
	assert.GreaterOrEqual(t, a[0], 500*time.Millisecond)
	assert.LessOrEqual(t, a[0], time.Second)
	assert.GreaterOrEqual(t, a[1], time.Second)
	assert.LessOrEqual(t, a[1], 2*time.Second)
	assert.Equal(t, a, waits(1), "the same seed, the same waits")
	assert.NotEqual(t, a, waits(2), "another seed, other waits")
}

// A failed attempt's module exchange stays in the ledger, marked as that
// attempt's; its other events are dropped with it.
func TestAFailedAttemptsExchangeIsKeptAndMarked(t *testing.T) {
	h, _ := retryHarness(t)
	retry := &domain.ToolRetry{Attempts: 3, Backoff: domain.ToolBackoff{Initial: domain.Duration(time.Second)}}
	n := 0
	tool := domain.LoopTool{Name: "fetch", Parameters: json.RawMessage(`{"type":"object"}`), Retry: retry,
		Call: func(_ context.Context, call domain.ToolCall, _ json.RawMessage) (json.RawMessage, error) {
			n++
			_ = call.RecordEvent("http.exchange", json.RawMessage(`{"role":"host","module":"arbor:http","key":"k","n":`+strconv.Itoa(n)+`}`))
			_ = call.RecordEvent("ext.fetched", json.RawMessage(`{"attempt":`+strconv.Itoa(n)+`}`))
			if n == 1 {
				return nil, timeout()
			}
			return json.RawMessage(`{"ok":true}`), nil
		}}
	runOneCall(h, tool)

	c := h.checkpointOf("c1")
	require.Len(t, c.events, 3, "the failed exchange, the last attempt's exchange and its other event")
	assert.Equal(t, "http.exchange", c.events[0].Kind)
	assert.JSONEq(t, `{"role":"host","module":"arbor:http","key":"k","n":1,"failed_attempt":1}`, string(c.events[0].Payload))
	assert.Equal(t, "http.exchange", c.events[1].Kind)
	assert.JSONEq(t, `{"role":"host","module":"arbor:http","key":"k","n":2}`, string(c.events[1].Payload), "the call's own, unmarked")
	assert.Equal(t, "ext.fetched", c.events[2].Kind)
	assert.JSONEq(t, `{"attempt":2}`, string(c.events[2].Payload), "the failed attempt's other event is dropped")
}
