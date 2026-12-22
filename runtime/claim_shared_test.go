package runtime

import (
	"context"
	goruntime "runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// K-56: a node starts its turns side by side. The store's claim is held in a
// test's hands for one actor while the others re-claim, linger toward a
// claim and start their turns; the poll alone excludes them all
// (docs/wake-path.md §4, the node's claim lock). Every wait is a channel; no
// test measures time.

// claimGate holds one store call: entered is told when the call reaches the
// store, and the call goes on when release is closed.
type claimGate struct {
	entered chan struct{}
	release chan struct{}
}

func newClaimGate() *claimGate {
	return &claimGate{entered: make(chan struct{}, 1), release: make(chan struct{})}
}

// gatedStore is the node's store with calls held in the test's hands: the
// next ClaimAgent of an agent, the next ClaimDue. It counts every call and
// keeps the order the calls entered and left the store in.
type gatedStore struct {
	Store
	mu      sync.Mutex
	claims  map[string][]*claimGate
	due     []*claimGate
	calls   map[string]int
	dues    int
	log     []string
	reached chan string // every ClaimAgent that reached the store, by agent
}

// gatedHarness is a harness whose node's store is a gatedStore.
func gatedHarness(t *testing.T, maxResidents int) (*harness, *gatedStore) {
	t.Helper()
	var gs *gatedStore
	h := newHarnessDeps(t, func(c *Config) { c.MaxResidents = maxResidents }, func(d *Deps) {
		gs = &gatedStore{Store: d.Coord, claims: map[string][]*claimGate{}, calls: map[string]int{}, reached: make(chan string, 512)}
		d.Coord = gs
	})
	return h, gs
}

func (s *gatedStore) holdClaim(agentID string) *claimGate {
	g := newClaimGate()
	s.mu.Lock()
	s.claims[agentID] = append(s.claims[agentID], g)
	s.mu.Unlock()
	return g
}

func (s *gatedStore) holdDue() *claimGate {
	g := newClaimGate()
	s.mu.Lock()
	s.due = append(s.due, g)
	s.mu.Unlock()
	return g
}

func (s *gatedStore) callsOf(agentID string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls[agentID]
}

func (s *gatedStore) dueCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dues
}

func (s *gatedStore) order() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.log...)
}

func (s *gatedStore) ClaimAgent(ctx context.Context, agentID, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	s.mu.Lock()
	s.calls[agentID]++
	var g *claimGate
	if q := s.claims[agentID]; len(q) > 0 {
		g, s.claims[agentID] = q[0], q[1:]
	}
	s.log = append(s.log, "claim "+agentID)
	s.mu.Unlock()
	select {
	case s.reached <- agentID:
	default:
	}
	if g != nil {
		g.entered <- struct{}{}
		select {
		case <-g.release:
		case <-ctx.Done():
			return domain.Claim{}, false, ctx.Err()
		}
	}
	c, ok, err := s.Store.ClaimAgent(ctx, agentID, node, ttl, now)
	s.mu.Lock()
	s.log = append(s.log, "claimed "+agentID)
	s.mu.Unlock()
	return c, ok, err
}

