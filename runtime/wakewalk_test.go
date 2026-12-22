package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// The wake path's seeded walk (docs/2026-11-12-plan-wake-path.md W3), in the stress
// tests' family: two nodes on one memory store, a few actors, and per seed
// a random walk of the explorer's steps (wakeexplore_test.go): hold an
// actor at one of its named points or let it go, or deliver one of the
// explorer's events, the fault events among them. After the walk every
// hold is let go and the explorer's liveness stages run on both nodes.
//
// What the oracle can judge of it. The oracle (wakeoracle_test.go) is a
// table of (state, configuration, event) for one actor held at one point
// of one node, with composition rules for the events delivered while it is
// held there, and its bounds are measured from the moment it is let go. A
// free walk leaves that table in three places: an actor let go and held
// again at another point (the state between the two is wherever the
// scheduler took it, and no row starts there); a second node that keeps
// running and hosts the actor (the table's other node polls once and
// stops: poll-other-node); and events delivered while nothing holds the
// actor (the table's states are each a held point, but for the two an
// ordering reaches inside, I and X+W). So the walk does not compose a
// bound per message. It asserts safety on the whole free walk (the
// explorer's checks: one turn of an actor at a time on one node, epochs
// rise, the handing rule, nothing consumed twice), and liveness only at
// quiescence after the longest bound the table gives a message: every
// message is taken by the end of the explorer's lease stage (the rest of
// every hold and a poll, then the lease's TTL and a poll: lease_then_poll),
// once everything is let go. The notice events are not checked: which
// notice event a notice shows depends on the state, which only the table
// gives. The fault configurations (a failed release, a watchdog end, a
// crash, a cap's stop, a full node) are the unit suite's, and so is
// own-timer-later, whose bound is counted from its due time.
//
// The residue (docs/wake-path.md §2, W20): with a node's renewals failing
// while a turn of an actor is in its step, the node gives the resident up
// at the margin and cancels the turn, and once the lease has run out in the
// store the other node's poll claims the actor. The walk's behavior is held
// at its gate whatever its context says, as a behavior that ignores its
// cancel is, so the two turns can be in it at once. Such an entry is judged
// by the explorer's rule (wpResidue): the turn inside was given up by its
// node's lapse, cancelled at least T/12 before proven + T, and the other
// turn entered at or after proven + T. It is counted and printed with its
// seeds; any other double entry fails. Every lapse, overlap or not, is held
// to the corrected rule as well (verdicts): judged with at least T/6 left.
//
// The walk found that the first rule (give up within one interval of the
// lease's end) left a claim made between two ticks almost no margin (seeds
// 1448 and 3529 at depth 24: 100 ms); pull request 75 corrected it.

// wkDepth is how many steps a walk takes; ARBOR_STRESS_OPS, the stress
// tests' operations per seed, overrides it.
func wkDepth() int {
	if n, err := strconv.Atoi(os.Getenv("ARBOR_STRESS_OPS")); err == nil && n > 0 {
		return n
	}
	return 6
}

// wkActors is how many actors the walk drives, each in a session of its
// own.
const wkActors = 2

// wkPoints are the points the walk holds an actor at: the explorer's, and
// the fault sets' that a running node reaches (released, forgotten,
// lingering).
var wkPoints = []string{wpInTurn, wpTurnEnd, wpAsking, wpAsked, wpHold, wpLeaving, wpUnregistered, wpReleased, wpForgotten, wpLingering}

// wkEvents are the events the walk delivers: the explorer's (its other
// node's poll is the second node's own) and the fault events.
var wkEvents = []string{wpMsg, wpMsgDropped, wpPollTick, wpOwnTimerDue, wpOtherSendDue, wpWatchLost, wpWatchRestored,
	wpAgentReadFails, wpInboxReadFails, wpClaimFails, wpRenewalsLapse, wpShutdown}

// wkStep is one step of a walk, as a failure prints it and
// ARBOR_STRESS_OUT keeps it.
type wkStep struct {
	Kind  string `json:"kind"` // hold, let-go, or one of wkEvents
	Actor int    `json:"actor,omitempty"`
	Node  string `json:"node,omitempty"`
	Point string `json:"point,omitempty"`
}

