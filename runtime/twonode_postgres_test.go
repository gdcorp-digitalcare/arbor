//go:build integration

package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"log/slog"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/integtest"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/store/postgres"
)

// Two real nodes over the real stores: the Postgres CoordinationStore
// (embedded Postgres 17, a fresh migrated database per test) and the Redis
// EphemeralStore (miniredis following the synthetic clock). The memory
// harness (node_test.go) plays "the other node" with direct store calls;
// here both nodes are Nodes, each with its own behavior, timers and watches
// (its own LISTEN connections), so claims, leases, fences and notices race
// the way they do in a fleet. The class of bug this is for (a lease/claim
// race between nodes, the parent/child commit deadlock) only shows on the
// real store.
//
// Time is the injected clock; timers are FakeTimers that nothing fires
// unless a test says so, so polls happen only on Kick and renewals never
// run. Notices are real NOTIFYs and arrive asynchronously; every wait on
// them is a channel receive under recv's deadline guard, never a sleep.

var pgAdminURL string

func TestMain(m *testing.M) {
	integtest.RunWithPostgres(m, func(url string) { pgAdminURL = url })
}

const nodeBoot = "node-boot" // the node name boots are committed under, outside either Node

// pgCluster is the shared stores and clock; pgNode is one Node over them.
type pgCluster struct {
	t     *testing.T
	coord domain.CoordinationStore
	eph   domain.EphemeralStore
	clock *memory.Clock
	rec   *commitLog
}

type pgNode struct {
	c      *pgCluster
	name   string
	node   *Node
	beh    *fakeBehavior
	timers *FakeTimers

	mu   sync.Mutex
	owns map[string]bool // nil: any agent; otherwise the wake policy claims only these

	turnEnds   chan turnEnd
	idles      chan string
	hibernates chan string

	ctx     context.Context
	cancel  context.CancelFunc
	done    chan error
	started bool
	stopped bool
}

// commitLog records every CommitStep the nodes make and its result.
type commitLog struct {
	mu      sync.Mutex
	commits []commitResult
}

type commitResult struct {
	Node    string
	AgentID string
	Epoch   int64
	Step    int
	Err     error
}

func (l *commitLog) add(r commitResult) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.commits = append(l.commits, r)
}

func (l *commitLog) all() []commitResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]commitResult(nil), l.commits...)
}

func (l *commitLog) failures() []commitResult {
	var out []commitResult
	for _, r := range l.all() {
		if r.Err != nil {
			out = append(out, r)
		}
	}
	return out
}

// nodeCoord is one node's view of the shared store: its commits are logged,
// and with dropEvicts its evict notices never arrive (NOTIFY is best effort;
// a lost one leaves the fence as the only guard).
type nodeCoord struct {
	Store
	node       string
	rec        *commitLog
	dropEvicts bool
}

func (c nodeCoord) CommitStep(ctx context.Context, sc domain.StepCommit, now time.Time) error {
	err := coordtest.CommitStamped(ctx, c.Store, nil, sc, now)
	c.rec.add(commitResult{Node: c.node, AgentID: sc.AgentID, Epoch: sc.Epoch, Step: sc.Step, Err: err})
	return err
}

func (c nodeCoord) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	if c.dropEvicts {
		return make(chan domain.EvictNotice), nil // never delivers
	}
	return c.Store.WatchEvict(ctx)
}

// affinity is DefaultPolicy that declines agents the node does not own, so
// a test can place a parent on one node and its child on the other while
// both hear every notice. Only notice and resident claims ask it first;
// a poll (ClaimDue) claims then asks, so tests Kick only the owning node.
type affinity struct {
	DefaultPolicy
	n *pgNode
}

func (p affinity) ShouldClaim(a domain.Agent, cfg domain.WakeConfig, due, inbox []domain.Message, now time.Time) bool {
	if !p.n.mayClaim(a.ID) {
		return false
	}
	return p.DefaultPolicy.ShouldClaim(a, cfg, due, inbox, now)
}

func (n *pgNode) mayClaim(agentID string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.owns == nil || n.owns[agentID]
}

func (n *pgNode) own(ids ...string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.owns == nil {
		n.owns = map[string]bool{}
	}
	for _, id := range ids {
		n.owns[id] = true
	}
}

// pgOpts tunes newPGCluster.
type pgOpts struct {
	storeOpts []postgres.Option
}

