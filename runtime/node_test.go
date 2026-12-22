package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/memory"
)

var t0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

const (
	nodeA   = "node-a"
	nodeB   = "node-b"
	ttl     = 30 * time.Second
	waitFor = 10 * time.Second // deadline guard on channel receives; never used to pass time
)

var counter struct {
	sync.Mutex
	n int
}

func id(prefix string) string {
	counter.Lock()
	defer counter.Unlock()
	counter.n++
	return fmt.Sprintf("%s-%d", prefix, counter.n)
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// zeroWake keeps every wait at zero so scenarios never depend on timers
// unless they mean to.
const zeroWake = `{"debounce":0,"debounceInitial":0,"debounceAfterTurns":1,"mergeMidTurn":true,"maxSteps":25}`

// harness is one node over in-memory stores, a controllable clock and timer
// source, and a scripted behavior.
type harness struct {
	t      *testing.T
	ctx    context.Context
	cancel context.CancelFunc
	coord  *memory.CoordinationStore
	// store is what the helpers below write and read through: coord,
	// unless a test runs the node over another store (the wake path's
	// orderings on SQLite and Postgres, wakestores_integration_test.go)
	store  Store
	eph    *memory.EphemeralStore
	clock  *memory.Clock
	timers *FakeTimers
	ticks  *tickHandle // the one way to move the timers and wait for what the tick caused (handle_test.go)
	beh    *fakeBehavior
	node   *Node
	cfg    Config

	turnEnds     chan turnEnd
	otherEnds    []turnEnd // received by turnEndOf for another agent, not yet asked for
	idles        chan string
	hibernates   chan string
	unregistered chan string
	reflections  chan struct{}
	done         chan error
	stopped      bool
}

type turnEnd struct {
	AgentID string
	Epoch   int64
	Outcome turnExit
}

func newHarness(t *testing.T, mod func(*Config)) *harness {
	t.Helper()
	return newHarnessTraced(t, mod, nil)
}

func newHarnessTraced(t *testing.T, mod func(*Config), tracer trace.Tracer) *harness {
	t.Helper()
	return newHarnessDeps(t, mod, func(d *Deps) { d.Tracer = tracer })
}

// newHarnessDeps is newHarness with the node's Deps open to the test after
// the harness filled them.
func newHarnessDeps(t *testing.T, mod func(*Config), deps func(*Deps)) *harness {
	t.Helper()
	h := &harness{
		t:            t,
		coord:        memory.NewCoordinationStore(),
		eph:          memory.NewEphemeralStore(),
		clock:        memory.NewClock(t0),
		beh:          newFakeBehavior(),
		turnEnds:     make(chan turnEnd, 64),
		idles:        make(chan string, 64),
		hibernates:   make(chan string, 64),
		unregistered: make(chan string, 64),
		reflections:  make(chan struct{}, 64),
		done:         make(chan error, 1),
	}
	h.store = h.coord
	h.timers = NewFakeTimers(h.clock)
	h.cfg = Config{
		NodeID: nodeA, LeaseTTL: ttl, PollInterval: time.Second, MaxResidents: 4,
		IdleHibernate: 4 * time.Minute, OutboxMaxLen: 100, DeltaMaxLen: 100, StreamTTL: time.Hour,
	}
	if mod != nil {
		mod(&h.cfg)
	}
	d := Deps{
		Coord: h.coord, Streams: h.eph, Fleet: h.eph, Behavior: h.beh, Clock: h.clock, Timers: h.timers,
		Logger: slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug})),
		// no resident leaves the table with its turn running
		UnregisteredInTurn: func(id string) { t.Errorf("%s was unregistered with its turn still running", id) },
	}
	if deps != nil {
		deps(&d)
	}
	h.node = New(h.cfg, d)
	h.node.hooks.turnEnd = func(agentID string, epoch int64, o turnExit) {
		h.turnEnds <- turnEnd{agentID, epoch, o}
	}
	h.node.hooks.idle = func(agentID string) { h.idles <- agentID }
	h.node.hooks.hibernated = func(agentID string) { h.hibernates <- agentID }
	h.node.hooks.unregistered = func(agentID string) { h.unregistered <- agentID }
	h.node.hooks.reflected = func() { h.reflections <- struct{}{} }
	h.ticks = newTickHandle(t, h.clock, h.timers, h.node)
	h.ctx, h.cancel = context.WithCancel(context.Background())
	t.Cleanup(h.stop)
	return h
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) { w.t.Log(string(p)); return len(p), nil }