func (s wkStep) String() string {
	switch s.Kind {
	case "hold":
		return fmt.Sprintf("hold a%d at %s", s.Actor, s.Point)
	case "let-go":
		return fmt.Sprintf("let a%d go", s.Actor)
	case wpMsg, wpMsgDropped, wpOwnTimerDue, wpOtherSendDue, wpTerminate, wpTerminateDropped:
		return fmt.Sprintf("%s to a%d", s.Kind, s.Actor)
	case wpWatchLost, wpWatchRestored:
		return s.Kind
	}
	return s.Kind + " on " + s.Node
}

var wkNodes = []string{nodeA, nodeB}

// wkWalkOf draws a walk from the seed alone: what it holds and lets go is
// its own bookkeeping, never the nodes' state, so the seed replays the
// same steps. A shutdown is drawn for one node at most, so one node always
// polls.
func wkWalkOf(seed int64, depth int) []wkStep { return wkWalkWith(seed, depth, wkEvents) }

// wkWalkWith is wkWalkOf over the events given: wkEvents is the walk's, and
// the closing walk's (wakeclosing_test.go) are those and a terminate, so a
// seed of the first walk draws what it always drew.
func wkWalkWith(seed int64, depth int, events []string) []wkStep {
	r := rand.New(rand.NewSource(seed))
	armed := make([]bool, wkActors)
	down := ""
	var out []wkStep
	for len(out) < depth {
		if r.Intn(3) == 0 {
			a := r.Intn(wkActors)
			if armed[a] {
				out = append(out, wkStep{Kind: "let-go", Actor: a})
			} else {
				out = append(out, wkStep{Kind: "hold", Actor: a, Point: wkPoints[r.Intn(len(wkPoints))]})
			}
			armed[a] = !armed[a]
			continue
		}
		ev := events[r.Intn(len(events))]
		st := wkStep{Kind: ev, Actor: r.Intn(wkActors), Node: wkNodes[r.Intn(len(wkNodes))]}
		switch ev {
		case wpMsg, wpMsgDropped, wpOwnTimerDue, wpOtherSendDue, wpTerminate, wpTerminateDropped:
			st.Node = ""
		case wpWatchLost, wpWatchRestored:
			st.Node, st.Actor = "", 0
		default:
			st.Actor = 0
		}
		if st.Node != "" && st.Node == down {
			continue // the node is down: draw again
		}
		if ev == wpShutdown {
			if down != "" {
				continue
			}
			down = st.Node
		}
		out = append(out, st)
	}
	return out
}

// wkGate holds an actor at the point it is armed for, at its next visit
// there on either node, until it is let go.
type wkGate struct {
	mu    sync.Mutex
	open  bool
	armed map[string]string        // actor → the point to hold it at
	held  map[string]chan struct{} // actor → its release, while armed or held
	note  func(string)
}

func (g *wkGate) at(point, agent string) {
	g.mu.Lock()
	if g.open || g.armed[agent] != point {
		g.mu.Unlock()
		return
	}
	delete(g.armed, agent) // one hold per arm
	rel := g.held[agent]
	g.mu.Unlock()
	g.note(fmt.Sprintf("held %s at %s", agent, point))
	<-rel
	g.note(fmt.Sprintf("let go %s at %s", agent, point))
}

func (g *wkGate) hold(agent, point string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.armed[agent] = point
	g.held[agent] = make(chan struct{})
}

func (g *wkGate) let(agent string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.armed, agent)
	if rel, ok := g.held[agent]; ok {
		close(rel)
		delete(g.held, agent)
	}
}

// letAll lets every actor go for good.
func (g *wkGate) letAll() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.open = true
	for a, rel := range g.held {
		close(rel)
		delete(g.held, a)
	}
}

// wkNode is one of the walk's two nodes.
type wkNode struct {
	name   string
	node   *Node
	tm     *wpTimers
	fs     *faultStore
	rec    *recordingActivity
	cancel context.CancelFunc
	done   chan error
	down   bool
	lapsed bool // its renewals failed past the lease (renewals-lapse)

	mu   sync.Mutex
	kept []wkRenewal // its renewals the store answered, each with the leases it kept
}

// wkRenewal is one renewal a node's store answered: the tick's clock
// reading it was made at (what the node moves proven to) and the actors
// whose leases it kept.
type wkRenewal struct {
	now  time.Time
	kept []string
}

// wkRenewStore records a node's answered renewals, above its fault store.
type wkRenewStore struct {
	Store
	n *wkNode
}

