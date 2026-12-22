package runtime

import (
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/sqlite"
)

// A node over a real SQLite store whose database is closed: every kernel
// call answers as a store that cannot be reached (coordtest RunDown). A
// closed store is the node shutting down, or a crash, or an operator who
// closed the database under it. Whatever each call answers, the node's
// loops make at most their one call per tick (counted against the
// injected timers, never real time), no turn holds the node's exit, the
// node stops, nothing panics, the log grows by a bounded number of lines
// per tick, and once Run has returned nothing calls the store again.
//
// The root (app.go App.Run) cancels the node, waits for it (bounded by
// shutdownGrace), and only then closes the stores: that order is the first
// test. A node whose components outlived the grace, or a store closed
// under a live node, is the other order: the second and third.

// closedHarness is one node over a SQLite store in a temporary file, its
// calls counted, its log lines counted.
type closedHarness struct {
	t      *testing.T
	db     *sqlite.Store
	coord  *countStore
	eph    *memory.EphemeralStore
	clock  *memory.Clock
	timers *FakeTimers
	ticks  *tickHandle
	beh    *fakeBehavior
	node   *Node
	logs   *lineCount
	ctx    context.Context
	cancel context.CancelFunc
	done   chan error
	live   bool // Run was started by start and its return not yet received
	ends   chan turnEnd
	idles  chan string
}

func newClosedHarness(t *testing.T) *closedHarness {
	t.Helper()
	db, err := sqlite.Open(filepath.Join(t.TempDir(), "arbor.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	h := &closedHarness{
		t: t, db: db, coord: newCountStore(db), eph: memory.NewEphemeralStore(), clock: memory.NewClock(t0),
		beh: newFakeBehavior(), logs: &lineCount{t: t},
		done: make(chan error, 1), ends: make(chan turnEnd, 64), idles: make(chan string, 64),
	}
	h.timers = NewFakeTimers(h.clock)
	cfg := Config{NodeID: nodeA, LeaseTTL: ttl, PollInterval: time.Second, MaxResidents: 4,
		IdleHibernate: 4 * time.Minute, OutboxMaxLen: 100, DeltaMaxLen: 100, StreamTTL: time.Hour}
	h.node = New(cfg, Deps{Coord: h.coord, Streams: h.eph, Fleet: h.eph, Behavior: h.beh, Clock: h.clock, Timers: h.timers,
		Logger: slog.New(h.logs)})
	h.node.hooks.turnEnd = func(agentID string, epoch int64, o turnExit) { h.ends <- turnEnd{agentID, epoch, o} }
	h.node.hooks.idle = func(agentID string) { h.idles <- agentID }
	h.ticks = newTickHandle(t, h.clock, h.timers, h.node)
	h.ctx, h.cancel = context.WithCancel(context.Background())
	t.Cleanup(h.join)
	return h
}

// join cancels the node and, where a test left it running, waits for Run
// to return: the node logs to the test (lineCount), and a line written
// after the test returned races with the test's end.
func (h *closedHarness) join() {
	h.cancel()
	if !h.live {
		return
	}
	h.live = false
	recv(h.t, h.done, "Run returns at the test's end")
}

func (h *closedHarness) start() {
	h.live = true
	go func() { h.done <- h.node.Run(h.ctx) }()
	recv(h.t, h.node.Ready(), "node ready")
}

// forest writes one session with one booted root to the store, and posts
// it a message.
func (h *closedHarness) forest() domain.Agent {
	h.t.Helper()
	ctx := context.Background()
	sid := id("session")
	root := domain.Agent{ID: id("root"), SessionID: sid, DefinitionURN: "care:root:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)},
		Status:  domain.AgentInitializing, State: raw(`{"n":0}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0}
	ses := domain.Session{ID: sid, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)},
		Status: domain.SessionRunning, CreatedAt: t0}
	require.NoError(h.t, h.db.CreateSession(ctx, ses, []domain.Agent{root},
		[]domain.Message{{ID: id("boot"), SessionID: sid, ToAgent: root.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}, nil))
	c, ok, err := h.db.ClaimAgent(ctx, root.ID, nodeA, ttl, t0)
	require.NoError(h.t, err)
	require.True(h.t, ok)
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.db, c.Due, domain.StepCommit{AgentID: root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA,
		Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{c.Due[0].Seq}, Status: domain.AgentRunning, Done: true}}, t0))
	require.NoError(h.t, h.db.ReleaseLease(ctx, root.ID, c.Agent.Epoch))
	_, _, err = h.db.InsertMessage(ctx, domain.Message{ID: id("msg"), SessionID: sid, ToAgent: root.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"hi"}`), DeliverAt: t0, CreatedAt: t0}, t0)
	require.NoError(h.t, err)
	return root
}

