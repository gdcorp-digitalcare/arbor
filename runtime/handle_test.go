package runtime

import (
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
)

// tickHandle is the one way a runtime test moves the node's timers: advance
// the injected clock, fire what is due, and return once everything the tick
// caused is done. FakeTimers.Fire only hands each due timer's channel a
// value; what the tick causes (a poll's claim, a renewal's store call and
// its lapse check, a sweep, a reflection, a reopen, a watchdog's verdict)
// happens afterwards on the loop's own goroutine, and the loop arms its
// next timer before it makes its call. A test that acts or asserts after
// Fire, or after waiting only for the re-arm, races that call; and a second
// timer fired while the first has not been taken may be taken first (Go's
// select), so a test that needs one order makes it (TickLoop, or a Tick for
// each).
//
// Each timer loop tells the node's armed hook which channel is its timer
// (Node.loopTimer) and its passed hook when a pass is done (Node.pass); the
// handle keeps the channel-to-loop map, FakeTimers.FireChans says which
// channels a fire delivered, so the handle waits for exactly the passes its
// fire started. A channel the hook never named (an idle hold, a linger, a
// call's deadline) is no loop's: nothing is waited for on it. It never
// sleeps and never polls the wall clock: a loop that does not finish fails
// the test by name under the hang guard (waitFor).
//
// A test that uses the handle moves every timer through it: a Fire made
// beside it leaves a pass the handle does not know it owes, and a later
// Tick may return for that one.
type tickHandle struct {
	t      *testing.T
	clock  *memory.Clock
	timers *FakeTimers
	node   *Node

	mu     sync.Mutex
	passes map[string]int
	loops  map[<-chan time.Time]string // the loop that armed each timer not yet fired and not ended
	armedN map[string]int              // timers each loop ever armed (including ones that fired at once)
	// A watchdog is one goroutine per turn, so its passes are matched by the
	// timer that started them, not by name: passedCh holds the timers whose
	// pass is done, gone those whose goroutine ended without one (disarmed).
	passedCh map[<-chan time.Time]bool
	gone     map[<-chan time.Time]bool
	other    int // timers the last Fire delivered that no loop armed (an idle hold, a linger, a deadline)
	note     chan struct{}

	// onArm, when a test sets it before the node runs, is called on the
	// arming goroutine after the timer is recorded and before the loop
	// uses it: a pause a test forces between the loop's re-arm and its call.
	onArm func(loop string)
}

// newTickHandle makes the handle of node over clock and timers and sets
// the node's armed, passed and disarmed hooks; call it before the node runs.
func newTickHandle(t *testing.T, clock *memory.Clock, timers *FakeTimers, node *Node) *tickHandle {
	t.Helper()
	k := &tickHandle{t: t, clock: clock, timers: timers, node: node, passes: map[string]int{}, loops: map[<-chan time.Time]string{}, armedN: map[string]int{}, passedCh: map[<-chan time.Time]bool{}, gone: map[<-chan time.Time]bool{}, note: make(chan struct{}, 1)}
	node.hooks.passed = k.passed
	node.hooks.armed = k.armed
	node.hooks.disarmed = k.disarmed
	return k
}

func (k *tickHandle) armed(loop string, ch <-chan time.Time) {
	k.mu.Lock()
	k.loops[ch] = loop
	k.armedN[loop]++
	k.mu.Unlock()
	if k.onArm != nil {
		k.onArm(loop)
	}
}

// disarmed: a loop instance ended and its timer ch will never start a pass.
// It leaves the map, and a wait for ch (fired before the instance ended) is
// satisfied.
func (k *tickHandle) disarmed(loop string, ch <-chan time.Time) {
	k.mu.Lock()
	delete(k.loops, ch)
	k.gone[ch] = true
	k.mu.Unlock()
	k.notify()
}

func (k *tickHandle) notify() {
	select {
	case k.note <- struct{}{}:
	default:
	}
}

// owed is one fired timer whose pass the handle waits for.
type owed struct {
	loop string
	ch   <-chan time.Time // matched by channel for a watchdog, else nil: matched by loop name
}

