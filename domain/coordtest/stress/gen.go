package stress

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"slices"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// t0 is when every run starts (T0).
var t0 = time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)

// T0 is when every run starts.
func T0() time.Time { return t0 }

// The world's bounds (the brief's small world): sessions open at once,
// actors per session, tree depth.
const (
	MaxOpenSessions = 2
	MaxActors       = 12
	MaxDepth        = 4
)

// nodes are the two nodes that claim and commit.
var nodes = []string{"node-a", "node-b"}

// illegalClasses are the refusals the generator attempts, each of which the
// kernel must refuse and be unchanged by.
var illegalClasses = []string{
	"stale-epoch", "step-order", "not-held", "transition", "turn-final", "dup-spawn", "subscribe-not-held",
	"bad-shape", "stale-holder", "consume-not-due", "consume-consumed", "release-stale", "delete-open",
	"post-not-held", "fork-position", "caps-invalid", "join-present", "send-before-spawn",
	"archive-open", "archive-stale", "write-archived",
}

// belief is what a node thinks it holds: the claim's epoch and the next
// step to commit.
type belief struct {
	epoch int64
	step  int
	final bool
}

// Gen is the generator of operations: a seeded PRNG over the small world,
// reading the model (read-only) to choose operations that are legal (and,
// on purpose, some that are not).
type Gen struct {
	r        *rand.Rand
	m        *Model
	now      time.Time
	n        int
	sessions []string // every session made, in order (forks, the deleted ones)
	held     map[string]map[string]*belief
	// Skip are illegal classes the generator leaves out (knownViolations).
	Skip  map[string]bool
	drain drainState
	// plan is the plans the directed operations follow (directed.go)
	plan []planStep
}

// NewGen is a generator for seed, reading m.
func NewGen(seed int64, m *Model) *Gen {
	g := &Gen{r: rand.New(rand.NewSource(seed)), m: m, now: t0, held: map[string]map[string]*belief{}}
	for _, n := range nodes {
		g.held[n] = map[string]*belief{}
	}
	return g
}

func (g *Gen) id(prefix string) string { g.n++; return fmt.Sprintf("%s%d", prefix, g.n) }

func (g *Gen) p(x float64) bool { return g.r.Float64() < x }

func pick[T any](g *Gen, xs []T) T { return xs[g.r.Intn(len(xs))] }

// Sessions is every session the generator made.
func (g *Gen) Sessions() []string { return slices.Clone(g.sessions) }

// Seen tells the generator a session exists (a replayed create or fork).
func (g *Gen) Seen(id string) {
	if !slices.Contains(g.sessions, id) {
		g.sessions = append(g.sessions, id)
	}
}

func (g *Gen) openSessions() []*domain.Session {
	var out []*domain.Session
	for _, id := range g.sessions {
		if s := g.m.sessions[id]; s != nil && s.Status == domain.SessionRunning {
			out = append(out, s)
		}
	}
	return out
}

func (g *Gen) liveSessions() []*domain.Session {
	var out []*domain.Session
	for _, id := range g.sessions {
		if s := g.m.sessions[id]; s != nil {
			out = append(out, s)
		}
	}
	return out
}

func (g *Gen) agentsOf(session string) []*domain.Agent {
	var out []*domain.Agent
	for _, a := range g.m.allAgents() {
		if a.SessionID == session {
			out = append(out, a)
		}
	}
	return out
}