// closeStore closes the database under the node; the calls from here on
// are counted apart.
func (h *closedHarness) closeStore() {
	h.t.Helper()
	h.coord.close(h.logs.n.Load())
	require.NoError(h.t, h.db.Close())
}

// tick moves the clock one poll interval, fires what is due, and returns
// once every loop whose timer fired has finished its pass: the poll has
// reached the closed store, the renewal has made its call and judged its
// residents, the sweep is done, each with its next timer armed (the tick
// handle, handle_test.go). A loop the scheduler ran late would otherwise arm
// its next tick from a later clock and skip periods, or make its call after
// the turn had ended: on a loaded machine the renewal's loop first ran after
// the turn had ended, and renewed nothing.
func (h *closedHarness) tick() {
	h.t.Helper()
	h.ticks.Tick(time.Second)
}

// stop cancels the node and waits for Run to return.
func (h *closedHarness) stop() {
	h.t.Helper()
	h.cancel()
	h.live = false
	assert.NoError(h.t, recv(h.t, h.done, "Run returns"))
	recv(h.t, h.node.Stopped(), "the node is stopped")
}

// The root's order: the node stops, then the store closes. The idle
// resident's lease is given back while the store is open, and once the
// store is closed nothing calls it, however far the clock moves.
func TestAStoreClosedAfterTheNodeStoppedIsNeverCalled(t *testing.T) {
	h := newClosedHarness(t)
	root := h.forest()
	h.start()
	h.node.Kick()
	recv(t, h.beh.started, "the turn")
	assert.Equal(t, exitFinal, recv(t, h.ends, "turn end").Outcome)
	recv(t, h.idles, "the resident holds its lease idle")
	h.stop()
	assert.Equal(t, 1, h.coord.calls(false)["ReleaseLease"], "the idle lease was given back before the store closed")
	a, err := h.db.GetAgent(context.Background(), root.ID)
	require.NoError(t, err)
	assert.Empty(t, a.LeaseHolder)

	h.closeStore()
	lines := h.logs.n.Load()
	for i := 0; i < 50; i++ {
		h.clock.Advance(ttl)
		h.timers.Fire()
	}
	assert.Empty(t, h.coord.calls(true), "nothing calls a store closed after the node stopped")
	assert.Equal(t, lines, h.logs.n.Load(), "nothing is logged")
}

// A node started on a store that is already closed fails its start: the
// watch is refused as unavailable (coordtest RunDown), Run returns the
// store's error, and no loop ever starts to poll the dead store.
func TestANodeStartedOnAClosedStoreFailsItsStart(t *testing.T) {
	h := newClosedHarness(t)
	h.forest()
	h.closeStore()
	go func() { h.done <- h.node.Run(h.ctx) }()
	err := recv(t, h.done, "Run returns")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "the store's error surfaces from Run: %v", err)
	assert.True(t, domain.IsRetryable(err), "%v", err)
	recv(t, h.node.Stopped(), "the node is stopped")
	for i := 0; i < 50; i++ {
		h.clock.Advance(ttl)
		h.timers.Fire()
	}
	assert.Equal(t, map[string]int{"WatchWork": 1}, h.coord.calls(true), "the watch, and nothing after it")
}

// A store closed under a running node, a turn in flight: each loop makes
// its one call per tick and logs one line for it, the node stops when
// asked, and after that nothing calls the store. The turn's step is held
// for 30 ticks, past the renewals' margin: its two renewals fail, so at the
// second (20s) the node can no longer prove it holds the lease and gives
// the turn up (docs/wake-path.md W20); the step that returns afterwards is
// not committed, no crash marker is tried, and a lost lease is never
// released. (Before 2026-11-12 the turn ran on unproven, and its commit,
// its crash marker and its release each failed once:
// TestAStoreClosedUnderARunningNodeBeforeTheMargin keeps that path, the
// step returning before the margin.)
func TestAStoreClosedUnderARunningNode(t *testing.T) {
	const ticks = 60
	end, after := storeClosedUnderARunningNode(t, ticks, ticks/2)
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome, "given up at the margin while the store was closed")
	assert.Zero(t, after["CommitStep"], "the given-up turn commits nothing: no step, no crash marker")
	assert.Zero(t, after["ReleaseLease"], "a lost lease is never released")
}