// owedOf names the loops of the channels a fire delivered, forgetting them;
// the ones no loop armed (or whose instance ended) are counted apart.
func (k *tickHandle) owedOf(chs []<-chan time.Time) []owed {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []owed
	k.other = 0
	for _, ch := range chs {
		if l, ok := k.loops[ch]; ok {
			o := owed{loop: l}
			if l == loopWatchdog {
				o.ch = ch
			}
			out = append(out, o)
			delete(k.loops, ch)
		} else if !k.gone[ch] { // a timer of an ended watchdog is a loop's, spent: not an "other"
			k.other++
		}
	}
	return out
}

func (k *tickHandle) passed(loop string, ch <-chan time.Time) {
	k.mu.Lock()
	if ch != nil {
		k.passedCh[ch] = true
	} else {
		k.passes[loop]++
	}
	k.mu.Unlock()
	k.notify()
}

func (k *tickHandle) snapshot() map[string]int {
	k.mu.Lock()
	defer k.mu.Unlock()
	base := make(map[string]int, len(k.passes))
	for l, n := range k.passes {
		base[l] = n
	}
	return base
}

// Tick advances the clock by d, fires every due timer and waits for the
// pass each one started; it returns how many timers fired.
func (k *tickHandle) Tick(d time.Duration) int {
	k.t.Helper()
	k.clock.Advance(d)
	return k.Fire()
}

// Others is how many timers the last Fire or Tick delivered that no loop
// armed (a resident's idle hold, a linger, a call's deadline): the handle
// waits for nothing on them, so a test that means "the hold did not end"
// asserts it is zero.
func (k *tickHandle) Others() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.other
}

// Armed is how many timers loop has armed since the node started, those
// that fired at once (a zero wait) included: zero says the loop never ran.
func (k *tickHandle) Armed(loop string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.armedN[loop]
}

// AwaitGone waits until the loop instance that armed ch has ended (the
// disarmed hook: its goroutine returned and will never read ch), with the
// handle's hang guard. A test that fires a timer an ended instance armed
// waits for this first: otherwise that instance's goroutine, not yet
// scheduled since its context ended, may still be in its select when the
// timer fires, and read it.
func (k *tickHandle) AwaitGone(ch <-chan time.Time) {
	k.t.Helper()
	guard := time.After(waitFor)
	for {
		k.mu.Lock()
		gone := k.gone[ch]
		k.mu.Unlock()
		if gone {
			return
		}
		select {
		case <-k.note:
		case <-guard:
			k.t.Fatalf("the loop instance of a timer did not end within %s", waitFor)
		}
	}
}

// Fire is Tick without the advance: the clock was moved by the test.
func (k *tickHandle) Fire() int {
	k.t.Helper()
	base := k.snapshot()
	chs := k.timers.FireChans()
	k.await(base, k.owedOf(chs))
	return len(chs)
}

// FireOthers fires, alone, the due timers no loop armed (a resident's idle
// hold, a linger, a call's deadline), and waits for nothing: a test that ends
// a hold while a loop's timer is due beside it (the poll, after an advance
// past it) makes the hold go first, where a Fire of both leaves the order to
// Go's select. It returns how many fired.
func (k *tickHandle) FireOthers() int {
	k.t.Helper()
	k.mu.Lock()
	loops := make(map[<-chan time.Time]bool, len(k.loops))
	for ch := range k.loops {
		loops[ch] = true
	}
	k.mu.Unlock()
	now := k.clock.Now()
	k.timers.mu.Lock()
	var others []<-chan time.Time
	for _, t := range k.timers.pending {
		if !t.at.After(now) && !loops[t.ch] {
			others = append(others, t.ch)
		}
	}
	k.timers.mu.Unlock()
	return k.timers.FireOnly(others...)
}

// TickLoop advances the clock by d and fires the due timers of one loop
// alone, waiting for its passes: the order between two loops' timers due at
// once is the test's. It returns how many fired.
func (k *tickHandle) TickLoop(d time.Duration, loop string) int {
	k.t.Helper()
	k.clock.Advance(d)
	return k.FireLoop(loop)
}

// FireLoop is TickLoop without the advance.
func (k *tickHandle) FireLoop(loop string) int {
	k.t.Helper()
	base := k.snapshot()
	k.mu.Lock()
	var mine []<-chan time.Time
	for ch, l := range k.loops {
		if l == loop {
			mine = append(mine, ch)
		}
	}
	k.mu.Unlock()
	chs := k.timers.FireOnlyChans(mine...)
	k.await(base, k.owedOf(chs))
	return len(chs)
}