func (h *harness) start() {
	go func() { h.done <- h.node.Run(h.ctx) }()
	recv(h.t, h.node.Ready(), "node ready")
}

// stop ends the node and waits for it; a second call is a no-op so a test
// may stop early to observe the shutdown.
func (h *harness) stop() {
	if h.stopped {
		return
	}
	h.stopped = true
	h.cancel()
	select {
	case err := <-h.done:
		assert.NoError(h.t, err)
	case <-time.After(waitFor):
		h.t.Error("node did not stop")
	}
}

// turnEndOf receives agentID's next turn end. Two agents' turns end on
// their own goroutines, so with more than one agent running their ends can
// reach turnEnds in either order (a tapped agent's whole turn may finish
// before the source's host reports its own end); ends of other agents are
// kept for a later turnEndOf.
func (h *harness) turnEndOf(agentID, what string) turnEnd {
	h.t.Helper()
	for i, e := range h.otherEnds {
		if e.AgentID == agentID {
			h.otherEnds = append(h.otherEnds[:i], h.otherEnds[i+1:]...)
			return e
		}
	}
	for {
		e := recv(h.t, h.turnEnds, what)
		if e.AgentID == agentID {
			return e
		}
		h.otherEnds = append(h.otherEnds, e)
	}
}

func recv[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(waitFor):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// forest is one session with one agent under test (root). A forest created
// with a parent has root as a child of parent; the parent is never hosted
// here (its boot message is far in the future and its lease is held by
// another node) so only root ever runs and the parent's inbox can be read.
type forest struct {
	session domain.Session
	root    domain.Agent
	parent  domain.Agent
}

// forestOpts tunes createForestWith.
type forestOpts struct {
	modules map[string]json.RawMessage
	labels  map[string]string
	child   bool            // root gets a parent agent in the same session
	state   json.RawMessage // root's initial state; default {"n":0}
	caps    []domain.Cap    // root's caps
	// revision is the session's pinned revision (rN); 0: none
	revision int
	// partition and mode are the session's partition and its mode; "": none
	partition string
	mode      domain.PartitionMode
	// kind is the session's kind; "": live
	kind domain.SessionKind
	// manifest is the session's pinned manifest; nil: none
	manifest json.RawMessage
	// params is the session's pinned params (a budget among them); nil: {}
	params json.RawMessage
}

func (h *harness) createForest(modules map[string]json.RawMessage) forest {
	h.t.Helper()
	return h.createForestWith(forestOpts{modules: modules})
}

func (h *harness) createForestWith(o forestOpts) forest {
	h.t.Helper()
	sid := id("session")
	modules := o.modules
	if modules == nil {
		modules = map[string]json.RawMessage{}
	}
	if _, ok := modules[domain.ModuleWake]; !ok {
		modules[domain.ModuleWake] = raw(zeroWake)
	}
	state := o.state
	if state == nil {
		state = raw(`{"n":0}`)
	}
	root := domain.Agent{
		ID: id("root"), SessionID: sid, DefinitionURN: "care:root:1", Modules: modules,
		Status: domain.AgentInitializing, State: state,
		MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0, Caps: o.caps,
	}
	params := o.params
	if params == nil {
		params = raw(`{}`)
	}
	ses := domain.Session{
		ID:         sid,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Revision: o.revision, Partition: o.partition, PartitionMode: o.mode, Params: params, Manifest: o.manifest},
		Status:     domain.SessionRunning,
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}}},
		Kind:      o.kind,
		Labels:    o.labels,
		CreatedAt: t0,
	}
	agents := []domain.Agent{root}
	boots := []domain.Message{{ID: id("boot"), SessionID: sid, ToAgent: root.ID, Kind: domain.KindBoot,
		Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}}
	var parent domain.Agent
	if o.child {
		// The parent is resident on another node (live lease held by nodeB)
		// so a child_report waking it never gets it claimed and hosted here;
		// its inbox stays inspectable.
		leased := t0.Add(100 * time.Hour)
		parent = domain.Agent{
			ID: id("parent"), SessionID: sid, DefinitionURN: "care:parent:1",
			Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)},
			Status:  domain.AgentRunning, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0,
			Epoch: 1, LeaseHolder: nodeB, LeaseExpiresAt: &leased,
		}
		root.ParentID = parent.ID
		root.DefinitionURN = "care:worker:1"
		agents = []domain.Agent{parent, root}
		boots = append(boots, domain.Message{ID: id("boot"), SessionID: sid, ToAgent: parent.ID, Kind: domain.KindBoot,
			Payload: raw(`{}`), DeliverAt: t0.Add(100 * time.Hour), CreatedAt: t0})
	}
	var binds []domain.Binding
	if o.child {
		// as spawn would have made it: the child's outbox to the parent
		binds = append(binds, domain.SpawnBinding(root, parent, nil))
	}
	require.NoError(h.t, h.store.CreateSession(context.Background(), ses, agents, boots, binds))
	return forest{session: ses, root: root, parent: parent}
}