func (s wkRenewStore) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	kept, err := s.Store.RenewLeases(ctx, node, ids, ttl, now)
	if err == nil {
		s.n.mu.Lock()
		s.n.kept = append(s.n.kept, wkRenewal{now: now, kept: slices.Clone(kept)})
		s.n.mu.Unlock()
	}
	return kept, err
}

// provenAt is when the node last proved its lease on agent at epoch: its
// claim at that epoch, or a later renewal that kept it before the node gave
// the epoch up.
func (n *wkNode) provenAt(agent string, epoch int64) (time.Time, bool) {
	proven, ok := wpClaimedIn(n.rec, agent, epoch)
	if !ok {
		return proven, false
	}
	end, lapsed := wpLapsedIn(n.rec, agent, epoch)
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, r := range n.kept {
		if r.now.After(proven) && (!lapsed || r.now.Before(end)) && slices.Contains(r.kept, agent) {
			proven = r.now
		}
	}
	return proven, true
}

// wkWalk is one seed's walk.
type wkWalk struct {
	t     *testing.T
	seed  int64
	steps []wkStep
	h     *harness
	beh   *wpBehavior
	gate  *wkGate
	nodes []*wkNode
	f     []forest
	msgs  []wkMsg

	mu      sync.Mutex
	trail   []string
	residue int // the overlaps that are the residue

	// the closing walk (wakeclosing_test.go): the actors a terminate was
	// delivered to, by index, whose later posts are refused
	terminated map[int]bool
	late       []string // the posts to a terminated actor that were not refused as they must be
}

// wkMsg is one message the walk inserted.
type wkMsg struct {
	seq   int64
	actor int
	step  int
}

func (w *wkWalk) note(s string) {
	w.mu.Lock()
	w.trail = append(w.trail, fmt.Sprintf("[%s] %s", w.h.clock.Now().Sub(t0), s))
	w.mu.Unlock()
}

func (w *wkWalk) node(name string) *wkNode {
	for _, n := range w.nodes {
		if n.name == name {
			return n
		}
	}
	return nil
}

// newWalk builds the two nodes and the actors, inside the caller's bubble.
func newWalk(t *testing.T, seed int64) *wkWalk { return newWalkOf(t, seed, wkWalkOf(seed, wkDepth())) }

// newWalkOf is newWalk over the steps given.
func newWalkOf(t *testing.T, seed int64, steps []wkStep) *wkWalk {
	w := &wkWalk{t: t, seed: seed, steps: steps, terminated: map[int]bool{}}
	w.gate = &wkGate{armed: map[string]string{}, held: map[string]chan struct{}{}, note: w.note}
	w.beh = &wpBehavior{inside: map[string]int{}, calls: map[string][]*wpCall{}, epochs: map[string][]int64{}, handed: map[int64]*wpHandings{}, steps: map[string]int{},
		gate: w.gate}
	var a *wkNode
	w.h = newHarnessDeps(t, nil, func(d *Deps) {
		a = w.nodeDeps(nodeA, d)
	})
	w.h.stopped = true // the walk runs and stops its nodes itself
	w.beh.clock = w.h.clock
	a.node = w.h.node
	w.hook(a)
	d := Deps{Coord: w.h.coord, Streams: w.h.eph, Fleet: w.h.eph, Behavior: w.beh, Clock: w.h.clock}
	b := w.nodeDeps(nodeB, &d)
	cfg := w.h.cfg
	cfg.NodeID = nodeB
	b.node = New(cfg, d)
	w.hook(b)
	w.nodes = []*wkNode{a, b}
	t.Cleanup(w.gate.letAll) // before the harness stops node a (cleanups run last first)
	for range wkActors {
		f := w.h.createForest(nil)
		w.h.bootDirect(f)
		w.f = append(w.f, f)
	}
	return w
}

// nodeDeps fills a node's deps: its own timers, its own fault store over
// the shared store, its events.
func (w *wkWalk) nodeDeps(name string, d *Deps) *wkNode {
	n := &wkNode{name: name, tm: &wpTimers{clock: d.Clock}, rec: &recordingActivity{}, done: make(chan error, 1)}
	n.fs = &faultStore{Store: d.Coord, armed: map[string][]faultMode{}, failed: make(chan failedCall, 64), renewals: make(chan error, 64)}
	d.Coord, d.Timers, d.Behavior, d.Activity = wkRenewStore{Store: n.fs, n: n}, n.tm, w.beh, n.rec
	d.Logger = slog.New(slog.DiscardHandler)
	return n
}

