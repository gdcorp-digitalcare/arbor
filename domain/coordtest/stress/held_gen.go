package stress

import (
	"slices"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The generator's side of held calls (held.go): the operations that hold a
// call, answer it, let it time out and kill its holder, and the rule that
// keeps an ordinary step from undoing a hold.

// heldCalls is a's held calls (none for an actor holding nothing).
func heldCalls(a *domain.Agent) []domain.HeldCall {
	h, _ := domain.HeldOf(a.State)
	return h.Calls
}

// consumedBy are the messages the step takes, as the model holds them.
func (g *Gen) consumedBy(st domain.Step) []domain.Message {
	var out []domain.Message
	for _, seq := range st.Consumed {
		if x := g.m.message(seq); x != nil {
			out = append(out, *x)
		}
	}
	return out
}

// settle makes st settle the held calls of a it takes the answers or the
// timeouts of (settleHeld): every step the generator makes passes it, so a
// step that takes what resolves a call is the step that clears it.
func (g *Gen) settle(a *domain.Agent, st *domain.Step) {
	if len(heldCalls(a)) > 0 {
		settleHeld(st, a, g.consumedBy(*st))
	}
}

// isCallTimer says x is a held call's timeout: a timer no step of the actor
// withdraws but the one that settles the call.
func isCallTimer(x *domain.Message) bool {
	_, ok := domain.IsCallTimeout(*x)
	return ok
}

// openForCalls says a can hold or answer a call: running (or about to),
// not closing or parked.
func openForCalls(a *domain.Agent) bool {
	return a.Status == domain.AgentRunning || a.Status == domain.AgentInitializing
}

// holdOp is h's commit that holds a call: the timeout comes a few seconds
// to a minute after, a timer due in the model's time.
func (g *Gen) holdOp(h current) *Op {
	callID, wakeID := g.id("call"), g.id("w")
	expires := g.now.Add(time.Duration(20+g.r.Intn(80)) * time.Second)
	// what follows, chosen by the id counter (no draw): the answer posted
	// and its turn, the timeout and its turn, or the call left held
	switch {
	case !g.planning():
	case g.n%3 == 0:
		g.plan = append(g.plan, planStep{kind: "settle", id: h.a.ID, how: "post-answer"})
	case g.n%3 == 1:
		g.plan = append(g.plan, planStep{kind: "settle", id: h.a.ID, how: "timeout"})
	}
	return g.commitOf(h, func(st *domain.Step) {
		keepRunning(h.a, st)
		holdCall(st, h.a, callID, wakeID, g.now, expires)
	})
}

// answerOp is the answer to a's first held call, posted from outside.
func (g *Gen) answerOp(a *domain.Agent) *Op {
	m := answerMessage(g.id("m"), a, heldCalls(a)[0].CallID, g.now)
	return &Op{Kind: OpPost, Agent: a.ID, Session: a.SessionID, Message: &m}
}

// settlePending says a message that settles one of a's held calls is
// pending for it (an answer posted, a timeout due or not).
func (g *Gen) settlePending(a *domain.Agent, answers bool) bool {
	for _, x := range g.m.msgs {
		if x.ToAgent != a.ID || x.ProcessedAt != nil {
			continue
		}
		for _, c := range heldCalls(a) {
			if _, isAnswer := domain.IsCallAnswer(*x); isAnswer == answers && domain.ResolvesCall(c.CallID, *x) {
				return true
			}
		}
	}
	return false
}

// directedHeldOthers are the directed operations on held calls that are
// not a held actor's commit (directedCommits holds the call itself).
func (g *Gen) directedHeldOthers(add func(string, func() *Op)) {
	var holding, answerable, killed []*domain.Agent
	for _, a := range g.m.allAgents() {
		if s := g.m.sessions[a.SessionID]; s == nil || s.Status == domain.SessionArchived {
			continue
		}
		switch {
		case a.Status == domain.AgentClosed && g.m.killedHolding[a.ID] && len(heldCalls(a)) > 0:
			killed = append(killed, a)
		case len(heldCalls(a)) > 0 && a.Status != domain.AgentClosed:
			holding = append(holding, a)
			if openForCalls(a) && !g.settlePending(a, true) {
				answerable = append(answerable, a)
			}
		}
	}
	if len(answerable) > 0 {
		// an answer posted, and the turn that takes it (plan settle)
		add("answer-call", func() *Op {
			a := pick(g, answerable)
			if g.planning() {
				g.plan = append(g.plan, planStep{kind: "settle", id: a.ID, how: "answer"})
			}
			return g.answerOp(a)
		})
	}
	var open []*domain.Agent
	for _, a := range holding {
		if openForCalls(a) {
			open = append(open, a)
		}
	}
	if len(open) > 0 && g.planning() {
		// the clock moved to the timeout, and the turn that takes it
		add("call-timeout", func() *Op {
			g.plan = append(g.plan, planStep{kind: "settle", id: pick(g, open).ID, how: "timeout"})
			return g.planned()
		})
	}
	// a kill leaves alone an actor a plan is settling the call of
	var killable []*domain.Agent
	for _, a := range holding {
		if !slices.ContainsFunc(g.plan, func(p planStep) bool { return p.kind == "settle" && p.id == a.ID }) {
			killable = append(killable, a)
		}
	}
	if len(killable) > 0 {
		add("kill-holding", func() *Op { return &Op{Kind: OpKill, Agent: pick(g, killable).ID} })
	}
	if len(killed) > 0 {
		add("answer-after-kill", func() *Op { return g.answerOp(pick(g, killed)) })
	}
}

// settleStep is a step of plan settle on actor p.id (the held call's turn
// that takes its answer or its timeout): the clock moves to the timeout
// for the "timeout" kind, a node claims the actor, its first step of the
// turn takes what is due. It gives up after a bounded wait.
func (g *Gen) settleStep(p planStep) ([]planStep, *Op, bool) {
	k := g.m.agents[p.id]
	if k == nil || !openForCalls(k) || len(heldCalls(k)) == 0 || p.n > 30 {
		return nil, nil, false
	}
	p.n++
	wait := []planStep{p}
	if p.how == "post-answer" {
		// the answer first, then the turn that takes it
		p.how = "answer"
		return []planStep{p}, g.answerOp(k), true
	}
	resolvers := func() (due []domain.Message) {
		for _, m := range g.m.due(k.ID, g.now) {
			for _, c := range heldCalls(k) {
				if domain.ResolvesCall(c.CallID, m) {
					due = append(due, m)
				}
			}
		}
		return due
	}
	due := resolvers()
	if len(due) == 0 {
		if p.how != "timeout" {
			return nil, nil, false
		}
		// the timeout not due yet: time passes to it
		for _, c := range heldCalls(k) {
			if x := g.m.messageByID(c.Wake); x != nil && x.ProcessedAt == nil && x.DeliverAt.After(g.now) {
				g.now = x.DeliverAt
			}
		}
		due = resolvers()
	}
	h, cur := g.currentOf(k.ID)
	switch {
	case cur && h.b.step == 1 && len(due) > 0:
		return nil, g.commit1(h), true
	case cur && h.b.step > 1:
		// its node holds it mid-turn: it lets go (the runtime releases)
		return wait, &Op{Kind: OpRelease, Node: h.node, Agent: k.ID, Epoch: h.b.epoch}, true
	case cur:
		return wait, nil, true
	}
	if op := g.claimFor(k); op != nil {
		return wait, op, true
	}
	// another node's lease stands: the plan waits it out, and claims at the
	// instant it ends
	if k.LeaseExpiresAt != nil && k.LeaseExpiresAt.After(g.now) {
		g.now = *k.LeaseExpiresAt
	}
	return wait, &Op{Kind: OpClaim, Node: pick(g, nodes), Agent: k.ID}, true
}