func exposed() map[string]json.RawMessage {
	return map[string]json.RawMessage{domain.ModuleHTTP: raw(`{"path":"/chat","admits":["customer"]}`)}
}

// bootDirect claims and commits the boot turn against the store so the node
// only ever sees ordinary turns.
func (h *harness) bootDirect(f forest) domain.Agent {
	h.t.Helper()
	ctx := context.Background()
	c, ok, err := h.store.ClaimAgent(ctx, f.root.ID, nodeA, ttl, h.clock.Now())
	require.NoError(h.t, err)
	require.True(h.t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(h.t, coordtest.CommitStamped(ctx, h.store, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeA, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs, Status: domain.AgentRunning, Done: true}}, h.clock.Now()))
	require.NoError(h.t, h.store.ReleaseLease(ctx, f.root.ID, c.Agent.Epoch))
	a, err := h.store.GetAgent(ctx, f.root.ID)
	require.NoError(h.t, err)
	return a
}

func (h *harness) post(f forest, text string, at time.Time) int64 {
	h.t.Helper()
	seq, _, err := h.store.InsertMessage(context.Background(), domain.Message{
		ID: id("msg"), SessionID: f.session.ID, ToAgent: f.root.ID, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"` + text + `"}`), DeliverAt: at, CreatedAt: h.clock.Now(),
		TraceContext: "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01",
	}, h.clock.Now())
	require.NoError(h.t, err)
	return seq
}

// report inserts a due child_report to the root from a child id.
func (h *harness) report(f forest, from string) int64 {
	h.t.Helper()
	seq, _, err := h.store.InsertMessage(context.Background(), domain.Message{
		ID: id("report"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: from, Kind: domain.KindChildReport,
		Payload: raw(`{"text":"done","exit_reason":"completed","from":"` + from + `"}`), DeliverAt: h.clock.Now(), CreatedAt: h.clock.Now(),
	}, h.clock.Now())
	require.NoError(h.t, err)
	return seq
}

func (h *harness) agent(id string) domain.Agent {
	h.t.Helper()
	a, err := h.store.GetAgent(context.Background(), id)
	require.NoError(h.t, err)
	return a
}

func (h *harness) steps(agentID string, epoch int64) []domain.TurnStep {
	h.t.Helper()
	st, err := h.store.LoadSteps(context.Background(), agentID, epoch)
	require.NoError(h.t, err)
	return st
}

func (h *harness) stream(key domain.Key) []domain.Entry {
	h.t.Helper()
	b, err := h.eph.ReadStreams(context.Background(), []domain.StreamRead{{Key: key}}, 100, false, h.clock.Now())
	require.NoError(h.t, err)
	if len(b) == 0 {
		return nil
	}
	return b[0].Entries
}

// unpumped is the stream backlog: entries the pump has not appended yet.
func (h *harness) unpumped() []domain.StreamEntry {
	h.t.Helper()
	out, err := h.coord.StreamBacklog(context.Background(), domain.StreamQuery{})
	require.NoError(h.t, err)
	return out
}

// streamEntryIDOf is the stream id of the root's newest outbox entry ({pos}-0).
func (h *harness) streamEntryIDOf(rootID string) string {
	h.t.Helper()
	a := h.agent(rootID)
	rows, err := h.coord.LedgerSince(context.Background(), a.SessionID, 0, 0)
	require.NoError(h.t, err)
	var pos int64
	for _, r := range rows {
		if r.Entry == "outbox" && r.FromAgent == rootID {
			pos = r.Pos
		}
	}
	return domain.StreamEntryID(pos).String()
}

func reply(text string) domain.Step {
	return domain.Step{Recorded: raw(`[{"role":"assistant","text":"` + text + `"}]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{Kind: "reply", Payload: raw(`{"text":"` + text + `"}`)})}, Done: true}
}