func (s *gatedStore) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	s.mu.Lock()
	s.dues++
	var g *claimGate
	if len(s.due) > 0 {
		g, s.due = s.due[0], s.due[1:]
	}
	s.log = append(s.log, "due")
	s.mu.Unlock()
	if g != nil {
		g.entered <- struct{}{}
		select {
		case <-g.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	claims, err := s.Store.ClaimDue(ctx, node, ttl, limit, now)
	s.mu.Lock()
	s.log = append(s.log, "dued")
	s.mu.Unlock()
	return claims, err
}

// startLog receives the turns the behavior starts, by agent: a turn of
// another agent that came first is kept for its own ask.
type startLog struct {
	t    *testing.T
	h    *harness
	seen []domain.Activation
}

func (s *startLog) of(agentID string) domain.Activation {
	s.t.Helper()
	for i, a := range s.seen {
		if a.Agent.ID == agentID {
			s.seen = append(s.seen[:i], s.seen[i+1:]...)
			return a
		}
	}
	for {
		a := recv(s.t, s.h.beh.started, "a turn of "+agentID)
		if a.Agent.ID == agentID {
			return a
		}
		s.seen = append(s.seen, a)
	}
}

// writerPending is true once a goroutine waits at the node's claim lock for
// it exclusively (the poll): on a read-write lock that is when a new
// reader is refused; a plain mutex has nothing to tell and answers true.
func writerPending(n *Node) bool {
	rl, ok := any(&n.claimMu).(interface{ TryRLock() bool })
	if !ok {
		return true
	}
	if rl.TryRLock() {
		any(&n.claimMu).(interface{ RUnlock() }).RUnlock()
		return false
	}
	return true
}

// awaitWriter returns when writerPending is true.
func awaitWriter(t *testing.T, n *Node) {
	t.Helper()
	deadline := time.After(waitFor)
	for !writerPending(n) {
		select {
		case <-deadline:
			t.Fatal("the poll never waited at the claim lock")
		default:
			goruntime.Gosched()
		}
	}
}

// awaitID receives from ch until it is id.
func awaitID(t *testing.T, ch <-chan string, id, what string) {
	t.Helper()
	for got := ""; got != id; got = recv(t, ch, what) {
	}
}

// T1. Residents re-claim side by side: one resident's claim held in the
// store does not keep the others from claiming and starting their turns.
func TestResidentsReclaimWhileAnotherResidentsClaimIsHeldInTheStore(t *testing.T) {
	h, gs := gatedHarness(t, 8)
	a, b, c := h.createForest(nil), h.createForest(nil), h.createForest(nil)
	for _, f := range []forest{a, b, c} {
		h.bootDirect(f)
	}
	h.start()
	for _, f := range []forest{a, b, c} {
		idleResident(t, h, f)
	}
	starts := &startLog{t: t, h: h}

	held := gs.holdClaim(a.root.ID)
	h.post(a, "two", h.clock.Now())
	recv(t, held.entered, "A's re-claim, in the store")
	h.post(b, "two", h.clock.Now())
	h.post(c, "two", h.clock.Now())
	starts.of(b.root.ID)
	starts.of(c.root.ID)
	assert.Equal(t, 2, gs.callsOf(a.root.ID), "A's re-claim is still in the store: its first claim and this one")

	close(held.release)
	starts.of(a.root.ID)
}

// T2. A linger's claim held in the store does not keep other actors'
// lingers or residents from claiming and starting their turns.
func TestALingersClaimHeldInTheStoreKeepsNoOtherClaimWaiting(t *testing.T) {
	h, gs := gatedHarness(t, 8)
	d, e, r := h.createForest(nil), h.createForest(nil), h.createForest(nil)
	for _, f := range []forest{d, e, r} {
		h.bootDirect(f)
	}
	h.start()
	idleResident(t, h, r)
	starts := &startLog{t: t, h: h}

	held := gs.holdClaim(d.root.ID)
	h.post(d, "one", h.clock.Now()) // not resident: a notice, a linger of nothing, a claim
	recv(t, held.entered, "D's claim, in the store")
	h.post(e, "one", h.clock.Now()) // another linger
	h.post(r, "two", h.clock.Now()) // a resident's re-claim
	starts.of(e.root.ID)
	starts.of(r.root.ID)

	close(held.release)
	starts.of(d.root.ID)
}

// T3. The poll excludes: with its ClaimDue held no re-claim and no linger's
// claim starts, and a poll waits for the claims in the store to return
// before it asks for anything.
func TestThePollExcludesEveryClaimAndWaitsForThemToReturn(t *testing.T) {
	t.Run("a poll in the store keeps a re-claim and a linger's claim out", func(t *testing.T) {
		h, gs := gatedHarness(t, 8)
		a, e := h.createForest(nil), h.createForest(nil)
		h.bootDirect(a)
		h.bootDirect(e)
		asked := make(chan string, 16)
		lingered := make(chan string, 16)
		h.node.hooks.asking = func(id string) { asked <- id }
		h.node.hooks.linger = func(id string, _ time.Duration) { lingered <- id }
		h.start()
		idleResident(t, h, a)
		starts := &startLog{t: t, h: h}
		aClaims := gs.callsOf(a.root.ID)

		due := gs.holdDue()
		kicked := make(chan struct{})
		go func() { h.node.Kick(); close(kicked) }()
		recv(t, due.entered, "the poll's ClaimDue, in the store")
		if h.node.claimMu.TryLock() {
			h.node.claimMu.Unlock()
			t.Fatal("the node's claim lock is free while the poll is in the store")
		}
		h.post(a, "two", h.clock.Now())
		h.post(e, "one", h.clock.Now())
		awaitID(t, asked, a.root.ID, "A asking for its next turn")
		awaitID(t, lingered, e.root.ID, "E's linger toward its claim")
		assert.Equal(t, aClaims, gs.callsOf(a.root.ID), "A's re-claim waits for the poll")
		assert.Equal(t, 0, gs.callsOf(e.root.ID), "E's claim waits for the poll")

		close(due.release)
		recv(t, kicked, "the poll's return")
		starts.of(a.root.ID)
		starts.of(e.root.ID)
		h.turnEndOf(e.root.ID, "E's turn")
		assert.EqualValues(t, 2, h.agent(e.root.ID).Epoch, "claimed once: by the poll or by the linger, not by both")
	})
	t.Run("a poll waits for a claim in the store to return", func(t *testing.T) {
		h, gs := gatedHarness(t, 8)
		a := h.createForest(nil)
		h.bootDirect(a)
		h.start()
		idleResident(t, h, a)
		starts := &startLog{t: t, h: h}

		held := gs.holdClaim(a.root.ID)
		h.post(a, "two", h.clock.Now())
		recv(t, held.entered, "A's re-claim, in the store")
		kicked := make(chan struct{})
		go func() { h.node.Kick(); close(kicked) }()
		awaitWriter(t, h.node)
		assert.Equal(t, 0, gs.dueCalls(), "the poll asks the store for nothing while a claim is in it")

		close(held.release)
		recv(t, kicked, "the poll's return")
		starts.of(a.root.ID)
		order := gs.order()
		claimed, due := -1, -1
		for i, e := range order {
			switch {
			case e == "claimed "+a.root.ID:
				claimed = i
			case e == "due":
				due = i
			}
		}
		require.GreaterOrEqual(t, claimed, 0, "%v", order)
		require.GreaterOrEqual(t, due, 0, "%v", order)
		assert.Less(t, claimed, due, "the claim returned before the poll asked: %v", order)
	})
}

// T4. The resident bound: lingers whose notices were taken when the node
// had room, a limit lowered to 4 while all 32 wait to claim, their claims
// in the store: no more than 4 are taken, by the node's count and by its
// reflection, and no more than 4 claims reach the store.
func TestThirtyTwoLingersNeverMakeMoreThanMaxResidentsResidents(t *testing.T) {
	t.Run("a node of 4 slots is told of 32 actors at once", func(t *testing.T) {
		h, gs := gatedHarness(t, 4)
		holdSteps(h)
		var fs []forest
		var gates []*claimGate
		for i := 0; i < 32; i++ {
			f := h.createForest(nil)
			h.bootDirect(f)
			gates = append(gates, gs.holdClaim(f.root.ID))
			fs = append(fs, f)
		}
		h.start()
		for _, f := range fs {
			h.post(f, "one", h.clock.Now())
		}
		for i := 0; i < 4; i++ {
			recv(t, gs.reached, "a claim in the store")
		}
		awaitPending(t, h.node, 4)
		assert.Len(t, gs.reached, 0, "the other 28 notices were deferred to the poll")
		for _, g := range gates {
			close(g.release)
		}
		steps := awaitSteps(t, h, 4)
		assert.Equal(t, 4, h.node.Residents())
		assert.Len(t, h.node.Reflection().Residents, 4)
		releaseSteps(steps)
	})
	t.Run("the limit lowered while 32 lingers wait", func(t *testing.T) {
		h, gs := gatedHarness(t, 32)
		holdSteps(h)
		var fs []forest
		var gates []*claimGate
		for i := 0; i < 32; i++ {
			f := h.createForest(nil)
			h.bootDirect(f)
			gates = append(gates, gs.holdClaim(f.root.ID))
			fs = append(fs, f)
		}
		lingering := make(chan string, 64)
		proceed := make(chan struct{})
		var once sync.Once
		release := func() { once.Do(func() { close(proceed) }) }
		t.Cleanup(release) // before the node's stop: a linger held in the hook ends
		h.node.hooks.linger = func(id string, _ time.Duration) { lingering <- id; <-proceed }
		h.start()
		for _, f := range fs {
			h.post(f, "one", h.clock.Now())
		}
		for range fs {
			recv(t, lingering, "a linger toward its claim")
		}
		h.node.knobs.mu.Lock()
		h.node.knobs.fleet[domain.TunableMaxResidents] = "4"
		h.node.knobs.mu.Unlock()
		release()

		for i := 0; i < 4; i++ {
			recv(t, gs.reached, "a claim in the store")
		}
		awaitPending(t, h.node, 4)
		assert.Len(t, gs.reached, 0, "28 of the 32 found the node full and claimed nothing")
		for _, g := range gates {
			close(g.release)
		}
		steps := awaitSteps(t, h, 4)
		assert.Equal(t, 4, h.node.Residents())
		assert.Len(t, h.node.Reflection().Residents, 4)
		releaseSteps(steps)
	})
}

// holdSteps gates every turn's step until releaseSteps: a test that counts
// the residents counts them while their turns are held, never after a turn
// may have ended and hibernated (a count at an instant that moves).
func holdSteps(h *harness) {
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
}

// awaitSteps receives n turns' steps, each held at its gate: the turn has
// started and its resident stays until the step is released.
func awaitSteps(t *testing.T, h *harness, n int) []stepCall {
	t.Helper()
	var calls []stepCall
	for i := 0; i < n; i++ {
		calls = append(calls, recv(t, h.beh.steps, "a turn's step, held"))
	}
	return calls
}

// releaseSteps lets the held steps return.
func releaseSteps(calls []stepCall) {
	for _, c := range calls {
		close(c.Release)
	}
}

// awaitPending returns when exactly n lingers are still in the table (their
// claims in the store): the rest have ended.
func awaitPending(t *testing.T, node *Node, n int) {
	t.Helper()
	deadline := time.After(waitFor)
	for {
		node.mu.Lock()
		got := len(node.pending)
		node.mu.Unlock()
		if got == n {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("%d lingers in the table, want %d", got, n)
		default:
			goruntime.Gosched()
		}
	}
}

// T5. One actor notified twice while its claim is in the store: the second
// notice joins the linger, and the store is asked once.
func TestOneActorNotifiedTwiceStartsOneLingerAndMakesOneClaim(t *testing.T) {
	h, gs := gatedHarness(t, 8)
	f := h.createForest(nil)
	h.bootDirect(f)
	notices := make(chan heard, 16)
	lingers := make(chan string, 16)
	h.node.hooks.notice = func(agentID, outcome, state string) { notices <- heard{agentID, outcome, state} }
	h.node.hooks.linger = func(id string, _ time.Duration) { lingers <- id }
	h.start()

	held := gs.holdClaim(f.root.ID)
	h.post(f, "one", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the first notice"))
	recv(t, held.entered, "the claim, in the store")
	h.post(f, "two", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerJoined, ""}, recv(t, notices, "the second notice"))

	close(held.release)
	starts := &startLog{t: t, h: h}
	starts.of(f.root.ID)
	h.turnEndOf(f.root.ID, "its turn")
	assert.Equal(t, 1, gs.callsOf(f.root.ID), "one claim reached the store")
	assert.Len(t, lingers, 1, "one linger")
}

// Q2. The explorer (wakeexplore_test.go) holds one actor on a node; this is
// two residents re-claiming and a linger claiming a third, their claims all
// in the store together, with the poll's exclusive section among them, in
// every order the three leave the store in: nothing runs twice for an actor,
// every message is taken once, and a re-claim asked for while the poll is in
// the store waits for it.
func TestTwoResidentsAndALingerClaimTogetherWithAPollAmongThem(t *testing.T) {
	orders := [][3]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, order := range orders {
		t.Run(string(rune('A'+order[0]))+string(rune('A'+order[1]))+string(rune('A'+order[2])), func(t *testing.T) {
			h, gs := gatedHarness(t, 8)
			a, b, c, d := h.createForest(nil), h.createForest(nil), h.createForest(nil), h.createForest(nil)
			for _, f := range []forest{a, b, c, d} {
				h.bootDirect(f)
			}
			h.start()
			idleResident(t, h, a)
			idleResident(t, h, b)
			starts := &startLog{t: t, h: h}
			fs := [3]forest{a, b, c} // a, b resident; c a linger's claim; d the poll's
			gates := [3]*claimGate{}
			for i, f := range fs {
				gates[i] = gs.holdClaim(f.root.ID)
			}
			dueGate := gs.holdDue()

			h.post(d, "later", h.clock.Now().Add(5*time.Second)) // a timer: no notice; the poll's
			for _, f := range fs {
				h.post(f, "two", h.clock.Now())
			}
			for i := range fs {
				recv(t, gates[i].entered, "the claim of "+fs[i].root.ID+", in the store")
			}
			h.clock.Advance(5 * time.Second)
			kicked := make(chan struct{})
			go func() { h.node.Kick(); close(kicked) }()
			awaitWriter(t, h.node)
			assert.Equal(t, 0, gs.dueCalls(), "the poll waits for the three claims")

			for _, i := range order {
				close(gates[i].release)
				starts.of(fs[i].root.ID)
			}
			recv(t, dueGate.entered, "the poll's ClaimDue, once the three have returned")
			// a re-claim asked for while the poll is in the store waits for it
			h.turnEndOf(a.root.ID, "A's second turn")
			aBefore := gs.callsOf(a.root.ID)
			h.post(a, "three", h.clock.Now())
			if h.node.claimMu.TryLock() {
				h.node.claimMu.Unlock()
				t.Fatal("the node's claim lock is free while the poll is in the store")
			}
			assert.Equal(t, aBefore, gs.callsOf(a.root.ID), "A's third turn waits for the poll")
			close(dueGate.release)
			recv(t, kicked, "the poll's return")
			starts.of(d.root.ID)
			starts.of(a.root.ID)

			for _, f := range []forest{a, b, c, d} {
				h.turnEndOf(f.root.ID, "a turn of "+f.root.ID)
			}
			for _, f := range []forest{a, b, c, d} {
				assert.Empty(t, h.inbox(f.root.ID), "every message of %s was taken", f.root.ID)
			}
			assert.Equal(t, 4, h.node.Residents())
		})
	}
}

// Q4. What lets one claimOne at a time be in the store for an actor: the
// linger's token in n.pending. A linger whose entry is gone or another's
// (the poll hosted the actor and it left, another notice started a linger)
// claims nothing, and its end takes out no entry but its own.
func TestALingerThatWasOvertakenClaimsNothingAndLeavesAnotherLingersEntry(t *testing.T) {
	h, gs := gatedHarness(t, 8)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.post(f, "later", h.clock.Now().Add(time.Second)) // a timer: no notice
	h.clock.Advance(time.Second)
	a := h.agent(f.root.ID)
	wake, err := domain.WakeOf(a)
	require.NoError(t, err)
	setPending := func(tok uint64) {
		h.node.mu.Lock()
		defer h.node.mu.Unlock()
		if tok == 0 {
			delete(h.node.pending, a.ID)
			return
		}
		h.node.pending[a.ID] = tok
	}

	setPending(0)
	h.node.claimOne(h.ctx, a, wake, 5)
	assert.Equal(t, 0, gs.callsOf(a.ID), "its entry is gone")
	setPending(6)
	h.node.claimOne(h.ctx, a, wake, 5)
	assert.Equal(t, 0, gs.callsOf(a.ID), "its entry is another linger's")
	h.node.claimAfterLinger(h.ctx, domain.WorkNotice{AgentID: a.ID, SessionID: a.SessionID}, 0, 5)
	assert.Equal(t, 0, gs.callsOf(a.ID))
	h.node.mu.Lock()
	assert.EqualValues(t, 6, h.node.pending[a.ID], "the other linger's entry stays")
	h.node.mu.Unlock()

	setPending(5)
	h.node.claimOne(h.ctx, a, wake, 5)
	assert.Equal(t, 1, gs.callsOf(a.ID), "its own entry: it claims")
	recv(t, h.beh.started, "the claim's turn")
	h.node.mu.Lock()
	assert.Empty(t, h.node.pending, "register took the entry")
	h.node.mu.Unlock()
}

// A claim in the store holds a slot of the node: with one slot, a second
// linger's claim made while the first is in the store finds none, and takes
// the slot once the first has claimed nothing.
func TestAClaimInTheStoreHoldsASlotAgainstAnotherLingersClaim(t *testing.T) {
	h, gs := gatedHarness(t, 1)
	holdSteps(h)
	f1, f2 := h.createForest(nil), h.createForest(nil)
	h.bootDirect(f1)
	h.bootDirect(f2)
	h.start()
	for _, f := range []forest{f1, f2} { // timers: no notice
		h.post(f, "later", h.clock.Now().Add(time.Second))
	}
	h.clock.Advance(time.Second)
	a1, a2 := h.agent(f1.root.ID), h.agent(f2.root.ID)
	wake, err := domain.WakeOf(a1)
	require.NoError(t, err)
	h.node.mu.Lock()
	h.node.pending[a1.ID], h.node.pending[a2.ID] = 1, 2
	h.node.mu.Unlock()

	held := gs.holdClaim(a1.ID)
	done := make(chan struct{})
	go func() { h.node.claimOne(h.ctx, a1, wake, 1); close(done) }()
	recv(t, held.entered, "the first claim, in the store")
	h.node.claimOne(h.ctx, a2, wake, 2)
	assert.Equal(t, 0, gs.callsOf(a2.ID), "the one slot is the first claim's")

	close(held.release)
	recv(t, done, "the first claim")
	steps := awaitSteps(t, h, 1)
	assert.Equal(t, 1, h.node.Residents())
	releaseSteps(steps)
}