// hook points every hook of the node at the gate.
func (w *wkWalk) hook(n *wkNode) {
	h := &n.node.hooks
	h.turnEnd = func(id string, epoch int64, exit turnExit) {
		w.note(fmt.Sprintf("%s: %s turn end epoch %d: %s", n.name, id, epoch, exit))
		if exit.Final {
			w.gate.at(wpTurnEnd, id)
		} else {
			w.gate.at(wpForgotten, id)
		}
	}
	h.asking = func(id string) { w.gate.at(wpAsking, id) }
	h.asked = func(id string) { w.gate.at(wpAsked, id) }
	h.idle = func(id string) { w.gate.at(wpHold, id) }
	h.leaving = func(id string) { w.gate.at(wpLeaving, id) }
	h.unregistered = func(id string) { w.gate.at(wpUnregistered, id) }
	h.hibernated = func(id string) { w.gate.at(wpReleased, id) }
	h.linger = func(id string, d time.Duration) { w.gate.at(wpLingering, id) }
	h.reflected = func() {}
	h.notice = func(id, outcome, state string) {
		w.note(fmt.Sprintf("%s: notice %s %s %s", n.name, id, outcome, state))
	}
	h.watch = func(name, state string) { w.note(fmt.Sprintf("%s: watch %s %s", n.name, name, state)) }
}

func (w *wkWalk) start() {
	for _, n := range w.nodes {
		ctx, cancel := context.WithCancel(context.Background())
		n.cancel = cancel
		n.tm.armPoll() // Run arms the poll's timer first
		go func() { n.done <- n.node.Run(ctx) }()
		recv(w.t, n.node.Ready(), n.name+" ready")
	}
}

// stop ends the nodes still running and waits for each.
func (w *wkWalk) stop() {
	for _, n := range w.nodes {
		n.cancel()
	}
	for _, n := range w.nodes {
		require.NoError(w.t, recv(w.t, n.done, n.name+" stops"))
	}
}

// settle lets the nodes run until every goroutine is durably blocked, and
// takes the injected failures they met.
func (w *wkWalk) settle() {
	synctest.Wait()
	for _, n := range w.nodes {
		for {
			select {
			case f := <-n.fs.failed:
				w.note(n.name + ": injected failure " + f.op)
				continue
			default:
			}
			break
		}
	}
}

// advanceTo moves the clock, firing every timer but the polls' that comes
// due on the way, on either node, each at its deadline and one at a time.
func (w *wkWalk) advanceTo(to time.Time) {
	for {
		var next *wkNode
		var at time.Time
		for _, n := range w.nodes {
			if t, ok := n.tm.earliest(); ok && !t.After(to) && (next == nil || t.Before(at)) {
				next, at = n, t
			}
		}
		if next == nil {
			break
		}
		if at.After(w.h.clock.Now()) {
			w.h.clock.Set(at)
		}
		tm := next.tm.take(func(t *wpTimer) bool { return t.label != wpLabelPoll && !t.at.After(at) })
		tm.ch <- w.h.clock.Now()
		w.settle()
	}
	if to.After(w.h.clock.Now()) {
		w.h.clock.Set(to)
	}
}

func (w *wkWalk) advance(d time.Duration) { w.advanceTo(w.h.clock.Now().Add(d)) }

// poll fires a running node's poll tick, then every resident retry timer
// it has armed (a timer of P after a failed read while asking), which the
// same tick brings due.
func (w *wkWalk) poll(n *wkNode) {
	if n.down {
		return
	}
	pt := n.tm.take(func(t *wpTimer) bool { return t.label == wpLabelPoll })
	if pt == nil {
		w.t.Fatalf("seed %d: %s has no poll timer armed (%s)\n%s", w.seed, n.name, n.tm, w.dump())
	}
	w.note(n.name + ": poll tick")
	n.tm.armPoll()
	pt.ch <- w.h.clock.Now()
	w.settle()
	for {
		rt := n.tm.take(func(t *wpTimer) bool { return t.label == "" && t.d == w.h.cfg.PollInterval })
		if rt == nil {
			break
		}
		rt.ch <- w.h.clock.Now()
		w.settle()
	}
}

func (w *wkWalk) insert(m domain.Message) int64 {
	seq, _, err := w.h.coord.InsertMessage(context.Background(), m, w.h.clock.Now())
	require.NoError(w.t, err)
	return seq
}