// ---- (a) notice -> claim -> step -> final commit -> pump --------------------

func TestNoticeRunsTurnAndPumpsOutbox(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(exposed())
	h.bootDirect(f)
	h.start()

	h.beh.script(f.root.ID, reply("hello"))
	seq := h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	assert.Equal(t, f.root.ID, tc.Agent.ID)
	assert.Equal(t, int64(2), tc.Agent.Epoch)
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, seq, tc.Batch[0].Seq)
	assert.Equal(t, "cust-1", tc.Identity.Subject)
	assert.NotNil(t, tc.Deltas, "exposed agents get a delta sink")

	call := recv(t, h.beh.steps, "step 1")
	assert.Equal(t, 1, call.Step)
	assert.Empty(t, call.Merged)

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed)

	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1)
	assert.Equal(t, h.streamEntryIDOf(f.root.ID), entries[0].ID.String(), "explicit id {pos}-0")
	assert.Equal(t, "reply", entries[0].Fields["kind"])
	assert.JSONEq(t, `{"text":"hello"}`, entries[0].Fields["payload"])
	assert.Empty(t, h.unpumped(), "marked delivered after the append")

	a := h.agent(f.root.ID)
	assert.Equal(t, 2, a.TurnCount)
	assert.Equal(t, nodeA, a.LeaseHolder, "resident after the turn")
	assert.Equal(t, 1, h.node.Residents())
}

// ---- (b) two due messages, one turn -----------------------------------------

func TestTwoDueMessagesOneTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	s1 := h.post(f, "one", h.clock.Now())
	s2 := h.post(f, "two", h.clock.Now())
	h.start()
	h.node.Kick()

	tc := recv(t, h.beh.started, "Receive")
	require.Len(t, tc.Batch, 2)
	assert.NotNil(t, tc.Deltas, "a root streams whether or not it is exposed")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.Equal(t, []int64{s1, s2}, st[0].Processed)
	assert.Equal(t, 1, h.node.Residents())
}

// A child its parent spawned with expose (the row carries the parent's http
// module) speaks as a root does: its turn gets a delta sink, and what it
// sends outside is its own outbox's, pumped to the clients under its id. A
// child spawned without it gets none: its words are its parent's to hear.
func TestAnExposedChildStreamsAndSpeaksAsItself(t *testing.T) {
	for _, tc := range []struct {
		name    string
		modules map[string]json.RawMessage
		streams bool
	}{{"exposed", exposed(), true}, {"not exposed", nil, false}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, nil)
			f := h.createForestWith(forestOpts{child: true, modules: tc.modules})
			h.bootDirect(f)
			h.start()
			h.beh.script(f.root.ID, reply("hello"))
			h.post(f, "hi", h.clock.Now())
			act := recv(t, h.beh.started, "Receive")
			recv(t, h.beh.steps, "step 1")
			recv(t, h.turnEnds, "turn end")
			if !tc.streams {
				assert.Nil(t, act.Deltas, "an unexposed child streams to no one")
				return
			}
			assert.NotNil(t, act.Deltas, "an exposed child streams its tokens")
			entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
			require.Len(t, entries, 1, "its reply is its own outbox's")
			assert.Equal(t, "reply", entries[0].Fields["kind"])
		})
	}
}

// ---- (c) mid-turn merge ------------------------------------------------------