// The same, the step returning at 15s, before the renewals' margin: the
// turn's commit fails, its crash marker fails, the turn ends as a crash and
// its lease release fails, each once. The marker fails at its read of the
// actor's activity, before its commit: the step's commit failed and may have
// applied, so the marker's activity is read again from the ledger, and a
// read that fails fails the marker (activity_note.go, activityOf).
func TestAStoreClosedUnderARunningNodeBeforeTheMargin(t *testing.T) {
	const ticks = 60
	end, after := storeClosedUnderARunningNode(t, ticks, 15)
	assert.Equal(t, domain.TurnEndCrash, end.Outcome.Reason, "the commit failed: a crash, recorded nowhere")
	assert.Equal(t, 1, after["CommitStep"], "the step's commit, once")
	assert.Equal(t, 1, after["ActorLedger"], "its crash marker's read of the actor's activity, once: the marker fails there")
	assert.LessOrEqual(t, after["ReleaseLease"], 1, "the crashed turn's lease handed back once")
}

// storeClosedUnderARunningNode closes the store under a node whose turn is
// held in its step, lets the step return after held ticks, runs the rest
// of ticks, stops the node, and asserts what both orders share; it returns
// the turn's end and the calls made on the closed store.
func storeClosedUnderARunningNode(t *testing.T, ticks, held int) (turnEnd, map[string]int) {
	t.Helper()
	h := newClosedHarness(t)
	h.forest()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.node.Kick()
	recv(t, h.beh.started, "the turn")
	step := recv(t, h.beh.steps, "the turn's step, held")

	h.closeStore()
	for i := 0; i < held; i++ {
		h.tick()
	}
	// The tick returns when each loop's pass is done, the renewal's call
	// and lapse check included (a renewal goroutine the scheduler ran late
	// once made its call after the step returned and the turn had ended,
	// finding no resident and calling nothing: pull request 195's
	// integration run). Every renewal of a period the turn held is done
	// before the step returns.
	close(step.Release)
	end := recv(t, h.ends, "the turn ends")
	for i := held; i < ticks; i++ {
		h.tick()
	}
	h.stop()

	after := h.coord.calls(true)
	t.Logf("calls on the closed store over %d ticks: %v; answers: %v; log lines after the close: %d", ticks, after, h.coord.answers(), h.logs.after(h.coord))
	assert.Equal(t, ticks, after["ClaimDue"], "one poll a tick, no more")
	// the renewal's and the sweeper's ticks are every 10s (LeaseTTL/3,
	// SweepInterval); each re-arms on its own goroutine, so one may slip
	// behind the poll's tick by a second: at most one call each per period
	assert.LessOrEqual(t, after["RenewLeases"], ticks/2/10, "one renewal every LeaseTTL/3 while the turn held the lease")
	assert.Positive(t, after["RenewLeases"])
	assert.LessOrEqual(t, after["Sweep"], ticks/10, "one sweep every SweepInterval")
	assert.Positive(t, after["Sweep"])
	assert.Equal(t, after["Sweep"], after["StreamBacklog"], "one re-pump read a sweep")
	assert.LessOrEqual(t, h.logs.after(h.coord), int64(2*ticks+20), "a bounded number of lines a tick")

	calls, lines := total(after), h.logs.n.Load()
	for i := 0; i < 50; i++ {
		h.clock.Advance(ttl)
		h.timers.Fire()
	}
	assert.Equal(t, calls, total(h.coord.calls(true)), "nothing calls the store once Run returned")
	assert.Equal(t, lines, h.logs.n.Load(), "nothing is logged once Run returned")
	return end, after
}

// The store closed as the node shuts down (a crash's order: the database
// goes first), a turn in flight that had committed a step: the turn's
// shutdown marker fails once, its lease release fails once, and Run
// returns; after that nothing calls the store.
func TestAStoreClosedAsTheNodeShutsDown(t *testing.T) {
	h := newClosedHarness(t)
	root := h.forest()
	h.beh.script(root.ID, domain.Step{Recorded: raw(`[{"role":"assistant","text":"thinking"}]`)})
	h.beh.set(func(b *fakeBehavior) { b.blockFrom = 2 })
	h.start()
	h.node.Kick()
	recv(t, h.beh.started, "the turn")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2, blocked until the shutdown")

	h.closeStore()
	h.stop()
	assert.Equal(t, domain.TurnEndCrash, recv(t, h.ends, "the turn ends").Outcome.Reason,
		"the shutdown's marker could not be written: a crash, recorded nowhere")
	after := h.coord.calls(true)
	t.Logf("calls on the closed store: %v; answers: %v; log lines after the close: %d", after, h.coord.answers(), h.logs.after(h.coord))
	assert.Equal(t, 1, after["CommitStep"], "the shutdown marker, once")
	assert.Equal(t, 1, after["ReleaseLease"], "the release at the shutdown, once")
	assert.LessOrEqual(t, total(after), 4)

	calls, lines := total(after), h.logs.n.Load()
	for i := 0; i < 50; i++ {
		h.clock.Advance(ttl)
		h.timers.Fire()
	}
	assert.Equal(t, calls, total(h.coord.calls(true)), "nothing calls the store once Run returned")
	assert.Equal(t, lines, h.logs.n.Load(), "nothing is logged once Run returned")
}

