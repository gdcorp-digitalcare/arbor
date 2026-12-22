package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"math/rand"
	"os"
	goruntime "runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/domain/coordtest/stress"
	"github.com/loaapp/arbor/store/memory"
)

// The kernel's stress test, level 2 (docs/model.md §2 "Stress tests"): two
// real Nodes on one store, the fake clock and timers, a random behavior
// (it consumes its batch; sends, emits and spawns; sometimes fails, panics,
// takes long, or waits for an answer a client posts later) and random
// faults (a failed commit, lost work notices, a failed claim, renewal or
// release, a node stopped mid-turn and another started in its place). Each
// turn makes a few recorded calls, each counted on the meter, and may
// crash between them; a cap's stop on the meter cuts turns, and the driver
// raises the cap and unparks. Terminates land mid-turn (the behavior
// terminates its own subtree from inside a turn, the driver terminates an
// actor whose turn is running, the session is sometimes terminated at the
// end), between two-step turns' steps and before the behavior's own drain,
// which, like the loop, lets go a terminate it is handed: the runtime must
// leave a terminate for its own claim, which closes the actor (the
// ClosingCloses invariant). At quiescence: every posted message was
// consumed exactly once; the behavior never ran twice at once for one
// actor; no recorded call's function ran again once its result was
// recorded, however many crashes and cuts its turn took (the behavior
// resumes from domain.UnfinishedTurn, as a real one does); no recorded call
// was recorded twice; no actor is left with due work; the level 1
// invariants hold on the final state.

// stressBehavior is the random behavior. It counts who is inside it per
// actor, and counts the executions of each recorded call's function,
// checking each against the ledger (a call already recorded must be
// answered from the turn it resumes, never run again).
type stressBehavior struct {
	mu       sync.Mutex
	r        *rand.Rand
	inside   map[string][]runIn // per actor: the runs inside it now
	bad      []string
	overlaps int            // runs of one actor at once on two nodes, the older's lease gone
	gate     chan struct{}  // a long step waits on it (or on its context)
	gated    map[string]int // per actor: its runs waiting on the gate now
	seq      int
	agents   int
	maxKids  int
	newChild func(parent domain.Agent, now time.Time) (domain.Agent, domain.Message)
	waiting  map[string]string // an actor waiting for an answer -> the call id
	clock    domain.Clock
	// resume reads the turn an activation resumes: domain.UnfinishedTurn,
	// or a mutant the mutation check swaps in.
	resume func(ctx context.Context, act domain.Activation) ([]domain.TurnStep, error)
	agent  func(id string) (domain.Agent, error) // the actor's row now
	execs  map[string]int                        // each recorded call's function: how many times it ran
	again  []string                              // a call whose function ran after its result was recorded
	// terminate terminates the actor whose turn is running, from inside
	// that turn (between its recorded calls and its next step): the driver's
	terminate func(a domain.Agent)
}

// unfinished is the kernel's resume: every step since the last final one.
func unfinished(ctx context.Context, act domain.Activation) ([]domain.TurnStep, error) {
	return domain.UnfinishedTurn(ctx, act.Ledger, act.Agent.ID, act.Agent.Epoch)
}

// oneEpochResume is the old resume (the mutant): only the previous epoch's
// steps, so a turn resumed twice loses its first claim's calls and batch.
func oneEpochResume(ctx context.Context, act domain.Activation) ([]domain.TurnStep, error) {
	steps, err := unfinished(ctx, act)
	var out []domain.TurnStep
	for _, s := range steps {
		if s.Epoch == act.Agent.Epoch-1 {
			out = append(out, s)
		}
	}
	return out, err
}

// runIn is one run inside the behavior: whose claim (node, epoch).
type runIn struct {
	node  string
	epoch int64
	id    int
}

// enter counts a run of a's claim inside the behavior. Two at once for one
// actor is a bug unless a node's turn ran past its lease and another node
// claimed the actor anew (a newer epoch: the fence turns the old one's
// commits away, which the level 1 invariants check); one node running two
// turns of one actor, or two runs of one epoch, is never right.
func (b *stressBehavior) enter(a domain.Agent, where string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seq++
	for _, o := range b.inside[a.ID] {
		switch {
		case o.epoch == a.Epoch:
			b.bad = append(b.bad, fmt.Sprintf("%s: %s runs twice at once in epoch %d", a.ID, where, a.Epoch))
		case o.node == a.LeaseHolder:
			b.bad = append(b.bad, fmt.Sprintf("%s: %s runs on %s for epochs %d and %d at once", a.ID, where, o.node, o.epoch, a.Epoch))
		default:
			b.overlaps++
		}
	}
	b.inside[a.ID] = append(b.inside[a.ID], runIn{node: a.LeaseHolder, epoch: a.Epoch, id: b.seq})
	return b.seq
}

func (b *stressBehavior) exit(agent string, id int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rs := b.inside[agent]
	for i, r := range rs {
		if r.id == id {
			b.inside[agent] = append(rs[:i:i], rs[i+1:]...)
			break
		}
	}
}

func (b *stressBehavior) roll() float64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.r.Float64()
}

func (b *stressBehavior) busy() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, rs := range b.inside {
		if len(rs) > 0 {
			return true
		}
	}
	return false
}

