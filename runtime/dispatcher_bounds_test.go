package runtime

import (
	"context"
	"encoding/json"
	goruntime "runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The dispatcher's bounds and bookkeeping
// (docs/2026-11-15-report-mutation-triage-kernel-a.md, runtime/dispatcher.go):
// which slots a lingering actor takes, what a linger waits for, what a poll
// says of what it was handed, a claim handed back, a claim held, and the
// ticks of a poll that claimed nothing.

// hourWake lingers an hour on every batch, so a test decides when it ends.
const hourWake = `{"debounce":"1h","debounceInitial":"1h","debounceAfterTurns":1,"mergeMidTurn":false,"maxSteps":25}`

// awaitLingerEnd returns when no notice is lingering toward a claim: the
// goroutine of the last one has finished, its claim made or not.
func awaitLingerEnd(t *testing.T, n *Node) {
	t.Helper()
	deadline := time.After(waitFor)
	for {
		n.mu.Lock()
		lingering := len(n.pending)
		n.mu.Unlock()
		if lingering == 0 {
			return
		}
		select {
		case <-deadline:
			t.Fatalf("%d notices still lingering", lingering)
		default:
			goruntime.Gosched()
		}
	}
}

// shapedStore is the node's store with what ClaimDue hands a poll shaped by
// the test, and the leases the node released recorded.
type shapedStore struct {
	Store
	mu       sync.Mutex
	shape    func([]domain.Claim) []domain.Claim
	released []leaseRef
}

type leaseRef struct {
	agent string
	epoch int64
}

func (s *shapedStore) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	claims, err := s.Store.ClaimDue(ctx, node, ttl, limit, now)
	s.mu.Lock()
	shape := s.shape
	s.mu.Unlock()
	if err != nil || shape == nil {
		return claims, err
	}
	return shape(claims), nil
}

func (s *shapedStore) ReleaseLease(ctx context.Context, agentID string, epoch int64) error {
	s.mu.Lock()
	s.released = append(s.released, leaseRef{agentID, epoch})
	s.mu.Unlock()
	return s.Store.ReleaseLease(ctx, agentID, epoch)
}

func (s *shapedStore) releasedLeases() []leaseRef {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]leaseRef(nil), s.released...)
}

func newShapedHarness(t *testing.T, mod func(*Config)) (*harness, *recordingActivity, *shapedStore) {
	t.Helper()
	var ss *shapedStore
	h := newHarnessDeps(t, mod, func(d *Deps) {
		ss = &shapedStore{Store: d.Coord}
		d.Coord = ss
	})
	rec := &recordingActivity{}
	h.node.d.Activity = rec
	return h, rec, ss
}

