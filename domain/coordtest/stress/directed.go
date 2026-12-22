package stress

import (
	"slices"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The generator's weighting toward the situations the checks exist for
// (cover.go). A store's per-push budget is a couple of seeds (SQLite's two
// of 150 operations), so a situation the ordinary draw makes once in a few
// hundred runs would never be checked there. Two levers, both reading the
// model only (so a seed means the same on every store and in a replay):
//
//   - directed operations (Directed of them): instead of a draw from the
//     weights, an operation that makes, or lays the ground for, one of the
//     situations whose ground the model's state holds now (an actor with a
//     timer of its own pending, a child closing with live children, a
//     closed session, ...), the one that has occurred least in this run
//     first (the model's counts, Model.cover; the hard ones, those that
//     take a chain of operations, first at a tie);
//   - plans (Gen.plan, PlanShare of the operations while one can act): a
//     situation that takes a chain of operations (a stop cap, the commit
//     that reaches it, a post of an unpark, the unpark's turn) is followed
//     step by step once a directed operation starts it, each step a legal
//     operation the ordinary draw could make (a claim, a commit, a post).

// Directed is the share of operations the generator directs.
const Directed = 0.35

// PlanShare is the share of operations a plan takes while one can act.
const PlanShare = 0.8

// maxPlans bounds the plans followed at once.
const maxPlans = 3

// current is a node and an actor it holds at the actor's epoch, its turn
// open: the next commit is its.
type current struct {
	node string
	a    *domain.Agent
	b    *belief
}

func (g *Gen) currents() []current {
	var out []current
	for _, node := range nodes {
		for _, id := range sortedBeliefs(g.held[node]) {
			b := g.held[node][id]
			a := g.m.agents[id]
			if a == nil || a.Epoch != b.epoch || a.Status == domain.AgentClosed || b.final {
				continue
			}
			out = append(out, current{node, a, b})
		}
	}
	return out
}

func (g *Gen) currentOf(id string) (current, bool) {
	for _, h := range g.currents() {
		if h.a.ID == id {
			return h, true
		}
	}
	return current{}, false
}

// commitOf is h's next commit: a step as the ordinary draw makes it, then
// shaped by f.
func (g *Gen) commitOf(h current, f func(st *domain.Step)) *Op {
	st := g.step(h.a, h.b)
	f(&st)
	g.settle(h.a, &st)
	c := domain.StepCommit{AgentID: h.a.ID, Epoch: h.b.epoch, Step: h.b.step, Node: h.node, Out: st}
	return &Op{Kind: OpCommit, Node: h.node, Agent: h.a.ID, Commit: &c}
}

// commit1 is h's next commit as the ordinary draw makes it.
func (g *Gen) commit1(h current) *Op {
	out := domain.Step{}
	if h.a.Status == domain.AgentParked {
		st, ok := g.parkedStep(h.a, h.b)
		if !ok {
			return &Op{Kind: OpRelease, Node: h.node, Agent: h.a.ID, Epoch: h.b.epoch}
		}
		out = st
	} else {
		out = g.step(h.a, h.b)
	}
	c := domain.StepCommit{AgentID: h.a.ID, Epoch: h.b.epoch, Step: h.b.step, Node: h.node, Out: out}
	return &Op{Kind: OpCommit, Node: h.node, Agent: h.a.ID, Commit: &c}
}

// keepOpen makes st leave the actor able to send: not closed by the step.
func keepOpen(a *domain.Agent, st *domain.Step) {
	if st.Status == domain.AgentClosed {
		st.Status = ""
		if a.Status == domain.AgentClosing {
			st.Done = false // a closing actor's turn ends by closing it
		}
	}
}

// closeStep makes st the step that closes a closing actor: it sends and
// withdraws nothing, as the ordinary draw's (step), and it keeps what it
// subscribes to, a binding made in its target's closing step (owed
// nothing: Facts.MadeClosing; the fixed trace closing-step-subscribes).
func closeStep(st *domain.Step) {
	st.Status, st.Done = domain.AgentClosed, true
	st.Send, st.Withdraw = nil, nil
}

// closeSubscribing is closeStep and a subscription with history to one of
// a's sources (its parent or a child), when it has one: a binding made in
// its target's closing step, so that the runs make the shape
// DeliveredExactlyOnce once read wrong (SitMadeClosing).
func (g *Gen) closeSubscribing(a *domain.Agent) func(*domain.Step) {
	return func(st *domain.Step) {
		closeStep(st)
		if bd, ok := g.subscribe(a, nil); ok {
			bd.StartNow = false
			st.Subscribe = []domain.Binding{bd}
		}
	}
}

// keepRunning makes st leave a running or initializing actor running.
func keepRunning(a *domain.Agent, st *domain.Step) {
	st.Status = ""
	if a.Status == domain.AgentInitializing {
		st.Status = domain.AgentRunning
	}
}

// pendingTimer is a's own message to itself not yet due, or nil.
func (g *Gen) pendingTimer(a *domain.Agent) *domain.Message {
	for _, x := range g.m.msgs {
		if x.ToAgent == a.ID && x.FromAgent == a.ID && x.ProcessedAt == nil && x.DeliverAt.After(g.now) && !isCallTimer(x) {
			return x
		}
	}
	return nil
}

// claimFor is a claim of a by the node that holds its lease, or by
// either when none does; nil when another holds it.
func (g *Gen) claimFor(a *domain.Agent) *Op {
	switch {
	case !a.LeaseLive(g.now):
		return &Op{Kind: OpClaim, Node: pick(g, nodes), Agent: a.ID}
	case slices.Contains(nodes, a.LeaseHolder):
		return &Op{Kind: OpClaim, Node: a.LeaseHolder, Agent: a.ID}
	}
	return nil
}

func (g *Gen) postTo(a *domain.Agent, kind domain.MessageKind) *Op {
	m := domain.Message{ID: g.id("m"), SessionID: a.SessionID, ToAgent: a.ID, Kind: kind, Payload: raw(`{"text":"t%d"}`, g.n), DeliverAt: g.now, CreatedAt: g.now, TraceContext: "00-t-s-01"}
	return &Op{Kind: OpPost, Agent: a.ID, Session: a.SessionID, Message: &m}
}

func (g *Gen) capOn(a *domain.Agent, action domain.CapAction) *Op {
	return &Op{Kind: OpCaps, Session: a.SessionID, Agent: a.ID, Caps: []domain.Cap{{Counter: "money", Scope: domain.CapActor,
		Thresholds: []domain.Threshold{{At: a.Meter.Get("money") + 1, Action: action}}}}}
}

// spend is h's commit that adds to its money: past a cap set at what it
// had spent (capOn), it reaches it.
func (g *Gen) spend(h current) *Op {
	return g.commitOf(h, func(st *domain.Step) {
		keepRunning(h.a, st)
		st.Meter = domain.Meter{"money": int64(1 + g.r.Intn(20))}
	})
}

// ---- plans ----------------------------------------------------------------------

// planStep is a step of a plan (Gen.plan), on actor id:
//
//   - close: a child to close itself, its children live (ownClose): the
//     commit ends its subtree (an actor's own close, K-5), its turn opened
//     by a claim first;
//   - parkkid: an actor to have a parked child (spawned if it has none live)
//     before its close (plan close) finds it;
//   - park: an actor with a stop cap at what it had spent, to commit a step
//     that spends (it is parked); then post-unpark (an unpark posted to it)
//     and unpark (its unpark turn);
//   - spend: an actor with a notify cap at what it had spent, to spend;
//   - every: an actor with a far timer of its own, to receive a message and
//     withdraw the timer in one step (a message posted to it first);
//   - whisper: an actor to speak to one participant of two (a second one
//     joins its session first);
//   - finish: a session (id) ended, closed, archived and imported, purged;
//   - epochs: an actor's turn left open across three claims, a step in
//     each;
//   - settle: an actor holding a call to take its answer (posted before
//     the plan) or its timeout (the clock moved to it) in a turn of its
//     own (held_gen.go).
type planStep struct {
	kind string
	id   string
	want domain.AgentStatus
	n    int    // epochs: the epochs its turn has had a step in so far; settle: its waits
	how  string // settle: "answer" or "timeout"
}

func (g *Gen) planning() bool { return len(g.plan) < maxPlans }

// ownClose is h's commit of its own close. It ends h's live descendants
// in the same commit. Its children are the ones h has; with none live a
// child is spawned in the same step, and with some, now and then one too
// (the commit then ends a child born in it).
func (g *Gen) ownClose(h current) *Op {
	return g.commitOf(h, func(st *domain.Step) {
		st.Status = domain.AgentClosing
		if !g.liveChildren(h.a) || g.n%3 == 0 {
			if sp, ok := g.spawn(h.a, st); ok {
				st.Send = append(st.Send, sp)
			}
		}
	})
}

// planned is the next operation of a plan, or nil; a step whose ground is
// gone is dropped, a step done is replaced by the next.
func (g *Gen) planned() *Op {
	var op *Op
	var keep []planStep
	for _, p := range g.plan {
		if op != nil {
			keep = append(keep, p)
			continue
		}
		next, o, ok := g.planStep(p)
		op = o
		if ok {
			keep = append(keep, next...)
		}
	}
	g.plan = keep
	return op
}

// planStep acts on one step: what follows it (itself while it waits), the
// operation (nil while it waits), and false once its ground is gone.
func (g *Gen) planStep(p planStep) ([]planStep, *Op, bool) {
	if p.kind == "finish" {
		return g.finish(p)
	}
	if p.kind == "settle" {
		return g.settleStep(p)
	}
	k := g.m.agents[p.id]
	if k == nil || g.m.sessions[k.SessionID] == nil {
		return nil, nil, false
	}
	h, cur := g.currentOf(k.ID)
	wait := []planStep{p}
	switch p.kind {
	case "close":
		switch {
		case k.Status != domain.AgentRunning && k.Status != domain.AgentInitializing:
			return nil, nil, false
		case cur && k.Status == domain.AgentRunning:
			return nil, g.ownClose(h), true
		case cur:
			return wait, g.commitOf(h, func(st *domain.Step) { st.Status, st.Done = domain.AgentRunning, false }), true
		}
		return wait, g.claimFor(k), true
	case "parkkid":
		// k has a child that is parked, for its close (plan close) to find:
		// a child spawned by a step of k's if it has none live and
		// unparked, then that child's own step that parks it
		if k.Status != domain.AgentRunning && k.Status != domain.AgentInitializing {
			return nil, nil, false
		}
		if g.parkedChild(k) {
			return nil, nil, true
		}
		var kid *domain.Agent
		for _, c := range g.children(k) {
			if c.Status == domain.AgentRunning || c.Status == domain.AgentInitializing {
				kid = c
				break
			}
		}
		switch {
		case kid == nil && cur:
			return wait, g.commitOf(h, func(st *domain.Step) {
				keepOpen(k, st)
				if sp, ok := g.spawn(k, st); ok {
					st.Send = append(st.Send, sp)
				}
			}), true
		case kid == nil:
			return wait, g.claimFor(k), true
		}
		if kh, ok := g.currentOf(kid.ID); ok {
			return wait, g.commitOf(kh, func(st *domain.Step) { st.Status, st.Done = domain.AgentParked, true }), true
		}
		return wait, g.claimFor(kid), true
	case "park", "spend":
		switch {
		case k.Status == domain.AgentParked && p.kind == "park":
			return []planStep{{kind: "post-unpark", id: k.ID}}, nil, true
		case k.Status != domain.AgentRunning && k.Status != domain.AgentInitializing:
			return nil, nil, false
		case cur:
			next := wait
			if p.kind == "spend" {
				next = nil
			}
			return next, g.spend(h), true
		}
		return wait, g.claimFor(k), true
	case "post-unpark":
		if k.Status != domain.AgentParked {
			return nil, nil, false
		}
		return []planStep{{kind: "unpark", id: k.ID}}, g.postTo(k, domain.KindUnpark), true
	case "unpark":
		if k.Status != domain.AgentParked {
			return nil, nil, false
		}
		if cur && h.b.step == 1 && hasDue(g.m.due(k.ID, g.now), domain.KindUnpark) {
			return wait, g.commit1(h), true
		}
		if cur && h.b.step > 1 {
			// its node holds it mid-turn: it lets go (the runtime releases)
			return wait, &Op{Kind: OpRelease, Node: h.node, Agent: k.ID, Epoch: h.b.epoch}, true
		}
		return wait, g.claimFor(k), true
	case "whisper":
		s := g.m.sessions[k.SessionID]
		if s.Status != domain.SessionRunning || (k.Status != domain.AgentRunning && k.Status != domain.AgentInitializing) {
			return nil, nil, false
		}
		present := domain.ParticipantsOf(*s)
		switch {
		case len(present) < 2:
			p := domain.Participant{Role: pick(g, []string{"player", "gm"}), Subject: g.id("u"), Audience: domain.AudienceCustomer, JoinedAt: g.now}
			return wait, &Op{Kind: OpJoin, Session: s.ID, Person: &p}, true
		case cur:
			p := pick(g, present)
			return nil, g.commitOf(h, func(st *domain.Step) {
				keepRunning(k, st)
				st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(`{"whisper":1}`), For: domain.ForParticipant(p.ID)})
			}), true
		}
		return wait, g.claimFor(k), true
	case "epochs":
		if k.Status != domain.AgentRunning && k.Status != domain.AgentInitializing {
			return nil, nil, false
		}
		if cur && h.b.step == 1 {
			p.n++
			var next []planStep
			if p.n < 3 {
				next = []planStep{p}
			}
			return next, g.commitOf(h, func(st *domain.Step) {
				keepRunning(k, st)
				st.Done = false
			}), true
		}
		return wait, g.claimFor(k), true
	case "every":
		t := g.pendingTimer(k)
		if t == nil || (k.Status != domain.AgentRunning && k.Status != domain.AgentInitializing) {
			return nil, nil, false
		}
		if !cur {
			return wait, g.claimFor(k), true
		}
		due := g.m.due(k.ID, g.now)
		if len(due) == 0 {
			return wait, g.postTo(k, domain.KindUserMsg), true
		}
		return nil, g.commitOf(h, func(st *domain.Step) {
			keepRunning(k, st)
			st.Withdraw = []string{t.ID}
			if len(st.Consumed) == 0 {
				st.Consumed = []int64{due[0].Seq}
			}
			st.Send = append(st.Send, domain.Send{To: domain.Address(k.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"again"}`), At: g.now.Add(5 * time.Second)})
		}), true
	}
	return nil, nil, false
}

// finish takes session p.id from running to purged: ended, its closing
// actors' closing turns (a claim of each first), archived and imported,
// then purged, and the import purged (want closed: a session purged once
// closed, never archived).
func (g *Gen) finish(p planStep) ([]planStep, *Op, bool) {
	s := g.m.sessions[p.id]
	wait := []planStep{p}
	switch {
	case s == nil:
		return nil, nil, false
	case s.Status == domain.SessionRunning:
		return wait, &Op{Kind: OpEnd, Session: s.ID}, true
	case s.Status == domain.SessionClosed && p.want == "" && g.m.cover[SitForkBornClosed] == 0 && len(g.liveSessions()) <= maxSessions && g.forkSpots()[SitForkBornClosed].s == s.ID:
		// first, a fork of it (born closed)
		return wait, g.forkOp(s.ID, g.forkSpots()[SitForkBornClosed].at), true
	case s.Status == domain.SessionClosed && p.want == "" && g.m.cover[RefusedSituation("archive-stale")] == 0:
		// first, an archive at a head a write has moved past (refused)
		return wait, &Op{Kind: OpArchive, Session: s.ID, Ref: g.id("art_"), Stale: g.n%2 == 0, Late: g.n%2 == 1, Illegal: "archive-stale"}, true
	case s.Status == domain.SessionClosed && p.want == "":
		op := &Op{Kind: OpArchive, Session: s.ID, Ref: g.id("art_")}
		if g.m.cover[SitArchiveThenImport] > 1 {
			return wait, op, true
		}
		op.Import = g.id("i")
		g.sessions = append(g.sessions, op.Import)
		// the import is purged after (a closed session, finished as one)
		return []planStep{p, {kind: "finish", id: op.Import, want: domain.AgentClosed}}, op, true
	case s.Status == domain.SessionClosed:
		return nil, &Op{Kind: OpDelete, Session: s.ID}, true
	case s.Status == domain.SessionArchived && g.m.cover[RefusedSituation("write-archived")] == 0:
		// first, a write to it (refused)
		return wait, &Op{Kind: OpEnd, Session: s.ID, Illegal: "write-archived"}, true
	case s.Status == domain.SessionArchived:
		return nil, &Op{Kind: OpDelete, Session: s.ID}, true
	}
	for _, a := range g.agentsOf(s.ID) {
		if a.Status != domain.AgentClosing {
			continue
		}
		if h, ok := g.currentOf(a.ID); ok {
			return wait, g.commitOf(h, g.closeSubscribing(h.a)), true
		}
		if op := g.claimFor(a); op != nil {
			return wait, op, true
		}
	}
	return wait, nil, true
}

// ---- directed operations --------------------------------------------------------

// tagServes is the situations each directed tag serves: what its
// operation makes, and what it only lays the ground for (ranked one
// behind: a tag that makes a situation goes first).
var tagServes = map[string]serves{
	"unpark":               {make: []string{SitUnpark}},
	"withdraw":             {make: []string{SitWithdraw}},
	"far-timer":            {ground: []string{SitEveryEntryKind, SitWithdraw, RefusedSituation("consume-not-due")}},
	"start-close":          {make: []string{SitOwnCloseEndsChildren, SitOwnCloseSpawn, SitOwnCloseParked}},
	"terminate-ended-none": {make: []string{SitTerminateEndedNone}},
	"send-to-ended":        {make: []string{SitSendToClosingBounces}},
	"tell-terminate":       {ground: []string{SitCloseUnreadOpenSender, RefusedSituation("consume-not-due")}},
	"whisper":              {make: []string{SitWhisper}},
	"join":                 {ground: []string{SitWhisper, SitSessionFactDelivery}},
	"start-now":            {make: []string{SitStartNow}},
	"subscribe-closing":    {make: []string{SitMadeClosing}},
	"claim-closing":        {ground: []string{SitMadeClosing}},
	"descendant-emit":      {make: []string{SitDescendantDelivery}},
	"forest-report":        {make: []string{SitForestDelivery}},
	"claim-at-expiry":      {make: []string{SitClaimAtExpiry}},
	"cap-notify":           {ground: []string{SitCapNotify}},
	"cap-subtree":          {ground: []string{SitSubtreeCapReached}},
	"cap-session":          {ground: []string{SitSessionCapReached}},
	"stale-holder":         {make: []string{SitFencedCommit}, ground: []string{RefusedSituation("stale-holder")}},
	"cap-stop":             {ground: []string{SitCapStop, SitParkedReceives, SitUnpark}},
	"post-parked":          {make: []string{SitParkedReceives}, ground: []string{SitUnpark}},
	"kill-unread-told":     {make: []string{SitCloseUnreadOpenSender, SitKillUnread}},
	"kill-unread-untold":   {make: []string{SitCloseUnreadClosedSender, SitKillUnread}},
	"advance":              {make: []string{SitAdvanceMoves}},
	"archive-import":       {make: []string{SitArchiveThenImport}, ground: []string{SitPurgeArchived}},
	"end":                  {ground: []string{SitArchiveThenImport, SitPurgeArchived}},
	"purge":                {make: []string{SitPurgeArchived}},
	"owed":                 {make: []string{SitOwedAcked}},
	"closing-spawn":        {make: []string{SitClosingSpawns}},
	"epochs":               {ground: []string{SitTurnThreeEpochs}},
	SitForkMidTurn:         {make: []string{SitForkMidTurn}},
	SitForkAtTurnEnd:       {make: []string{SitForkAtTurnEnd}},
	SitForkPastAClose:      {make: []string{SitForkPastAClose}},
	SitForkBornClosed:      {make: []string{SitForkBornClosed}},
	"hold-call":            {make: []string{SitCallHeld}, ground: []string{SitHeldCallAnswered, SitHeldCallTimesOut, SitKillHoldingCall}},
	"answer-call":          {ground: []string{SitHeldCallAnswered}},
	"call-timeout":         {ground: []string{SitHeldCallTimesOut}},
	"kill-holding":         {make: []string{SitKillHoldingCall}, ground: []string{SitAnswerAfterKill}},
	"answer-after-kill":    {make: []string{SitAnswerAfterKill}},
}

// serves is what a directed tag serves.
type serves struct{ make, ground []string }

// hard are the situations whose ground takes a chain of operations: at a
// tie they go first.
var hard = map[string]bool{
	SitCloseUnreadOpenSender: true, SitCloseUnreadClosedSender: true, SitOwnCloseEndsChildren: true, SitOwnCloseSpawn: true, SitOwnCloseParked: true, SitEveryEntryKind: true, SitCapStop: true, SitUnpark: true, SitWithdraw: true, SitArchiveThenImport: true, SitSubtreeCapReached: true, SitSessionCapReached: true, SitMadeClosing: true,
	SitHeldCallAnswered: true, SitHeldCallTimesOut: true, SitKillHoldingCall: true, SitAnswerAfterKill: true,
}

// directed is a directed operation, or nil when none has ground.
func (g *Gen) directed() *Op {
	// the candidates by tag: a tag is chosen first, among those with a
	// candidate one whose situations have occurred least in this run (ties
	// drawn), then one of its candidates
	cands := map[string][]func() *Op{}
	var tags []string
	add := func(tag string, f func() *Op) {
		if len(cands[tag]) == 0 {
			tags = append(tags, tag)
		}
		cands[tag] = append(cands[tag], f)
	}
	for _, h := range g.currents() {
		g.directedCommits(h, add)
	}
	g.directedOthers(add)
	if len(tags) == 0 {
		return nil
	}
	rank := func(tag string) int {
		n := 1 << 30
		count := func(sit string) int {
			if hard[sit] {
				return g.m.cover[sit] - 1
			}
			return g.m.cover[sit]
		}
		for _, sit := range tagServes[tag].make {
			n = min(n, count(sit))
		}
		for _, sit := range tagServes[tag].ground {
			n = min(n, count(sit)+1)
		}
		return n
	}
	var least []string
	for _, t := range tags {
		switch {
		case len(least) == 0 || rank(t) < rank(least[0]):
			least = []string{t}
		case rank(t) == rank(least[0]):
			least = append(least, t)
		}
	}
	return pick(g, cands[pick(g, least)])()
}

// directedCommits are the directed commits of h, an actor a node holds.
func (g *Gen) directedCommits(h current, add func(string, func() *Op)) {
	a := h.a
	if a.Status == domain.AgentParked {
		if h.b.step == 1 && hasDue(g.m.due(a.ID, g.now), domain.KindUnpark) {
			add("unpark", func() *Op { return g.commit1(h) })
		}
		return
	}
	open := a.Status == domain.AgentRunning || a.Status == domain.AgentInitializing
	if open && len(heldCalls(a)) == 0 {
		// a call held: the record, the call_waiting entry and the timeout's
		// timer in one step, and the actor waits between steps
		add("hold-call", func() *Op { return g.holdOp(h) })
	}
	if t := g.pendingTimer(a); t != nil && open {
		add("withdraw", func() *Op {
			return g.commitOf(h, func(st *domain.Step) {
				keepRunning(a, st)
				st.Withdraw = []string{t.ID}
			})
		})
	}
	if open && g.planning() {
		// a far timer, the turn going on: then a message, and a step that
		// receives it and withdraws the timer (plan every)
		add("far-timer", func() *Op {
			g.plan = append(g.plan, planStep{kind: "every", id: a.ID})
			return g.commitOf(h, func(st *domain.Step) {
				keepRunning(a, st)
				st.Send = append(st.Send, domain.Send{To: domain.Address(a.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"far"}`), At: g.now.Add(time.Duration(60+g.r.Intn(120)) * time.Second)})
				st.Done = false
			})
		})
	}
	for _, k := range g.children(a) {
		k := k
		switch {
		case !k.Status.Live():
			// a terminate to a child already closing or closed (with live
			// descendants or none), or a message to it: bounced at the send
			add("terminate-ended-none", func() *Op {
				return g.commitOf(h, func(st *domain.Step) {
					keepOpen(a, st)
					st.Send = append(st.Send, domain.TerminateSend(k.ID))
				})
			})
			add("send-to-ended", func() *Op {
				return g.commitOf(h, func(st *domain.Step) {
					keepOpen(a, st)
					st.Send = append(st.Send, domain.Send{To: domain.Address(k.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"late":1}`)})
				})
			})
		case a.Status != domain.AgentClosing:
			// told something due later, then terminated: it closes with the
			// message unread and its sender open
			add("tell-terminate", func() *Op {
				return g.commitOf(h, func(st *domain.Step) {
					keepOpen(a, st)
					st.Send = append(st.Send, domain.Send{To: domain.Address(k.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"last":1}`),
						At: g.now.Add(time.Duration(5+g.r.Intn(20)) * time.Second)}, domain.TerminateSend(k.ID))
				})
			})
		}
	}
	if a.Status == domain.AgentClosing && (a.ParentID != "" || len(g.children(a)) > 0) {
		// its closing step subscribes it to its source's history: owed
		// nothing, since it is closed by the time the history would reach it
		add("subscribe-closing", func() *Op {
			return g.commitOf(h, func(st *domain.Step) {
				closeStep(st)
				if bd, ok := g.subscribe(a, nil); ok {
					bd.StartNow = false
					st.Subscribe = []domain.Binding{bd}
				}
			})
		})
	}
	if a.Status == domain.AgentClosing {
		// a closing actor's turn spawns: the child is born closing
		add("closing-spawn", func() *Op {
			return g.commitOf(h, func(st *domain.Step) {
				keepOpen(a, st)
				if sp, ok := g.spawn(a, st); ok {
					st.Send = append(st.Send, sp)
				}
			})
		})
		return
	}
	if s := g.m.sessions[a.SessionID]; s != nil {
		if present := domain.ParticipantsOf(*s); len(present) >= 2 {
			p := pick(g, present)
			add("whisper", func() *Op {
				return g.commitOf(h, func(st *domain.Step) {
					keepOpen(a, st)
					st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: "reply", Body: raw(`{"whisper":1}`), For: domain.ForParticipant(p.ID)})
				})
			})
		}
	}
	if a.ParentID != "" || len(g.children(a)) > 0 {
		add("start-now", func() *Op {
			return g.commitOf(h, func(st *domain.Step) {
				keepOpen(a, st)
				if bd, ok := g.subscribe(a, st.Send); ok {
					bd.StartNow = true
					st.Subscribe = []domain.Binding{bd}
				}
			})
		})
	}
	if a.ParentID == "" {
		for _, b := range g.m.binds {
			if t := g.m.agents[b.Target.Actor]; b.Session == a.SessionID && b.Source.Kind == domain.BindForest && b.Source.Actor != a.ID &&
				t != nil && t.Status != domain.AgentClosed && domain.BindingTypeMatches(b.Types, "report", nil) {
				// a root's own fact, heard by the forest binding of another root
				add("forest-report", func() *Op {
					return g.commitOf(h, func(st *domain.Step) {
						keepOpen(a, st)
						st.Send = append(st.Send, domain.Send{To: domain.ToNoOne, Type: "report", Body: raw(`{"fact":%d}`, g.r.Intn(99))})
					})
				})
				break
			}
		}
	}
	if a.ParentID != "" {
		for _, b := range g.m.binds {
			if b.Session == a.SessionID && b.Source.Kind == domain.BindActor && b.Source.Descendants && b.Source.Actor != a.ID &&
				strings.Contains(a.Path+"/", "/"+b.Source.Actor+"/") && domain.BindingTypeMatches(b.Types, "note", nil) {
				// a fact below a binding's source that hears its descendants
				add("descendant-emit", func() *Op {
					return g.commitOf(h, func(st *domain.Step) {
						keepOpen(a, st)
						st.Send = append(st.Send, domain.Send{To: domain.ToNoOne, Type: "note", Body: raw(`{"below":%d}`, g.r.Intn(99))})
					})
				})
				break
			}
		}
	}
}