// await waits until every owed pass is done: each loop (but the watchdog)
// has finished as many passes as it had timers fired, past what base held,
// and each watchdog timer fired has had its pass or its instance's end.
func (k *tickHandle) await(base map[string]int, fired []owed) {
	k.t.Helper()
	want := map[string]int{}
	var chans []<-chan time.Time
	for _, o := range fired {
		if o.ch != nil {
			chans = append(chans, o.ch)
		} else {
			want[o.loop]++
		}
	}
	if len(want) == 0 && len(chans) == 0 {
		return
	}
	guard := time.After(waitFor)
	for {
		k.mu.Lock()
		var late []string
		for l, n := range want {
			if got := k.passes[l] - base[l]; got < n {
				late = append(late, fmt.Sprintf("%s (%d of %d passes)", l, got, n))
			}
		}
		waiting := 0
		for _, ch := range chans {
			if !k.passedCh[ch] && !k.gone[ch] {
				waiting++
			}
		}
		if waiting > 0 {
			late = append(late, fmt.Sprintf("%s (%d of %d timers neither passed nor ended)", loopWatchdog, waiting, len(chans)))
		}
		k.mu.Unlock()
		if len(late) == 0 {
			return
		}
		select {
		case <-k.note:
		case <-guard:
			sort.Strings(late)
			k.t.Fatalf("the tick's pass was not finished by %s: %s", waitFor, strings.Join(late, ", "))
		}
	}
}

// ---- the handle's proofs ----------------------------------------------------
//
// Each forces the order a slow machine would take and shows what the handle
// waits for. The old waits are kept here as they were, to pin what they did
// not say.

// renewalHeld is a closed-store node whose turn is held in its step and
// whose renewal loop can be paused where a slow machine would pause it:
// after it armed its next timer, before it makes its call. hold arms the
// pause for the loop's next re-arm; entered says the loop is paused, release
// lets it go.
func renewalHeld(t *testing.T) (h *closedHarness, hold func(), entered chan struct{}, release chan struct{}, step *stepCall) {
	t.Helper()
	h = newClosedHarness(t)
	entered, release = make(chan struct{}, 8), make(chan struct{})
	var paused atomic.Bool
	h.ticks.onArm = func(loop string) {
		if loop == loopLeases && paused.CompareAndSwap(true, false) {
			entered <- struct{}{}
			<-release
		}
	}
	h.forest()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.node.Kick()
	recv(t, h.beh.started, "the turn")
	c := recv(t, h.beh.steps, "the turn's step, held")
	h.closeStore()
	return h, func() { paused.Store(true) }, entered, release, &c
}

// The wait the closed-store tick had until the tick handle (pull request
// 43): the loops that fired have armed their next. The renewal arms its next
// before its call, so this returns with the call not made: nine ticks pass,
// the tenth fires the renewal, the loop re-arms and is held there, and the
// tick is "done".
func TestTheOldTickWaitReturnsBeforeTheRenewalsCall(t *testing.T) {
	h, hold, entered, release, step := renewalHeld(t)
	tick := func() {
		armed := h.timers.Pending()
		h.clock.Advance(time.Second)
		h.timers.Fire()
		recv(t, h.coord.polls, "the tick's poll")
		require.True(t, h.timers.Await(armed, waitFor), "every loop that ticked armed its next tick")
	}
	for i := 0; i < 9; i++ {
		tick()
	}
	hold()
	tick()
	recv(t, entered, "the renewal loop held after its re-arm")
	assert.Zero(t, h.coord.calls(true)["RenewLeases"], "the old wait returned with the renewal's call not made")
	close(release)
	close(step.Release)
	recv(t, h.ends, "the turn ends")
}

// The handle's tick does not return until the renewal's pass is done: with
// the loop held after its re-arm it has not returned, and once the loop is
// let go it does, with the call made and counted.
func TestTheHandlesTickWaitsForTheRenewalsCall(t *testing.T) {
	h, hold, entered, release, step := renewalHeld(t)
	for i := 0; i < 9; i++ {
		h.tick()
	}
	hold()
	ticked := make(chan struct{})
	go func() {
		defer close(ticked)
		h.tick() // the tenth: fires the renewal
	}()
	recv(t, entered, "the renewal loop held after its re-arm")
	select {
	case <-ticked:
		t.Fatal("the tick returned with the renewal loop held")
	default:
	}
	close(release)
	recv(t, ticked, "the tick returns once the renewal is done")
	assert.Equal(t, 1, h.coord.calls(true)["RenewLeases"], "the call was made before the tick returned")
	close(step.Release)
	recv(t, h.ends, "the turn ends")
}