// do applies step i.
func (w *wkWalk) do(i int, st wkStep) {
	w.note("step " + st.String())
	now := w.h.clock.Now()
	f := w.f[st.Actor]
	n := w.node(st.Node)
	keep := func(seq int64) { w.msgs = append(w.msgs, wkMsg{seq: seq, actor: st.Actor, step: i}) }
	if w.terminated[st.Actor] && wkRefused(st.Kind) {
		w.refused(i, st, now) // a post to an actor the terminate reached
		return
	}
	switch st.Kind {
	case "hold":
		w.gate.hold(f.root.ID, st.Point)
	case "let-go":
		w.gate.let(f.root.ID)
	case wpMsg:
		keep(w.h.post(f, fmt.Sprintf("s%d", i), now))
	case wpMsgDropped:
		w.h.coord.DropWorkNotices(1)
		keep(w.h.post(f, fmt.Sprintf("s%d", i), now))
		w.h.coord.DropWorkNotices(0)
	case wpPollTick:
		w.poll(n)
	case wpOwnTimerDue:
		keep(w.h.timer(f, now.Add(wpDelta)))
		w.advance(wpDelta)
	case wpOtherSendDue:
		keep(w.insert(domain.Message{ID: id("peer"), SessionID: f.session.ID, ToAgent: f.root.ID, FromAgent: "peer-of-" + f.root.ID,
			Kind: domain.KindPeerMsg, Payload: raw(`{"text":"later"}`), DeliverAt: now.Add(wpDelta), CreatedAt: now}))
		w.advance(wpDelta)
	case wpWatchLost:
		var since []int
		for _, n := range w.nodes {
			since = append(since, n.tm.nextSeq())
		}
		w.h.coord.DropWatches()
		w.settle()
		for j, n := range w.nodes {
			n.tm.labelSince(since[j], wpLabelReopen)
		}
	case wpWatchRestored:
		for _, n := range w.nodes {
			for {
				rt := n.tm.take(func(t *wpTimer) bool { return t.label == wpLabelReopen })
				if rt == nil {
					break
				}
				rt.ch <- w.h.clock.Now()
				w.settle()
			}
		}
	case wpAgentReadFails, wpInboxReadFails, wpClaimFails:
		n.fs.arm(wpFaultOp[st.Kind], failError)
	case wpRenewalsLapse:
		// every renewal of the node fails from here on, and the lease's TTL
		// passes with every node's timers on the way
		for range 1000 {
			n.fs.arm("RenewLeases", failError)
		}
		n.lapsed = true
		w.advance(w.h.cfg.LeaseTTL)
	case wpShutdown:
		n.cancel()
		n.down = true
	case wpTerminate, wpTerminateDropped:
		w.terminate(st, now)
	default:
		w.t.Fatalf("no step %q", st.Kind)
	}
	w.settle()
}

// disarm takes back every one-shot fault not yet spent (the renewals'
// stand: a lapse is for good), as the explorer does once it lets go.
func (w *wkWalk) disarm() {
	for _, n := range w.nodes {
		n.fs.mu.Lock()
		for op := range n.fs.armed {
			if op != "RenewLeases" {
				delete(n.fs.armed, op)
			}
		}
		n.fs.mu.Unlock()
	}
}

func (w *wkWalk) pollAll(why string) {
	w.note(why)
	for _, n := range w.nodes {
		w.poll(n)
	}
}

// until is the latest end of a hold on a running node.
func (w *wkWalk) until() (time.Time, bool) {
	var at time.Time
	for _, n := range w.nodes {
		if n.down {
			continue
		}
		for _, r := range n.node.Reflection().Residents {
			if r.Until != nil && r.Until.After(at) {
				at = *r.Until
			}
		}
	}
	return at, !at.IsZero()
}

// taken counts each message's consumptions over every committed step.
func (w *wkWalk) taken() map[int64]int {
	out := map[int64]int{}
	for _, f := range w.f {
		a := w.h.agent(f.root.ID)
		for ep := int64(1); ep <= a.Epoch; ep++ {
			for _, st := range w.h.steps(a.ID, ep) {
				for _, s := range st.Processed {
					out[s]++
				}
			}
		}
	}
	return out
}