func TestMidTurnMerge(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[]`)},
		domain.Step{Recorded: raw(`[]`), Done: true},
	)
	s1 := h.post(f, "one", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	c1 := recv(t, h.beh.steps, "step 1")
	s2 := h.post(f, "two", h.clock.Now()) // lands while step 1 is running
	close(c1.Release)

	c2 := recv(t, h.beh.steps, "step 2")
	require.Len(t, c2.Merged, 1)
	assert.Equal(t, s2, c2.Merged[0].Seq)
	close(c2.Release)
	recv(t, h.turnEnds, "turn end")

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 2)
	assert.Equal(t, []int64{s1}, st[0].Processed)
	assert.Equal(t, []int64{s2}, st[1].Processed)
	assert.True(t, st[1].Final)
}

// ---- (d) spawn boots the child on the same node -----------------------------

func TestSpawnBootsChildImmediately(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ClaimDelayBase = time.Hour }) // unhinted claims would wait
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()

	child := domain.Agent{
		ID: id("child"), SessionID: f.session.ID, ParentID: f.root.ID, DefinitionURN: "care:worker:1",
		Modules: map[string]json.RawMessage{domain.ModuleWake: raw(zeroWake)}, State: raw(`{}`),
		MaxLifetimeAt: t0.Add(time.Hour), CreatedAt: t0,
	}
	boot := domain.Message{ID: id("boot"), SessionID: f.session.ID, ToAgent: child.ID, FromAgent: f.root.ID,
		Kind: domain.KindBoot, Payload: raw(`{"task":"go"}`)}
	h.beh.script(f.root.ID, domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.SpawnSend(child, boot)}, Done: true})
	h.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), Status: domain.AgentRunning, Done: true})
	h.post(f, "spawn", h.clock.Now())

	tc := recv(t, h.beh.started, "parent Receive")
	assert.Equal(t, f.root.ID, tc.Agent.ID)
	recv(t, h.beh.steps, "parent step")

	tc = recv(t, h.beh.started, "child Receive")
	assert.Equal(t, child.ID, tc.Agent.ID)
	assert.Equal(t, int64(1), tc.Agent.Epoch)
	require.Len(t, tc.Batch, 1)
	assert.Equal(t, domain.KindBoot, tc.Batch[0].Kind)
	recv(t, h.beh.steps, "child step")

	ends := map[string]turnExit{}
	for range 2 {
		e := recv(t, h.turnEnds, "turn end")
		ends[e.AgentID] = e.Outcome
	}
	assert.Equal(t, map[string]turnExit{f.root.ID: exitFinal, child.ID: exitFinal}, ends)
	assert.Equal(t, domain.AgentRunning, h.agent(child.ID).Status)
	assert.Equal(t, nodeA, h.agent(child.ID).LeaseHolder)
	assert.Equal(t, 2, h.node.Residents())
}

// ---- (e) zombie: stale commit rejected -------------------------------------

func TestStaleCommitEndsTurn(t *testing.T) {
	// The evict notice is lost, so the late commit reaches the fence (an
	// evicted turn commits nothing: TestEvictedMidStepCommitsNothing).
	h := newHarnessDeps(t, nil, func(d *Deps) { d.Coord = deafCoord{d.Coord} })
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	oldEpoch := tc.Agent.Epoch
	c1 := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(ttl + time.Second)
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok, "node-b steals the expired lease")
	close(c1.Release)

	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndStale), end.Outcome)
	assert.Equal(t, oldEpoch, end.Epoch)
	assert.Empty(t, h.steps(f.root.ID, oldEpoch), "nothing written under the stale epoch")
	assert.Equal(t, nodeB, h.agent(f.root.ID).LeaseHolder, "the thief's lease is untouched")
	assert.Equal(t, 0, h.node.Residents())
}

// ---- (f) evict notice cancels a running turn -------------------------------

func TestEvictCancelsRunningTurn(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")

	h.clock.Advance(ttl + time.Second)
	_, ok, err := h.coord.ClaimAgent(context.Background(), f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)

	recv(t, call.Ctx.Done(), "turn ctx cancelled")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndLeaseLost), end.Outcome)
	assert.Equal(t, 0, h.node.Residents())
	assert.Equal(t, nodeB, h.agent(f.root.ID).LeaseHolder)
}

// ---- (g) resume passes prior steps to the behavior -------------------------

func TestResumePassesPriorSteps(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	ctx := context.Background()

	// A turn that crashed after step 1 on some node whose lease then expired.
	s1 := h.post(f, "one", h.clock.Now())
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[{"partial":true}]`), Consumed: []int64{s1}}}, h.clock.Now()))
	h.clock.Advance(ttl + time.Second)

	h.start()
	h.post(f, "two", h.clock.Now())

	tc := recv(t, h.beh.started, "Receive")
	assert.Equal(t, c.Agent.Epoch+1, tc.Agent.Epoch)
	require.Len(t, unfinishedOf(t, tc), 1)
	assert.Equal(t, c.Agent.Epoch, unfinishedOf(t, tc)[0].Epoch)
	assert.JSONEq(t, `[{"partial":true}]`, string(unfinishedOf(t, tc)[0].Entries))

	call := recv(t, h.beh.steps, "step")
	assert.Equal(t, 1, call.Step, "step numbering restarts per epoch")
	recv(t, h.turnEnds, "turn end")
	require.Len(t, h.steps(f.root.ID, tc.Agent.Epoch), 1)
}