func (b *stressBehavior) release() {
	b.mu.Lock()
	close(b.gate)
	b.gate = make(chan struct{})
	b.mu.Unlock()
}

func (b *stressBehavior) Receive(ctx context.Context, act domain.Activation) (domain.Turn, error) {
	defer b.exit(act.Agent.ID, b.enter(act.Agent, "Receive"))
	if b.roll() < 0.02 {
		return nil, errors.New("stress: receive failed")
	}
	// a claim that finds the actor closing runs the close (its terminate
	// in the batch, or taken by the turn this one resumes); a terminate
	// handed to a running turn mid-turn is let go, as the loop does ("the
	// host handles termination"): the runtime must never hand it one
	t := &stressTurn{b: b, act: act, answered: map[string]bool{}, closing: act.Agent.Status == domain.AgentClosing}
	// the turn this one resumes, as the behavior reads it: its recorded
	// calls are answered, its batch handed again
	steps, err := b.resume(ctx, act)
	if err != nil {
		return nil, err
	}
	var seqs []int64
	for _, s := range steps {
		t.resumedAt = append(t.resumedAt, fmt.Sprintf("%d/%d", s.Epoch, s.Step))
		seqs = append(seqs, s.Processed...)
		for _, c := range callIDs(s.Entries) {
			t.answered[c] = true
		}
	}
	for _, seq := range seqs {
		t.batch = append(t.batch, domain.Message{Seq: seq, ToAgent: act.Agent.ID})
	}
	t.batch = append(t.batch, act.Batch...)
	// the turn's number: how many turns of this actor ended before it,
	// read from its ledger (the same for every claim of one turn)
	es, err := domain.ReadAll(ctx, act.Ledger.From(ctx, 1))
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.Kind == domain.ActorRecorded && e.Epoch < act.Agent.Epoch && e.Recorded != nil && e.Recorded.Final {
			t.number++
		}
	}
	return t, nil
}

type stressTurn struct {
	b         *stressBehavior
	act       domain.Activation
	answered  map[string]bool  // the calls the resumed turn recorded
	batch     []domain.Message // the batch the turn began with, then what this claim was handed
	number    int              // the turn's number on its actor
	resumedAt []string         // the resumed turn's steps, epoch/step
	closing   bool             // the claim found the actor closing: this turn closes it
	split     bool             // the turn committed a non-final step already
}

// calls is the turn's plan: one to three recorded calls, named by the
// actor, the turn's number and their place, the same on every claim of
// the turn.
func (t *stressTurn) calls() []string {
	h := fnv.New32a()
	_, _ = h.Write([]byte(t.act.Agent.ID))
	k := 1 + (int(h.Sum32())+t.number)%3
	out := make([]string, k)
	for i := range out {
		out[i] = fmt.Sprintf("call-%s-t%d-%d", t.act.Agent.ID, t.number, i)
	}
	return out
}

// run is one recorded call: its function runs (counted, and checked
// against the ledger: a call already recorded must never run again), then
// its result is committed with one unit on the meter.
func (t *stressTurn) run(ctx context.Context, call string) error {
	b, act := t.b, t.act
	done, err := recordedCalls(ctx, act)
	if err != nil {
		return err
	}
	// A run whose claim is no longer the actor's (its lease lapsed and
	// another node claimed it anew, which then recorded the call) is a
	// zombie: its execution was never going to commit (the fence turns it
	// away) and it cannot know better. The newer claim came before the
	// record the ledger shows, so reading the epoch after the ledger tells.
	zombie := false
	if done[call] {
		cur, err := b.agent(act.Agent.ID)
		if err != nil {
			return err
		}
		zombie = cur.Epoch != act.Agent.Epoch
	}
	b.mu.Lock()
	b.execs[call]++
	if done[call] && !zombie {
		b.again = append(b.again, fmt.Sprintf("%s ran again in epoch %d after its result was recorded (run %d); the turn resumed %v; the ledger: %s",
			call, act.Agent.Epoch, b.execs[call], t.resumedAt, recordedRows(ctx, act)))
	}
	b.mu.Unlock()
	rec, _ := json.Marshal([]map[string]any{{"call": call}})
	return act.Checkpoint(ctx, domain.Step{Recorded: rec, Meter: domain.Meter{"money": 1}}, domain.CheckpointOpts{Call: true})
}

// recordedRows lists act's recorded entries (epoch/step, final, calls), for
// a violation's detail.
func recordedRows(ctx context.Context, act domain.Activation) string {
	es, err := domain.ReadAll(ctx, act.Ledger.From(ctx, 1))
	if err != nil {
		return err.Error()
	}
	var parts []string
	for _, e := range es {
		if e.Kind != domain.ActorRecorded {
			continue
		}
		final := e.Recorded != nil && e.Recorded.Final
		parts = append(parts, fmt.Sprintf("%d/%d final=%v row=%v %s", e.Epoch, e.Step, final, e.Recorded != nil, callIDs(e.Body)))
	}
	return strings.Join(parts, "; ")
}

