package runtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
)

// A store that is unavailable for a while is one line in the log, not a
// line a tick: each of the node's periodic store calls (the poll's ClaimDue,
// the lease renewal, the sweep, the sweeper's backlog read) logs once when
// the store becomes unavailable to it and once when it answers again, with
// how many calls failed and for how long. Only the log is quieter: every
// call is still made every tick (the counts below), and a failure that is
// not unavailable is logged each time. (closed_store_test.go found it.)

type logLine struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

// lineLog is a slog handler that keeps every line.
type lineLog struct {
	mu    sync.Mutex
	lines []logLine
}

func (l *lineLog) Enabled(context.Context, slog.Level) bool { return true }
func (l *lineLog) Handle(_ context.Context, r slog.Record) error {
	ln := logLine{level: r.Level, msg: r.Message, attrs: map[string]any{}}
	r.Attrs(func(a slog.Attr) bool { ln.attrs[a.Key] = a.Value.Any(); return true })
	l.mu.Lock()
	l.lines = append(l.lines, ln)
	l.mu.Unlock()
	return nil
}
func (l *lineLog) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *lineLog) WithGroup(string) slog.Handler      { return l }

// with returns the lines whose message contains every part.
func (l *lineLog) with(parts ...string) []logLine {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []logLine
	for _, ln := range l.lines {
		ok := true
		for _, p := range parts {
			ok = ok && strings.Contains(ln.msg, p)
		}
		if ok {
			out = append(out, ln)
		}
	}
	return out
}

type outageHarness struct {
	t       *testing.T
	mem     *memory.CoordinationStore
	coord   *countStore
	logs    *lineLog
	ticks   *tickHandle
	beh     *fakeBehavior
	node    *Node
	ctx     context.Context
	stop    context.CancelFunc
	done    chan error
	live    bool
	release chan struct{} // lets the held step return
}

// the node's periodic calls, as their log lines name them
var outageKinds = []string{"claim due", "renew leases", "sweep", "stream backlog lookup"}