// ---- (h) crash policy park ---------------------------------------------------

func TestCrashParkCommitsErrorEvent(t *testing.T) {
	h := newHarness(t, nil)
	mods := exposed()
	mods[domain.ModuleLifetime] = raw(`{"max":"1h","onCrash":"park"}`)
	f := h.createForest(mods)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	seq := h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitParked, end.Outcome)

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1)
	assert.True(t, st[0].Final)
	assert.Equal(t, []int64{seq}, st[0].Processed, "the failed step's messages are consumed, not retried")

	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1)
	assert.Equal(t, "error", entries[0].Fields["kind"])
	assert.Contains(t, entries[0].Fields["payload"], "boom")
	assert.Empty(t, h.unpumped())

	a := h.agent(f.root.ID)
	// The park sets the status and nothing else.
	assert.JSONEq(t, `{"n":0}`, string(a.State), "no change to the behavior's state")
	assert.Equal(t, domain.AgentParked, a.Status)
}

// ---- crash policy retry releases the lease so a later claim resumes --------

func TestCrashRetryReleasesLease(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.fail = errors.New("boom") })
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, ended(domain.TurnEndCrash), end.Outcome)
	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 1, "a crash under retry leaves one non-final marker step, never a final one")
	assert.False(t, st[0].Final)
	assert.Equal(t, "", h.agent(f.root.ID).LeaseHolder, "lease released")
	assert.Equal(t, 0, h.node.Residents())
}

// ---- (i) idle hibernation releases the lease -------------------------------

func TestIdleHibernationReleasesLease(t *testing.T) {
	h := newHarness(t, nil) // IdleHibernate 4m, MaxResidents 4 -> 1 resident waits 3m
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "hi", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.turnEnds, "turn end")
	recv(t, h.idles, "idle wait armed")

	h.clock.Advance(3*time.Minute - time.Second)
	h.ticks.Fire()
	// the hold's timer is a resident's, not a loop's: the handle does not
	// wait for it, so that it was not delivered is read off what it fired
	assert.Zero(t, h.ticks.Others(), "the idle hold's timer was not delivered: only the loops' timers fired")
	assert.Equal(t, nodeA, h.agent(f.root.ID).LeaseHolder, "still resident before the scaled idle elapses")

	h.clock.Advance(time.Second)
	h.timers.Fire()
	recv(t, h.hibernates, "hibernated")
	assert.Equal(t, "", h.agent(f.root.ID).LeaseHolder)
	assert.Equal(t, 0, h.node.Residents())
}

// ---- a notice for an idle resident runs a new turn under a new epoch -------

func TestIdleResidentWakesOnNotice(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "one", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive 1")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 1")
	recv(t, h.idles, "idle")

	h.post(f, "two", h.clock.Now())
	tc2 := recv(t, h.beh.started, "Receive 2")
	assert.Equal(t, tc.Agent.Epoch+1, tc2.Agent.Epoch)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 2")
	assert.Equal(t, 1, h.node.Residents())
}

// ---- a poll that claims a resident whose lease lapsed re-hosts it -----------

// Renewals run on a timer; when they fall behind the TTL the store sees the
// lease of a live resident expire, and the next poll claims the agent again
// at a newer epoch. That claim is ours: the old resident is fenced off and
// the new one hosts the due batch. Skipping the claim because the agent is
// "already resident" left its lease held by no turn until it expired again.
func TestPollReclaimingALapsedResidentRehostsIt(t *testing.T) {
	h := newHarness(t, nil) // ttl 30s; the idle window (3m) outlasts it
	f := h.createForest(nil)
	h.bootDirect(f)
	// Both before start: no notice reaches the resident later.
	h.post(f, "one", h.clock.Now())
	h.post(f, "later", t0.Add(45*time.Second))
	h.start()
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive 1")
	require.Len(t, tc.Batch, 1)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end 1")
	recv(t, h.idles, "idle wait armed (cut to the future message)")

	// No timer fires: the renewal never runs, the lease (t0+30s) lapses.
	h.clock.Advance(time.Minute)
	h.node.Kick()
	tc2 := recv(t, h.beh.started, "Receive on the re-hosted claim")
	assert.Greater(t, tc2.Agent.Epoch, tc.Agent.Epoch)
	require.Len(t, tc2.Batch, 1)
	assert.JSONEq(t, `{"text":"later"}`, string(tc2.Batch[0].Payload))
	recv(t, h.beh.steps, "step")
	end := recv(t, h.turnEnds, "turn end 2")
	assert.Equal(t, exitFinal, end.Outcome)
	a := h.agent(f.root.ID)
	assert.Equal(t, nodeA, a.LeaseHolder)
	assert.Equal(t, 1, h.node.Residents())
}