// run walks, lets everything go, and checks; it returns the failures.
func (w *wkWalk) run() []string {
	w.start()
	for i, st := range w.steps {
		w.do(i, st)
	}
	w.note("let everything go")
	w.gate.letAll()
	w.settle()
	w.disarm()
	// liveness at quiescence after the longest bound: the explorer's
	// stages through the lease (wpStageLease)
	stage := wpStageNow
	all := func() bool {
		done := w.taken()
		for _, m := range w.msgs {
			if done[m.seq] == 0 && !w.resolved(m) {
				return false
			}
		}
		for a := range w.terminated {
			if w.h.agent(w.f[a].root.ID).Status != domain.AgentClosed {
				return false // the close is owed, as a message is
			}
		}
		return true
	}
	for ; stage <= wpStageLease && !all(); stage++ {
		switch stage {
		case wpStagePoll:
			w.pollAll("liveness: one poll tick")
		case wpStageHold:
			if at, ok := w.until(); ok {
				w.advanceTo(at)
			}
			w.pollAll("liveness: the holds over, one poll tick")
		case wpStageLease:
			w.advance(w.h.cfg.LeaseTTL)
			w.pollAll("liveness: the lease's TTL over, one poll tick")
		}
	}
	var fails []string
	if !all() {
		// past every bound, for the report only: late or never
		w.advance(10 * time.Minute)
		w.pollAll("ten minutes later, one poll tick")
		done := w.taken()
		for _, m := range w.msgs {
			if done[m.seq] == 0 && !w.resolved(m) {
				fails = append(fails, fmt.Sprintf("message %d (step %d, %s) was not taken by the end of the lease stage, nor ten minutes later", m.seq, m.step, w.steps[m.step]))
			}
		}
		if len(fails) == 0 {
			fails = append(fails, "a message was not taken by the end of the lease stage (the longest bound the oracle gives one); every one was ten minutes later")
		}
	}
	actors := make([]string, 0, len(w.f))
	for _, f := range w.f {
		actors = append(actors, f.root.ID)
	}
	fails = append(fails, wpSafety(w.beh, actors, w.h.agent, w.h.steps)...)
	// every overlap the behavior saw (an entry while every turn inside had
	// been told to stop) is the residue by the explorer's rule, or fails
	w.beh.mu.Lock()
	overlaps := slices.Clone(w.beh.overlaps)
	w.beh.mu.Unlock()
	in := func(read func(*wkNode, string, int64) (time.Time, bool)) func(string, string, int64) (time.Time, bool) {
		return func(node, agent string, epoch int64) (time.Time, bool) {
			n := w.node(node)
			if n == nil {
				return time.Time{}, false
			}
			return read(n, agent, epoch)
		}
	}
	lapsedAt := func(n *wkNode, agent string, epoch int64) (time.Time, bool) { return wpLapsedIn(n.rec, agent, epoch) }
	for _, ov := range overlaps {
		n, fs := wpResidue(ov, w.h.cfg.LeaseTTL, in((*wkNode).provenAt), in(lapsedAt), func(agent string, epoch int64) bool { return len(w.h.steps(agent, epoch)) > 0 })
		w.residue += n
		fails = append(fails, fs...)
	}
	fails = append(fails, w.verdicts()...)
	fails = append(fails, w.closingChecks()...)
	done := w.taken()
	for _, m := range w.msgs {
		if n := done[m.seq]; n > 1 {
			fails = append(fails, fmt.Sprintf("message %d (step %d) consumed %d times", m.seq, m.step, n))
		}
	}
	return fails
}

