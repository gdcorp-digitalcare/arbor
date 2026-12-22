package stress

import (
	"math"
	"time"

	"github.com/loaapp/arbor/domain"
)

// DrainNode is the node the drain claims with: a simple scheduler that
// claims and steps every actor until nothing is due.
const DrainNode = "node-q"

// drainState is the drain's progress.
type drainState struct {
	started bool
	ops     int
}

// Drain is the next operation of the drain (ok false when it is done):
// every node forgets what it held, time passes the leases, then a simple
// scheduler claims every due actor, commits one step that consumes its
// batch (as the runtime would: an initializing actor starts, a closing one
// closes, a parked one comes back on an unpark), and releases it, until
// nothing is due; then time moves to the next timer, while there is one.
func (g *Gen) Drain() (Op, bool) {
	d := &g.drain
	if !d.started {
		d.started = true
		for _, n := range nodes {
			g.held[n] = map[string]*belief{}
		}
		g.held[DrainNode] = map[string]*belief{}
		g.now = g.now.Add(TTL + time.Second)
	}
	if d.ops > 2000 {
		return Op{}, false
	}
	d.ops++
	held := g.held[DrainNode]
	for _, id := range sortedBeliefs(held) {
		b := held[id]
		a := g.m.agents[id]
		if a == nil || a.Status == domain.AgentClosed || a.Epoch != b.epoch {
			delete(held, id)
			continue
		}
		if b.final {
			return Op{Kind: OpRelease, At: g.now, Node: DrainNode, Agent: id, Epoch: b.epoch}, true
		}
		c := domain.StepCommit{AgentID: id, Epoch: b.epoch, Step: b.step, Node: DrainNode, Out: g.drainStep(a, b)}
		return Op{Kind: OpCommit, At: g.now, Node: DrainNode, Agent: id, Commit: &c}, true
	}
	if len(g.m.ClaimCandidates(g.now)) > 0 {
		return Op{Kind: OpClaimDue, At: g.now, Node: DrainNode}, true
	}
	if t, ok := g.nextLiveTimer(); ok {
		g.now = t
		return Op{Kind: OpClaimDue, At: g.now, Node: DrainNode}, true
	}
	return Op{}, false
}

func (g *Gen) nextLiveTimer() (time.Time, bool) {
	var best time.Time
	for _, x := range g.m.msgs {
		a := g.m.agents[x.ToAgent]
		if a == nil || a.Status == domain.AgentClosed || x.ProcessedAt != nil || !x.DeliverAt.After(g.now) {
			continue
		}
		if best.IsZero() || x.DeliverAt.Before(best) {
			best = x.DeliverAt
		}
	}
	// an open turn's backoff ends (domain.OpenTurnBackoff): the drain moves
	// the clock to its not-before as it does to a timer's due time
	if t, ok := g.m.nextNotBefore(g.now); ok && (best.IsZero() || t.Before(best)) {
		best = t
	}
	return best, !best.IsZero()
}

// drainStep is the one step the scheduler commits for a.
func (g *Gen) drainStep(a *domain.Agent, b *belief) domain.Step {
	st := domain.Step{Recorded: []byte(`[{"drain":1}]`), Done: true}
	due := g.m.due(a.ID, g.now)
	switch a.Status {
	case domain.AgentParked:
		// the unpark turn: it consumes the unparks and comes back; a
		// terminate is the kernel's to have moved it to closing already
		for _, m := range due {
			if m.Kind == domain.KindUnpark {
				st.Consumed = append(st.Consumed, m.Seq)
			}
		}
		if len(st.Consumed) > 0 && b.step == 1 {
			st.Status = domain.AgentRunning
		}
		return st
	case domain.AgentInitializing:
		st.Status = domain.AgentRunning
	case domain.AgentClosing:
		st.Status = domain.AgentClosed
	}
	for _, m := range due {
		st.Consumed = append(st.Consumed, m.Seq)
	}
	g.settle(a, &st)
	return st
}

// Teardown is the operations that end the run: every open agent of every
// live session killed, then every session deleted.
func (g *Gen) Teardown() []Op {
	g.now = g.now.Add(time.Second)
	var out []Op
	for _, s := range g.liveSessions() {
		for _, a := range g.agentsOf(s.ID) {
			// every open agent (a child outlives a parent that closed
			// itself; killing an agent a kill above closed is a no-op)
			if a.Status != domain.AgentClosed {
				out = append(out, Op{Kind: OpKill, At: g.now, Agent: a.ID})
			}
		}
	}
	// a session ends with its last agent (a fork made after its agents
	// closed is born closed); terminating a closed one is a no-op
	for _, s := range g.liveSessions() {
		out = append(out, Op{Kind: OpEnd, At: g.now, Session: s.ID}, Op{Kind: OpDelete, At: g.now, Session: s.ID})
	}
	// the module host makes every call the ends owe: none is left
	return append(out, Op{Kind: OpOwed, At: g.now, Max: math.MaxInt32})
}

// parkedStep is what a holder of a parked actor commits: after a stop held
// it mid-turn, nothing (the crossing commit is the cut: the runtime lets
// go, and the turn stays open for the unpark to resume); in a new turn,
// the unpark turn when an unpark is due, which resumes and finishes an open
// turn as it returns the actor to running. ok is false when the turn should
// not run at all (the runtime releases).
func (g *Gen) parkedStep(a *domain.Agent, b *belief) (domain.Step, bool) {
	if b.step > 1 {
		return domain.Step{}, false
	}
	var unparks []int64
	for _, m := range g.m.due(a.ID, g.now) {
		if m.Kind == domain.KindUnpark {
			unparks = append(unparks, m.Seq)
		}
	}
	if len(unparks) == 0 {
		return domain.Step{}, false
	}
	return domain.Step{Recorded: []byte(`[]`), Consumed: unparks, Status: domain.AgentRunning, Done: true}, true
}