// ---- (j) poll tick claims a due timer ---------------------------------------

func TestPollClaimsDueTimer(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "later", h.clock.Now().Add(time.Minute)) // a timer; no notice

	h.node.Kick()
	assert.Equal(t, 0, h.node.Residents(), "not due yet")

	h.clock.Advance(time.Minute)
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive")
	require.Len(t, tc.Batch, 1)
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
}

// ---- (k) MaxSteps forces a final commit ------------------------------------

func TestMaxStepsForcesFinalCommit(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{
		domain.ModuleWake: raw(`{"debounce":0,"debounceInitial":0,"mergeMidTurn":false,"maxSteps":2}`),
	})
	h.bootDirect(f)
	h.start()
	h.beh.script(f.root.ID,
		domain.Step{Recorded: raw(`[1]`)},
		domain.Step{Recorded: raw(`[2]`)},
		domain.Step{Recorded: raw(`[3]`)},
	)
	h.post(f, "loop", h.clock.Now())

	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	recv(t, h.beh.steps, "step 2")
	end := recv(t, h.turnEnds, "turn end")
	assert.Equal(t, exitFinal, end.Outcome)
	select {
	case c := <-h.beh.steps:
		t.Fatalf("behavior ran step %d past MaxSteps", c.Step)
	default:
	}

	st := h.steps(f.root.ID, 2)
	require.Len(t, st, 3)
	assert.False(t, st[1].Final)
	assert.True(t, st[2].Final)
	// The forced final step records nothing and consumes nothing; it
	// publishes the limit as a cap_reached on the kernel's steps counter
	// (to no member: a root's is on its record, nothing about a turn cut
	// short is silent; a child's parent also gets its child_event:
	// TestChildExitReasonMaxSteps).
	assert.JSONEq(t, `[]`, string(st[2].Entries))
	assert.Empty(t, st[2].Processed)
	sent := h.sentBy(st[2])
	require.Len(t, sent, 1)
	assert.Equal(t, domain.TypeCapReached, sent[0].Type)
	r, ok := domain.CapReachedOf(sent[0].Body)
	require.True(t, ok)
	assert.Equal(t, domain.CapReached{Counter: domain.CounterSteps, Scope: domain.CapActor, Actor: f.root.ID, At: 3, Spent: 3, Action: domain.CapStop, Turn: true}, r,
		"the boot step and the turn's two: the limit of two after the claim")
	assert.Equal(t, domain.AgentRunning, h.agent(f.root.ID).Status, "status unchanged")
}

// ---- sweeper re-pumps outbox rows that never reached the stream -------------