// directedOthers are the directed operations that are not a held actor's
// commit.
func (g *Gen) directedOthers(add func(string, func() *Op)) {
	g.directedHeldOthers(add)
	var children, open, parked []*domain.Agent
	for _, a := range g.m.allAgents() {
		if g.m.sessions[a.SessionID] == nil {
			continue
		}
		switch a.Status {
		case domain.AgentRunning, domain.AgentInitializing:
			open = append(open, a)
			if p := g.m.agents[a.ParentID]; p != nil && p.Status.Live() && !slices.ContainsFunc(g.plan, func(s planStep) bool { return s.id == a.ID }) {
				children = append(children, a)
			}
		case domain.AgentParked:
			parked = append(parked, a)
		}
	}
	// a closing actor with a source to subscribe to, claimed so that its
	// closing step is a node's to make (the directed commit "subscribe-closing")
	var closing []*domain.Agent
	for _, a := range g.m.allAgents() {
		if g.m.sessions[a.SessionID] != nil && a.Status == domain.AgentClosing && (a.ParentID != "" || len(g.children(a)) > 0) {
			if _, held := g.currentOf(a.ID); !held && g.claimFor(a) != nil {
				closing = append(closing, a)
			}
		}
	}
	if len(closing) > 0 {
		add("claim-closing", func() *Op { return g.claimFor(pick(g, closing)) })
	}
	if g.planning() {
		if len(children) > 0 {
			// a child closes itself, its children live (a parked one among
			// them while that has not occurred, and a parent that has one
			// is chosen first): the commit ends its subtree
			add("start-close", func() *Op {
				k := pick(g, children)
				if g.m.cover[SitOwnCloseParked] == 0 && g.planning() {
					// the parent is first given a parked child
					g.plan = append(g.plan, planStep{kind: "parkkid", id: k.ID})
				}
				g.plan = append(g.plan, planStep{kind: "close", id: k.ID})
				return g.planned()
			})
		}
		if len(open) > 0 {
			add("cap-stop", func() *Op {
				a := pick(g, open)
				g.plan = append(g.plan, planStep{kind: "park", id: a.ID})
				return g.capOn(a, domain.CapStop)
			})
			add("cap-notify", func() *Op {
				a := pick(g, open)
				g.plan = append(g.plan, planStep{kind: "spend", id: a.ID})
				return g.capOn(a, domain.CapNotify)
			})
			// a cap of the actor's subtree at what it had spent, then a
			// commit that spends; the same for the session's cap, set on the
			// session of an open actor (the commit counts in every scope)
			add("cap-subtree", func() *Op {
				a := pick(g, open)
				g.plan = append(g.plan, planStep{kind: "spend", id: a.ID})
				return &Op{Kind: OpCaps, Session: a.SessionID, Agent: a.ID, Caps: []domain.Cap{{Counter: "money", Scope: domain.CapSubtree,
					Thresholds: []domain.Threshold{{At: a.Subtree.Get("money") + 1, Action: domain.CapNotify}}}}}
			})
			add("cap-session", func() *Op {
				a := pick(g, open)
				g.plan = append(g.plan, planStep{kind: "spend", id: a.ID})
				return &Op{Kind: OpCaps, Session: a.SessionID, Caps: []domain.Cap{{Counter: "money", Scope: domain.CapSession,
					Thresholds: []domain.Threshold{{At: g.m.sessions[a.SessionID].Meter.Get("money") + 1, Action: domain.CapNotify}}}}}
			})
		}
	}
	if node, a, b := g.holder(true); a != nil {
		add("stale-holder", func() *Op {
			c := domain.StepCommit{AgentID: a.ID, Epoch: b.epoch, Step: b.step, Node: node, Out: domain.Step{Recorded: raw(`[{"late":1}]`), State: raw(`{"late":1}`), Done: true}}
			return &Op{Kind: OpCommit, Node: node, Agent: a.ID, Commit: &c, Illegal: "stale-holder"}
		})
	}
	var leased []*domain.Agent
	for _, a := range g.m.allAgents() {
		if a.LeaseHolder != "" && a.LeaseExpiresAt != nil && a.LeaseExpiresAt.After(g.now) && a.Status != domain.AgentClosed && slices.Contains(nodes, a.LeaseHolder) {
			leased = append(leased, a)
		}
	}
	if len(leased) > 0 {
		// another node's claim at the instant a lease runs out
		add("claim-at-expiry", func() *Op {
			a := pick(g, leased)
			g.now = *a.LeaseExpiresAt
			other := nodes[0]
			if a.LeaseHolder == other {
				other = nodes[1]
			}
			return &Op{Kind: OpClaim, Node: other, Agent: a.ID}
		})
	}
	if len(open) > 0 && g.planning() {
		add("epochs", func() *Op {
			g.plan = append(g.plan, planStep{kind: "epochs", id: pick(g, open).ID})
			return g.planned()
		})
	}
	if len(parked) > 0 {
		add("post-parked", func() *Op { return g.postTo(pick(g, parked), domain.KindUserMsg) })
	}
	// mail one actor sent another, unread: a kill of its addressee with its
	// sender open (told), or of the sender with the addressee below it, or of
	// the addressee with its sender closed already (nobody is told)
	var told, untold []string
	for _, x := range g.m.msgs {
		to, from := g.m.agents[x.ToAgent], g.m.agents[x.FromAgent]
		if x.ProcessedAt != nil || !domain.Bounces(*x) || to == nil || from == nil || to.Status == domain.AgentClosed {
			continue
		}
		switch {
		case from.Status == domain.AgentClosed:
			untold = append(untold, to.ID)
		case strings.HasPrefix(to.Path, from.Path+"/"):
			untold = append(untold, from.ID)
		}
		if from.Status != domain.AgentClosed && !strings.HasPrefix(from.Path, to.Path+"/") {
			told = append(told, to.ID)
		}
	}
	if len(told) > 0 {
		add("kill-unread-told", func() *Op { return &Op{Kind: OpKill, Agent: pick(g, told)} })
	}
	if len(untold) > 0 {
		add("kill-unread-untold", func() *Op { return &Op{Kind: OpKill, Agent: pick(g, untold)} })
	}
	var running, closed, archived []*domain.Session
	for _, s := range g.liveSessions() {
		switch s.Status {
		case domain.SessionRunning:
			running = append(running, s)
		case domain.SessionClosed:
			closed = append(closed, s)
		case domain.SessionArchived:
			archived = append(archived, s)
		}
	}
	for _, x := range g.m.msgs {
		if s := g.m.sessions[x.SessionID]; s != nil && s.Status != domain.SessionArchived && x.ProcessedAt == nil && x.DeliverAt.After(g.now) {
			add("advance", g.advance)
			break
		}
	}
	switch {
	case len(closed) > 0:
		add("archive-import", func() *Op {
			op := &Op{Kind: OpArchive, Session: pick(g, closed).ID, Ref: g.id("art_"), Import: g.id("i")}
			g.sessions = append(g.sessions, op.Import)
			return op
		})
	case len(running) > 1 && len(running) == len(g.liveSessions())-len(archived) && g.planning():
		// none is closing or closed: one ends, closes, is archived and
		// imported, then purged (plan finish)
		var free []*domain.Session
		for _, s := range running {
			if !slices.ContainsFunc(g.plan, func(p planStep) bool { a := g.m.agents[p.id]; return a != nil && a.SessionID == s.ID }) {
				free = append(free, s)
			}
		}
		if len(free) > 0 {
			add("end", func() *Op {
				g.plan = append(g.plan, planStep{kind: "finish", id: pick(g, free).ID})
				return g.planned()
			})
		}
	}
	if len(archived) > 0 {
		add("purge", func() *Op { return &Op{Kind: OpDelete, Session: pick(g, archived).ID} })
	}
	if len(g.m.owed) > 0 {
		add("owed", func() *Op { return &Op{Kind: OpOwed, Limit: 3, Max: 1 + g.r.Intn(2)} })
	}
	if g.planning() && len(open) > 0 {
		// an entry for one participant of two: a second joins, then an
		// actor of the session speaks to one (plan whisper)
		add("join", func() *Op {
			g.plan = append(g.plan, planStep{kind: "whisper", id: pick(g, open).ID})
			return g.planned()
		})
	}
	if len(g.liveSessions()) <= maxSessions {
		// a fork is a session more the run observes on every operation it
		// observes whole: forks while the world is small
		spots := g.forkSpots()
		for _, k := range []string{SitForkMidTurn, SitForkAtTurnEnd, SitForkPastAClose, SitForkBornClosed} {
			if x, ok := spots[k]; ok {
				add(k, func() *Op { return g.forkOp(x.s, x.at) })
			}
		}
	}
}