func total(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// countStore counts every call the node makes of its store (the methods
// runtime's non-test code calls: grep n.d.Coord), before and after the
// close, and the codes the store answered after it.
type countStore struct {
	Store
	mu       sync.Mutex
	closed   bool
	before   map[string]int
	after    map[string]int
	codes    map[string]int
	closedAt int64         // log lines when the store closed
	polls    chan struct{} // a ClaimDue made after the close
}

func newCountStore(s Store) *countStore {
	return &countStore{Store: s, before: map[string]int{}, after: map[string]int{}, codes: map[string]int{}, polls: make(chan struct{}, 1024)}
}

func (s *countStore) close(lines int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed, s.closedAt = true, lines
}

func (s *countStore) note(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.before[op]++
		return
	}
	s.after[op]++
	code := "ok"
	if de := domain.As(err); de != nil {
		code = de.Code
		if de.Retryable {
			code += " (retryable)"
		}
	} else if err != nil {
		code = "not a domain error"
	}
	s.codes[op+": "+code]++
}

func (s *countStore) calls(closed bool) map[string]int {
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.before
	if closed {
		src = s.after
	}
	out := map[string]int{}
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (s *countStore) answers() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.codes))
	for k := range s.codes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return strings.Join(keys, "; ")
}

func (s *countStore) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	ch, err := s.Store.WatchWork(ctx)
	s.note("WatchWork", err)
	return ch, err
}

func (s *countStore) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	ch, err := s.Store.WatchEvict(ctx)
	s.note("WatchEvict", err)
	return ch, err
}

func (s *countStore) GetAgent(ctx context.Context, id string) (domain.Agent, error) {
	a, err := s.Store.GetAgent(ctx, id)
	s.note("GetAgent", err)
	return a, err
}

func (s *countStore) GetSession(ctx context.Context, id string) (domain.Session, error) {
	v, err := s.Store.GetSession(ctx, id)
	s.note("GetSession", err)
	return v, err
}

func (s *countStore) PeekDue(ctx context.Context, agentID string, now time.Time) ([]domain.Message, error) {
	v, err := s.Store.PeekDue(ctx, agentID, now)
	s.note("PeekDue", err)
	return v, err
}

func (s *countStore) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	c, ok, err := s.Store.ClaimAgent(ctx, agentID, node, ttl, now)
	s.note("ClaimAgent", err)
	return c, ok, err
}

func (s *countStore) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	v, err := s.Store.ClaimDue(ctx, node, ttl, limit, now)
	s.note("ClaimDue", err)
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		s.polls <- struct{}{}
	}
	return v, err
}

func (s *countStore) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	v, err := s.Store.RenewLeases(ctx, node, ids, ttl, now)
	s.note("RenewLeases", err)
	return v, err
}

func (s *countStore) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	err := s.Store.ReleaseLease(ctx, agentID, epoch)
	s.note("ReleaseLease", err)
	return err
}

func (s *countStore) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	err := s.Store.CommitStep(ctx, c, now)
	s.note("CommitStep", err)
	return err
}

func (s *countStore) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	v, err := s.Store.Sweep(ctx, now)
	s.note("Sweep", err)
	return v, err
}

func (s *countStore) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	v, err := s.Store.StreamBacklog(ctx, q)
	s.note("StreamBacklog", err)
	return v, err
}

func (s *countStore) MarkDelivered(ctx context.Context, bindingID string, pos int64, now time.Time) error {
	err := s.Store.MarkDelivered(ctx, bindingID, pos, now)
	s.note("MarkDelivered", err)
	return err
}

func (s *countStore) ActorLedger(ctx context.Context, sessionID, agentID string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	v, err := s.Store.ActorLedger(ctx, sessionID, agentID, from, limit, backward)
	s.note("ActorLedger", err)
	return v, err
}

// lineCount is a slog handler that counts the node's lines (and writes
// them to the test's log).
type lineCount struct {
	t *testing.T
	n atomic.Int64
}

func (l *lineCount) Enabled(context.Context, slog.Level) bool { return true }

func (l *lineCount) Handle(_ context.Context, r slog.Record) error {
	n := l.n.Add(1)
	var b strings.Builder
	r.Attrs(func(a slog.Attr) bool {
		b.WriteString(" " + a.String())
		return true
	})
	l.t.Logf("%d %s %s%s", n, r.Level, r.Message, b.String())
	return nil
}

func (l *lineCount) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *lineCount) WithGroup(string) slog.Handler      { return l }

// after is the lines logged since the store closed.
func (l *lineCount) after(s *countStore) int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return l.n.Load() - s.closedAt
}