// recordedCalls is every call id act's ledger already recorded.
func recordedCalls(ctx context.Context, act domain.Activation) (map[string]bool, error) {
	out := map[string]bool{}
	if act.Ledger == nil {
		return out, nil
	}
	es, err := domain.ReadAll(ctx, act.Ledger.From(ctx, 1))
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.Kind != domain.ActorRecorded {
			continue
		}
		for _, c := range callIDs(e.Body) {
			out[c] = true
		}
	}
	return out, nil
}

func callIDs(raw json.RawMessage) []string {
	var items []struct {
		Call string `json:"call"`
	}
	_ = json.Unmarshal(raw, &items)
	var out []string
	for _, it := range items {
		if it.Call != "" {
			out = append(out, it.Call)
		}
	}
	return out
}

func (t *stressTurn) Step(ctx context.Context, more []domain.Message) (domain.Step, error) {
	b, act := t.b, t.act
	defer b.exit(act.Agent.ID, b.enter(act.Agent, "Step"))
	switch x := b.roll(); {
	case x < 0.04:
		return domain.Step{}, errors.New("stress: step failed")
	case x < 0.06:
		panic("stress: step panicked")
	case x < 0.10:
		// a long step: until the driver lets it go or the turn ends
		b.mu.Lock()
		gate := b.gate
		b.gated[act.Agent.ID]++
		b.mu.Unlock()
		ungate := func() {
			b.mu.Lock()
			b.gated[act.Agent.ID]--
			b.mu.Unlock()
		}
		select {
		case <-gate:
			ungate()
		case <-ctx.Done():
			ungate()
			return domain.Step{}, ctx.Err()
		}
	}
	t.batch = append(t.batch, more...)
	if t.closing {
		rec, _ := json.Marshal([]map[string]any{{"close": len(t.batch)}})
		return domain.Step{Recorded: rec, Status: domain.AgentClosed, Done: true}, nil
	}
	// the turn's recorded calls, those the resumed turn did not record yet;
	// a crash may come between any two
	for i, call := range t.calls() {
		if t.answered[call] {
			continue
		}
		if i > 0 && b.roll() < 0.2 {
			return domain.Step{}, errors.New("stress: crashed between calls")
		}
		if err := t.run(ctx, call); err != nil {
			return domain.Step{}, err // a stop's cut, a lost lease, a refused commit
		}
		t.answered[call] = true
	}
	// a terminate that lands mid-turn (a session's end, a parent's close,
	// the sweep), then what arrived meanwhile, as the loop merges it before
	// its next model call (Activation.Drain), and a turn of two steps, the
	// runtime merging between them: where that terminate would be handed
	// to the turn if the runtime let it
	if b.terminate != nil && b.roll() < 0.08 {
		b.terminate(act.Agent)
	}
	if act.Drain != nil && b.roll() < 0.3 {
		t.batch = append(t.batch, act.Drain(ctx)...)
	}
	if !t.split && b.roll() < 0.35 {
		t.split = true
		rec, _ := json.Marshal([]map[string]any{{"part": len(t.batch)}})
		return domain.Step{Recorded: rec}, nil
	}
	batch := t.batch
	rec, _ := json.Marshal([]map[string]any{{"batch": len(batch)}})
	st := domain.Step{Recorded: rec, Done: true}
	now := b.clock.Now()
	if b.roll() < 0.5 {
		st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: "reply", Body: json.RawMessage(fmt.Sprintf(`{"n":%d}`, len(batch)))})
	}
	if b.roll() < 0.15 {
		st.Send = append(st.Send, domain.Send{To: domain.Address(act.Agent.ID), Type: string(domain.KindWake), Body: json.RawMessage(`{"kind":"t"}`), At: now.Add(5 * time.Second)})
	}
	if act.Agent.ParentID != "" && b.roll() < 0.3 {
		st.Send = append(st.Send, domain.ReportSend(json.RawMessage(`{"text":"done"}`)))
	}
	if b.roll() < 0.1 {
		b.mu.Lock()
		if _, ok := b.waiting[act.Agent.ID]; !ok {
			b.waiting[act.Agent.ID] = fmt.Sprintf("q-%s-%d", act.Agent.ID, act.Agent.Epoch)
			st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: "call_waiting", Body: json.RawMessage(`{"q":"` + b.waiting[act.Agent.ID] + `"}`)})
		}
		b.mu.Unlock()
	}
	b.mu.Lock()
	spawn := b.agents < b.maxKids && domain.DepthOf(act.Agent.Path) < 3 && b.r.Float64() < 0.08
	if spawn {
		b.agents++
	}
	b.mu.Unlock()
	if spawn {
		child, boot := b.newChild(act.Agent, now)
		st.Send = append(st.Send, domain.SpawnSend(child, boot))
	}
	if act.Agent.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
	return st, nil
}

// nodeStress is one run: a cluster of two Nodes on coord.
type nodeStress struct {
	t      *testing.T
	r      *rand.Rand
	coord  stress.Store
	mem    *memory.CoordinationStore // the fault hooks, when the store is the memory one
	eph    Streams
	fleet  Fleet
	clock  *memory.Clock
	beh    *stressBehavior
	nodes  map[string]*stressNode
	ends   chan struct{}
	posted []int64
	// sent is each posted message's recipient and kind, by seq
	sent map[int64]stressPost
	sid  string
	// at is where the driver is (a round of the run, or of the quiesce),
	// for the log
	at  string
	log []string
	// midTurn is how many terminates landed on an actor whose turn was
	// running at the time
	midTurn atomic.Int64
	// roots lets a terminate reach a root (late in the run, so the world
	// keeps working for most of it)
	roots atomic.Bool
	// wait blocks until every goroutine of the run but the driver is
	// durably blocked (synctest.Wait, on the memory stores, whose run is a
	// bubble); nil on a store reached over the network, where settle reads
	// the nodes instead (inFlight)
	wait func()
}