func (g *Gen) anyAgent(pred func(*domain.Agent) bool) *domain.Agent {
	var out []*domain.Agent
	for _, s := range g.liveSessions() {
		for _, a := range g.agentsOf(s.ID) {
			if pred == nil || pred(a) {
				out = append(out, a)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return pick(g, out)
}

func raw(format string, args ...any) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(format, args...))
}

// Next is the next operation. The caller applies it (to the model and the
// store) and reports the model's result with Observe.
func (g *Gen) Next() Op {
	// time passes: a little each time, sometimes a lease's worth, sometimes
	// to the next timer
	switch {
	case g.p(0.04):
		g.now = g.now.Add(TTL + time.Duration(g.r.Intn(3000))*time.Millisecond)
	case g.p(0.05):
		if t, ok := g.nextTimer(); ok {
			g.now = t
		}
	case g.p(0.1):
		g.now = g.now.Add(time.Duration(1+g.r.Intn(8)) * time.Second)
	default:
		g.now = g.now.Add(time.Duration(g.r.Intn(400)) * time.Millisecond)
	}
	if len(g.openSessions()) == 0 || (len(g.openSessions()) < MaxOpenSessions && g.p(0.03)) {
		return g.create()
	}
	if op := g.atExpiry(); op != nil && g.p(0.06) {
		op.At = g.now
		return *op
	}
	// the weighting toward the situations the checks exist for (cover.go,
	// directed.go): a plan's next step, or a directed operation
	if len(g.plan) > 0 && g.p(PlanShare) {
		if op := g.planned(); op != nil {
			op.At = g.now
			return *op
		}
	}
	if g.p(Directed) {
		if op := g.directed(); op != nil {
			op.At = g.now
			return *op
		}
	}
	if g.p(RefusalShare) {
		if op := g.refusal(); op != nil {
			op.At = g.now
			return *op
		}
	}
	for {
		var op *Op
		switch w := g.r.Intn(100); {
		case w < 12:
			op = g.post()
		case w < 20:
			op = g.claim()
		case w < 26:
			op = g.claimDue()
		case w < 52:
			op = g.commit()
		case w < 58:
			op = g.illegalCommit()
		case w < 63:
			op = g.release()
		case w < 66:
			op = g.renew()
		case w < 68:
			op = g.crash()
		case w < 70:
			op = g.terminate()
		case w < 71:
			op = g.kill()
		case w < 72:
			op = g.end()
		case w < 74:
			op = &Op{Kind: OpSweep}
		case w < 76:
			op = g.delete()
		case w < 77:
			op = g.archive()
		case w < 78:
			op = g.fork()
		case w < 81:
			op = g.caps()
		case w < 86:
			op = g.participant()
		case w < 91:
			op = g.pump()
		case w < 93:
			op = g.fact()
		case w < 95:
			op = g.owed()
		case w < 96:
			op = g.advance()
		default:
			op = g.illegalOther()
		}
		if op != nil {
			op.At = g.now
			return *op
		}
	}
}

// atExpiry is a claim by another node at the edge of a held lease: just
// before it runs out, at the instant it does, or just after (the lease is
// live while its expiry is after now).
func (g *Gen) atExpiry() *Op {
	var held []*domain.Agent
	for _, a := range g.m.allAgents() {
		if a.LeaseHolder != "" && a.LeaseExpiresAt != nil && a.LeaseExpiresAt.After(g.now) && a.Status != domain.AgentClosed {
			held = append(held, a)
		}
	}
	if len(held) == 0 {
		return nil
	}
	a := pick(g, held)
	g.now = a.LeaseExpiresAt.Add(pick(g, []time.Duration{-500 * time.Millisecond, -time.Millisecond, 0, 0, time.Millisecond}))
	other := nodes[0]
	if a.LeaseHolder == other {
		other = nodes[1]
	}
	if g.p(0.5) {
		return &Op{Kind: OpClaim, Node: other, Agent: a.ID}
	}
	return &Op{Kind: OpClaimDue, Node: other}
}

func (g *Gen) nextTimer() (time.Time, bool) {
	var best time.Time
	for _, x := range g.m.msgs {
		if x.ProcessedAt == nil && x.DeliverAt.After(g.now) && (best.IsZero() || x.DeliverAt.Before(best)) {
			best = x.DeliverAt
		}
	}
	return best, !best.IsZero()
}

// ---- sessions --------------------------------------------------------------------

func (g *Gen) create() Op {
	sid := g.id("s")
	r1, r2 := g.id("r"), g.id("r")
	part := pick(g, []string{"", "x", "y"})
	release, seed := 1+g.r.Intn(2), g.r.Intn(100)
	params := raw(`{"seed":%d}`, seed)
	if seed%4 != 0 {
		// three apps in four use two resource modules: their ends owe
		// lifecycle calls
		params = raw(`{"seed":%d,"uses":{"notes":{},"memory":{"k":1}}}`, seed)
	}
	s := domain.Session{ID: sid, EntryAgent: r1, Status: domain.SessionRunning, CreatedAt: g.now,
		Definition:   domain.Definition{App: App, Release: fmt.Sprintf("%d.0.0", release), Revision: release, Partition: part, Build: "b1", Params: params},
		Labels:       map[string]string{"phase": pick(g, []string{"a", "b"})},
		Grants:       []domain.Grant{{Principal: domain.Principal{Kind: domain.PrincipalSubject, Value: "u1"}, Actions: []domain.Action{domain.ActionPost}}},
		Participants: []domain.Participant{{ID: "p1", Role: "player", Subject: "u1", Audience: domain.AudienceCustomer, JoinedAt: g.now}},
	}
	if g.p(0.5) {
		s.Caps = []domain.Cap{{Counter: "money", Scope: domain.CapSession, Thresholds: []domain.Threshold{{At: 150, Action: domain.CapNotify}, {At: 400, Action: domain.CapStop}}}}
	}
	root := func(id, def string) domain.Agent {
		a := domain.Agent{ID: id, SessionID: sid, DefinitionURN: App + ":" + def + ":1", Status: domain.AgentInitializing, State: raw(`{}`),
			MaxLifetimeAt: g.now.Add(time.Duration(2+g.r.Intn(10)) * time.Minute), CreatedAt: g.now}
		if g.p(0.3) {
			a.Caps = []domain.Cap{{Counter: "tokens", Scope: domain.CapSubtree, Thresholds: []domain.Threshold{{At: 300, Action: domain.CapNotify}, {At: 600, Action: domain.CapStop}}}}
		}
		return a
	}
	roots := []domain.Agent{root(r1, "front"), root(r2, "watch")}
	// the bundle's peer edges (model.md §2.1): a root may hold another
	// root's address, granted at creation; its sends across go through the
	// granted-address path below (domain.Holds is the model's rule too)
	if g.p(0.5) {
		roots[1].Granted = []domain.Address{domain.Address(r1)}
	}
	if g.p(0.3) {
		roots[0].Granted = []domain.Address{domain.Address(r2)}
	}
	boots := []domain.Message{
		{ID: g.id("boot"), SessionID: sid, ToAgent: r1, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: g.now, CreatedAt: g.now},
		{ID: g.id("boot"), SessionID: sid, ToAgent: r2, Kind: domain.KindBoot, Payload: raw(`{}`), DeliverAt: g.now, CreatedAt: g.now},
	}
	binds := []domain.Binding{
		// the entry root hears who joins and leaves
		{ID: g.id("b"), Source: domain.BindingSource{Kind: domain.BindSession}, Types: domain.SessionFactTypes(), Target: domain.BindingTarget{Actor: r1}, Made: domain.MadeByDefinition, StartNow: true},
		// the watcher hears the whole of the entry root's tree (a wiretap)
		{ID: g.id("b"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: r1, Descendants: true}, Types: []string{"reply", "note", string(domain.KindChildEvent), domain.TypeCapReached}, Target: domain.BindingTarget{Actor: r2}, Made: domain.MadeByDefinition},
		// and every other root's
		{ID: g.id("b"), Source: domain.BindingSource{Kind: domain.BindForest, Actor: r2}, Types: []string{"report"}, Target: domain.BindingTarget{Actor: r2}, Made: domain.MadeByDefinition, StartNow: true},
	}
	g.sessions = append(g.sessions, sid)
	return Op{Kind: OpCreate, At: g.now, Create: &Create{Session: s, Roots: roots, Boots: boots, Bindings: binds}}
}

func (g *Gen) end() *Op {
	ss := g.openSessions()
	if len(ss) == 0 {
		return nil
	}
	return &Op{Kind: OpEnd, Session: pick(g, ss).ID}
}

func (g *Gen) delete() *Op {
	var closed []string
	for _, s := range g.liveSessions() {
		if s.Status == domain.SessionClosed || s.Status == domain.SessionArchived {
			closed = append(closed, s.ID)
		}
	}
	if len(closed) > 0 && g.p(0.8) {
		return &Op{Kind: OpDelete, Session: pick(g, closed)}
	}
	ss := g.liveSessions()
	if len(ss) == 0 {
		return nil
	}
	s := pick(g, ss)
	op := &Op{Kind: OpDelete, Session: s.ID}
	if s.Status != domain.SessionClosed && s.Status != domain.SessionArchived {
		op.Illegal = "delete-open"
	}
	return op
}

// archive archives a closed session (a purge is a delete of an archived
// one), and sometimes tries one that is open, or archives at a head a late
// write moved.
func (g *Gen) archive() *Op {
	var closed, other []string
	for _, s := range g.liveSessions() {
		if s.Status == domain.SessionClosed {
			closed = append(closed, s.ID)
		} else {
			other = append(other, s.ID)
		}
	}
	op := &Op{Kind: OpArchive, Ref: g.id("art_")}
	switch {
	case len(closed) > 0 && g.p(0.8):
		op.Session = pick(g, closed)
		switch {
		case g.p(0.15):
			op.Stale, op.Illegal = true, "archive-stale"
		case g.p(0.15):
			op.Late, op.Illegal = true, "archive-stale"
		case g.p(0.15):
			// then imported as a session of its own (born closed: an
			// archive's actors are)
			op.Import = g.id("i")
			g.sessions = append(g.sessions, op.Import)
		}
	case len(other) > 0:
		op.Session = pick(g, other)
		if s := g.m.sessions[op.Session]; s.Status != domain.SessionArchived {
			op.Illegal = "archive-open"
		}
	default:
		return nil
	}
	return op
}

// advance moves a session's clock forward (Sessions.AdvanceClock), most
// often one with a message due later, past it.
func (g *Gen) advance() *Op {
	var pending, other []string
	for _, s := range g.liveSessions() {
		if s.Status == domain.SessionArchived {
			continue
		}
		waits := false
		for _, x := range g.m.msgs {
			if x.SessionID == s.ID && x.ProcessedAt == nil && x.DeliverAt.After(g.now) {
				waits = true
				break
			}
		}
		if waits {
			pending = append(pending, s.ID)
		} else {
			other = append(other, s.ID)
		}
	}
	op := &Op{Kind: OpAdvance, By: time.Duration(1+g.r.Intn(30000)) * time.Millisecond}
	switch {
	case len(pending) > 0 && g.p(0.85):
		op.Session = pick(g, pending)
	case len(other) > 0:
		op.Session = pick(g, other)
	case len(pending) > 0:
		op.Session = pick(g, pending)
	default:
		return nil
	}
	return op
}

// owed is the module host's delivery: the owed lifecycle calls of one
// session (sometimes one deleted long ago) or of every one, a few
// acknowledged, the first sometimes twice.
func (g *Gen) owed() *Op {
	op := &Op{Kind: OpOwed, Limit: pick(g, []int{0, 1, 3}), Max: g.r.Intn(3), Again: g.p(0.3)}
	if g.p(0.5) && len(g.sessions) > 0 {
		op.Session = pick(g, g.sessions)
	}
	return op
}

func (g *Gen) fork() *Op {
	ss := g.liveSessions()
	if len(ss) == 0 {
		return nil
	}
	s := pick(g, ss)
	ledger, _ := g.m.LedgerSince(nilCtx, s.ID, 0, 0)
	if len(ledger) == 0 {
		return nil
	}
	// a fork is taken at a write's end (an entry the ledger read marks);
	// sometimes, illegally, inside a write or past the ledger
	var ends, inside []int64
	for _, e := range ledger {
		if e.ForkPoint {
			ends = append(ends, e.Pos)
		} else {
			inside = append(inside, e.Pos)
		}
	}
	cmd := domain.ForkCmd{From: s.ID, NewID: g.id("f"), By: "u2", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
	op := &Op{Kind: OpFork, Session: s.ID, Fork: &cmd}
	switch {
	case g.p(0.03) || len(ends) == 0:
		cmd.At = g.m.pos + 1000
		op.Illegal = "fork-position"
	case g.p(0.15) && len(inside) > 0:
		cmd.At = pick(g, inside)
		op.Illegal = "fork-position"
	default:
		cmd.At = pick(g, ends)
	}
	for _, a := range g.agentsOf(s.ID) {
		cmd.AgentIDs[a.ID] = a.ID + "~" + cmd.NewID
	}
	for _, b := range g.m.binds {
		if b.Session == s.ID {
			cmd.BindingIDs[b.ID] = b.ID + "~" + cmd.NewID
		}
	}
	if op.Illegal == "" {
		g.sessions = append(g.sessions, cmd.NewID)
	}
	return op
}

func (g *Gen) caps() *Op {
	s := pick(g, append(g.liveSessions(), nil))
	if s == nil {
		return nil
	}
	if g.p(0.4) {
		at := int64(50 + g.r.Intn(600))
		return &Op{Kind: OpCaps, Session: s.ID, Caps: []domain.Cap{{Counter: "money", Scope: domain.CapSession,
			Thresholds: []domain.Threshold{{At: at, Action: pick(g, []domain.CapAction{domain.CapNotify, domain.CapStop, domain.CapRefuse})}}}}}
	}
	as := g.agentsOf(s.ID)
	if len(as) == 0 { // an archived session: its caps, refused
		return &Op{Kind: OpCaps, Session: s.ID}
	}
	a := pick(g, as)
	var caps []domain.Cap
	if g.p(0.8) {
		caps = []domain.Cap{{Counter: pick(g, []string{"money", "tokens"}), Scope: pick(g, []domain.CapScope{domain.CapActor, domain.CapSubtree}),
			Thresholds: []domain.Threshold{{At: int64(20 + g.r.Intn(300)), Action: pick(g, []domain.CapAction{domain.CapNotify, domain.CapStop, domain.CapRefuse})}}}}
	}
	return &Op{Kind: OpCaps, Session: s.ID, Agent: a.ID, Caps: caps}
}

func (g *Gen) participant() *Op {
	ss := g.liveSessions()
	if len(ss) == 0 {
		return nil
	}
	s := pick(g, ss)
	present := domain.ParticipantsOf(*s)
	switch {
	case g.p(0.45):
		subj := pick(g, []string{"u1", "u2", "u3", "anon-" + g.id("x")})
		p := domain.Participant{Role: pick(g, []string{"player", "gm"}), Subject: subj, Audience: domain.AudienceCustomer, Scopes: g.scopes(), JoinedAt: g.now}
		if subj[0] == 'a' {
			p.Audience = domain.AudienceAnonymous
		}
		return &Op{Kind: OpJoin, Session: s.ID, Person: &p, Max: pick(g, []int{0, 2, 3})}
	case g.p(0.6) && len(s.Participants) > 0:
		p := pick(g, s.Participants)
		return &Op{Kind: OpLeave, Session: s.ID, Person: &domain.Participant{ID: p.ID}}
	case len(present) > 0:
		p := pick(g, present)
		// the same subject is a scopes refresh (a write when the set
		// differs, no event); another is an identify
		return &Op{Kind: OpIdentify, Session: s.ID, Person: &domain.Participant{ID: p.ID, Subject: pick(g, []string{"u4", "u5", p.Subject}), Audience: domain.AudienceCustomer, Scopes: g.scopes()}}
	}
	return nil
}

// scopes is a participant's scopes as a join or a post might carry them:
// none, one, or a set out of order with a repeat (the store normalizes).
func (g *Gen) scopes() []string {
	return pick(g, [][]string{nil, {"sessions:write"}, {"settings:write", "admin:read", "settings:write"}})
}

func (g *Gen) pump() *Op {
	ss := g.liveSessions()
	if len(ss) == 0 {
		return nil
	}
	return &Op{Kind: OpPump, Session: pick(g, ss).ID, Limit: g.r.Intn(4)}
}

func (g *Gen) fact() *Op {
	ss := g.liveSessions()
	if len(ss) == 0 {
		return nil
	}
	s := pick(g, ss)
	ev := domain.LedgerEvent{Kind: pick(g, []string{"module_failed", "note", "report"}), Payload: raw(`{"k":%d}`, g.r.Intn(9))}
	// in any actor's name, a closed one's too (a module's failed lifecycle
	// call): a fork reads a close by its position, not by what follows it
	as := g.agentsOf(s.ID)
	if len(as) > 0 && g.p(0.7) {
		ev.AgentID = pick(g, as).ID
	}
	return &Op{Kind: OpFact, Session: s.ID, Events: []domain.LedgerEvent{ev}}
}

// ---- messages and claims ---------------------------------------------------------

func (g *Gen) post() *Op {
	a := g.anyAgent(func(a *domain.Agent) bool { return a.Status != domain.AgentClosed })
	if a == nil {
		return nil
	}
	kind := pick(g, []domain.MessageKind{domain.KindUserMsg, domain.KindUserMsg, domain.KindClientEvent})
	if a.Status == domain.AgentParked && g.p(0.5) {
		kind = domain.KindUnpark
	}
	at := g.now
	if g.p(0.2) {
		at = g.now.Add(time.Duration(1+g.r.Intn(20)) * time.Second)
	}
	m := domain.Message{ID: g.id("m"), SessionID: a.SessionID, ToAgent: a.ID, Kind: kind, Payload: raw(`{"text":"t%d"}`, g.n), DeliverAt: at, CreatedAt: g.now, TraceContext: "00-t-s-01"}
	return &Op{Kind: OpPost, Agent: a.ID, Session: a.SessionID, Message: &m}
}

func (g *Gen) claim() *Op {
	a := g.anyAgent(nil)
	if a == nil {
		return nil
	}
	return &Op{Kind: OpClaim, Node: pick(g, nodes), Agent: a.ID}
}

func (g *Gen) claimDue() *Op {
	limit := pick(g, []int{0, 1, 2, 5})
	return &Op{Kind: OpClaimDue, Node: pick(g, nodes), Limit: limit}
}

func (g *Gen) release() *Op {
	node := pick(g, nodes)
	ids := sortedBeliefs(g.held[node])
	if len(ids) == 0 {
		return nil
	}
	id := pick(g, ids)
	b := g.held[node][id]
	op := &Op{Kind: OpRelease, Node: node, Agent: id, Epoch: b.epoch}
	if a := g.m.agents[id]; a != nil && a.Epoch != b.epoch {
		op.Illegal = "release-stale"
	}
	return op
}

func sortedBeliefs(m map[string]*belief) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (g *Gen) renew() *Op {
	node := pick(g, nodes)
	ids := sortedBeliefs(g.held[node])
	if len(ids) == 0 {
		return nil
	}
	return &Op{Kind: OpRenew, Node: node, Agents: ids}
}

func (g *Gen) crash() *Op {
	node := pick(g, nodes)
	if len(g.held[node]) == 0 {
		return nil
	}
	return &Op{Kind: OpCrash, Node: node}
}

func (g *Gen) terminate() *Op {
	a := g.anyAgent(nil)
	if a == nil {
		return nil
	}
	return &Op{Kind: OpTerminate, Agent: a.ID}
}

func (g *Gen) kill() *Op {
	a := g.anyAgent(nil)
	if a == nil {
		return nil
	}
	return &Op{Kind: OpKill, Agent: a.ID}
}

// ---- commits ---------------------------------------------------------------------

// holder is a node and an agent it believes it holds, and the belief.
func (g *Gen) holder(stale bool) (string, *domain.Agent, *belief) {
	type h struct {
		node string
		id   string
	}
	var hs []h
	for _, node := range nodes {
		for _, id := range sortedBeliefs(g.held[node]) {
			b := g.held[node][id]
			a := g.m.agents[id]
			if a == nil {
				continue
			}
			current := a.Epoch == b.epoch && a.Status != domain.AgentClosed
			if current == stale {
				continue
			}
			hs = append(hs, h{node, id})
		}
	}
	if len(hs) == 0 {
		return "", nil, nil
	}
	x := pick(g, hs)
	return x.node, g.m.agents[x.id], g.held[x.node][x.id]
}

func (g *Gen) commit() *Op {
	node, a, b := g.holder(false)
	if a == nil {
		return g.claimDue()
	}
	if b.final {
		// a new turn: the runtime claims again (a held agent may be reclaimed by its holder)
		return &Op{Kind: OpClaim, Node: node, Agent: a.ID}
	}
	out := domain.Step{}
	if a.Status == domain.AgentParked {
		st, ok := g.parkedStep(a, b)
		if !ok {
			// the park holds it: the runtime runs nothing and releases
			return &Op{Kind: OpRelease, Node: node, Agent: a.ID, Epoch: b.epoch}
		}
		out = st
	} else {
		out = g.step(a, b)
	}
	c := domain.StepCommit{AgentID: a.ID, Epoch: b.epoch, Step: b.step, Node: node, Out: out}
	return &Op{Kind: OpCommit, Node: node, Agent: a.ID, Commit: &c}
}

// liveChildren says a has a child neither closing nor closed.
func (g *Gen) liveChildren(a *domain.Agent) bool {
	for _, k := range g.children(a) {
		if k.Status.Live() {
			return true
		}
	}
	return false
}

// parkedChild says a has a parked child.
func (g *Gen) parkedChild(a *domain.Agent) bool {
	for _, k := range g.children(a) {
		if k.Status == domain.AgentParked {
			return true
		}
	}
	return false
}

// liveBelow says a has a live descendant.
func (g *Gen) liveBelow(a *domain.Agent) bool {
	for _, d := range g.m.subtree(a) {
		if d != a && d.Status.Live() {
			return true
		}
	}
	return false
}

func (g *Gen) holds(a *domain.Agent, id string) bool {
	t := g.m.agents[id]
	return t != nil && domain.Holds(*a, *t)
}

func (g *Gen) children(a *domain.Agent) []*domain.Agent {
	var out []*domain.Agent
	for _, x := range g.agentsOf(a.SessionID) {
		if x.ParentID == a.ID {
			out = append(out, x)
		}
	}
	return out
}

// step is a random legal step of a.
func (g *Gen) step(a *domain.Agent, b *belief) domain.Step {
	st := domain.Step{Recorded: raw(`[{"r":%d}]`, g.r.Intn(1000))}
	due := g.m.due(a.ID, g.now)
	for _, m := range due {
		if b.step == 1 || g.p(0.5) {
			st.Consumed = append(st.Consumed, m.Seq)
		}
	}
	consumedKinds := map[domain.MessageKind]bool{}
	for _, m := range due {
		if slices.Contains(st.Consumed, m.Seq) {
			consumedKinds[m.Kind] = true
		}
	}
	switch a.Status {
	case domain.AgentInitializing:
		if g.p(0.8) {
			st.Status = domain.AgentRunning
		}
	case domain.AgentRunning:
		switch {
		case g.p(0.03):
			st.Status = domain.AgentClosing
		case g.p(0.03):
			st.Status = domain.AgentParked
		}
	case domain.AgentClosing:
		if g.p(0.6) {
			st.Status, st.Done = domain.AgentClosed, true
		}
	}
	if st.Status != domain.AgentClosed {
		for n := g.r.Intn(4); n > 0; n-- {
			if s, ok := g.send(a, &st); ok {
				st.Send = append(st.Send, s)
			}
		}
		if g.p(0.08) {
			if bd, ok := g.subscribe(a, st.Send); ok {
				st.Subscribe = append(st.Subscribe, bd)
			}
		}
	}
	// a withdrawal (Step.Withdraw), chosen by the id counter, not a draw,
	// so the generator's draws stay as they were: its oldest pending timer,
	// and now and then an id nobody sent
	if st.Status != domain.AgentClosed && g.n%5 == 0 {
		for _, x := range g.m.msgs {
			if x.ToAgent == a.ID && x.FromAgent == a.ID && x.ProcessedAt == nil && x.DeliverAt.After(g.now) && !isCallTimer(x) {
				st.Withdraw = append(st.Withdraw, x.ID)
				break
			}
		}
		if g.n%10 == 0 {
			st.Withdraw = append(st.Withdraw, "nobody-sent-this")
		}
	}
	if g.p(0.15) {
		st.Labels = map[string]string{"phase": pick(g, []string{"a", "b", "c"})}
	}
	if g.p(0.5) {
		st.Meter = domain.Meter{"money": int64(1 + g.r.Intn(40))}
		if g.p(0.5) {
			st.Meter["tokens"] = int64(1 + g.r.Intn(120))
		}
	}
	if g.p(0.7) {
		st.State = raw(`{"n":%d}`, g.r.Intn(100))
	}
	if g.p(0.3) {
		st.Projection = raw(`{"status":"s%d"}`, g.r.Intn(5))
	}
	if g.p(0.2) {
		st.Notes = []domain.Note{{Type: "loop.note", Body: raw(`{"i":%d}`, g.r.Intn(9))}}
	}
	if !st.Done {
		st.Done = g.p(0.5)
	}
	// A turn that has taken a closing actor's terminate ends only by
	// closing it, as the runtime's do (a running turn never merges one; the
	// claim it brings closes): ended otherwise, nothing would claim the
	// actor again.
	if a.Status == domain.AgentClosing && st.Status != domain.AgentClosed && !terminateLeft(due, st.Consumed) {
		st.Done = false
	}
	// a step that takes what settles a held call clears it, withdraws its
	// timer and says it is settled; one that does not leaves the record
	g.settle(a, &st)
	return st
}

// terminateLeft says a terminate among due is not in consumed.
func terminateLeft(due []domain.Message, consumed []int64) bool {
	for _, m := range due {
		if m.Kind == domain.KindTerminate && !slices.Contains(consumed, m.Seq) {
			return true
		}
	}
	return false
}

func (g *Gen) send(a *domain.Agent, st *domain.Step) (domain.Send, bool) {
	kids := g.children(a)
	for _, s := range st.Send {
		if s.Spawn != nil {
			kids = append(kids, &domain.Agent{ID: string(s.To), ParentID: a.ID, SessionID: a.SessionID})
		}
	}
	switch w := g.r.Intn(100); {
	case w < 12: // a timer
		return domain.Send{To: domain.Address(a.ID), Type: string(domain.KindWake), Body: raw(`{"kind":"t"}`), At: g.now.Add(time.Duration(1+g.r.Intn(20)) * time.Second)}, true
	case w < 18 && a.ParentID != "":
		return domain.Send{To: domain.Address(a.ParentID), Type: string(domain.KindPeerMsg), Body: raw(`{"up":1}`)}, true
	case w < 27 && len(kids) > 0:
		k := pick(g, kids)
		s := domain.Send{To: domain.Address(k.ID), Type: string(domain.KindPeerMsg), Body: raw(`{"down":1}`)}
		if g.n%4 == 0 {
			// due later: a child that closes first bounces it at its close
			// (domain.Bounces). Chosen by the id counter, not a draw, so
			// the generator's draws stay as they were.
			s.At = g.now.Add(time.Duration(5+g.n%20) * time.Second)
		}
		if len(kids) > 1 && g.p(0.3) {
			for _, other := range kids {
				if other.ID != k.ID && len(s.Grant) < 2 && g.p(0.7) {
					s.Grant = append(s.Grant, domain.Address(other.ID))
				}
			}
		}
		return s, true
	case w < 30 && len(a.Granted) > 0:
		to := pick(g, a.Granted)
		if g.holds(a, string(to)) {
			return domain.Send{To: to, Type: string(domain.KindPeerMsg), Body: raw(`{"side":1}`)}, true
		}
	case w < 48:
		s := domain.Send{To: domain.ToOutside, Type: pick(g, []string{"reply", "note", "report", string(domain.KindChildReport)}), Body: raw(`{"say":%d}`, g.r.Intn(99))}
		s.For = pick(g, []domain.EntryFor{domain.ForAll, domain.ForAll, domain.ForParticipant("p1"), domain.ForParticipant("p2"), domain.ForRole("gm"), domain.ForNone})
		return s, true
	case w < 58:
		return domain.Send{To: domain.ToNoOne, Type: pick(g, []string{"note", "status", "report"}), Body: raw(`{"fact":%d}`, g.r.Intn(99))}, true
	case w < 85:
		return g.spawn(a, st)
	case w < 95 && len(kids) > 0:
		// a child with children of its own when there is one: the kernel
		// closes the whole subtree
		var deep []*domain.Agent
		for _, k := range kids {
			if len(g.children(k)) > 0 {
				deep = append(deep, k)
			}
		}
		if len(deep) > 0 {
			return domain.TerminateSend(pick(g, deep).ID), true
		}
		return domain.TerminateSend(pick(g, kids).ID), true
	}
	return domain.Send{}, false
}

func (g *Gen) spawn(a *domain.Agent, st *domain.Step) (domain.Send, bool) {
	n := len(g.agentsOf(a.SessionID))
	for _, s := range st.Send {
		if s.Spawn != nil {
			n++
		}
	}
	// a closing actor may spawn too (a turn its terminate overtook): the
	// child is born closing
	if n >= MaxActors || domain.DepthOf(a.Path) >= MaxDepth {
		return domain.Send{}, false
	}
	id := g.id("a")
	child := domain.Agent{ID: id, DefinitionURN: App + ":kid:1", State: raw(`{}`), CreatedAt: g.now,
		MaxLifetimeAt: g.now.Add(time.Duration(30+g.r.Intn(300)) * time.Second)}
	if g.n%3 == 0 {
		// an exposed child (it carries the http module): the stream of
		// its root carries its emits. Chosen by the id counter, not a
		// draw, so the generator's draws stay as they were.
		child.Modules = map[string]json.RawMessage{domain.ModuleHTTP: raw(`{}`)}
	}
	if g.p(0.4) {
		child.Idle = domain.Duration(time.Duration(20+g.r.Intn(60)) * time.Second)
	}
	if g.p(0.4) {
		child.Caps = []domain.Cap{{Counter: pick(g, []string{"money", "tokens"}), Scope: pick(g, []domain.CapScope{domain.CapActor, domain.CapSubtree}),
			Thresholds: []domain.Threshold{{At: int64(20 + g.r.Intn(80)), Action: domain.CapNotify}, {At: int64(100 + g.r.Intn(150)), Action: domain.CapStop}}}}
	}
	boot := domain.Message{ID: g.id("boot"), SessionID: a.SessionID, ToAgent: id, FromAgent: a.ID, Kind: domain.KindBoot, Payload: raw(`{"task":%d}`, g.n), DeliverAt: g.now, CreatedAt: g.now}
	var binds []domain.Binding
	if g.p(0.2) {
		binds = append(binds, domain.Binding{ID: g.id("b"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: a.ID}, Types: []string{"note"}, Made: domain.MadeBySpawn})
	}
	s := domain.SpawnSend(child, boot, binds...)
	if g.p(0.3) {
		s.Spawn.Report = []string{"reply", string(domain.KindChildReport), string(domain.KindChildEvent)}
	}
	if kids := g.children(a); len(kids) > 0 && g.p(0.25) {
		s.Grant = []domain.Address{domain.Address(pick(g, kids).ID)}
	}
	return s, true
}

func (g *Gen) subscribe(a *domain.Agent, sends []domain.Send) (domain.Binding, bool) {
	var srcs []string
	if a.ParentID != "" {
		srcs = append(srcs, a.ParentID)
	}
	for _, k := range g.children(a) {
		srcs = append(srcs, k.ID)
	}
	for _, s := range sends {
		if s.Spawn != nil {
			srcs = append(srcs, string(s.To))
		}
	}
	if len(srcs) == 0 {
		return domain.Binding{}, false
	}
	b := domain.Binding{ID: g.id("b"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: pick(g, srcs), Descendants: g.p(0.5)},
		Target: domain.BindingTarget{Actor: a.ID}, Made: domain.MadeByBehavior, StartNow: g.p(0.5)}
	if g.p(0.6) {
		b.Types = []string{pick(g, []string{"reply", "note", "report"})}
	}
	return b, true
}

// illegalCommit is a commit the kernel must refuse.
func (g *Gen) illegalCommit() *Op {
	if node, a, b := g.holder(true); a != nil && g.p(0.3) && !g.Skip["stale-holder"] {
		c := domain.StepCommit{AgentID: a.ID, Epoch: b.epoch, Step: b.step, Node: node, Out: domain.Step{Recorded: raw(`[{"late":1}]`), State: raw(`{"late":1}`), Done: true}}
		return &Op{Kind: OpCommit, Node: node, Agent: a.ID, Commit: &c, Illegal: "stale-holder"}
	}
	node, a, b := g.holder(false)
	if a == nil {
		return nil
	}
	return g.commitAs(pick(g, commitClasses), node, a, b)
}

// commitClasses are the illegal classes of a commit (commitAs).
var commitClasses = []string{"stale-epoch", "step-order", "not-held", "transition", "turn-final", "dup-spawn", "subscribe-not-held", "bad-shape", "consume-not-due", "consume-consumed", "send-before-spawn"}

// commitAs is a commit of a, which node believes it holds at b, made as
// the illegal class, or nil when the world has no ground for the class.
func (g *Gen) commitAs(class, node string, a *domain.Agent, b *belief) *Op {
	c := domain.StepCommit{AgentID: a.ID, Epoch: b.epoch, Step: b.step, Node: node, Out: domain.Step{Recorded: raw(`[{"bad":1}]`), State: raw(`{"bad":1}`), Meter: domain.Meter{"money": 5}}}
	op := &Op{Kind: OpCommit, Node: node, Agent: a.ID, Commit: &c}
	switch class {
	case "stale-epoch":
		if b.epoch < 2 {
			return nil
		}
		c.Epoch = b.epoch - 1
		op.Illegal = class
	case "step-order":
		c.Step = b.step + 1 + g.r.Intn(2)
		op.Illegal = class
	case "not-held":
		t := g.anyAgent(func(x *domain.Agent) bool { return !domain.Holds(*a, *x) })
		if t == nil {
			return nil
		}
		c.Out.Send = []domain.Send{{To: domain.ToOutside, Type: "reply"}, {To: domain.Address(t.ID), Type: string(domain.KindPeerMsg), Body: raw(`{}`)}}
		op.Illegal = class
	case "transition":
		bad := map[domain.AgentStatus]domain.AgentStatus{domain.AgentInitializing: domain.AgentClosed, domain.AgentRunning: domain.AgentInitializing,
			domain.AgentParked: domain.AgentClosed, domain.AgentClosing: domain.AgentInitializing} // closing absorbs a running (domain.TerminateOvertakes)
		c.Out.Status = bad[a.Status]
		op.Illegal = class
	case "turn-final":
		if !b.final {
			return nil
		}
		op.Illegal = class
	case "dup-spawn":
		other := g.anyAgent(nil)
		child := domain.Agent{ID: other.ID, DefinitionURN: App + ":kid:1", CreatedAt: g.now, MaxLifetimeAt: g.now.Add(time.Hour)}
		c.Out.Send = []domain.Send{domain.SpawnSend(child, domain.Message{ID: g.id("boot"), Kind: domain.KindBoot, Payload: raw(`{}`)})}
		op.Illegal = class
	case "subscribe-not-held":
		t := g.anyAgent(func(x *domain.Agent) bool { return x.SessionID == a.SessionID && !domain.Holds(*a, *x) })
		if t == nil {
			return nil
		}
		c.Out.Subscribe = []domain.Binding{{ID: g.id("b"), Source: domain.BindingSource{Kind: domain.BindActor, Actor: t.ID}, Target: domain.BindingTarget{Actor: a.ID}, Made: domain.MadeByBehavior}}
		op.Illegal = class
	case "bad-shape":
		c.Out.Send = []domain.Send{{To: domain.ToOutside, Type: ""}}
		op.Illegal = class
	case "send-before-spawn":
		// a send to a child ahead of the send that spawns it: refused
		// whole, by its shape (domain.CheckSpawnOrder)
		sp, ok := g.spawn(a, &c.Out)
		if !ok {
			return nil
		}
		msg := domain.Send{To: sp.To, Type: pick(g, []string{string(domain.KindPeerMsg), string(domain.KindTerminate)}), Body: raw(`{"early":1}`)}
		c.Out.Send = []domain.Send{{To: domain.ToOutside, Type: "note", Body: raw(`{}`)}, msg, sp}
		op.Illegal = class
	case "consume-not-due":
		var seq int64
		for _, x := range g.m.msgs {
			if x.ToAgent == a.ID && x.ProcessedAt == nil && x.DeliverAt.After(g.now) {
				seq = x.Seq
			}
		}
		if seq == 0 || g.Skip[class] {
			return nil
		}
		c.Out.Consumed = []int64{seq}
		op.Illegal = class
	case "consume-consumed":
		var seq int64
		for _, x := range g.m.msgs {
			if x.ProcessedAt != nil {
				seq = x.Seq
			}
		}
		if seq == 0 || g.Skip[class] {
			return nil
		}
		c.Out.Consumed = []int64{seq}
		op.Illegal = class
	}
	return op
}

func (g *Gen) illegalOther() *Op {
	var archived []*domain.Session
	for _, s := range g.liveSessions() {
		if s.Status == domain.SessionArchived {
			archived = append(archived, s)
		}
	}
	if len(archived) > 0 && g.p(0.3) {
		// a write to an archived session: refused
		s := pick(g, archived)
		switch g.r.Intn(3) {
		case 0:
			m := domain.Message{ID: g.id("m"), SessionID: s.ID, ToAgent: s.EntryAgent, Kind: domain.KindUserMsg, Payload: raw(`{"text":"late"}`), DeliverAt: g.now, CreatedAt: g.now}
			return &Op{Kind: OpPost, Agent: s.EntryAgent, Session: s.ID, Message: &m, Illegal: "write-archived"}
		case 1:
			return &Op{Kind: OpEnd, Session: s.ID, Illegal: "write-archived"}
		default:
			cmd := domain.ForkCmd{From: s.ID, At: 1, NewID: g.id("f"), By: "u2", AgentIDs: map[string]string{}, BindingIDs: map[string]string{}}
			return &Op{Kind: OpFork, Session: s.ID, Fork: &cmd, Illegal: "write-archived"}
		}
	}
	switch g.r.Intn(4) {
	case 0: // an actor posts to an address it does not hold
		from := g.anyAgent(nil)
		if from == nil {
			return nil
		}
		to := g.anyAgent(func(x *domain.Agent) bool { return x.SessionID == from.SessionID && !domain.Holds(*from, *x) })
		if to == nil {
			return nil
		}
		m := domain.Message{ID: g.id("m"), SessionID: from.SessionID, ToAgent: to.ID, FromAgent: from.ID, Kind: domain.KindPeerMsg, Payload: raw(`{}`), DeliverAt: g.now, CreatedAt: g.now}
		return &Op{Kind: OpPost, Agent: to.ID, Message: &m, Illegal: "post-not-held"}
	case 1:
		ss := g.liveSessions()
		if len(ss) == 0 {
			return nil
		}
		return &Op{Kind: OpCaps, Session: pick(g, ss).ID, Caps: []domain.Cap{{Counter: "money", Scope: domain.CapActor, Thresholds: []domain.Threshold{{At: 0, Action: "boom"}}}}, Illegal: "caps-invalid"}
	case 2:
		ss := g.liveSessions()
		if len(ss) == 0 {
			return nil
		}
		s := pick(g, ss)
		present := domain.ParticipantsOf(*s)
		if len(present) == 0 {
			return nil
		}
		p := domain.Participant{Role: "player", Subject: pick(g, present).Subject, Audience: domain.AudienceCustomer, JoinedAt: g.now}
		return &Op{Kind: OpJoin, Session: s.ID, Person: &p, Illegal: "join-present"}
	default:
		return g.illegalCommit()
	}
}

// Observe updates what the nodes believe from an operation's result (the
// model's).
func (g *Gen) Observe(op Op, r Result) {
	switch op.Kind {
	case OpClaim, OpClaimDue:
		if g.held[op.Node] == nil {
			g.held[op.Node] = map[string]*belief{}
		}
		for _, c := range r.Claims {
			g.held[op.Node][c.Agent.ID] = &belief{epoch: c.Agent.Epoch, step: 1}
		}
	case OpCommit:
		b := g.held[op.Node][op.Agent]
		if b == nil {
			return
		}
		switch {
		case r.Code == "":
			b.step++
			b.final = op.Commit.Out.Done
		case domain.HasCode(errCode(r.Code), domain.CodeStaleEpoch), domain.HasCode(errCode(r.Code), domain.CodeAgentClosed):
			if op.Commit.Epoch == b.epoch {
				delete(g.held[op.Node], op.Agent)
			}
		}
		if a := g.m.agents[op.Agent]; a != nil && a.Status == domain.AgentClosed {
			delete(g.held[op.Node], op.Agent)
		}
	case OpRelease:
		delete(g.held[op.Node], op.Agent)
	case OpCrash:
		g.held[op.Node] = map[string]*belief{}
	case OpKill, OpDelete, OpArchive:
		for _, n := range nodes {
			for id := range g.held[n] {
				if a := g.m.agents[id]; a == nil || a.Status == domain.AgentClosed {
					delete(g.held[n], id)
				}
			}
		}
	}
}

func errCode(c string) error { return domain.New(c, c) }