func newPGCluster(t *testing.T, o pgOpts) *pgCluster {
	t.Helper()
	if pgAdminURL == "" {
		t.Fatal("no Postgres: TestMain did not run")
	}
	coord, err := postgres.NewCoordinationStore(context.Background(), integtest.NewPool(t, pgAdminURL), o.storeOpts...)
	require.NoError(t, err)
	eph, _ := integtest.NewEphemeralStore(t, t0)
	return &pgCluster{t: t, coord: coord, eph: eph, clock: memory.NewClock(t0), rec: &commitLog{}}
}

// node builds (but does not start) a Node named name over the cluster.
func (c *pgCluster) node(name string, mod func(*Config), dropEvicts bool) *pgNode {
	c.t.Helper()
	n := &pgNode{
		c: c, name: name, beh: newFakeBehavior(),
		turnEnds: make(chan turnEnd, 1024), idles: make(chan string, 1024), hibernates: make(chan string, 1024),
		done: make(chan error, 1),
	}
	n.timers = NewFakeTimers(c.clock)
	cfg := Config{
		NodeID: name, LeaseTTL: ttl, PollInterval: time.Second, MaxResidents: 64,
		IdleHibernate: 4 * time.Minute, OutboxMaxLen: 100, DeltaMaxLen: 100, StreamTTL: time.Hour,
	}
	if mod != nil {
		mod(&cfg)
	}
	n.node = New(cfg, Deps{
		Coord:   nodeCoord{Store: c.coord, node: name, rec: c.rec, dropEvicts: dropEvicts},
		Streams: c.eph, Fleet: c.eph, Behavior: n.beh, Clock: c.clock, Timers: n.timers,
		Policy: affinity{n: n},
		Logger: slog.New(slog.NewTextHandler(testWriter{c.t}, &slog.HandlerOptions{Level: slog.LevelInfo})),
	})
	n.node.hooks.turnEnd = func(agentID string, epoch int64, o turnExit) { n.turnEnds <- turnEnd{agentID, epoch, o} }
	n.node.hooks.idle = func(agentID string) { n.idles <- agentID }
	n.node.hooks.hibernated = func(agentID string) { n.hibernates <- agentID }
	n.ctx, n.cancel = context.WithCancel(context.Background())
	c.t.Cleanup(n.stop)
	return n
}

func (n *pgNode) start() {
	n.c.t.Helper()
	n.started = true
	go func() { n.done <- n.node.Run(n.ctx) }()
	recv(n.c.t, n.node.Ready(), n.name+" ready")
}

func (n *pgNode) stop() {
	if n.stopped || !n.started {
		return
	}
	n.stopped = true
	n.cancel()
	select {
	case err := <-n.done:
		assert.NoError(n.c.t, err)
	case <-time.After(waitFor):
		n.c.t.Errorf("%s did not stop", n.name)
	}
}

// ---- store helpers ----------------------------------------------------------

func (c *pgCluster) session(sid string, labels map[string]string) domain.Session {
	return domain.Session{
		ID:         sid,
		Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)},
		Status:     domain.SessionRunning,
		Grants: []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "cust-1"},
			Actions: []domain.Action{domain.ActionPost, domain.ActionTail}}},
		Labels:    labels,
		CreatedAt: t0,
	}
}