// The handle knows whose timer each one is: the first four from Run's
// order, every re-arm from the loop's own frame. One tick of an hour fires
// all four loops, and the handle returns when each has finished one pass;
// the next tick, from their re-arms, the same again.
func TestTheHandleNamesTheLoopsTimers(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ReflectInterval = 2 * time.Second })
	h.start()
	for round := 1; round <= 3; round++ {
		assert.Equal(t, 4, h.ticks.Tick(time.Hour), "the poll, the renewal, the sweep and the reflection")
		h.ticks.mu.Lock()
		assert.Equal(t, map[string]int{loopDispatch: round, loopLeases: round, loopSweeper: round, loopReflect: round}, h.ticks.passes, "round %d", round)
		h.ticks.mu.Unlock()
	}
}

// One loop's timer alone: the others' stay pending, the order between them
// is the test's.
func TestTheHandleFiresOneLoopAlone(t *testing.T) {
	h := newHarness(t, func(c *Config) { c.ReflectInterval = 2 * time.Second })
	h.start()
	h.clock.Advance(time.Hour)
	require.Equal(t, 4, h.timers.Pending())
	assert.Equal(t, 1, h.ticks.FireLoop(loopSweeper), "the sweep's timer")
	assert.Equal(t, 4, h.timers.Pending(), "the sweeper re-armed; the three others still wait")
	assert.Equal(t, 0, h.ticks.FireLoop(loopSweeper), "its new timer is not yet due: the clock has not moved")
	h.ticks.mu.Lock()
	assert.Equal(t, map[string]int{loopSweeper: 1}, h.ticks.passes)
	h.ticks.mu.Unlock()
	assert.Equal(t, 3, h.ticks.Fire(), "the rest, in one fire")
}

// The watchdog's timer is a loop's too: a stalled turn's tick returns once
// the watchdog has ruled.
func TestTheHandleWaitsForTheWatchdogsVerdict(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.block = true })
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1")
	h.ticks.Tick(stall)
	h.ticks.mu.Lock()
	assert.Len(t, h.ticks.passedCh, 1, "the watchdog's pass, by its timer")
	h.ticks.mu.Unlock()
	select {
	case <-call.Ctx.Done():
	default:
		t.Fatal("the tick returned before the watchdog cancelled the turn")
	}
	recv(t, h.turnEnds, "turn end")
}

// The poll tick and the reopen, the dispatcher held where a slow machine
// would hold it (its loss of the work watch, in the watch hook, before it
// takes anything), the gate let go from another goroutine at a time the test
// does not control. The handle's fire of the tick returns only when the
// dispatcher has finished the tick's pass, so the reopen is never due
// beside it, whatever the pace: the wake for the lost watch is always
// written. (Fired without the wait, both are ready when the held dispatcher
// resumes and its select takes either: the 2026-11-14 flake.)
//
// The leases loop is held as well, busy in a renewal pass (its renewed hook)
// when the store drops both watches, so that it notices the loss of the
// evict watch late: the test waits for BOTH losses to be seen (each loop
// arms its reopen timer before it tells the watch hook it lost the watch)
// before the clock moves; a reopen timer armed after the clock moved would
// be due later than the test fires it. The four states are two loops' and
// have no order between them: the test asserts none.
func TestTheHandleTakesThePollTickBeforeTheReopenWhateverTheDispatchersPace(t *testing.T) {
	h, rec, states := watchHarness(t)
	hold, lost := make(chan struct{}), make(chan struct{})
	seen := h.node.hooks.watch
	h.node.hooks.watch = func(name, state string) {
		seen(name, state)
		if name == watchWork && state == "lost" {
			close(lost)
			<-hold
		}
	}
	busy, free := make(chan struct{}, 1), make(chan struct{})
	var renewalHeld atomic.Bool
	h.node.hooks.renewed = func() {
		if renewalHeld.CompareAndSwap(true, false) {
			busy <- struct{}{}
			<-free
		}
	}
	f := h.createForest(nil)
	h.bootDirect(f)
	h.start()
	idleResident(t, h, f)

	// the leases loop busy in a renewal pass: its tick alone, raw (the pass
	// cannot end while it is held), and the poll tick that came due with it
	h.ticks.mu.Lock()
	var renewals []<-chan time.Time
	for ch, l := range h.ticks.loops {
		if l == loopLeases {
			renewals = append(renewals, ch)
		}
	}
	h.ticks.mu.Unlock()
	renewalHeld.Store(true)
	h.clock.Advance(ttl / 3)
	require.Equal(t, 1, len(h.timers.FireOnlyChans(renewals...)), "the renewal tick alone")
	recv(t, busy, "the leases loop held in its renewal pass")
	h.ticks.FireLoop(loopDispatch) // the poll tick due since 1s

	half := h.cfg.PollInterval / 2
	h.clock.Advance(half)
	h.coord.DropWatches()
	recv(t, lost, "the dispatcher held at the loss")
	go close(free) // the leases loop is let go at a time of its own
	awaitStates(t, states, "work lost", "evict lost")
	h.clock.Advance(half)
	go close(hold) // at a time of its own
	require.Equal(t, 1, h.ticks.FireLoop(loopDispatch), "the poll tick alone")
	h.clock.Advance(half)
	h.ticks.Fire() // the reopens
	awaitStates(t, states, "work restored", "evict restored")
	h.node.flushCoalesced()

	var causes []string
	for _, w := range rec.of(domain.NodeEventWakeResidents) {
		causes = append(causes, w.Fields[domain.NodeFieldCause])
	}
	assert.Equal(t, []string{domain.WakeCauseWatchLost, domain.WakeCauseWatchRestored}, causes, "a wake for each tick taken while the watch is down, and one at its return")
}