func newOutageHarness(t *testing.T) *outageHarness {
	t.Helper()
	h := &outageHarness{t: t, mem: memory.NewCoordinationStore(), logs: &lineLog{}, beh: newFakeBehavior(), done: make(chan error, 1)}
	h.coord = newCountStore(h.mem)
	eph := memory.NewEphemeralStore()
	clock := memory.NewClock(t0)
	timers := NewFakeTimers(clock)
	cfg := Config{NodeID: nodeA, LeaseTTL: ttl, PollInterval: time.Second, MaxResidents: 4,
		IdleHibernate: 4 * time.Minute, OutboxMaxLen: 100, DeltaMaxLen: 100, StreamTTL: time.Hour}
	h.node = New(cfg, Deps{Coord: h.coord, Streams: eph, Fleet: eph, Behavior: h.beh, Clock: clock, Timers: timers,
		Logger: slog.New(h.logs)})
	h.ticks = newTickHandle(t, clock, timers, h.node)
	h.ctx, h.stop = context.WithCancel(context.Background())
	t.Cleanup(h.join)

	// one resident whose turn is held in its step, so its lease is renewed
	ctx := context.Background()
	sid := id("session")
	root := domain.Agent{ID: id("root"), SessionID: sid, DefinitionURN: "care:root:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)},
		Status:  domain.AgentInitializing, State: raw(`{"n":0}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0}
	ses := domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)},
		Status: domain.SessionRunning, CreatedAt: t0}
	require.NoError(t, h.mem.CreateSession(ctx, ses, []domain.Agent{root},
		[]domain.Message{{ID: id("boot"), SessionID: sid, ToAgent: root.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	c, ok, err := h.mem.ClaimAgent(ctx, root.ID, nodeA, ttl, t0)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.mem, c.Due, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning, Done: true}}, t0))
	require.NoError(t, h.mem.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
	_, _, err = h.mem.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: sid, ToAgent: root.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"hi"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(t, err)

	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.live = true
	go func() { h.done <- h.node.Run(h.ctx) }()
	recv(t, h.node.Ready(), "node ready")
	h.node.Kick()
	recv(t, h.beh.started, "the turn")
	h.release = recv(t, h.beh.steps, "the turn's step, held").Release
	h.coord.close(0) // from here the calls are counted apart (the store itself stays open)
	return h
}

func (h *outageHarness) join() {
	if h.release != nil {
		close(h.release)
		h.release = nil
	}
	h.stop()
	if h.live {
		h.live = false
		recv(h.t, h.done, "Run returns at the test's end")
	}
}

func (h *outageHarness) tick(n int) {
	h.t.Helper()
	for i := 0; i < n; i++ {
		h.ticks.Tick(time.Second)
	}
}

func (h *outageHarness) unavailableLines(kind string) []logLine {
	return h.logs.with(kind, "the store is unavailable")
}

func (h *outageHarness) againLines(kind string) []logLine {
	return h.logs.with(kind, "the store answers again")
}

// Unavailable for 15 ticks: one line per call kind, the calls still made
// every tick; the store answering again: one line per kind with its count;
// a second outage: its own one line.
func TestAnOutageIsOneLineAndItsEndOneLine(t *testing.T) {
	h := newOutageHarness(t)

	h.mem.Unavailable(true)
	h.tick(15)
	calls := h.coord.calls(true)
	assert.Equal(t, 15, calls["ClaimDue"], "the poll still tries every tick")
	assert.Positive(t, calls["RenewLeases"])
	assert.Positive(t, calls["Sweep"])
	assert.Positive(t, calls["StreamBacklog"])
	for _, kind := range outageKinds {
		assert.Len(t, h.unavailableLines(kind), 1, "%s: one line for the outage, not one a tick", kind)
		assert.Empty(t, h.againLines(kind), "%s: not answering yet", kind)
	}
	for _, ln := range h.logs.with("claim due failed") {
		assert.NotEqual(t, "claim due failed", ln.msg, "the old line is not logged for an unavailable store")
	}

	failed := map[string]int{"claim due": calls["ClaimDue"], "renew leases": calls["RenewLeases"],
		"sweep": calls["Sweep"], "stream backlog lookup": calls["StreamBacklog"]}
	h.mem.Unavailable(false)
	h.tick(10)
	for _, kind := range outageKinds {
		again := h.againLines(kind)
		require.Len(t, again, 1, "%s: one line when the store answers again", kind)
		assert.EqualValues(t, failed[kind], again[0].attrs["failed"], "%s: the calls that failed", kind)
		assert.Equal(t, slog.LevelInfo, again[0].level)
		assert.Contains(t, again[0].attrs, "unavailable_for")
	}
	assert.Equal(t, 25, h.coord.calls(true)["ClaimDue"], "the poll was never skipped")

	h.mem.Unavailable(true)
	h.tick(15)
	for _, kind := range outageKinds {
		assert.Len(t, h.unavailableLines(kind), 2, "%s: the second outage has its own line", kind)
		assert.Len(t, h.againLines(kind), 1, "%s: and no recovery yet", kind)
	}
	assert.Equal(t, 40, h.coord.calls(true)["ClaimDue"], "the poll made every one of its 40 calls")
}

// An outage's recovery line carries how long it lasted by the node's clock.
func TestAnOutageEndsWithItsDuration(t *testing.T) {
	h := newOutageHarness(t)
	h.mem.Unavailable(true)
	h.tick(5)
	h.mem.Unavailable(false)
	h.tick(1)
	again := h.againLines("claim due")
	require.Len(t, again, 1)
	assert.Equal(t, 5*time.Second, again[0].attrs["unavailable_for"], "from the first failure to the first answer")
	assert.EqualValues(t, 5, again[0].attrs["failed"])
}

// A failure that is not unavailable is logged every time, as before.
func TestAFailureThatIsNotUnavailableIsLoggedEveryTime(t *testing.T) {
	h := newOutageHarness(t)
	for i := 0; i < 5; i++ {
		h.mem.FailNext("ClaimDue", domain.Internal("store broke", nil))
		h.tick(1)
	}
	assert.Len(t, h.logs.with("claim due failed"), 5, "each internal failure is its own line")
	assert.Empty(t, h.unavailableLines("claim due"))
	assert.Empty(t, h.againLines("claim due"))
}