// verdicts checks every lapse a node made in the walk by the corrected
// rule (docs/wake-path.md W20), overlap or not: at the verdict (the
// event's judged) at least T/6 was left before the lease's end (its
// lease_end), the cancel (the event's own instant) came at least T/12
// before it, and the lease's end is the one the walk reads for the node
// (its claim or last kept renewal, plus T).
func (w *wkWalk) verdicts() []string {
	ttl := w.h.cfg.LeaseTTL
	var out []string
	for _, n := range w.nodes {
		for _, ne := range n.rec.of(domain.NodeEventLeaseLost) {
			if ne.Fields[domain.NodeFieldCause] != domain.LeaseLostCauseLapsed {
				continue
			}
			judged, err1 := time.Parse(time.RFC3339Nano, ne.Fields[domain.NodeFieldJudged])
			end, err2 := time.Parse(time.RFC3339Nano, ne.Fields[domain.NodeFieldLeaseEnd])
			if err1 != nil || err2 != nil {
				out = append(out, fmt.Sprintf("lapse on %s: a lapsed lease_lost without judged or lease_end: %v", n.name, ne.Fields))
				continue
			}
			agent := ne.Fields[agentKey]
			var epoch int64
			fmt.Sscan(ne.Fields[epochKey], &epoch)
			if left := end.Sub(judged); left < ttl/6 {
				out = append(out, fmt.Sprintf("lapse on %s: %s at epoch %d judged at t0+%s with %s left before its lease's end (t0+%s), less than T/6", n.name, agent, epoch, judged.Sub(t0), left, end.Sub(t0)))
			}
			if left := end.Sub(ne.At); left < ttl/12 {
				out = append(out, fmt.Sprintf("lapse on %s: %s at epoch %d cancelled at t0+%s, %s before its lease's end (t0+%s), less than T/12", n.name, agent, epoch, ne.At.Sub(t0), left, end.Sub(t0)))
			}
			if proven, ok := n.provenAt(agent, epoch); !ok || !proven.Add(ttl).Equal(end) {
				out = append(out, fmt.Sprintf("lapse on %s: %s at epoch %d: its lease_end t0+%s is not the walk's proven + T (t0+%s, found %v)", n.name, agent, epoch, end.Sub(t0), proven.Add(ttl).Sub(t0), ok))
			}
		}
	}
	return out
}

// dump is both nodes as W2's reads show them, the actors' inboxes and
// leases, and the walk's trail.
func (w *wkWalk) dump() string {
	now := w.h.clock.Now()
	var b strings.Builder
	fmt.Fprintf(&b, "dump at t0+%s:\n", now.Sub(t0))
	for _, n := range w.nodes {
		n.node.FlushEvents()
		r := n.node.Reflection()
		fmt.Fprintf(&b, "  %s (down %v, renewals lapsed %v):\n    residents:\n", n.name, n.down, n.lapsed)
		for _, res := range r.Residents {
			until := "-"
			if res.Until != nil {
				until = fmt.Sprintf("%s (in %s)", res.Until.Sub(t0), res.Until.Sub(now))
			}
			fmt.Fprintf(&b, "      %s epoch %d state %s phase %s until %s\n", res.AgentID, res.Epoch, res.State, res.Phase, until)
		}
		fmt.Fprintf(&b, "    lingering: %v\n    releasing: %v\n    notices:\n", r.Lingering, r.Releasing)
		for _, ne := range n.rec.of(domain.NodeEventNotice) {
			fmt.Fprintf(&b, "      t0+%s %v\n", ne.At.Sub(t0), ne.Fields)
		}
		b.WriteString("    events:\n")
		n.rec.mu.Lock()
		for _, ne := range n.rec.events {
			if ne.Kind == domain.NodeEventNotice || ne.Kind == domain.NodeEventPump {
				continue
			}
			fmt.Fprintf(&b, "      t0+%s %s %v\n", ne.At.Sub(t0), ne.Kind, ne.Fields)
		}
		n.rec.mu.Unlock()
		fmt.Fprintf(&b, "    timers: %s\n", n.tm)
	}
	for i, f := range w.f {
		fmt.Fprintf(&b, "  a%d %s:\n", i, f.root.ID)
		inbox, err := w.h.coord.PeekDue(context.Background(), f.root.ID, now.Add(inboxHorizon))
		if err != nil {
			fmt.Fprintf(&b, "    (read failed: %v)\n", err)
		}
		for _, m := range inbox {
			fmt.Fprintf(&b, "    seq %d %s due t0+%s (due now: %v)\n", m.Seq, m.Kind, m.DeliverAt.Sub(t0), m.Due(now))
		}
		if a, err := w.h.coord.GetAgent(context.Background(), f.root.ID); err == nil {
			exp := "-"
			if a.LeaseExpiresAt != nil {
				exp = fmt.Sprintf("t0+%s (live: %v)", a.LeaseExpiresAt.Sub(t0), a.LeaseLive(now))
			}
			fmt.Fprintf(&b, "    lease: holder %q epoch %d expires %s status %s\n", a.LeaseHolder, a.Epoch, exp, a.Status)
		}
		w.beh.mu.Lock()
		fmt.Fprintf(&b, "    turns at epochs: %v\n", w.beh.epochs[f.root.ID])
		w.beh.mu.Unlock()
	}
	b.WriteString("  trail:\n")
	w.mu.Lock()
	for _, s := range w.trail {
		fmt.Fprintf(&b, "    %s\n", s)
	}
	w.mu.Unlock()
	return b.String()
}