// maxSessions bounds the live sessions a directed fork adds to.
const maxSessions = 4

func hasDue(due []domain.Message, kind domain.MessageKind) bool {
	for _, m := range due {
		if m.Kind == kind {
			return true
		}
	}
	return false
}

// ---- forks ----------------------------------------------------------------------

// spot is a session and a write's end in it.
type spot struct {
	s  string
	at int64
}

// forkSpots are, for each kind of fork (forkKinds), the newest write's end
// of the newest session a fork there would be of that kind.
func (g *Gen) forkSpots() map[string]spot {
	out := map[string]spot{}
	for _, s := range g.liveSessions() {
		ledger, _ := g.m.LedgerSince(nilCtx, s.ID, 0, 0)
		for _, e := range ledger {
			if !e.ForkPoint {
				continue
			}
			cmd := domain.ForkCmd{From: s.ID, At: e.Pos}
			for _, k := range forkKinds(g.m, &cmd) {
				out[k] = spot{s.ID, e.Pos}
			}
			if forkBornClosed(g.m, &cmd) {
				out[SitForkBornClosed] = spot{s.ID, e.Pos}
			}
		}
	}
	return out
}

// forkOp is a fork of session s at at.
func (g *Gen) forkOp(s string, at int64) *Op {
	cmd := domain.ForkCmd{From: s, At: at, NewID: g.id("f"), By: "u2", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
	for _, a := range g.agentsOf(s) {
		cmd.AgentIDs[a.ID] = a.ID + "~" + cmd.NewID
	}
	for _, b := range g.m.binds {
		if b.Session == s {
			cmd.BindingIDs[b.ID] = b.ID + "~" + cmd.NewID
		}
	}
	g.sessions = append(g.sessions, cmd.NewID)
	return &Op{Kind: OpFork, Session: s, Fork: &cmd}
}

// forkBornClosed says a fork at cmd.At is born closed: the session has an
// actor, and every one is closed as of the fork point
// (domain.ForkBornClosed).
func forkBornClosed(m *Model, cmd *domain.ForkCmd) bool {
	n := 0
	for _, a := range m.agents {
		if a.SessionID != cmd.From {
			continue
		}
		n++
		if a.ClosedPos == 0 || a.ClosedPos > cmd.At {
			return false
		}
	}
	return n > 0
}

// forkKinds are the situations of a fork at cmd.At on m's state: inside
// an actor's open turn, where every turn has ended, past an actor's close.
func forkKinds(m *Model, cmd *domain.ForkCmd) []string {
	var out []string
	mid, ended, past := false, false, false
	for _, a := range m.agents {
		if a.SessionID != cmd.From {
			continue
		}
		past = past || (a.ClosedPos > 0 && a.ClosedPos <= cmd.At)
		var newest *domain.TurnStep
		for e := int64(1); e <= a.Epoch; e++ {
			for i, st := range m.steps[skey(a.ID, e)] {
				if st.Pos <= cmd.At && (newest == nil || st.Pos > newest.Pos) {
					newest = &m.steps[skey(a.ID, e)][i]
				}
			}
		}
		switch {
		case newest == nil:
		case newest.Final:
			ended = true
		default:
			mid = true
		}
	}
	if past {
		out = append(out, SitForkPastAClose)
	}
	if mid {
		out = append(out, SitForkMidTurn)
	}
	if ended && !mid {
		out = append(out, SitForkAtTurnEnd)
	}
	return out
}

// ---- illegal classes ---------------------------------------------------------------

// RefusalShare is the share of the ordinary draw's operations that make
// an illegal class not yet refused in this run, while one has ground.
const RefusalShare = 0.9

// refusal is an operation of an illegal class (cover.go, refusals) the
// model has not yet refused in this run: the class drawn evenly among
// those the world has ground for, then one of its operations. Nil when
// every class has occurred or none has ground. It reads the model alone.
func (g *Gen) refusal() *Op {
	byClass := map[string][]*Op{}
	var classes []string
	put := func(class string, op *Op) {
		if op == nil {
			return
		}
		if len(byClass[class]) == 0 {
			classes = append(classes, class)
		}
		byClass[class] = append(byClass[class], op)
	}
	unseen := func(class string) bool { return g.m.cover[RefusedSituation(class)] == 0 }
	for _, h := range g.currents() {
		for _, class := range commitClasses {
			if unseen(class) && class != "turn-final" {
				put(class, g.commitAs(class, h.node, h.a, h.b))
			}
		}
	}
	if unseen("turn-final") {
		// a commit after the turn's final step: the node still holds the actor
		for _, node := range nodes {
			for _, id := range sortedBeliefs(g.held[node]) {
				b := g.held[node][id]
				a := g.m.agents[id]
				if a != nil && a.Epoch == b.epoch && a.Status != domain.AgentClosed && b.final {
					put("turn-final", g.commitAs("turn-final", node, a, b))
				}
			}
		}
	}
	for _, class := range []string{"release-stale", "delete-open", "archive-open", "archive-stale", "write-archived", "post-not-held", "fork-position", "caps-invalid", "join-present"} {
		if unseen(class) {
			put(class, g.refusalOf(class))
		}
	}
	if unseen("consume-not-due") && len(byClass["consume-not-due"]) == 0 {
		// the ground: a message to a held actor that is not due yet (the
		// commit that consumes it is refused, once it is there)
		if cur := g.currents(); len(cur) > 0 {
			a := pick(g, cur).a
			m := domain.Message{ID: g.id("m"), SessionID: a.SessionID, ToAgent: a.ID, Kind: domain.KindUserMsg, Payload: raw(`{"text":"later"}`), DeliverAt: g.now.Add(time.Duration(20+g.r.Intn(40)) * time.Second), CreatedAt: g.now, TraceContext: "00-t-s-01"}
			return &Op{Kind: OpPost, Agent: a.ID, Session: a.SessionID, Message: &m}
		}
	}
	if len(classes) == 0 {
		return nil
	}
	return pick(g, byClass[pick(g, classes)])
}

// refusalOf is an operation of an illegal class that is not a commit, or
// nil when the world has no ground for it. The class is what a refusal
// of it is counted by (cover.go).
func (g *Gen) refusalOf(class string) *Op {
	var running, closed, archived []*domain.Session
	for _, s := range g.liveSessions() {
		switch s.Status {
		case domain.SessionRunning:
			running = append(running, s)
		case domain.SessionClosing:
			// neither closed nor archived, and no join
		case domain.SessionClosed:
			closed = append(closed, s)
		case domain.SessionArchived:
			archived = append(archived, s)
		}
	}
	var notDone []*domain.Session // running or closing
	for _, s := range g.liveSessions() {
		if s.Status == domain.SessionRunning || s.Status == domain.SessionClosing {
			notDone = append(notDone, s)
		}
	}
	switch class {
	case "release-stale":
		for _, node := range nodes {
			for _, id := range sortedBeliefs(g.held[node]) {
				if a := g.m.agents[id]; a != nil && a.Epoch != g.held[node][id].epoch {
					return &Op{Kind: OpRelease, Node: node, Agent: id, Epoch: g.held[node][id].epoch, Illegal: class}
				}
			}
		}
	case "delete-open":
		if len(notDone) > 0 {
			return &Op{Kind: OpDelete, Session: pick(g, notDone).ID, Illegal: class}
		}
	case "archive-open":
		if len(notDone) > 0 {
			return &Op{Kind: OpArchive, Session: pick(g, notDone).ID, Ref: g.id("art_"), Illegal: class}
		}
	case "archive-stale":
		if len(closed) > 0 {
			op := &Op{Kind: OpArchive, Session: pick(g, closed).ID, Ref: g.id("art_"), Illegal: class}
			if g.p(0.5) {
				op.Stale = true
			} else {
				op.Late = true
			}
			return op
		}
	case "write-archived":
		if len(archived) > 0 {
			s := pick(g, archived)
			switch g.r.Intn(3) {
			case 0:
				m := domain.Message{ID: g.id("m"), SessionID: s.ID, ToAgent: s.EntryAgent, Kind: domain.KindUserMsg, Payload: raw(`{"text":"late"}`), DeliverAt: g.now, CreatedAt: g.now}
				return &Op{Kind: OpPost, Agent: s.EntryAgent, Session: s.ID, Message: &m, Illegal: class}
			case 1:
				return &Op{Kind: OpEnd, Session: s.ID, Illegal: class}
			default:
				cmd := domain.ForkCmd{From: s.ID, At: 1, NewID: g.id("f"), By: "u2", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
				return &Op{Kind: OpFork, Session: s.ID, Fork: &cmd, Illegal: class}
			}
		}
	case "post-not-held":
		// an actor posts to a live one of its session it does not hold
		var pairs [][2]*domain.Agent
		for _, s := range g.liveSessions() {
			for _, from := range g.agentsOf(s.ID) {
				for _, to := range g.agentsOf(s.ID) {
					if from.Status != domain.AgentClosed && to.Status != domain.AgentClosed && !domain.Holds(*from, *to) {
						pairs = append(pairs, [2]*domain.Agent{from, to})
					}
				}
			}
		}
		if len(pairs) == 0 {
			return nil
		}
		pr := pick(g, pairs)
		from, to := pr[0], pr[1]
		m := domain.Message{ID: g.id("m"), SessionID: from.SessionID, ToAgent: to.ID, FromAgent: from.ID, Kind: domain.KindPeerMsg, Payload: raw(`{}`), DeliverAt: g.now, CreatedAt: g.now}
		return &Op{Kind: OpPost, Agent: to.ID, Message: &m, Illegal: class}
	case "fork-position":
		if len(g.liveSessions()) > 0 {
			var live []*domain.Session
			for _, s := range g.liveSessions() {
				if s.Status != domain.SessionArchived {
					live = append(live, s)
				}
			}
			if len(live) == 0 {
				return nil
			}
			s := pick(g, live)
			cmd := domain.ForkCmd{From: s.ID, At: g.m.pos + 1000, NewID: g.id("f"), By: "u2", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
			for _, a := range g.agentsOf(s.ID) {
				cmd.AgentIDs[a.ID] = a.ID + "~" + cmd.NewID
			}
			for _, b := range g.m.binds {
				if b.Session == s.ID {
					cmd.BindingIDs[b.ID] = b.ID + "~" + cmd.NewID
				}
			}
			return &Op{Kind: OpFork, Session: s.ID, Fork: &cmd, Illegal: class}
		}
	case "caps-invalid":
		if len(notDone)+len(closed) > 0 {
			s := pick(g, append(slices.Clone(notDone), closed...))
			return &Op{Kind: OpCaps, Session: s.ID, Caps: []domain.Cap{{Counter: "money", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 0, Action: "boom"}}}}, Illegal: class}
		}
	case "join-present":
		var with []*domain.Session
		for _, s := range running {
			if len(domain.ParticipantsOf(*s)) > 0 {
				with = append(with, s)
			}
		}
		if len(with) > 0 {
			s := pick(g, with)
			p := domain.Participant{Role: "player", Subject: pick(g, domain.ParticipantsOf(*s)).Subject, Audience: domain.AudienceCustomer, JoinedAt: g.now}
			return &Op{Kind: OpJoin, Session: s.ID, Person: &p, Illegal: class}
		}
	}
	return nil
}