// A notice lingering toward a claim holds one of the node's slots: another
// notice at a node whose slots are all taken that way is deferred to the
// poll, and the poll leaves the free slot to the lingering one.
func TestALingeringNoticeHoldsASlotAgainstANewNoticeAndThePoll(t *testing.T) {
	h, _, notices := noticeHarness(t, func(c *Config) { c.MaxResidents = 1 })
	lingerer := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	other := h.createForest(nil)
	h.bootDirect(lingerer)
	h.bootDirect(other)
	h.start()

	h.joined(lingerer, "p1", h.clock.Now())
	assert.Equal(t, heard{lingerer.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the lingerer's notice"))
	h.joined(other, "p2", h.clock.Now())
	assert.Equal(t, heard{other.root.ID, domain.NoticeDeferredFull, ""}, recv(t, notices, "the other's notice"), "the one slot is the lingerer's")

	h.node.Kick()
	assert.Equal(t, 0, h.node.Residents(), "the poll does not take the slot the lingerer is waiting for")
	assert.Equal(t, []string{lingerer.root.ID}, h.node.Reflection().Lingering)
}

// A notice that lingered and claimed nothing leaves no trace: a later notice
// for the actor starts a linger of its own, it does not join one that ended.
func TestALingerThatEndsLeavesNothingForALaterNoticeToJoin(t *testing.T) {
	h, _, notices := noticeHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	h.bootDirect(f)
	h.start()

	h.joined(f, "p1", h.clock.Now())
	assert.Equal(t, heard{f.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the first notice"))
	h.stop() // the linger ends with the node, claiming nothing
	h.node.mu.Lock()
	assert.Empty(t, h.node.pending, "the lingerer is out of the table when its goroutine is")
	h.node.mu.Unlock()
}

// An unhinted notice (one raised by a node that is not this one) waits the
// policy's linger plus ClaimDelayBase for each resident this node has, so a
// busy node leaves a notice to the node that raised it; a hinted one does not.
func TestAnUnhintedNoticeLingersLongerByTheLoadOnTheNode(t *testing.T) {
	h := newHarness(t, func(c *Config) {
		c.ClaimDelayBase = 7 * time.Millisecond
		c.IdleHibernate = 1000 * time.Hour
		c.LeaseTTL = 1000 * time.Hour
	})
	lingers := make(chan time.Duration, 16)
	h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d }
	resident, a, b := h.createForest(nil), h.createForest(nil), h.createForest(nil)
	for _, f := range []forest{resident, a, b} {
		h.bootDirect(f)
	}
	h.start()
	idleResident(t, h, resident)
	for len(lingers) > 0 {
		<-lingers
	}

	ctx := h.ctx
	h.node.onNotice(ctx, domain.WorkNotice{AgentID: a.root.ID, SessionID: a.session.ID, NodeHint: "node-elsewhere"})
	assert.Equal(t, 7*time.Millisecond, recv(t, lingers, "an unhinted notice's linger"), "the policy's none, and 7ms for the one resident")
	h.node.onNotice(ctx, domain.WorkNotice{AgentID: b.root.ID, SessionID: b.session.ID, NodeHint: nodeA})
	assert.Equal(t, time.Duration(0), recv(t, lingers, "a hinted notice's linger"), "this node raised it")
}

// A claim made when the node has filled its slots meanwhile (its limit was
// lowered) is not made.
func TestAClaimAfterALingerIsNotMadeOnceTheNodeIsFull(t *testing.T) {
	h, _, notices := noticeHarness(t, func(c *Config) { c.IdleHibernate = 1000 * time.Hour; c.LeaseTTL = 1000 * time.Hour })
	lingers := make(chan time.Duration, 16)
	h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d }
	resident := h.createForest(nil)
	lingerer := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	h.bootDirect(resident)
	h.bootDirect(lingerer)
	h.start()
	idleResident(t, h, resident)
	recv(t, notices, "the resident's first notice")
	recv(t, lingers, "the resident's linger")

	h.joined(lingerer, "p1", h.clock.Now())
	assert.Equal(t, heard{lingerer.root.ID, domain.NoticeLingerStarted, ""}, recv(t, notices, "the lingerer's notice"))
	assert.Equal(t, time.Hour, recv(t, lingers, "the lingerer's linger, its timer armed"))
	// the fleet lowers the node's slots to the one the resident holds
	h.node.knobs.mu.Lock()
	h.node.knobs.fleet[domain.TunableMaxResidents] = "1"
	h.node.knobs.mu.Unlock()

	h.clock.Advance(time.Hour)
	h.timers.Fire()
	awaitLingerEnd(t, h.node)
	assert.Equal(t, 1, h.node.Residents(), "the claim waited for a slot there is none of")
	assert.Equal(t, "", h.agent(lingerer.root.ID).LeaseHolder, "nothing was claimed")
}

// A poll says how many messages its claims were handed, summed, and which
// of them it hosted and which it held.
func TestAPollSumsTheMessagesItsClaimsWereHandedAndHostsPastAHeldOne(t *testing.T) {
	h, rec, ss := newShapedHarness(t, nil)
	held := h.createForestWith(forestOpts{modules: map[string]json.RawMessage{domain.ModuleWake: raw(`{"batch":{"count":3}}`)}})
	wanted := h.createForest(nil)
	h.bootDirect(held)
	h.bootDirect(wanted)
	h.start()
	ss.mu.Lock()
	ss.shape = func(cs []domain.Claim) []domain.Claim { // the held one first, whatever the store's order
		var first, rest []domain.Claim
		for _, c := range cs {
			if c.Agent.ID == held.root.ID {
				first = append(first, c)
			} else {
				rest = append(rest, c)
			}
		}
		return append(first, rest...)
	}
	ss.mu.Unlock()

	h.post(held, "later", h.clock.Now().Add(time.Minute)) // timers: no notice
	h.post(wanted, "later", h.clock.Now().Add(time.Minute))
	h.clock.Advance(time.Minute)
	h.node.Kick()

	tc := recv(t, h.beh.started, "the wanted actor's turn, past the held one")
	assert.Equal(t, wanted.root.ID, tc.Agent.ID)
	polls := rec.of(domain.NodeEventPoll)
	require.Len(t, polls, 1)
	assert.Equal(t, map[string]string{"due": "2", "claimed": "1", "skipped": "0", "held": "1"}, polls[0].Fields, "two messages due in all, one claim hosted, one held")
	assert.Equal(t, 2, h.node.Residents(), "the held one is resident too")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
}

// A claim the store hands for an agent a park holds is handed back at once,
// never held and never hosted, and the claims after it are still taken.
func TestAClaimForAParkedAgentIsHandedBackAndTheClaimsAfterItAreStillHosted(t *testing.T) {
	h, rec, ss := newShapedHarness(t, nil)
	parked := h.createForest(nil)
	wanted := h.createForest(nil)
	h.bootDirect(parked)
	h.bootDirect(wanted)
	h.start()
	handed := h.agent(parked.root.ID)
	handed.Status = domain.AgentParked
	handed.Epoch = 9
	require.True(t, domain.ParkHolds(handed, []domain.Message{{Kind: domain.KindUserMsg}}))
	ss.mu.Lock()
	ss.shape = func(cs []domain.Claim) []domain.Claim {
		return append([]domain.Claim{{Agent: handed, Due: []domain.Message{{Seq: 1, Kind: domain.KindUserMsg}}}}, cs...)
	}
	ss.mu.Unlock()

	h.post(wanted, "later", h.clock.Now().Add(time.Minute))
	h.clock.Advance(time.Minute)
	h.node.Kick()

	tc := recv(t, h.beh.started, "the next claim's turn")
	assert.Equal(t, wanted.root.ID, tc.Agent.ID)
	assert.Equal(t, []leaseRef{{parked.root.ID, 9}}, ss.releasedLeases(), "the parked agent's lease went back")
	polls := rec.of(domain.NodeEventPoll)
	require.Len(t, polls, 1)
	assert.Equal(t, map[string]string{"due": "2", "claimed": "1", "skipped": "1", "held": "0"}, polls[0].Fields)
	claims := rec.of(domain.NodeEventClaim)
	require.Len(t, claims, 1)
	assert.Equal(t, wanted.root.ID, claims[0].Fields[agentKey])
	assert.Empty(t, rec.of(domain.NodeEventHeld), "handed back is not held")
	recv(t, h.beh.steps, "step")
	recv(t, h.turnEnds, "turn end")
}

// A poll that cannot claim (the node is full, or the store's claim failed)
// is a tick that claimed nothing, counted with the others.
func TestAPollThatCannotClaimIsCountedAsAnIdleTick(t *testing.T) {
	t.Run("a full node", func(t *testing.T) {
		h, rec := newActivityHarness(t, func(c *Config) { c.MaxResidents = 1 })
		f := h.createForest(nil)
		h.bootDirect(f)
		h.beh.set(func(b *fakeBehavior) { b.gated = true })
		h.start()
		h.post(f, "one", h.clock.Now())
		recv(t, h.beh.started, "Receive")
		call := recv(t, h.beh.steps, "step, held") // the one slot is a turn in progress
		h.node.Kick()
		h.node.Kick()
		assert.Empty(t, rec.of(domain.NodeEventPoll), "ticks are counted, not written")
		h.clock.Advance(10 * time.Second)
		h.node.Kick()
		polls := rec.of(domain.NodeEventPoll)
		require.Len(t, polls, 1)
		assert.Equal(t, map[string]string{"idle_ticks": "3"}, polls[0].Fields)
		h.beh.set(func(b *fakeBehavior) { b.gated = false })
		close(call.Release)
		recv(t, h.turnEnds, "turn end")
	})
	t.Run("a claim that failed", func(t *testing.T) {
		h, rec := newActivityHarness(t, nil)
		h.start()
		h.coord.FailNext("ClaimDue", nil)
		h.node.Kick()
		h.node.Kick()
		assert.Empty(t, rec.of(domain.NodeEventPoll))
		h.clock.Advance(10 * time.Second)
		h.node.Kick()
		polls := rec.of(domain.NodeEventPoll)
		require.Len(t, polls, 1)
		assert.Equal(t, map[string]string{"idle_ticks": "3"}, polls[0].Fields, "the failed tick is one of them")
	})
}

// A message that arrives while a linger of delay 0 is between its own peek
// and claimOne's is claimed by claimOne's peek, not left to the poll. The
// linger's peek saw one message and the batch (wake.batch.count 2) is not
// whole; the second message's notice is ignored (the linger is the actor's
// pending entry), so claimOne's own peek is the only read that sees it
// (docs/wake-path.md W7 and e1: "before claimOne's peek, the peek sees its
// message"). The peek is not a repeat of the linger's even with no delay,
// and TestWakePathOrderings does not reach this: its setup message always
// satisfies the policy at the linger's peek.
func TestAMessageDuringALingerOfNoDelayIsClaimedByClaimOnesPeek(t *testing.T) {
	h := newHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(`{"batch":{"count":2}}`)})
	h.bootDirect(f)
	lingers := make(chan time.Duration, 1)
	proceed := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(proceed) }) }
	t.Cleanup(release) // before the node's stop: a linger held in the hook ends
	h.node.hooks.linger = func(_ string, d time.Duration) { lingers <- d; <-proceed }
	h.start()

	h.post(f, "one", h.clock.Now())
	assert.Zero(t, recv(t, lingers, "the linger, after its own peek"))
	h.post(f, "two", h.clock.Now()) // its notice is ignored: the linger is pending
	release()

	recv(t, h.beh.started, "the claim, from claimOne's peek of both messages")
}