// wkSeeds is the walk's seeds: stressSeeds(def) of them, from
// ARBOR_STRESS_FIRST when it is set (the nightly run's first seed), or the
// one ARBOR_STRESS_SEED names.
func wkSeeds(def int) []int64 {
	if n, err := strconv.ParseInt(os.Getenv("ARBOR_STRESS_SEED"), 10, 64); err == nil {
		return []int64{n}
	}
	first := int64(1)
	if n, err := strconv.ParseInt(os.Getenv("ARBOR_STRESS_FIRST"), 10, 64); err == nil {
		first = n
	}
	var out []int64
	for i := range stressSeeds(def) {
		out = append(out, first+int64(i))
	}
	return out
}

// wkWrite writes a failing walk where the stress tests write theirs
// (ARBOR_STRESS_OUT, when set): its steps as JSON lines, and the failure.
func wkWrite(t *testing.T, seed int64, steps []wkStep, text string) {
	dir := os.Getenv("ARBOR_STRESS_OUT")
	if dir == "" {
		return
	}
	path := filepath.Join(dir, fmt.Sprintf("stress-wakepath-walk-seed%d.jsonl", seed))
	var lines []byte
	for _, st := range steps {
		b, _ := json.Marshal(st)
		lines = append(append(lines, b...), '\n')
	}
	if err := os.WriteFile(path, lines, 0o644); err != nil {
		t.Logf("not written: %v", err)
		return
	}
	if err := os.WriteFile(path+".txt", []byte(text), 0o644); err != nil {
		t.Logf("not written: %v", err)
	}
	t.Logf("written to %s", path)
}

// TestStressTwoNodesWakePathWalk runs the walk for each seed, each in a
// bubble of its own, and prints its summary: the seeds, the failures, and
// the residue's entries with their seeds.
func TestStressTwoNodesWakePathWalk(t *testing.T) {
	var mu sync.Mutex
	residueSeeds := map[int64]int{}
	failed := []int64{}
	seeds := wkSeeds(8)
	t.Cleanup(func() {
		mu.Lock()
		defer mu.Unlock()
		ks := slices.Sorted(maps.Keys(residueSeeds))
		var parts []string
		for _, s := range ks {
			parts = append(parts, fmt.Sprintf("%d (%d)", s, residueSeeds[s]))
		}
		sort.Slice(failed, func(i, j int) bool { return failed[i] < failed[j] })
		entries := 0
		for _, n := range residueSeeds {
			entries += n
		}
		t.Logf("wake path walk: %d seeds, depth %d, %d actors on two nodes, %d failed %v\nresidue: a behaviour that ignores its cancel: %d entries in %d seeds (a turn entering while one its node gave up at the margin was still in the behavior; counted, not failed): %s",
			len(seeds), wkDepth(), wkActors, len(failed), failed, entries, len(ks), strings.Join(parts, ", "))
	})
	for _, seed := range seeds {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				w := newWalk(t, seed)
				fails := w.run()
				mu.Lock()
				if w.residue > 0 {
					residueSeeds[seed] = w.residue
				}
				if len(fails) > 0 {
					failed = append(failed, seed)
				}
				mu.Unlock()
				if len(fails) > 0 {
					var steps []string
					for i, st := range w.steps {
						steps = append(steps, fmt.Sprintf("  %d %s", i, st))
					}
					ops := ""
					if d := wkDepth(); d != 6 {
						ops = fmt.Sprintf("ARBOR_STRESS_OPS=%d ", d)
					}
					// the seed replays the steps; the interleaving inside a
					// settle is the scheduler's, as in the stress tests
					text := fmt.Sprintf("walk seed %d failed\nreplay: %sARBOR_STRESS_SEED=%d go test ./runtime/ -race -run '^TestStressTwoNodesWakePathWalk$'\nsteps:\n%s\nfailed:\n  %s\n%s",
						seed, ops, seed, strings.Join(steps, "\n"), strings.Join(fails, "\n  "), w.dump())
					wkWrite(t, seed, w.steps, text)
					t.Error(text)
				}
				w.gate.letAll()
				w.stop()
			})
		})
	}
}