type stressPost struct {
	to   string
	kind domain.MessageKind
}

type stressNode struct {
	node   *Node
	timers *FakeTimers
	ticks  *tickHandle
	cancel context.CancelFunc
	done   chan error
}

// stressModules sets lifetime.maxRetries far past domain.MaxRetriesCeiling
// (10) on purpose: the modules are built directly into the runtime, below
// the ceiling's reach (the publish's and the settings' check), so a chaos
// run's crashes never park an actor and the stress keeps driving it.
var stressModules = func() map[string]json.RawMessage {
	return map[string]json.RawMessage{
		domain.ModuleWake:     raw(zeroWake),
		domain.ModuleLifetime: raw(`{"max":"6h","onCrash":"retry","maxRetries":1000000,"retry_wakes":1000}`),
	}
}

func (s *nodeStress) start(name string) {
	ctx, cancel := context.WithCancel(context.Background())
	n := &stressNode{timers: NewFakeTimers(s.clock), cancel: cancel, done: make(chan error, 1)}
	n.node = New(Config{NodeID: name, LeaseTTL: ttl, PollInterval: time.Second, MaxResidents: 64,
		IdleHibernate: 4 * time.Minute, OutboxMaxLen: 100, DeltaMaxLen: 100, StreamTTL: time.Hour},
		Deps{Coord: s.coord, Streams: s.eph, Fleet: s.fleet, Behavior: s.beh, Clock: s.clock, Timers: n.timers,
			Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	n.node.hooks.turnEnd = func(string, int64, turnExit) {
		select {
		case s.ends <- struct{}{}:
		default:
		}
	}
	n.ticks = newTickHandle(s.t, s.clock, n.timers, n.node)
	go func() { n.done <- n.node.Run(ctx) }()
	recv(s.t, n.node.Ready(), name+" ready")
	s.nodes[name] = n
}

func (s *nodeStress) stop(name string) {
	n := s.nodes[name]
	if n == nil {
		return
	}
	delete(s.nodes, name)
	n.cancel()
	select {
	case err := <-n.done:
		require.NoError(s.t, err)
	case <-time.After(waitFor):
		s.t.Fatalf("%s did not stop", name)
	}
}

func (s *nodeStress) names() []string {
	var out []string
	for n := range s.nodes {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// settle lets what the last action started run. On the memory stores the
// run is a synctest bubble and settle returns once every goroutine of both
// nodes is durably blocked: on the fake clock's timers, on the driver's
// gate, on a notice, on a stop. Whatever a kick, a post, a tick or a
// release set going has gone as far as it can without the driver, so the
// driver never runs ahead of what it started, whatever the machine's load
// or GOMAXPROCS. (Returning once nothing looked in flight was not that: a
// claim's host between its registration and its turn, or a resident between
// its turn's end and its idle hold, is neither a running turn nor a
// lingering notice, and at one CPU the driver ran its 600 quiesce rounds
// before those goroutines were scheduled.) Over the network (Postgres) no
// goroutine blocked on a socket is durably blocked, and settle returns once
// a turn ends or nothing is in flight (inFlight). A condition, not a clock:
// the run's time is the fake clock's.
func (s *nodeStress) settle() {
	if s.wait != nil {
		s.wait()
		select {
		case <-s.ends:
		default:
		}
		return
	}
	guard := time.After(30 * time.Second)
	for {
		select {
		case <-s.ends:
			return
		case <-guard:
			s.t.Fatalf("level 2: the nodes never settled at %s", s.at)
		default:
		}
		if !s.inFlight() {
			return
		}
		goruntime.Gosched()
	}
}

// inFlight says a node is doing something that will end without the
// driver: a notice lingering toward a claim, or a turn running whose
// behavior is not waiting on the driver's gate (one that is ends when the
// driver releases it, or when its turn is cut). A resident held idle, a
// timer not yet fired and a lease not yet lapsed wait on the fake clock,
// which only the driver moves.
func (s *nodeStress) inFlight() bool {
	var running []string
	for _, name := range s.names() {
		n := s.nodes[name].node
		n.mu.Lock()
		lingering := len(n.pending) > 0
		for id, r := range n.residents {
			if r.turn {
				running = append(running, id)
			}
		}
		n.mu.Unlock()
		if lingering {
			return true
		}
	}
	s.beh.mu.Lock()
	defer s.beh.mu.Unlock()
	for _, id := range running {
		if s.beh.gated[id] == 0 {
			return true
		}
	}
	return false
}

// tick moves the clock and fires every node's due timers, a node at a time,
// each returning when the passes its timers started are done (the tick
// handle). On the memory stores settle (synctest.Wait) would wait for
// them anyway, since a pass in flight is a goroutine that is not durably
// blocked; over the network (Postgres) settle reads inFlight, which sees
// only lingers and turns, so the handle is what waits there.
func (s *nodeStress) tick(d time.Duration) {
	s.clock.Advance(d)
	for _, name := range s.names() {
		s.nodes[name].ticks.Fire()
	}
}

// post posts a message to an actor the driver read as open. The actor may
// have closed since (a terminate from inside a turn): the store refuses
// that post (conflict.agent_closed), and it is not posted.
func (s *nodeStress) post(to string, kind domain.MessageKind, body string) {
	ctx := context.Background()
	seq, _, err := s.coord.InsertMessage(ctx, domain.Message{ID: id("m"), SessionID: s.sid, ToAgent: to, Kind: kind,
		Payload: raw(body), DeliverAt: s.clock.Now(), CreatedAt: s.clock.Now()}, s.clock.Now())
	if domain.HasCode(err, domain.CodeAgentClosed) {
		s.log = append(s.log, fmt.Sprintf("%s: post %s to %s refused: closed", s.at, kind, to))
		return
	}
	require.NoError(s.t, err)
	s.posted = append(s.posted, seq)
	s.sent[seq] = stressPost{to: to, kind: kind}
	s.log = append(s.log, fmt.Sprintf("%s: post %s to %s, seq %d", s.at, kind, to, seq))
}

// unconsumed is what the driver knows of a posted message that was not
// consumed exactly once: its recipient and kind, the recipient's row, what
// is due for it, and the driver's last 40 actions.
func (s *nodeStress) unconsumed(seq int64, n int) string {
	ctx := context.Background()
	p := s.sent[seq]
	var b strings.Builder
	fmt.Fprintf(&b, "posted message %d (%s to %s) was consumed %d times\n", seq, p.kind, p.to, n)
	if a, err := s.coord.GetAgent(ctx, p.to); err != nil {
		fmt.Fprintf(&b, "recipient: %v\n", err)
	} else {
		fmt.Fprintf(&b, "recipient: status %s, epoch %d, lease holder %q, closed pos %d\n", a.Status, a.Epoch, a.LeaseHolder, a.ClosedPos)
	}
	if due, err := s.coord.PeekDue(ctx, p.to, s.clock.Now().Add(time.Hour)); err != nil {
		fmt.Fprintf(&b, "due: %v\n", err)
	} else {
		var ds []string
		for _, m := range due {
			ds = append(ds, fmt.Sprintf("%d %s", m.Seq, m.Kind))
		}
		fmt.Fprintf(&b, "due: [%s]\n", strings.Join(ds, ", "))
	}
	tail := s.log[max(0, len(s.log)-40):]
	fmt.Fprintf(&b, "the driver's last %d actions:\n  %s", len(tail), strings.Join(tail, "\n  "))
	return b.String()
}

func (s *nodeStress) agents() []domain.Agent {
	as, err := s.coord.ListAgents(context.Background(), s.sid)
	require.NoError(s.t, err)
	return as
}

// stopMoney is an actor cap that stops at at units of money (one per
// recorded call).
func stopMoney(at int64) []domain.Cap {
	return []domain.Cap{{Counter: "money", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: at, Action: domain.CapStop}}}}
}

// unpark raises a parked actor's stop past what it spent (by a few calls,
// or for good) and posts the unpark the raise leaves: the claim it brings
// resumes the turn the stop cut.
func (s *nodeStress) unpark(a domain.Agent, forGood bool) {
	more := int64(2 + s.r.Intn(6))
	if forGood {
		more = 1 << 40
	}
	require.NoError(s.t, s.coord.SetCaps(context.Background(), s.sid, a.ID, stopMoney(a.Meter.Get("money")+more)))
	s.post(a.ID, domain.KindUnpark, `{"by":"cap","reason":"cap_reached"}`)
}

// runNodeStress runs one seed of level 2 on coord (mem: its fault hooks,
// nil on a store that has none) and checks it.
func runNodeStress(t *testing.T, coord stress.Store, mem *memory.CoordinationStore, eph Streams, fleet Fleet, seed int64, rounds int) {
	s := driveNodeStress(t, coord, mem, eph, fleet, seed, rounds, unfinished, nil)
	s.check()
}

// driveNodeStress runs one seed of level 2 to quiescence, the behavior
// resuming turns with resume; wait is how settle waits (nodeStress.wait).
func driveNodeStress(t *testing.T, coord stress.Store, mem *memory.CoordinationStore, eph Streams, fleet Fleet, seed int64, rounds int,
	resume func(context.Context, domain.Activation) ([]domain.TurnStep, error), wait func()) *nodeStress {
	clock := memory.NewClock(t0)
	s := &nodeStress{t: t, r: rand.New(rand.NewSource(seed)), coord: coord, mem: mem, eph: eph, fleet: fleet, clock: clock, wait: wait,
		nodes: map[string]*stressNode{}, ends: make(chan struct{}, 1), sid: id("session"), sent: map[int64]stressPost{}}
	s.beh = &stressBehavior{r: rand.New(rand.NewSource(seed + 1)), inside: map[string][]runIn{}, gate: make(chan struct{}), gated: map[string]int{},
		maxKids: 6, waiting: map[string]string{}, clock: clock, resume: resume, execs: map[string]int{},
		agent: func(id string) (domain.Agent, error) { return coord.GetAgent(context.Background(), id) }}
	s.beh.terminate = s.terminateMidTurn
	caps := func(r *rand.Rand) []domain.Cap {
		if r.Intn(2) == 0 {
			return stopMoney(int64(2 + r.Intn(6)))
		}
		return nil
	}
	s.beh.newChild = func(parent domain.Agent, now time.Time) (domain.Agent, domain.Message) {
		s.beh.mu.Lock()
		capped := caps(s.beh.r)
		s.beh.mu.Unlock()
		c := domain.Agent{ID: id("kid"), DefinitionURN: "care:kid:1", Modules: stressModules(), State: raw(`{}`), MaxLifetimeAt: now.Add(6 * time.Hour), CreatedAt: now,
			Caps: capped}
		return c, domain.Message{ID: id("boot"), Kind: domain.KindBoot, Payload: raw(`{}`)}
	}
	ctx := context.Background()
	var roots []domain.Agent
	for i := 0; i < 2; i++ {
		roots = append(roots, domain.Agent{ID: id("root"), SessionID: s.sid, DefinitionURN: "care:root:1", Modules: stressModules(),
			Status: domain.AgentInitializing, State: raw(`{}`), MaxLifetimeAt: t0.Add(6 * time.Hour), CreatedAt: t0, Caps: caps(s.r)})
	}
	var boots []domain.Message
	for _, r := range roots {
		boots = append(boots, domain.Message{ID: id("boot"), SessionID: s.sid, ToAgent: r.ID, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: t0, CreatedAt: t0})
	}
	require.NoError(t, coord.CreateSession(ctx, domain.Session{ID: s.sid, Definition: domain.Definition{App: "care", Release: "1.0.0", Params: raw(`{}`)},
		Status: domain.SessionRunning, CreatedAt: t0, EntryAgent: roots[0].ID}, roots, boots, nil))
	s.start(nodeA)
	s.start(nodeB)
	defer func() {
		for _, n := range s.names() {
			s.stop(n)
		}
	}()

	for i := 0; i < rounds; i++ {
		s.at = fmt.Sprintf("round %d", i)
		as := s.open()
		if len(as) == 0 {
			break // every actor terminated
		}
		switch x := s.r.Intn(100); {
		case x < 35:
			a := as[s.r.Intn(len(as))]
			s.post(a.ID, domain.KindUserMsg, fmt.Sprintf(`{"text":"%d"}`, i))
		case x < 40:
			if who, q := s.waiter(); who != "" {
				s.post(who, domain.KindClientEvent, `{"type":"call_answer","q":"`+q+`"}`)
			}
		case x < 55:
			s.tick(time.Duration(1+s.r.Intn(3)) * time.Second)
		case x < 60:
			s.tick(ttl + time.Second)
		case x < 66:
			if names := s.names(); len(names) > 0 {
				s.nodes[names[s.r.Intn(len(names))]].node.Kick()
			}
		case x < 70:
			s.beh.release()
		case x < 80 && mem != nil:
			switch s.r.Intn(6) {
			case 0:
				mem.FailNextCommit(domain.Unavailable("stress: the commit failed", nil))
			case 1:
				mem.DropWorkNotices(1 + s.r.Intn(3))
			default:
				mem.FailNext([]string{"ClaimDue", "ClaimAgent", "RenewLeases", "ReleaseLease"}[s.r.Intn(4)], nil)
			}
		case x < 83:
			// a node stopped mid-turn (or between turns); another takes its name
			name := []string{nodeA, nodeB}[s.r.Intn(2)]
			if _, ok := s.nodes[name]; ok {
				s.stop(name)
				s.start(name)
			}
		case x < 90:
			// an operator raises the cap a stop held an actor at
			var parked []domain.Agent
			for _, a := range as {
				if a.Status == domain.AgentParked {
					parked = append(parked, a)
				}
			}
			if len(parked) > 0 {
				s.unpark(parked[s.r.Intn(len(parked))], false)
			}
		case x < 93:
			// a terminate from outside, landing mid-turn when a turn is running
			s.terminate(as)
		}
		if i >= rounds*3/4 {
			s.roots.Store(true)
		}
		s.settle()
	}
	if s.r.Intn(3) == 0 {
		// the client ends the session, whatever is running
		_, err := s.coord.TerminateSession(context.Background(), s.sid, s.clock.Now())
		require.NoError(t, err)
		s.log = append(s.log, s.at+": terminate the session")
	}
	s.quiesce()
	return s
}

// open is the session's actors that take messages: not closing or closed.
func (s *nodeStress) open() []domain.Agent {
	var out []domain.Agent
	for _, a := range s.agents() {
		if a.Status != domain.AgentClosing && a.Status != domain.AgentClosed {
			out = append(out, a)
		}
	}
	return out
}

// waiter takes one actor waiting for an answer and its call id; an actor
// that is closing or closed waits for nothing any more.
func (s *nodeStress) waiter() (string, string) {
	open := map[string]bool{}
	for _, a := range s.open() {
		open[a.ID] = true
	}
	s.beh.mu.Lock()
	defer s.beh.mu.Unlock()
	for _, a := range sortedKeys(s.beh.waiting) {
		q := s.beh.waiting[a]
		delete(s.beh.waiting, a)
		if open[a] {
			return a, q
		}
	}
	return "", ""
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// terminate terminates an actor and its subtree as a parent's or the
// sweep's terminate does: one whose turn is running when there is one (the
// terminate lands mid-turn), else any; a root only late in the run.
func (s *nodeStress) terminate(open []domain.Agent) {
	var running, any []domain.Agent
	s.beh.mu.Lock()
	for _, a := range open {
		if a.ParentID == "" && !s.roots.Load() {
			continue
		}
		any = append(any, a)
		if len(s.beh.inside[a.ID]) > 0 {
			running = append(running, a)
		}
	}
	s.beh.mu.Unlock()
	pick := running
	if len(pick) == 0 {
		pick = any
	}
	if len(pick) == 0 {
		return
	}
	a := pick[s.r.Intn(len(pick))]
	_, err := s.coord.TerminateSubtree(context.Background(), a.ID, s.clock.Now())
	require.NoError(s.t, err)
	s.log = append(s.log, fmt.Sprintf("%s: terminate %s (mid-turn: %v)", s.at, a.ID, len(running) > 0))
	if len(running) > 0 {
		s.midTurn.Add(1)
	}
}

// terminateMidTurn is the behavior's terminator: a's turn is running (it
// calls from inside it), and a terminate to a's subtree lands there, a
// root's only late in the run. The store refuses nothing here: a closing
// or closed actor is left as it is.
func (s *nodeStress) terminateMidTurn(a domain.Agent) {
	if a.ParentID == "" && !s.roots.Load() {
		return
	}
	cur, err := s.coord.GetAgent(context.Background(), a.ID)
	if err != nil || cur.Status == domain.AgentClosing || cur.Status == domain.AgentClosed {
		return
	}
	if _, err := s.coord.TerminateSubtree(context.Background(), a.ID, s.clock.Now()); err == nil {
		s.midTurn.Add(1)
	}
}

// quiesce stops the faults and lets the nodes run, moving the clock past
// every lease and timer, until nothing is due, nothing is unfinished and
// the behavior is idle.
func (s *nodeStress) quiesce() {
	if s.mem != nil {
		s.mem.DropWorkNotices(0)
	}
	s.at = "quiesce"
	for who, q := s.waiter(); who != ""; who, q = s.waiter() {
		s.post(who, domain.KindClientEvent, `{"type":"call_answer","q":"`+q+`"}`)
	}
	calm := 0
	for round := 0; round < 600; round++ {
		s.at = fmt.Sprintf("quiesce %d", round)
		// every actor a stop holds comes back for good: its cut turn resumes
		// and finishes
		for _, a := range s.agents() {
			if a.Status != domain.AgentParked {
				continue
			}
			due, err := s.coord.PeekDue(context.Background(), a.ID, s.clock.Now())
			require.NoError(s.t, err)
			if domain.ParkHolds(a, due) {
				s.unpark(a, true)
			}
		}
		if round%50 == 49 {
			s.tick(ttl + time.Second)
		} else {
			s.tick(time.Second)
		}
		s.beh.release()
		for _, name := range s.names() {
			s.nodes[name].node.Kick()
		}
		s.settle()
		// quiet three rounds running: a commit may still be in flight
		// after the behavior returned
		if !s.beh.busy() && s.quiet() {
			calm++
			if calm >= 3 {
				return
			}
		} else {
			calm = 0
		}
	}
	s.t.Fatalf("level 2: the nodes did not come to rest\n%s", strings.Join(s.unrest(), "\n"))
}

func (s *nodeStress) quiet() bool { return len(s.unrest()) == 0 }

// unrest is what is still to do: a live actor with due work (a parked one
// holds what its park holds), a parked actor (quiesce brings it back), an
// unfinished turn (its newest step, whichever epoch, not final).
func (s *nodeStress) unrest() []string {
	ctx := context.Background()
	var out []string
	now := s.clock.Now()
	whole, err := domain.SessionSnapshotOf(ctx, s.coord, domain.SnapshotQuery{SessionIDs: []string{s.sid}, Steps: true})
	require.NoError(s.t, err)
	steps := whole.Steps
	newest := map[string]domain.TurnStep{}
	for _, st := range steps {
		if cur, ok := newest[st.AgentID]; !ok || st.Pos > cur.Pos {
			newest[st.AgentID] = st
		}
	}
	for _, a := range s.agents() {
		if a.Status == domain.AgentClosed {
			continue
		}
		due, err := s.coord.PeekDue(ctx, a.ID, now.Add(10*time.Second))
		require.NoError(s.t, err)
		if len(due) > 0 && !domain.ParkHolds(a, due) {
			out = append(out, fmt.Sprintf("%s (%s, lease %q) has %d due", a.ID, a.Status, a.LeaseHolder, len(due)))
		}
		if a.Status == domain.AgentParked {
			out = append(out, fmt.Sprintf("%s is parked", a.ID))
		}
		if st, ok := newest[a.ID]; ok && !st.Final {
			out = append(out, fmt.Sprintf("%s's turn is unfinished at epoch %d step %d (lease %q)", a.ID, st.Epoch, st.Step, a.LeaseHolder))
		}
	}
	return out
}

func (s *nodeStress) check() {
	ctx := context.Background()
	t := s.t
	s.beh.mu.Lock()
	bad := append([]string(nil), s.beh.bad...)
	again := append([]string(nil), s.beh.again...)
	s.beh.mu.Unlock()
	require.Empty(t, bad, "the behavior ran twice at once for one actor")
	require.Empty(t, again, "a recorded call's function ran at most once per turn, however many crashes and cuts")

	ledger, err := s.coord.LedgerSince(ctx, s.sid, 0, 0)
	require.NoError(t, err)
	consumed := map[int64]int{}
	for _, e := range ledger {
		if e.Entry == "processed" {
			consumed[e.Seq]++
		}
	}
	for _, seq := range s.posted {
		if consumed[seq] != 1 {
			require.FailNow(t, s.unconsumed(seq, consumed[seq]))
		}
	}
	whole, err := domain.SessionSnapshotOf(ctx, s.coord, domain.SnapshotQuery{SessionIDs: []string{s.sid}, Steps: true})
	require.NoError(t, err)
	steps := whole.Steps
	calls := map[string]int{}
	for _, st := range steps {
		for _, c := range callIDs(st.Entries) {
			calls[c]++
		}
	}
	for c, n := range calls {
		require.Equal(t, 1, n, "call %s was recorded %d times", c, n)
	}
	t.Logf("level 2: %d recorded calls; %d turns resumed, %d of them across three or more claims; %d stops; %d terminates mid-turn",
		len(calls), s.resumed(steps), s.resumedTwice(steps), s.stops(ctx), s.midTurn.Load())
	snap, err := stress.Observe(ctx, s.coord, []string{s.sid}, nil, s.clock.Now())
	require.NoError(t, err)
	var vs []string
	for _, v := range append(stress.Check(snap, stress.Facts{}), stress.Quiescent(snap, s.clock.Now())...) {
		vs = append(vs, v.Invariant+": "+v.Detail)
	}
	require.Empty(t, vs, "the level 1 invariants on the final state")
}

// turnEpochs is how many claims each turn took: per actor, its steps in
// ledger order, cut at each final step.
func turnEpochs(steps []domain.TurnStep) []int {
	sorted := append([]domain.TurnStep(nil), steps...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Pos < sorted[j].Pos })
	open := map[string]map[int64]bool{}
	var out []int
	for _, st := range sorted {
		if open[st.AgentID] == nil {
			open[st.AgentID] = map[int64]bool{}
		}
		open[st.AgentID][st.Epoch] = true
		if st.Final {
			out = append(out, len(open[st.AgentID]))
			delete(open, st.AgentID)
		}
	}
	return out
}

func (s *nodeStress) resumed(steps []domain.TurnStep) int {
	k := 0
	for _, n := range turnEpochs(steps) {
		if n >= 2 {
			k++
		}
	}
	return k
}

func (s *nodeStress) resumedTwice(steps []domain.TurnStep) int {
	k := 0
	for _, n := range turnEpochs(steps) {
		if n >= 3 {
			k++
		}
	}
	return k
}

// stops is how many times a cap's stop held an actor.
func (s *nodeStress) stops(ctx context.Context) int {
	parks, err := s.coord.LedgerEvents(ctx, s.sid, []string{domain.LedgerEventPark}, 0, 0)
	require.NoError(s.t, err)
	k := 0
	for _, e := range parks {
		if p, ok := domain.ParkFromEvent(e); ok && p.Reason == domain.ParkReasonCapReached {
			k++
		}
	}
	return k
}

// stressSeeds is the level 2 budget: ARBOR_STRESS_SEEDS overrides it.
func stressSeeds(def int) int {
	if n, err := strconv.Atoi(os.Getenv("ARBOR_STRESS_SEEDS")); err == nil && n > 0 {
		return n
	}
	return def
}

func TestStressTwoNodes(t *testing.T) {
	for i := 0; i < stressSeeds(4); i++ {
		seed := int64(i + 1)
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				coord := memory.NewCoordinationStore()
				eph := memory.NewEphemeralStore()
				driveNodeStress(t, coord, coord, eph, eph, seed, 120, unfinished, synctest.Wait).check()
			})
		})
	}
}

// The mutation check: a behavior that resumes the old way (only the
// previous epoch's steps) runs a recorded call again once a resumed turn
// crashes or is cut again, and the execution count catches it.
func TestStressTwoNodesCatchesAOneEpochResume(t *testing.T) {
	caught := 0
	for seed := int64(1); seed <= 12 && caught == 0; seed++ {
		synctest.Test(t, func(t *testing.T) {
			coord := memory.NewCoordinationStore()
			eph := memory.NewEphemeralStore()
			s := driveNodeStress(t, coord, coord, eph, eph, seed, 120, oneEpochResume, synctest.Wait)
			s.beh.mu.Lock()
			caught += len(s.beh.again)
			s.beh.mu.Unlock()
		})
	}
	require.NotZero(t, caught, "the one-epoch resume ran no recorded call twice in 12 seeds: the invariant does not see it")
}