// A watchdog is a goroutine per turn, and its timer outlives it: the turn
// ends, the goroutine returns on the turn's context, and a timer it armed
// stays pending. The handle matches a watchdog's pass by the timer that
// started it, and an instance that ended in place of a pass (the node's
// disarmed hook) satisfies the wait.
//
// Forced order: the watchdog's goroutine is held after its re-arm (the
// armed hook blocks it); the turn ends and the new timer is delivered
// while it is held, so both the turn's context and the timer are ready when
// it resumes, and its select may take either: the pass, or the end with no
// pass. The handle returns either way.
func TestTheHandleReturnsWhenTheWatchdogTakesTheTurnsEndForItsTimer(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var paused atomic.Bool
	h.ticks.onArm = func(loop string) {
		if loop == loopWatchdog && paused.CompareAndSwap(true, false) {
			entered <- struct{}{}
			<-release
		}
	}
	h.start()
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.post(f, "hi", h.clock.Now())
	tc := recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held")

	// the first watchdog tick: the turn is active, so it re-arms, and is held there
	paused.Store(true)
	h.clock.Advance(stall)
	tc.Activity()
	h.timers.Fire() // raw: its pass cannot end while it is held
	recv(t, entered, "the watchdog held after its re-arm")

	// the turn ends while it is held, and the new timer comes due and is delivered
	close(call.Release)
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	h.clock.Advance(stall)
	base := h.ticks.snapshot()
	chs := h.timers.FireChans()
	go close(release) // now both are ready when it resumes
	h.ticks.await(base, h.ticks.owedOf(chs))
}

// A watchdog timer fired after its turn ended and its goroutine with it is
// no loop's: nothing is waited for, and the fire returns at once.
func TestAWatchdogTimerFiredAfterItsTurnEndedWaitsForNothing(t *testing.T) {
	h := newHarness(t, stallCfg)
	f := h.createForest(nil)
	h.bootDirect(f)
	gone := make(chan struct{}, 4)
	seen := h.node.hooks.disarmed
	h.node.hooks.disarmed = func(loop string, ch <-chan time.Time) { seen(loop, ch); gone <- struct{}{} }
	h.start()
	h.post(f, "hi", h.clock.Now())
	recv(t, h.beh.started, "Receive")
	recv(t, h.beh.steps, "step 1")
	assert.Equal(t, exitFinal, recv(t, h.turnEnds, "turn end").Outcome)
	recv(t, gone, "the watchdog's goroutine ended")

	h.clock.Advance(stall)
	h.ticks.Fire() // the stale watchdog timer is due: returns at once
	assert.Zero(t, h.ticks.Others(), "a watchdog timer of an ended turn is a loop's, spent: not an unnamed timer")
}