func agentRow(sid, prefix, urn, parent string, mods map[string]json.RawMessage) domain.Agent {
	if mods == nil {
		mods = map[string]json.RawMessage{}
	}
	if _, ok := mods[domain.ModuleWake]; !ok {
		mods[domain.ModuleWake] = raw(zeroWake)
	}
	return domain.Agent{
		ID: id(prefix), SessionID: sid, ParentID: parent, DefinitionURN: urn, Modules: mods,
		Status: domain.AgentInitializing, State: raw(`{"n":0}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0,
	}
}

func bootMsg(a domain.Agent) domain.Message {
	return domain.Message{ID: id("boot"), SessionID: a.SessionID, ToAgent: a.ID, FromAgent: a.ParentID, Kind: domain.KindBoot,
		Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0}
}

// boot claims and commits an agent's boot turn under nodeBoot and releases
// the lease, so the nodes only ever see ordinary turns.
func (c *pgCluster) boot(agentID string) {
	c.t.Helper()
	ctx := context.Background()
	cl, ok, err := c.coord.ClaimAgent(ctx, agentID, nodeBoot, ttl, c.clock.Now())
	require.NoError(c.t, err)
	require.True(c.t, ok, "boot claim %s", agentID)
	var seqs []int64
	for _, m := range cl.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(c.t, coordtest.CommitStamped(ctx, c.coord, nil, domain.StepCommit{AgentID: agentID, Epoch: cl.Agent.Epoch, Step: 1, Node: nodeBoot, Out: domain.Step{Recorded: raw(`[]`), Consumed: seqs, Status: domain.AgentRunning, Done: true}}, c.clock.Now()))
	require.NoError(c.t, c.coord.ReleaseLease(ctx, agentID, cl.Agent.Epoch))
}

// rootForest creates a session with one root agent and boots it.
func (c *pgCluster) rootForest(mods map[string]json.RawMessage) (domain.Session, domain.Agent) {
	c.t.Helper()
	sid := id("session")
	root := agentRow(sid, "root", "care:root:1", "", mods)
	ses := c.session(sid, nil)
	require.NoError(c.t, c.coord.CreateSession(context.Background(), ses, []domain.Agent{root}, []domain.Message{bootMsg(root)}, nil))
	c.boot(root.ID)
	return ses, root
}

func (c *pgCluster) post(sid, to, text string, at time.Time) int64 {
	c.t.Helper()
	seq, _, err := c.coord.InsertMessage(context.Background(), domain.Message{
		ID: id("msg"), SessionID: sid, ToAgent: to, Kind: domain.KindUserMsg,
		Payload: raw(`{"text":"` + text + `"}`), DeliverAt: at, CreatedAt: c.clock.Now(),
	}, c.clock.Now())
	require.NoError(c.t, err)
	return seq
}

func (c *pgCluster) agent(agentID string) domain.Agent {
	c.t.Helper()
	a, err := c.coord.GetAgent(context.Background(), agentID)
	require.NoError(c.t, err)
	return a
}

func (c *pgCluster) steps(agentID string, epoch int64) []domain.TurnStep {
	c.t.Helper()
	st, err := c.coord.LoadSteps(context.Background(), agentID, epoch)
	require.NoError(c.t, err)
	return st
}

// deliveries is what the bindings delivered to agentID and it has not
// consumed yet: the entries themselves.
func (c *pgCluster) deliveries(agentID string) []domain.Message {
	c.t.Helper()
	due, err := c.coord.PeekDue(context.Background(), agentID, c.clock.Now().Add(time.Hour))
	require.NoError(c.t, err)
	var out []domain.Message
	for _, m := range due {
		if m.Via != nil {
			out = append(out, m)
		}
	}
	return out
}

// kickBoth runs one poll tick on each node at the same moment.
func kickBoth(a, b *pgNode) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, n := range []*pgNode{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			n.node.Kick()
		}()
	}
	close(start)
	wg.Wait()
}

// collectTurns receives Receives, steps and turn ends from the nodes
// until want turns have ended, and returns which node ran each agent's
// turns. The deadline only guards a hang; nothing waits on time passing.
func collectTurns(t *testing.T, want int, nodes ...*pgNode) map[string][]string {
	t.Helper()
	ran := map[string][]string{}
	var cases []reflect.SelectCase
	type src struct {
		n    *pgNode
		kind int // 0 started, 1 step, 2 turn end
	}
	var srcs []src
	for _, n := range nodes {
		for k, ch := range []any{n.beh.started, n.beh.steps, n.turnEnds} {
			cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(ch)})
			srcs = append(srcs, src{n, k})
		}
	}
	deadline := time.After(4 * waitFor)
	cases = append(cases, reflect.SelectCase{Dir: reflect.SelectRecv, Chan: reflect.ValueOf(deadline)})
	for ended := 0; ended < want; {
		i, v, _ := reflect.Select(cases)
		if i == len(srcs) {
			t.Fatalf("timed out: %d of %d turns ended; ran %v", ended, want, ran)
		}
		switch s := srcs[i]; s.kind {
		case 0:
			tc := v.Interface().(domain.Activation)
			ran[tc.Agent.ID] = append(ran[tc.Agent.ID], s.n.name)
		case 2:
			e := v.Interface().(turnEnd)
			assert.Equal(t, exitFinal, e.Outcome, "%s on %s", e.AgentID, s.n.name)
			ended++
		}
	}
	// Receives that raced the last turn end (none expected)
	for _, n := range nodes {
		for len(n.beh.started) > 0 {
			tc := <-n.beh.started
			ran[tc.Agent.ID] = append(ran[tc.Agent.ID], n.name)
		}
	}
	return ran
}

// ---- (a) two nodes, one due agent: exactly one claims ----------------------

// Both nodes poll at once over the same due agents: ClaimDue on one must
// skip what the other locked or leased, so every agent runs exactly one
// turn, on one node, at epoch 2, and a second round of polls claims nothing.
func TestPostgresTwoNodesPollingClaimEachAgentOnce(t *testing.T) {
	c := newPGCluster(t, pgOpts{})
	// 16 slots each for 24 agents: neither poll can take them all, so both
	// claim. A node that fills up holds nobody idle (scaledIdle is zero), so
	// residency is not asserted here, only the claims.
	small := func(cfg *Config) { cfg.MaxResidents = 16 }
	a := c.node(nodeA, small, false)
	b := c.node(nodeB, small, false)
	const k = 24
	roots := map[string]bool{}
	for range k {
		ses, root := c.rootForest(nil)
		c.post(ses.ID, root.ID, "hi", c.clock.Now())
		roots[root.ID] = true
	}
	// started after the posts: no notice reaches either node, only the polls
	a.start()
	b.start()
	kickBoth(a, b)

	ran := collectTurns(t, k, a, b)
	require.Len(t, ran, k)
	split := map[string]int{}
	for agentID, nodes := range ran {
		require.True(t, roots[agentID])
		require.Len(t, nodes, 1, "%s ran on %v", agentID, nodes)
		split[nodes[0]]++
		assert.EqualValues(t, 2, c.agent(agentID).Epoch, "%s claimed once since its boot", agentID)
		st := c.steps(agentID, 2)
		require.Len(t, st, 1)
		assert.True(t, st[0].Final)
	}
	t.Logf("split: %v", split)
	assert.Positive(t, split[nodeA], "both polls claimed")
	assert.Positive(t, split[nodeB], "both polls claimed")

	// nothing is due any more: another pair of polls claims nothing
	kickBoth(a, b)
	for agentID := range roots {
		assert.EqualValues(t, 2, c.agent(agentID).Epoch, "%s not claimed again", agentID)
	}
	assert.Empty(t, a.beh.started)
	assert.Empty(t, b.beh.started)
	assert.Empty(t, c.rec.failures())
}

// Both nodes hear every notice (one NOTIFY per message, a LISTEN per node)
// and race ClaimAgent for it: one wins per agent, the other is refused.
func TestPostgresTwoNodesNoticesClaimEachAgentOnce(t *testing.T) {
	c := newPGCluster(t, pgOpts{})
	a := c.node(nodeA, nil, false)
	b := c.node(nodeB, nil, false)
	const k = 24
	type target struct{ sid, id string }
	var targets []target
	for range k {
		ses, root := c.rootForest(nil)
		targets = append(targets, target{ses.ID, root.ID})
	}
	a.start()
	b.start()
	for _, tg := range targets {
		c.post(tg.sid, tg.id, "hi", c.clock.Now())
	}

	ran := collectTurns(t, k, a, b)
	require.Len(t, ran, k)
	for agentID, nodes := range ran {
		require.Len(t, nodes, 1, "%s ran on %v", agentID, nodes)
		ag := c.agent(agentID)
		assert.EqualValues(t, 2, ag.Epoch, "%s claimed once since its boot", agentID)
		assert.Equal(t, nodes[0], ag.LeaseHolder)
	}
	assert.Equal(t, k, a.node.Residents()+b.node.Residents())
	t.Logf("split: %s %d, %s %d", nodeA, a.node.Residents(), nodeB, b.node.Residents())
	assert.Empty(t, c.rec.failures())
}

// ---- (b) a lapsed lease is re-hosted at epoch+1; the stale commit is fenced -

// lapse runs a turn on a that holds step 1 open, lets its lease lapse, and
// has b's poll re-host the agent at epoch+1 and finish the turn there. It
// returns a's held step and the agent.
func lapse(t *testing.T, c *pgCluster, a, b *pgNode) (stepCall, domain.Agent, int64, int64) {
	t.Helper()
	ses, root := c.rootForest(nil)
	a.beh.set(func(fb *fakeBehavior) { fb.gated = true })
	a.start()
	seq := c.post(ses.ID, root.ID, "hi", c.clock.Now())
	tc := recv(t, a.beh.started, "Receive on a")
	require.EqualValues(t, 2, tc.Agent.Epoch)
	held := recv(t, a.beh.steps, "step 1 on a")

	// a's renewals never run (no timer fires): the lease lapses
	c.clock.Advance(ttl + time.Second)
	b.start()
	b.node.Kick()
	tcB := recv(t, b.beh.started, "Receive on b")
	assert.Equal(t, root.ID, tcB.Agent.ID)
	assert.EqualValues(t, 3, tcB.Agent.Epoch, "re-hosted at epoch+1")
	require.Len(t, tcB.Batch, 1, "the lapsed turn consumed nothing")
	assert.Equal(t, seq, tcB.Batch[0].Seq)
	recv(t, b.beh.steps, "step 1 on b")
	assert.Equal(t, exitFinal, recv(t, b.turnEnds, "turn end on b").Outcome)
	return held, root, seq, tc.Agent.Epoch
}

func assertFenced(t *testing.T, c *pgCluster, root domain.Agent, seq, staleEpoch int64) {
	t.Helper()
	assert.Empty(t, c.steps(root.ID, staleEpoch), "nothing written under the stale epoch")
	st := c.steps(root.ID, staleEpoch+1)
	require.Len(t, st, 1)
	assert.Equal(t, []int64{seq}, st[0].Processed)
	ag := c.agent(root.ID)
	assert.Equal(t, nodeB, ag.LeaseHolder, "the re-host's lease is untouched")
	assert.Equal(t, staleEpoch+1, ag.Epoch)
	for _, r := range c.rec.all() {
		if r.Node == nodeB {
			assert.NoError(t, r.Err, "b's commit")
		}
	}
}

// The evict NOTIFY never reaches a (best effort; lost): its turn finishes
// its step with a live context and commits under the stale epoch. The
// fence alone must reject it with conflict.stale_epoch.
func TestPostgresLapsedLeaseFencesTheStaleCommit(t *testing.T) {
	c := newPGCluster(t, pgOpts{})
	a := c.node(nodeA, nil, true)
	b := c.node(nodeB, nil, false)
	held, root, seq, staleEpoch := lapse(t, c, a, b)

	close(held.Release)
	end := recv(t, a.turnEnds, "turn end on a")
	assert.Equal(t, ended(domain.TurnEndStale), end.Outcome)
	assert.Equal(t, staleEpoch, end.Epoch)

	var aCommits []commitResult
	for _, r := range c.rec.all() {
		if r.Node == nodeA {
			aCommits = append(aCommits, r)
		}
	}
	require.Len(t, aCommits, 1, "a tried exactly one commit")
	assert.True(t, domain.HasCode(aCommits[0].Err, domain.CodeStaleEpoch), "a's commit: %v", aCommits[0].Err)
	assertFenced(t, c, root, seq, staleEpoch)
	assert.Equal(t, 0, a.node.Residents())
}

// The evict NOTIFY reaches a while its step is in flight (the memory
// store's ClaimAgent notifies the same way): a's turn context is cancelled,
// and when the step returns the turn ends as a zombie, stale or lease_lost,
// never as a crash, and nothing lands.
//
// Found on first run (2026-10-03), memory and Postgres differ: the runtime
// commits the returned step under the cancelled turn context. The memory
// store ignores ctx and answers conflict.stale_epoch (stale); the
// Postgres store fails the call with "unavailable: postgres unavailable:
// context canceled", which exitOf maps to crash (an ERROR
// "commit failed" log, turns{exit=crashed}). Nothing is written either way.
func TestPostgresEvictedTurnEndsWithoutCrashing(t *testing.T) {
	c := newPGCluster(t, pgOpts{})
	a := c.node(nodeA, nil, false)
	b := c.node(nodeB, nil, false)
	held, root, seq, staleEpoch := lapse(t, c, a, b)

	recv(t, held.Ctx.Done(), "a's turn cancelled by the evict notice")
	close(held.Release)
	end := recv(t, a.turnEnds, "turn end on a")
	assert.Contains(t, []turnExit{ended(domain.TurnEndStale), ended(domain.TurnEndLeaseLost)}, end.Outcome,
		"an evicted turn is a zombie, not a crash (got %s)", end.Outcome)
	for _, r := range c.rec.all() {
		if r.Node == nodeA {
			assert.Error(t, r.Err, "a's commit after the evict must not land")
		}
	}
	assertFenced(t, c, root, seq, staleEpoch)
	assert.Equal(t, 0, a.node.Residents())
}

// ---- (c) parent on a, child on b, committing at once: no deadlock ----------

// The e2e's deadlock (store/postgres/deadlock_test.go) under the runtime: a
// parent resident on a and its child resident on b both run a turn per
// round, released together, so their commit_step calls race. The parent's
// commit sends the child a message, the child's commits its task status and
// a report to the parent (future-dated, so neither wakes the other; the FK
// locks are the same). The store's retry is off (one attempt) so a deadlock
// surfaces as a failed commit instead of being retried away.
func TestPostgresParentAndChildOnTwoNodesNeverDeadlock(t *testing.T) {
	c := newPGCluster(t, pgOpts{storeOpts: []postgres.Option{postgres.WithAttempts(1)}})
	a := c.node(nodeA, nil, false)
	b := c.node(nodeB, nil, false)

	sid := id("session")
	parent := agentRow(sid, "parent", "care:front:1", "", nil)
	child := agentRow(sid, "child", "care:researcher:1", parent.ID, nil)
	ses := c.session(sid, nil)
	ctx := context.Background()
	require.NoError(t, c.coord.CreateSession(ctx, ses, []domain.Agent{parent}, []domain.Message{bootMsg(parent)}, nil))
	// the parent boots and spawns the child, as a front does
	cl, ok, err := c.coord.ClaimAgent(ctx, parent.ID, nodeBoot, ttl, c.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, coordtest.CommitStamped(ctx, c.coord, nil, domain.StepCommit{AgentID: parent.ID, Epoch: cl.Agent.Epoch, Step: 1, Node: nodeBoot, Out: domain.Step{Recorded: raw(`[]`), Consumed: []int64{cl.Due[0].Seq}, Status: domain.AgentRunning, Done: true, Send: []domain.Send{domain.SpawnSend(child, bootMsg(child))}}}, c.clock.Now()))
	require.NoError(t, c.coord.ReleaseLease(ctx, parent.ID, cl.Agent.Epoch))
	c.boot(child.ID)

	a.own(parent.ID)
	b.own(child.ID)
	for _, n := range []*pgNode{a, b} {
		n.beh.set(func(fb *fakeBehavior) { fb.gated = true })
		n.start()
	}

	const rounds = 300
	far := t0.Add(1000 * time.Hour)
	for i := 1; i <= rounds; i++ {
		now := c.clock.Now()
		state := raw(fmt.Sprintf(`{"round":%d}`, i))
		a.beh.script(parent.ID, domain.Step{Recorded: raw(`[]`), State: state, Done: true, Send: []domain.Send{domain.MessageSend(domain.Message{ID: fmt.Sprintf("to-child-%d", i), SessionID: sid, ToAgent: child.ID, FromAgent: parent.ID,
			Kind: domain.KindUserMsg, Payload: raw(`{"text":"more"}`), DeliverAt: far, CreatedAt: now})}})
		status := domain.TaskStatus{Text: fmt.Sprintf("round %d", i), At: now, By: domain.TaskStatusByAgent}
		childState := domain.UpdateAgentState(state, func(s *domain.AgentState) { s.Status = &status })
		b.beh.script(child.ID, domain.Step{Recorded: raw(`[]`), State: childState, Projection: domain.ProjectAgent(childState), Done: true, Send: []domain.Send{domain.StatusSend(child.ID, status), domain.MessageSend(domain.Message{ID: fmt.Sprintf("report-%d", i), SessionID: sid, ToAgent: parent.ID, FromAgent: child.ID,
			Kind: domain.KindChildReport, Payload: raw(`{"text":"done"}`), DeliverAt: far, CreatedAt: now})}})
		c.post(sid, parent.ID, "go", now)
		c.post(sid, child.ID, "go", now)

		tcA := recv(t, a.beh.started, fmt.Sprintf("round %d: parent Receive on a", i))
		require.Equal(t, parent.ID, tcA.Agent.ID)
		tcB := recv(t, b.beh.started, fmt.Sprintf("round %d: child Receive on b", i))
		require.Equal(t, child.ID, tcB.Agent.ID)
		sa := recv(t, a.beh.steps, fmt.Sprintf("round %d: parent step", i))
		sb := recv(t, b.beh.steps, fmt.Sprintf("round %d: child step", i))
		close(sa.Release)
		close(sb.Release)
		ea := recv(t, a.turnEnds, fmt.Sprintf("round %d: parent turn end", i))
		eb := recv(t, b.turnEnds, fmt.Sprintf("round %d: child turn end", i))
		require.Equal(t, exitFinal, ea.Outcome, "round %d: parent; failures %v", i, c.rec.failures())
		require.Equal(t, exitFinal, eb.Outcome, "round %d: child; failures %v", i, c.rec.failures())
		c.clock.Advance(time.Second) // a new now per round; each round's re-claim renews the lease
	}

	assert.Empty(t, c.rec.failures(), "no commit failed (a 40P01 deadlock surfaces here)")
	assert.Len(t, c.rec.all(), 2*rounds, "one commit per turn, none lost")
	p, ch := c.agent(parent.ID), c.agent(child.ID)
	assert.JSONEq(t, fmt.Sprintf(`{"round":%d}`, rounds), string(p.State))
	assert.Equal(t, fmt.Sprintf("round %d", rounds), domain.Shown(ch).StatusShown().Text, "the child's status, its projection")
	assert.JSONEq(t, fmt.Sprintf(`{"round":%d}`, rounds), string(domain.WithAgentState(ch.State, domain.AgentState{})))
	assert.Equal(t, nodeA, p.LeaseHolder)
	assert.Equal(t, nodeB, ch.LeaseHolder)
	// every cross message landed: rounds to the child, rounds reports to the parent, all still pending
	inbox := func(agentID string) int {
		ms, err := c.coord.PeekDue(ctx, agentID, far)
		require.NoError(t, err)
		return len(ms)
	}
	assert.Equal(t, rounds, inbox(child.ID))
	assert.Equal(t, rounds, inbox(parent.ID))
}

// ---- (d) a binding across nodes: a delivery is dated at the entry ----------

// The source runs on a and replies at T; the observer is hosted on b, which
// only polls at T+10s. The delivery b hands its behavior is as old as the
// reply row (T), not as old as the poll that found it.
func TestPostgresWiretapAcrossNodesCarriesTheRowTime(t *testing.T) {
	c := newPGCluster(t, pgOpts{})
	a := c.node(nodeA, nil, false)
	b := c.node(nodeB, nil, false)

	sid := id("session")
	source := agentRow(sid, "source", "care:front:1", "", exposed())
	observer := agentRow(sid, "observer", "care:observer:1", "", nil)
	bind := domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: source.ID}, Types: []string{"reply"},
		Target: domain.BindingTarget{Actor: observer.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, c.coord.CreateSession(context.Background(), c.session(sid, nil), []domain.Agent{source, observer},
		[]domain.Message{bootMsg(source), bootMsg(observer)}, []domain.Binding{bind}))
	c.boot(source.ID)
	c.boot(observer.ID)
	a.own(source.ID)
	b.own(observer.ID)

	a.start()
	a.beh.script(source.ID, tracedReply("hello"))
	c.clock.Advance(3 * time.Second)
	repliedAt := c.clock.Now()
	c.post(sid, source.ID, "hi", repliedAt)
	recv(t, a.beh.started, "source Receive on a")
	recv(t, a.beh.steps, "source step")
	require.Equal(t, exitFinal, recv(t, a.turnEnds, "source turn end").Outcome)

	got := c.deliveries(observer.ID)
	require.Len(t, got, 1)
	assert.True(t, got[0].DeliverAt.Equal(repliedAt), "the delivery %s is dated at the reply row's time %s", got[0].DeliverAt, repliedAt)

	c.clock.Advance(10 * time.Second)
	b.start()
	b.node.Kick()
	tc := recv(t, b.beh.started, "observer Receive on b")
	require.Equal(t, observer.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1)
	m := tc.Batch[0]
	assert.Equal(t, domain.MessageKind("reply"), m.Kind, "the entry itself")
	assert.Equal(t, source.ID, m.FromAgent)
	assert.True(t, m.DeliverAt.Equal(repliedAt), "the tap's DeliverAt %s is the row's time %s, not the poll's %s", m.DeliverAt, repliedAt, c.clock.Now())
	assert.Equal(t, replyTrace, m.TraceContext)
	assert.Equal(t, domain.BoundOutbox, m.Via.Entry)
	assert.Equal(t, got[0].Via.Pos, m.Via.Pos)
	assert.JSONEq(t, `{"text":"hello"}`, string(m.Payload))
	recv(t, b.beh.steps, "observer step")
	require.Equal(t, exitFinal, recv(t, b.turnEnds, "observer turn end").Outcome)

	assert.Empty(t, c.deliveries(observer.ID), "the observer's commit on b consumed the delivery")
	bs, err := c.coord.ListBindings(context.Background(), sid)
	require.NoError(t, err)
	for _, x := range bs {
		if x.ID == bind.ID {
			assert.Equal(t, got[0].Via.Pos, x.Position)
		}
	}
	assert.Empty(t, c.rec.failures())
}

// ---- (e) a park on a is unclaimable from b; the supervisor wakes on b ----------

// A worker parks on a. Its park event taps the supervisor, which b hosts; b's
// poll and both nodes' notices pass the parked worker over.
func TestPostgresParkOnOneNodeIsUnclaimableFromTheOtherAndWakesTheSupervisor(t *testing.T) {
	c := newPGCluster(t, pgOpts{})
	a := c.node(nodeA, nil, false)
	b := c.node(nodeB, nil, false)
	ctx := context.Background()

	sid := id("session")
	leased := t0.Add(100 * time.Hour)
	front := agentRow(sid, "front", "care:front:1", "", exposed())
	front.Status, front.State, front.Epoch, front.LeaseHolder, front.LeaseExpiresAt = domain.AgentRunning, raw(`{}`), 1, "node-elsewhere", &leased
	workerMods := parked()
	delete(workerMods, domain.ModuleHTTP)
	worker := agentRow(sid, "worker", "care:worker:1", front.ID, workerMods)
	supervisor := agentRow(sid, "supervisor", "care:supervisor:1", "", map[string]json.RawMessage{domain.ModuleSupervisor: raw(`{}`)})
	bind := domain.Binding{ID: id("bind"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: front.ID, Descendants: true}, Types: []string{domain.LedgerEventPark},
		Target: domain.BindingTarget{Actor: supervisor.ID}, Made: domain.MadeByDefinition}
	require.NoError(t, c.coord.CreateSession(ctx, c.session(sid, nil), []domain.Agent{front, supervisor}, []domain.Message{bootMsg(supervisor)},
		[]domain.Binding{bind}))
	require.NoError(t, coordtest.CommitStamped(ctx, c.coord, nil, domain.StepCommit{AgentID: front.ID, Epoch: 1, Step: 1, Node: "node-elsewhere", Out: domain.Step{Recorded: raw(`[]`), Done: true, Send: []domain.Send{domain.SpawnSend(worker, bootMsg(worker))}}}, c.clock.Now()))
	c.boot(worker.ID)
	c.boot(supervisor.ID)
	a.own(worker.ID)
	b.own(supervisor.ID)

	a.beh.set(func(fb *fakeBehavior) {
		fb.before = func(_ context.Context, tc domain.Activation, _ int) error {
			if tc.Agent.ID == worker.ID {
				return errors.New("boom")
			}
			return nil
		}
	})
	a.start()
	b.start()
	c.post(sid, worker.ID, "hi", c.clock.Now())
	tc := recv(t, a.beh.started, "worker Receive on a")
	require.Equal(t, worker.ID, tc.Agent.ID)
	recv(t, a.beh.steps, "worker step")
	require.Equal(t, exitParked, recv(t, a.turnEnds, "worker parks").Outcome)
	require.Equal(t, worker.ID, recv(t, a.hibernates, "a parked worker gives its lease back"))
	parkedEpoch := c.agent(worker.ID).Epoch
	require.Equal(t, domain.AgentParked, c.agent(worker.ID).Status)

	// the supervisor wakes on b: by the tap's notice, or else by b's poll
	b.node.Kick()
	tc = recv(t, b.beh.started, "supervisor Receive on b")
	require.Equal(t, supervisor.ID, tc.Agent.ID)
	require.Len(t, tc.Batch, 1, "one event tap")
	m := tc.Batch[0]
	assert.Equal(t, domain.MessageKind(domain.LedgerEventPark), m.Kind, "the entry itself")
	assert.Equal(t, domain.BoundEvent, m.Via.Entry)
	assert.Equal(t, worker.ID, m.FromAgent)
	assert.Equal(t, 1, m.Via.Depth)
	recv(t, b.beh.steps, "supervisor step")
	require.Equal(t, exitFinal, recv(t, b.turnEnds, "supervisor turn end").Outcome)
	assert.Empty(t, c.deliveries(supervisor.ID), "the supervisor consumed the delivery")

	// the next message to the worker: notices on both nodes and both polls pass it over
	a.beh.set(func(fb *fakeBehavior) { fb.before = nil })
	seq := c.post(sid, worker.ID, "again", c.clock.Now())
	b.node.Kick()
	a.node.Kick()
	c.clock.Advance(ttl + time.Second) // past any lease a stray claim could hold
	b.node.Kick()
	a.node.Kick()
	a.stop()
	b.stop()

	assert.Empty(t, a.beh.started, "a ran no turn for the parked worker")
	for len(b.beh.started) > 0 {
		assert.NotEqual(t, worker.ID, (<-b.beh.started).Agent.ID, "b ran no turn for the parked worker")
	}
	w := c.agent(worker.ID)
	assert.Empty(t, w.LeaseHolder, "no lease on the parked worker")
	assert.Equal(t, parkedEpoch, w.Epoch, "no claim since the park")
	assert.Equal(t, domain.AgentParked, w.Status, "still parked")
	due, err := c.coord.PeekDue(ctx, worker.ID, c.clock.Now())
	require.NoError(t, err)
	var seqs []int64
	for _, m := range due {
		seqs = append(seqs, m.Seq)
	}
	sort.Slice(seqs, func(i, j int) bool { return seqs[i] < seqs[j] })
	assert.Contains(t, seqs, seq, "the message waits, unprocessed")
	assert.Empty(t, c.rec.failures())
}