func TestSweeperRepumpsUnpumpedOutbox(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.RepumpAge = time.Minute })
	f := h.createForest(exposed())
	h.bootDirect(f)
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{domain.OutboxSend(domain.OutboxEvent{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{}`)})}, Done: true}}, h.clock.Now()))
	require.Len(t, h.unpumped(), 1)
	h.clock.Advance(2 * time.Minute)
	h.start()

	h.node.Sweep()
	assert.Empty(t, h.unpumped())
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 1)
	assert.Equal(t, h.streamEntryIDOf(f.root.ID), entries[0].ID.String())

	// Pumping again is idempotent: the explicit id conflict counts as pumped.
	h.node.Sweep()
	assert.Len(t, h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID)), 1)
}

// The pump writes each entry's prev (domain.StreamFields): the stream's
// previous row, "0" for its first, so a tail finds a hole by comparing it
// with its cursor.
func TestThePumpWritesEachEntrysPrev(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.RepumpAge = time.Minute })
	f := h.createForest(exposed())
	h.bootDirect(f)
	ctx := context.Background()
	c, ok, err := h.coord.ClaimAgent(ctx, f.root.ID, nodeB, ttl, h.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	reply := func(n string) domain.Send {
		return domain.OutboxSend(domain.OutboxEvent{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Kind: "reply", Payload: raw(`{"n":"` + n + `"}`)})
	}
	require.NoError(t, coordtest.CommitStamped(ctx, h.coord, c.Due, domain.StepCommit{AgentID: f.root.ID, Epoch: c.Agent.Epoch, Step: 1, Node: nodeB, Out: domain.Step{Recorded: raw(`[]`), Send: []domain.Send{reply("a"), reply("b")}, Done: true}}, h.clock.Now()))
	h.clock.Advance(2 * time.Minute)
	h.start()

	h.node.Sweep()
	entries := h.stream(domain.OutboxStreamKey(f.session.ID, f.root.ID))
	require.Len(t, entries, 2)
	assert.Equal(t, "0", entries[0].Fields[domain.StreamFieldPrev], "the stream's first row")
	assert.Equal(t, strconv.FormatInt(entries[0].ID.Major, 10), entries[1].Fields[domain.StreamFieldPrev])
}

// ---- a full node ignores notices until a slot frees --------------------------

func TestMaxResidentsBoundsClaims(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.MaxResidents = 1 })
	f1 := h.createForest(nil)
	f2 := h.createForest(nil)
	h.bootDirect(f1)
	h.bootDirect(f2)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f1, "one", h.clock.Now())
	recv(t, h.beh.started, "Receive f1")
	c1 := recv(t, h.beh.steps, "step")

	h.post(f2, "two", h.clock.Now())
	h.node.Kick()
	assert.Equal(t, 1, h.node.Residents())
	select {
	case tc := <-h.beh.started:
		t.Fatalf("claimed %s beyond MaxResidents", tc.Agent.ID)
	default:
	}

	// With MaxResidents 1 the scaled idle is zero: the resident hibernates
	// as soon as its turn ends, without arming a timer.
	close(c1.Release)
	recv(t, h.turnEnds, "turn end")
	recv(t, h.hibernates, "hibernated")
	h.node.Kick()
	tc := recv(t, h.beh.started, "Receive f2")
	assert.Equal(t, f2.root.ID, tc.Agent.ID)
	c2 := recv(t, h.beh.steps, "step f2")
	close(c2.Release)
	recv(t, h.turnEnds, "turn end f2")
}

// ---- a re-host waits for the old turn to leave the behavior ----------------

// When a poll re-hosts a resident whose lease lapsed while its turn was
// still running (a step stuck in a call that does not heed its context),
// the old turn is cancelled and fenced, but its behavior call may not have
// returned. The new turn does not enter the behavior until it has: one
// actor's behavior never runs twice at once on a node (found by the stress
// test: the re-host started Receive beside the stuck Step).
func TestRehostWaitsForTheOldTurnToLeave(t *testing.T) {
	h := newHarness(t, nil)
	waiting := make(chan string, 4)
	h.node.hooks.waitingAlone = func(agentID string) { waiting <- agentID }
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "one", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive 1")
	call := recv(t, h.beh.steps, "step 1, stuck")

	// no timer fires: the renewal never runs, the lease lapses; a poll
	// finds the agent due again and claims it at a newer epoch
	h.clock.Advance(time.Minute)
	h.post(f, "two", h.clock.Now())
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	h.node.Kick()
	recv(t, call.Ctx.Done(), "the old turn is cancelled")
	// the re-host waits for the old host to leave the behavior (hostAlone),
	// and nothing entered it before then
	assert.Equal(t, f.root.ID, recv(t, waiting, "the re-host waits for the old turn"))
	select {
	case tc2 := <-h.beh.started:
		t.Fatalf("the re-hosted turn (epoch %d) entered the behavior while epoch %d's step was still in it", tc2.Agent.Epoch, tc.Agent.Epoch)
	default:
	}
	close(call.Release) // the stuck call returns at last
	tc2 := recv(t, h.beh.started, "Receive on the re-hosted claim, after the old step left")
	assert.Greater(t, tc2.Agent.Epoch, tc.Agent.Epoch)
	recv(t, h.beh.steps, "step")
}

// The composition's services run with the node: started by Run with its
// context, and Run returns only once each has returned.
func TestServicesRunWithTheNode(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	h := newHarnessDeps(t, nil, func(d *Deps) {
		d.Services = []func(context.Context){func(ctx context.Context) {
			close(started)
			<-ctx.Done()
			close(ended)
		}}
	})
	h.start()
	recv(t, started, "the service started")
	h.stop()
	select {
	case <-ended:
	default:
		t.Fatal("Run returned before its service did")
	}
}
