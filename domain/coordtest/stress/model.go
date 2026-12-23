package stress

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Model is the reference model: plain Go state saying what the kernel's
// state must be after any sequence of operations, written from the model
// (docs/model.md §2) and not from any store. It answers every method of the
// kernel's eight interfaces, so the same observation (Observe) reads it and
// a store alike and the two are compared field by field.
//
// Where the stores' documented reference (store/memory) and the
// production store (Postgres) once disagreed, the model takes the reading
// model.md gives; the choices are listed in Choices.
//
// It is single-threaded: the sequential runner applies one operation at a
// time to it and to the store under test.
type Model struct {
	erasing  map[[2]string]time.Time // MarkPartitionErasing's marks
	pos      int64
	sessions map[string]*domain.Session
	agents   map[string]*domain.Agent
	msgs     []*domain.Message // in seq order
	steps    map[string][]domain.TurnStep
	outbox   []*domain.OutboxEvent // in position order
	events   []*mEvent             // in position order
	binds    map[string]*mBinding
	// madeClosing is the bindings a step made in the commit that closed
	// their target, and their copies in forks and imports: owed nothing
	// (Facts.MadeClosing)
	madeClosing map[string]bool
	delivered   map[string]bool
	index       map[string][]domain.ActorIndexRow
	origin      map[int64]int64
	// ends is each session's write ends, ascending: after each operation
	// (endWrites), the highest position it gave in each session it wrote in
	ends map[string][]int64
	// owed is the lifecycle calls owed to the resource modules, oldest
	// first; lastCall the newest id given (never reused).
	owed     []domain.LifecycleCall
	lastCall int64
	// cover counts the situations the model passes through (cover.go):
	// the run's coverage, and what the generator's directed operations read
	// (directed.go). lastNode is the node of each agent's newest commit and
	// handed the messages each agent's claims handed over, by the epoch that
	// first had them: what the situations read, never what the model
	// answers.
	cover    Coverage
	lastNode map[string]string
	handed   map[string]map[int64]int64
	// killedHolding is the actors a kill closed while their state held a
	// call (held.go): what an answer to such a call is refused for.
	killedHolding map[string]bool
}

type mEvent struct {
	Pos     int64
	Session string
	Agent   string
	Epoch   int64
	Kind    string
	Payload json.RawMessage
	At      time.Time
}

// mBinding is a binding with where it started: entries at or below Start
// are never delivered (a creation-time value; Position moves).
type mBinding struct {
	domain.Binding
	Start int64
}

// NewModel is an empty kernel.
func NewModel() *Model {
	return &Model{
		sessions: map[string]*domain.Session{}, agents: map[string]*domain.Agent{},
		steps: map[string][]domain.TurnStep{}, binds: map[string]*mBinding{}, madeClosing: map[string]bool{},
		delivered: map[string]bool{}, index: map[string][]domain.ActorIndexRow{}, origin: map[int64]int64{},
		ends: map[string][]int64{}, lastNode: map[string]string{}, handed: map[string]map[int64]int64{}, cover: Coverage{},
		killedHolding: map[string]bool{},
	}
}

// endWrites records the end of the write an operation made, given the
// position before it: in every session it gave a position past before (a
// row's, or an actor's close), the highest of them. An operation is one
// write; one that wrote nothing ends none.
func (m *Model) endWrites(before int64) {
	if m.pos == before {
		return
	}
	top := map[string]int64{}
	at := func(session string, pos int64) {
		if pos > before && pos > top[session] {
			top[session] = pos
		}
	}
	for _, x := range m.msgs {
		at(x.SessionID, x.Seq)
		at(x.SessionID, x.ProcessedPos)
	}
	for _, o := range m.outbox {
		if a := m.agents[o.AgentID]; a != nil {
			at(a.SessionID, o.Pos)
		}
	}
	for _, e := range m.events {
		at(e.Session, e.Pos)
	}
	for _, st := range m.steps {
		for _, x := range st {
			if a := m.agents[x.AgentID]; a != nil {
				at(a.SessionID, x.Pos)
			}
		}
	}
	for _, a := range m.agents {
		at(a.SessionID, a.ClosedPos)
	}
	for session, end := range top {
		if es := m.ends[session]; len(es) == 0 || es[len(es)-1] != end {
			m.ends[session] = append(es, end)
		}
	}
}

// forkPoint says pos ends a write of session.
func (m *Model) forkPoint(session string, pos int64) bool {
	return domain.IsForkPoint(m.ends[session], pos)
}

var _ domain.CoordinationStore = (*Model)(nil)

func (m *Model) next() int64 { m.pos++; return m.pos }

func skey(agent string, epoch int64) string { return fmt.Sprintf("%s/%d", agent, epoch) }

func dead(ctx context.Context) error {
	if ctx.Err() != nil {
		return domain.Unavailable("the caller's context is done", ctx.Err())
	}
	return nil
}

// ---- rows ------------------------------------------------------------------

func copyRaw(r json.RawMessage) json.RawMessage {
	if r == nil {
		return nil
	}
	return append(json.RawMessage(nil), r...)
}

func copyAgent(a domain.Agent) domain.Agent {
	c := a
	if a.Modules != nil {
		c.Modules = map[string]json.RawMessage{}
		for k, v := range a.Modules {
			c.Modules[k] = copyRaw(v)
		}
	}
	c.State, c.Projection, c.InitialProjection = copyRaw(a.State), copyRaw(a.Projection), copyRaw(a.InitialProjection)
	c.Granted = slices.Clone(a.Granted)
	c.Meter, c.Subtree, c.Caps = a.Meter.Clone(), a.Subtree.Clone(), domain.CloneCaps(a.Caps)
	for _, p := range []**time.Time{&c.LeaseExpiresAt, &c.LastTurnAt, &c.ClosedAt} {
		if *p != nil {
			t := **p
			*p = &t
		}
	}
	return c
}

func copySession(s domain.Session) domain.Session {
	c := s
	c.Grants = slices.Clone(s.Grants)
	if s.Labels != nil {
		c.Labels = map[string]string{}
		for k, v := range s.Labels {
			c.Labels[k] = v
		}
	}
	c.Params, c.Manifest = copyRaw(s.Params), copyRaw(s.Manifest)
	c.Participants = domain.CloneParticipants(s.Participants)
	c.Meter, c.Caps = s.Meter.Clone(), domain.CloneCaps(s.Caps)
	if s.ForkedFrom != nil {
		o := *s.ForkedFrom
		c.ForkedFrom = &o
	}
	if s.ClosedAt != nil {
		t := *s.ClosedAt
		c.ClosedAt = &t
	}
	if s.Archive != nil {
		a := *s.Archive
		c.Archive = &a
	}
	if s.Outcome != nil {
		o := *s.Outcome
		o.Artifacts = slices.Clone(o.Artifacts)
		c.Outcome = &o
	}
	return c
}

func copyStep(st domain.TurnStep) domain.TurnStep {
	st.Entries = copyRaw(st.Entries)
	st.Projection = copyRaw(st.Projection)
	st.Processed = slices.Clone(st.Processed)
	st.Meter = st.Meter.Clone()
	if len(st.Notes) == 0 {
		st.Notes = nil
	} else {
		st.Notes = domain.CloneNotes(st.Notes)
	}
	return st
}

func copyMsg(m domain.Message) domain.Message {
	m.Payload = copyRaw(m.Payload)
	m.Via = domain.CloneDelivery(m.Via)
	if m.ProcessedAt != nil {
		t := *m.ProcessedAt
		m.ProcessedAt = &t
	}
	return m
}

// byCreation orders agents as the kernel walks them: oldest first, then id.
func byCreation(as []*domain.Agent) {
	sort.Slice(as, func(i, j int) bool {
		if !as[i].CreatedAt.Equal(as[j].CreatedAt) {
			return as[i].CreatedAt.Before(as[j].CreatedAt)
		}
		return as[i].ID < as[j].ID
	})
}

func (m *Model) allAgents() []*domain.Agent {
	out := make([]*domain.Agent, 0, len(m.agents))
	for _, a := range m.agents {
		out = append(out, a)
	}
	byCreation(out)
	return out
}

// subtree is root and its descendants, parents before children, level by
// level, oldest first within a level.
func (m *Model) subtree(root *domain.Agent) []*domain.Agent {
	out := []*domain.Agent{root}
	all := m.allAgents()
	for i := 0; i < len(out); i++ {
		for _, a := range all {
			if a.ParentID == out[i].ID {
				out = append(out, a)
			}
		}
	}
	// parents before children, level by level, oldest first within a
	// level: every store walks a subtree in this order
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := domain.DepthOf(out[i].Path), domain.DepthOf(out[j].Path)
		if di != dj {
			return di < dj
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *Model) message(seq int64) *domain.Message {
	for _, x := range m.msgs {
		if x.Seq == seq {
			return x
		}
	}
	return nil
}

// messageByID is the message with id (the newest of that id), or nil.
func (m *Model) messageByID(id string) *domain.Message {
	for i := len(m.msgs) - 1; i >= 0; i-- {
		if m.msgs[i].ID == id {
			return m.msgs[i]
		}
	}
	return nil
}

func (m *Model) insert(msg domain.Message, now time.Time) int64 {
	c := copyMsg(msg)
	if c.DeliverAt.IsZero() {
		c.DeliverAt = now
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.ProcessedAt, c.ProcessedEpoch, c.ProcessedPos = nil, 0, 0
	c.Seq = m.next()
	m.msgs = append(m.msgs, &c)
	if to := m.agents[c.ToAgent]; to != nil && to.Status == domain.AgentParked {
		m.cover.saw(SitParkedReceives)
	}
	return c.Seq
}

func (m *Model) event(session, agent string, epoch int64, kind string, payload json.RawMessage, at time.Time) int64 {
	e := &mEvent{Pos: m.next(), Session: session, Agent: agent, Epoch: epoch, Kind: kind, Payload: copyRaw(payload), At: at}
	m.events = append(m.events, e)
	return e.Pos
}

func (m *Model) due(agent string, now time.Time) []domain.Message {
	var out []domain.Message
	for _, x := range m.msgs {
		if x.ToAgent == agent && x.ProcessedAt == nil && !x.DeliverAt.After(now) {
			out = append(out, copyMsg(*x))
		}
	}
	return out
}

// backoffHolds says a's open turn (resume, its steps) is within its backoff
// at now (domain.OpenTurnWaits: not before its newest step's commit time
// plus the backoff of its failed turns), and nothing due ends the wait.
func (m *Model) backoffHolds(a *domain.Agent, resume []domain.TurnStep, now time.Time) bool {
	if len(resume) == 0 {
		return false
	}
	at := resume[len(resume)-1].CommittedAt
	return domain.OpenTurnWaits(*a, nil, at, now) && domain.OpenTurnWaits(*a, m.due(a.ID, now), at, now)
}

// nextNotBefore is the soonest instant after now an open turn leaves its
// backoff (domain.OpenTurnNotBefore), of an agent that is not closed or
// parked.
func (m *Model) nextNotBefore(now time.Time) (time.Time, bool) {
	var best time.Time
	for _, a := range m.allAgents() {
		if a.Status == domain.AgentClosed || a.Status == domain.AgentParked {
			continue
		}
		resume := m.openTurn(a)
		if len(resume) == 0 || a.FailedTurns <= 0 {
			continue
		}
		t := domain.OpenTurnNotBefore(resume[len(resume)-1].CommittedAt, a.FailedTurns)
		if t.After(now) && (best.IsZero() || t.Before(best)) {
			best = t
		}
	}
	return best, !best.IsZero()
}

// unfinished says a's newest committed step, whichever epoch committed it,
// is not final: its turn is open.
func (m *Model) unfinished(a *domain.Agent) bool {
	return len(m.openTurn(a)) > 0
}

// openTurn is a's unfinished turn: every step since its newest final step,
// across epochs, oldest first (docs/model.md §2.3).
func (m *Model) openTurn(a *domain.Agent) []domain.TurnStep {
	var turn []domain.TurnStep
	for e := a.Epoch; e >= 1; e-- {
		st := m.steps[skey(a.ID, e)]
		for i := len(st) - 1; i >= 0; i-- {
			if st[i].Final {
				e = 0
				break
			}
			turn = append([]domain.TurnStep{copyStep(st[i])}, turn...)
		}
	}
	return turn
}

// ---- bindings and the binder ------------------------------------------------

func (m *Model) checkBindings(session string, bs []domain.Binding, known func(string) bool) error {
	seen := map[string]bool{}
	for _, b := range bs {
		if err := b.Validate(); err != nil {
			return err
		}
		if _, ok := m.binds[b.ID]; ok || seen[b.ID] {
			return domain.New(domain.CodeDuplicate, "binding "+b.ID+" already exists")
		}
		seen[b.ID] = true
	}
	for _, b := range bs {
		refs := []string{b.Target.Actor + b.Target.Stream}
		if b.Source.Kind == domain.BindActor || b.Source.Kind == domain.BindForest {
			refs = append(refs, b.Source.Actor)
		}
		for _, id := range refs {
			if known(id) {
				continue
			}
			if a, ok := m.agents[id]; !ok || a.SessionID != session {
				return domain.NotFound("agent", id)
			}
		}
	}
	return nil
}

// addBinding stores b: StartNow starts it at the current position (it
// delivers nothing that already happened); otherwise it starts where it
// says (0: the whole history, delivered at once to an actor target).
func (m *Model) addBinding(b domain.Binding) {
	c := mBinding{Binding: domain.CloneBinding(b)}
	if c.StartNow {
		c.Position = m.pos
	}
	c.Start = c.Position
	c.Created, c.StartNow = m.pos, false // the position it was made at (Binding.Created)
	m.binds[c.ID] = &c
	if c.Start == 0 && !c.IsStream() {
		m.deliver(c.Session, 0, c.ID)
	}
}

// entries is every emitted entry of session past after, in position order.
func (m *Model) entries(session string, after int64) []domain.BoundEntry {
	var out []domain.BoundEntry
	for _, o := range m.outbox {
		if a := m.agents[o.AgentID]; a != nil && a.SessionID == session && o.Pos > after {
			out = append(out, domain.BoundEntry{Pos: o.Pos, Source: o.AgentID, Entry: domain.BoundOutbox, Type: o.Kind, Body: o.Payload, For: o.For, Trace: o.TraceContext, At: o.CreatedAt})
		}
	}
	for _, e := range m.events {
		if e.Session == session && e.Pos > after {
			out = append(out, domain.BoundEntry{Pos: e.Pos, Source: e.Agent, Entry: domain.BoundEvent, Type: e.Kind, Body: e.Payload, For: domain.ForNone, At: e.At})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out
}

// matches is the binding rule, written out: the type filter; a session
// source hears only the session's own facts; an actor target never hears
// itself; an actor source its actor (and with Descendants its subtree); a
// forest source every root's tree but the excluded one (descendants only
// with Descendants); a stream only the exposed descendants.
func (m *Model) matches(b *mBinding, e domain.BoundEntry) (int, bool) {
	if !domain.BindingTypeMatches(b.Types, e.Type, e.Body) {
		return 0, false
	}
	if b.Source.Kind == domain.BindSession {
		return 0, e.Source == "" && domain.FactRoleMatches(b.Source.Roles, e.Body)
	}
	src := m.agents[e.Source]
	if src == nil || src.SessionID != b.Session || (b.Target.Actor != "" && src.ID == b.Target.Actor) {
		return 0, false
	}
	path := strings.Split(strings.Trim(src.Path, "/"), "/")
	var depth int
	switch b.Source.Kind {
	case domain.BindActor:
		i := slices.Index(path, b.Source.Actor)
		if i < 0 {
			return 0, false
		}
		depth = len(path) - 1 - i
	case domain.BindForest:
		if path[0] == b.Source.Actor {
			return 0, false
		}
		depth = len(path) - 1
	case domain.BindDefinition:
		root := m.agents[path[0]]
		if root == nil || root.Template() != b.Source.Definition {
			return 0, false
		}
		depth = len(path) - 1
	default:
		return 0, false
	}
	if depth > 0 && !b.Source.Descendants {
		return 0, false
	}
	// a stream hears a descendant only when it is exposed (it carries the
	// http module): an exposed child speaks to the clients itself
	if depth > 0 && b.IsStream() {
		if _, ok := src.Modules[domain.ModuleHTTP]; !ok {
			return 0, false
		}
	}
	return depth, true
}

// deliver is the binder over session's entries past after: one inbox
// message per (binding, entry) for every actor-target binding (only: that
// one) whose start is below the entry, whose target is not closed, and
// that matches, in entry order then binding id; a pair delivered before is
// not delivered again.
func (m *Model) deliver(session string, after int64, only string) {
	var bs []*mBinding
	for _, b := range m.binds {
		if b.Session == session && b.Target.Actor != "" && (only == "" || b.ID == only) {
			bs = append(bs, b)
		}
	}
	sort.Slice(bs, func(i, j int) bool { return bs[i].ID < bs[j].ID })
	for _, e := range m.entries(session, after) {
		for _, b := range bs {
			if e.Pos <= b.Start {
				continue
			}
			t := m.agents[b.Target.Actor]
			if t == nil || t.Status == domain.AgentClosed {
				continue
			}
			depth, ok := m.matches(b, e)
			if !ok {
				continue
			}
			id := domain.DeliveryID(b.ID, e.Pos)
			if m.delivered[id] {
				continue
			}
			m.delivered[id] = true
			var src *domain.Agent
			if e.Source != "" {
				src = m.agents[e.Source]
			}
			if depth > 0 {
				m.cover.saw(SitDescendantDelivery)
			}
			switch b.Source.Kind {
			case domain.BindSession:
				m.cover.saw(SitSessionFactDelivery)
			case domain.BindForest:
				m.cover.saw(SitForestDelivery)
			}
			msg := domain.DeliveryMessage(b.Binding, e, src, depth)
			m.insert(msg, e.At)
			if e.Pos > b.Position {
				b.Position = e.Pos
			}
		}
	}
}

// ---- transitions -------------------------------------------------------------

func (m *Model) closing(a *domain.Agent, now time.Time, reason string) {
	a.Status = domain.AgentClosing
	payload, _ := json.Marshal(map[string]string{"reason": reason})
	m.insert(domain.Message{ID: fmt.Sprintf("terminate-%s-%d", a.ID, m.pos+1), SessionID: a.SessionID, ToAgent: a.ID, FromAgent: a.ID,
		Kind: domain.KindTerminate, Payload: payload, DeliverAt: now, CreatedAt: now}, now)
}

// closed closes a, recording where (domain.Agent.ClosedPos): a child's
// close is its child_event row, a root's is at (its closing step's row)
// when there is one, else the next position, taken for itself.
func (m *Model) closed(a *domain.Agent, now time.Time, at int64) {
	a.Status = domain.AgentClosed
	a.LeaseHolder, a.LeaseExpiresAt = "", nil
	t := now
	a.ClosedAt = &t
	var unread []domain.Message
	for _, x := range m.msgs {
		if x.ToAgent == a.ID && x.ProcessedAt == nil {
			pt := now
			x.ProcessedAt, x.ProcessedEpoch = &pt, a.Epoch
			unread = append(unread, copyMsg(*x))
		}
	}
	switch {
	case a.ParentID != "":
		a.ClosedPos = m.event(a.SessionID, a.ID, a.Epoch, string(domain.KindChildEvent), domain.ChildEventPayload(*a, domain.ChildEvent{Event: domain.ChildEventClosed}), now)
	case at > 0:
		a.ClosedPos = at
	default:
		a.ClosedPos = m.next()
	}
	// what another actor sent it, unread, goes back to its sender after
	// the close's own row, in the order received (domain.Bounces)
	for _, x := range unread {
		sender := m.agents[x.FromAgent]
		switch {
		case domain.BouncesTo(x, sender):
			m.cover.saw(SitCloseUnreadOpenSender)
		case domain.Bounces(x):
			m.cover.saw(SitCloseUnreadClosedSender)
		}
		if domain.BouncesTo(x, sender) {
			m.insert(domain.BounceOf(x, *a, domain.UndeliverableClosed, now), now)
		}
	}
	m.maybeClose(a.SessionID, now)
}

func (m *Model) transition(a *domain.Agent, to domain.AgentStatus, now time.Time, reason string, at int64) {
	switch to {
	case domain.AgentClosing:
		m.closing(a, now, reason)
	case domain.AgentClosed:
		m.closed(a, now, at)
	default:
		a.Status = to
	}
}

func (m *Model) maybeClose(session string, now time.Time) {
	s := m.sessions[session]
	if s == nil || s.Status == domain.SessionClosed {
		return
	}
	for _, a := range m.agents {
		if a.SessionID == session && a.Status != domain.AgentClosed {
			return
		}
	}
	s.Status = domain.SessionClosed
	t := now
	s.ClosedAt = &t
	m.owe(*s, domain.ModuleSessionClosed, nil)
	// the close keeps the outcome event's outcome on the row (Session.Outcome)
	defer func() {
		for _, o := range m.outbox {
			if a := m.agents[o.AgentID]; a != nil && a.SessionID == session && o.Kind == domain.KindOutcome {
				s.Outcome = nil
				if oc, ok := domain.OutcomeFromPayload(o.Payload); ok {
					s.Outcome = &oc
				}
			}
		}
	}()
	for _, o := range m.outbox {
		if a := m.agents[o.AgentID]; a != nil && a.SessionID == session && o.Kind == domain.KindOutcome {
			return
		}
	}
	entry := m.agents[s.EntryAgent]
	if s.EntryAgent == "" {
		for _, a := range m.allAgents() {
			if a.SessionID == session && a.ParentID == "" {
				entry = a
				break
			}
		}
	}
	if entry == nil {
		return
	}
	reason := domain.EndReasonCrashed
	for _, x := range m.msgs {
		if x.ToAgent == entry.ID && x.Kind == domain.KindTerminate {
			var p struct {
				Reason string `json:"reason"`
			}
			_ = json.Unmarshal(x.Payload, &p)
			if p.Reason != "" {
				reason = p.Reason
			}
			break
		}
	}
	payload, _ := json.Marshal(domain.Outcome{Status: domain.OutcomeStatusFor(reason), EndReason: reason})
	m.outbox = append(m.outbox, &domain.OutboxEvent{AgentID: entry.ID, Epoch: entry.Epoch, Pos: m.next(), Kind: domain.KindOutcome, Payload: payload, CreatedAt: now})
}

func (m *Model) terminateSubtree(root *domain.Agent, now time.Time, reason string) int {
	n := 0
	for _, a := range m.subtree(root) {
		if a.Status.Live() {
			m.closing(a, now, reason)
			n++
		}
	}
	return n
}

// ---- Sessions ----------------------------------------------------------------

func (m *Model) CreateSession(ctx context.Context, s domain.Session, roots []domain.Agent, boots []domain.Message, bindings []domain.Binding) error {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return err
	}
	kind, err := domain.ParseSessionKind(string(s.Kind))
	if err != nil {
		return err
	}
	s.Kind = kind
	if _, ok := m.sessions[s.ID]; ok {
		return domain.New(domain.CodeDuplicate, "session exists")
	}
	if until, ok := m.erasing[[2]string{s.App, s.Partition}]; ok && s.Partition != "" && s.CreatedAt.Before(until) {
		return domain.PartitionErasing(s.App, s.Partition, until)
	}
	if s.ExternalID != "" {
		for _, o := range m.sessions {
			if o.App == s.App && o.ExternalID == s.ExternalID {
				return domain.New(domain.CodeDuplicate, "external id exists")
			}
		}
	}
	for _, a := range roots {
		if _, ok := m.agents[a.ID]; ok {
			return domain.New(domain.CodeDuplicate, "agent exists")
		}
	}
	isRoot := map[string]bool{}
	for _, a := range roots {
		isRoot[a.ID] = true
	}
	if err := m.checkBindings(s.ID, bindings, func(id string) bool { return isRoot[id] }); err != nil {
		return err
	}
	c := copySession(s)
	m.sessions[s.ID] = &c
	for _, a := range roots {
		r := copyAgent(a)
		r.Path = "/" + r.ID
		r.InitialProjection = copyRaw(r.Projection) // what it was created with
		m.agents[r.ID] = &r
	}
	for _, b := range boots {
		m.insert(b, b.DeliverAt)
	}
	for _, p := range c.Participants {
		ev := domain.ParticipantLedgerEvent(domain.LedgerEventParticipantJoined, p)
		m.event(s.ID, "", 0, ev.Kind, ev.Payload, p.JoinedAt)
	}
	for _, a := range roots {
		if domain.IsExposed(*m.agents[a.ID]) {
			m.addBinding(domain.StreamBinding(*m.agents[a.ID]))
		}
	}
	for _, b := range bindings {
		b.Session = s.ID
		m.addBinding(b)
	}
	return nil
}

func (m *Model) GetSession(_ context.Context, id string) (domain.Session, error) {
	s, ok := m.sessions[id]
	if !ok {
		return domain.Session{}, domain.NotFound("session", id)
	}
	return copySession(*s), nil
}

func (m *Model) FindSessions(ctx context.Context, f domain.SessionFilter) ([]domain.Session, error) {
	if err := f.Check(); err != nil {
		return nil, err
	}
	var out []domain.Session
	for _, s := range m.sessions {
		agents := func() []domain.Agent { as, _ := m.ListAgents(ctx, s.ID); return as }
		if !f.MatchesAfter(*s) || !f.MatchesSession(*s, agents) || len(f.States) > 0 && !f.MatchesStates(*s, agents()) {
			continue
		}
		out = append(out, copySession(*s))
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	limit := f.Limit
	if limit <= 0 {
		limit = domain.DefaultFindLimit
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *Model) TallySessions(ctx context.Context, f domain.SessionFilter, q domain.TallyQuery) (domain.SessionTally, error) {
	all := make([]domain.Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		all = append(all, *s)
	}
	return domain.TallyOf(all, func(s domain.Session) []domain.Agent { as, _ := m.ListAgents(ctx, s.ID); return as }, f, q)
}

func (m *Model) ListPartitions(ctx context.Context, app string) ([]domain.PartitionSummary, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	by := map[string]*domain.PartitionSummary{}
	newest := map[string]*domain.Session{} // the newest running session, not a fork
	for _, s := range m.sessions {
		if s.App != app || s.Partition == "" {
			continue
		}
		p := by[s.Partition]
		if p == nil {
			p = &domain.PartitionSummary{Partition: s.Partition}
			by[s.Partition] = p
		}
		p.Sessions++
		if s.Status == domain.SessionRunning {
			p.Running++
			if n := newest[s.Partition]; s.ForkedFrom == nil && (n == nil || s.CreatedAt.After(n.CreatedAt) || s.CreatedAt.Equal(n.CreatedAt) && s.ID > n.ID) {
				newest[s.Partition] = s
			}
		}
		if s.CreatedAt.After(p.LastActivity) {
			p.LastActivity = s.CreatedAt
		}
	}
	for _, a := range m.agents {
		s := m.sessions[a.SessionID]
		if s == nil || s.App != app || s.Partition == "" || a.LastTurnAt == nil {
			continue
		}
		if p := by[s.Partition]; a.LastTurnAt.After(p.LastActivity) {
			p.LastActivity = *a.LastTurnAt
		}
	}
	out := []domain.PartitionSummary{}
	for _, p := range by {
		if n := newest[p.Partition]; n != nil {
			p.RunningSession = n.ID
		}
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Partition < out[j].Partition })
	return out, nil
}

func (m *Model) SetCaps(ctx context.Context, session, agent string, caps []domain.Cap) error {
	if err := dead(ctx); err != nil {
		return err
	}
	if err := domain.ValidateCaps(caps, agent == "", "caps"); err != nil {
		return err
	}
	s, ok := m.sessions[session]
	if !ok {
		return domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		return domain.ErrSessionArchived(session)
	}
	if agent == "" {
		s.Caps = domain.CloneCaps(caps)
		return nil
	}
	a, ok := m.agents[agent]
	if !ok || a.SessionID != session {
		return domain.NotFound("agent", agent)
	}
	a.Caps = domain.CloneCaps(caps)
	return nil
}

func (m *Model) TerminateSession(ctx context.Context, session string, now time.Time) (int, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return 0, err
	}
	s, ok := m.sessions[session]
	if !ok {
		return 0, domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		return 0, domain.ErrSessionArchived(session)
	}
	if s.Status == domain.SessionRunning {
		s.Status = domain.SessionClosing
	}
	after := m.pos
	n := 0
	for _, a := range m.allAgents() {
		if a.SessionID == session && a.ParentID == "" {
			n += m.terminateSubtree(a, now, domain.EndReasonClosedByClient)
		}
	}
	m.maybeClose(session, now)
	m.deliver(session, after, "")
	if s.Status == domain.SessionClosing {
		m.cover.saw(SitEndLeavesClosing)
	}
	return n, nil
}

func (m *Model) DeleteSession(ctx context.Context, session string) (bool, error) {
	if err := dead(ctx); err != nil {
		return false, err
	}
	s, ok := m.sessions[session]
	if !ok {
		return false, nil
	}
	if s.Status != domain.SessionClosed && s.Status != domain.SessionArchived {
		return false, domain.SessionOpen(session, s.Status)
	}
	if s.Status == domain.SessionArchived {
		m.cover.saw(SitPurgeArchived)
	}
	for _, a := range m.agents {
		if a.SessionID != session && m.sessions[a.SessionID] != nil {
			m.cover.saw(SitPurgeBesideRows) // another session holds rows the delete must leave
			break
		}
	}
	m.removeRows(session)
	delete(m.sessions, session)
	m.owe(*s, domain.ModuleSessionDeleted, nil)
	// the purge-only call: one row, for no module in particular
	m.lastCall++
	pc := domain.PurgedCallOf(*s)
	pc.ID = m.lastCall
	m.owed = append(m.owed, pc)
	return true, nil
}

// ArchiveSession is the kernel's archive (domain.Sessions.ArchiveSession):
// a closed session at the head its archive was read at loses every row
// but its own, which becomes archived.
func (m *Model) ArchiveSession(ctx context.Context, session string, rec domain.SessionArchive) error {
	if err := dead(ctx); err != nil {
		return err
	}
	s, ok := m.sessions[session]
	if !ok {
		return domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		if s.Archive != nil && s.Archive.Ref == rec.Ref {
			return nil
		}
		return domain.ErrSessionArchived(session)
	}
	if s.Status != domain.SessionClosed {
		return domain.SessionOpen(session, s.Status)
	}
	if head := m.head(session); head != rec.Head {
		return domain.ArchiveStale(session, rec.Head, head)
	}
	m.removeRows(session)
	s.Status = domain.SessionArchived
	r := rec
	r.At = r.At.UTC()
	s.Archive = &r
	m.owe(*s, domain.ModuleSessionDeleted, nil)
	return nil
}

// removeRows removes every row of session but its own.
func (m *Model) removeRows(session string) {
	mine := map[string]bool{}
	for id, a := range m.agents {
		if a.SessionID == session {
			mine[id] = true
		}
	}
	gone := map[int64]bool{}
	keep := m.msgs[:0:0]
	for _, x := range m.msgs {
		if x.SessionID == session {
			gone[x.Seq], gone[x.ProcessedPos] = true, true
			delete(m.delivered, x.ID)
			continue
		}
		keep = append(keep, x)
	}
	m.msgs = keep
	ob := m.outbox[:0:0]
	for _, o := range m.outbox {
		if mine[o.AgentID] {
			gone[o.Pos] = true
			continue
		}
		ob = append(ob, o)
	}
	m.outbox = ob
	ev := m.events[:0:0]
	for _, e := range m.events {
		if e.Session == session {
			gone[e.Pos] = true
			continue
		}
		ev = append(ev, e)
	}
	m.events = ev
	for k, st := range m.steps {
		if len(st) > 0 && mine[st[0].AgentID] {
			for _, x := range st {
				gone[x.Pos] = true
			}
			delete(m.steps, k)
		}
	}
	for id, b := range m.binds {
		if b.Session == session {
			delete(m.binds, id)
		}
	}
	for id := range mine {
		delete(m.agents, id)
		delete(m.index, id)
	}
	for p := range gone {
		delete(m.origin, p)
	}
	delete(m.ends, session)
}

// ForkSession applies the fork rule (domain.PlanFork) to the model's rows.
// The rule itself is the domain's, shared with every store: the model
// checks what each store writes of it, and the fork invariant
// (ForkCopiesItsOrigin) checks the rule's result against the origin. A fork
// of closed actors is born closed with its copied outcome (the rule's
// too); the model owes its close's calls after the fork's, as the stores.
func (m *Model) ForkSession(ctx context.Context, cmd domain.ForkCmd, now time.Time) (domain.Session, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.Session{}, err
	}
	if err := cmd.Validate(); err != nil {
		return domain.Session{}, err
	}
	kinds := forkKinds(m, &cmd) // the situations of a fork there, read before it
	origin, ok := m.sessions[cmd.From]
	if !ok {
		return domain.Session{}, domain.NotFound("session", cmd.From)
	}
	if origin.Status == domain.SessionArchived {
		return domain.Session{}, domain.ErrSessionArchived(cmd.From)
	}
	if _, ok := m.sessions[cmd.NewID]; ok {
		return domain.Session{}, domain.New(domain.CodeDuplicate, "session exists")
	}
	src := domain.ForkSource{Session: copySession(*origin)}
	in := map[string]bool{}
	for _, a := range m.allAgents() {
		if a.SessionID == cmd.From {
			src.Agents = append(src.Agents, copyAgent(*a))
			in[a.ID] = true
		}
	}
	for _, x := range m.msgs {
		if x.SessionID == cmd.From {
			src.Messages = append(src.Messages, copyMsg(*x))
		}
	}
	keys := make([]string, 0, len(m.steps))
	for k := range m.steps {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, st := range m.steps[k] {
			if in[st.AgentID] {
				src.Steps = append(src.Steps, copyStep(st))
			}
		}
	}
	for _, o := range m.outbox {
		if in[o.AgentID] {
			src.Outbox = append(src.Outbox, *o)
		}
	}
	for _, e := range m.events {
		if e.Session == cmd.From {
			src.Events = append(src.Events, domain.ForkEventRow{Pos: e.Pos, AgentID: e.Agent, Epoch: e.Epoch, Kind: e.Kind, Payload: e.Payload, At: e.At})
		}
	}
	for _, b := range m.binds {
		if b.Session == cmd.From {
			bc := domain.CloneBinding(b.Binding)
			src.Bindings = append(src.Bindings, bc)
		}
	}
	sort.Slice(src.Bindings, func(i, j int) bool { return src.Bindings[i].ID < src.Bindings[j].ID })
	for _, a := range src.Agents {
		src.Index = append(src.Index, m.index[a.ID]...)
	}
	src.WriteEnds = slices.Clone(m.ends[cmd.From])
	next := m.pos
	plan, err := domain.PlanFork(src, cmd, now, func() int64 { next++; return next })
	if err != nil {
		return domain.Session{}, err
	}
	for _, a := range plan.Agents {
		if _, ok := m.agents[a.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, "agent exists")
		}
	}
	for _, b := range plan.Bindings {
		if _, ok := m.binds[b.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, "binding exists")
		}
	}
	m.pos = next
	s := copySession(plan.Session)
	m.sessions[s.ID] = &s
	// the fork's writes are the origin's up to At (the last its own);
	// endWrites adds the origin's, its fork event
	m.ends[s.ID] = slices.Clone(plan.WriteEnds)
	for _, a := range plan.Agents {
		c := copyAgent(a)
		m.agents[c.ID] = &c
	}
	for _, x := range plan.Messages {
		c := copyMsg(x)
		if c.Via != nil {
			m.delivered[c.ID] = true
		}
		m.msgs = append(m.msgs, &c)
	}
	sort.SliceStable(m.msgs, func(i, j int) bool { return m.msgs[i].Seq < m.msgs[j].Seq })
	for _, st := range plan.Steps {
		k := skey(st.AgentID, st.Epoch)
		m.steps[k] = append(m.steps[k], copyStep(st))
	}
	for _, o := range plan.Outbox {
		c := o
		c.Payload = copyRaw(o.Payload)
		m.outbox = append(m.outbox, &c)
	}
	sort.SliceStable(m.outbox, func(i, j int) bool { return m.outbox[i].Pos < m.outbox[j].Pos })
	for _, e := range plan.Events {
		m.events = append(m.events, &mEvent{Pos: e.Pos, Session: s.ID, Agent: e.AgentID, Epoch: e.Epoch, Kind: e.Kind, Payload: copyRaw(e.Payload), At: e.At})
	}
	for _, b := range plan.Bindings {
		c := mBinding{Binding: domain.CloneBinding(b)}
		c.Start = c.Position
		m.binds[c.ID] = &c
	}
	for old, n := range cmd.BindingIDs {
		if m.madeClosing[old] {
			m.madeClosing[n] = true
		}
	}
	for p, o := range plan.OriginPos {
		m.origin[p] = o
	}
	for _, r := range plan.Index {
		m.index[r.AgentID] = append(m.index[r.AgentID], r)
	}
	oe := plan.OriginEvent
	m.events = append(m.events, &mEvent{Pos: oe.Pos, Session: cmd.From, Kind: oe.Kind, Payload: copyRaw(oe.Payload), At: oe.At})
	sort.SliceStable(m.events, func(i, j int) bool { return m.events[i].Pos < m.events[j].Pos })
	renames := map[string]string{}
	for _, a := range plan.Agents {
		for old, n := range cmd.AgentIDs {
			if n == a.ID {
				renames[old] = n
			}
		}
	}
	owedBefore := len(m.owed)
	m.owe(s, domain.ModuleSessionForked, renames)
	if len(m.owed) > owedBefore {
		m.cover.saw(SitForkOwesForked)
	}
	if s.Status == domain.SessionClosed {
		m.cover.saw(SitForkBornClosed)
		// born closed (domain.ForkBornClosed): the plan wrote the close (its
		// outcome is a copied row); the close's calls follow the fork's
		m.owe(s, domain.ModuleSessionClosed, nil)
	}
	for _, k := range kinds {
		m.cover.saw(k)
	}
	return copySession(s), nil
}

// ImportSession writes the import rule's rows (domain.PlanImport: the fork
// rule over an archive's rows) as a session of its own: the plan's bytes
// are its own, no origin is written, and its calls carry each module's
// export. The stress harness drives no import (its scenarios are the
// contract suite's); the model answers it as the stores do.
func (m *Model) ImportSession(ctx context.Context, cmd domain.ImportCmd, now time.Time) (domain.Session, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.Session{}, err
	}
	if err := cmd.Validate(); err != nil {
		return domain.Session{}, err
	}
	if _, ok := m.sessions[cmd.NewID]; ok {
		return domain.Session{}, domain.New(domain.CodeDuplicate, "session exists")
	}
	next := m.pos
	plan, err := domain.PlanImport(cmd, now, func() int64 { next++; return next })
	if err != nil {
		return domain.Session{}, err
	}
	for _, a := range plan.Agents {
		if _, ok := m.agents[a.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, "agent exists")
		}
	}
	for _, b := range plan.Bindings {
		if _, ok := m.binds[b.ID]; ok {
			return domain.Session{}, domain.New(domain.CodeDuplicate, "binding exists")
		}
	}
	m.pos = next
	s := copySession(plan.Session)
	m.sessions[s.ID] = &s
	m.ends[s.ID] = slices.Clone(plan.WriteEnds)
	for _, a := range plan.Agents {
		c := copyAgent(a)
		m.agents[c.ID] = &c
	}
	for _, x := range plan.Messages {
		c := copyMsg(x)
		m.msgs = append(m.msgs, &c)
	}
	sort.SliceStable(m.msgs, func(i, j int) bool { return m.msgs[i].Seq < m.msgs[j].Seq })
	for _, st := range plan.Steps {
		k := skey(st.AgentID, st.Epoch)
		m.steps[k] = append(m.steps[k], copyStep(st))
	}
	for _, o := range plan.Outbox {
		c := o
		c.Payload = copyRaw(o.Payload)
		m.outbox = append(m.outbox, &c)
	}
	sort.SliceStable(m.outbox, func(i, j int) bool { return m.outbox[i].Pos < m.outbox[j].Pos })
	for _, e := range plan.Events {
		m.events = append(m.events, &mEvent{Pos: e.Pos, Session: s.ID, Agent: e.AgentID, Epoch: e.Epoch, Kind: e.Kind, Payload: copyRaw(e.Payload), At: e.At})
	}
	sort.SliceStable(m.events, func(i, j int) bool { return m.events[i].Pos < m.events[j].Pos })
	for _, b := range plan.Bindings {
		c := mBinding{Binding: domain.CloneBinding(b)}
		c.Start = c.Position
		m.binds[c.ID] = &c
	}
	for old, n := range cmd.BindingIDs {
		if m.madeClosing[old] {
			m.madeClosing[n] = true
		}
	}
	for _, r := range plan.Index {
		m.index[r.AgentID] = append(m.index[r.AgentID], r)
	}
	for _, c := range domain.ImportCallsOf(s, cmd, domain.ImportRenames(cmd, plan.Agents)) {
		m.lastCall++
		c.ID = m.lastCall
		m.owed = append(m.owed, c)
	}
	if s.Status == domain.SessionClosed {
		m.owe(s, domain.ModuleSessionClosed, nil)
	}
	m.cover.saw(SitArchiveThenImport) // the harness imports only what it archived (op.go)
	return copySession(s), nil
}

// ---- Actors ---------------------------------------------------------------------

func (m *Model) ListAgents(_ context.Context, session string) ([]domain.Agent, error) {
	if _, ok := m.sessions[session]; !ok {
		return nil, domain.NotFound("session", session)
	}
	var out []domain.Agent
	for _, a := range m.allAgents() {
		if a.SessionID == session {
			out = append(out, copyAgent(*a))
		}
	}
	return out, nil
}

func (m *Model) GetAgent(_ context.Context, id string) (domain.Agent, error) {
	a, ok := m.agents[id]
	if !ok {
		return domain.Agent{}, domain.NotFound("agent", id)
	}
	return copyAgent(*a), nil
}

func (m *Model) EnsureRootInstance(context.Context, domain.RootInstance, time.Time) (domain.Agent, bool, error) {
	return domain.Agent{}, false, domain.Internal("stress: instances are not modelled", nil)
}

func (m *Model) TerminateSubtree(ctx context.Context, root string, now time.Time) (int, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return 0, err
	}
	a, ok := m.agents[root]
	if !ok {
		return 0, domain.NotFound("agent", root)
	}
	after := m.pos
	n := m.terminateSubtree(a, now, domain.EndReasonTerminated)
	m.deliver(a.SessionID, after, "")
	return n, nil
}

func (m *Model) KillSubtree(ctx context.Context, root string, now time.Time) (int, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return 0, err
	}
	r, ok := m.agents[root]
	if !ok {
		return 0, domain.NotFound("agent", root)
	}
	after := m.pos
	n := 0
	unread := false
	for _, a := range m.subtree(r) {
		for _, x := range m.msgs {
			unread = unread || (a.Status != domain.AgentClosed && x.ToAgent == a.ID && x.ProcessedAt == nil)
		}
	}
	if unread {
		m.cover.saw(SitKillUnread)
	}
	for _, a := range m.subtree(r) {
		if a.Status == domain.AgentClosed {
			continue
		}
		if _, held := domain.HeldOf(a.State); held {
			m.killedHolding[a.ID] = true
			m.cover.saw(SitKillHoldingCall)
		}
		a.Epoch++
		m.closed(a, now, 0)
		n++
	}
	m.deliver(r.SessionID, after, "")
	return n, nil
}

func (m *Model) Sweep(ctx context.Context, now time.Time) (domain.SweepResult, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.SweepResult{}, err
	}
	res := domain.SweepResult{}
	after := m.pos
	touched := map[string]bool{}
	for _, a := range m.allAgents() {
		if !a.Status.Live() {
			continue
		}
		since := a.CreatedAt
		if a.LastTurnAt != nil {
			since = *a.LastTurnAt
		}
		switch {
		case !a.MaxLifetimeAt.After(now):
			res.Terminated += m.terminateSubtree(a, now, domain.EndReasonMaxLifetime)
			touched[a.SessionID] = true
		case a.Idle > 0 && !since.Add(a.Idle.D()).After(now):
			res.Terminated += m.terminateSubtree(a, now, domain.EndReasonIdle)
			touched[a.SessionID] = true
		}
	}
	for _, s := range sortedKeys(touched) {
		m.deliver(s, after, "")
	}
	return res, nil
}

func sortedKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ---- Participants -----------------------------------------------------------------

func (m *Model) JoinParticipant(ctx context.Context, session string, p domain.Participant, max int) (domain.Participant, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.Participant{}, err
	}
	s, ok := m.sessions[session]
	if !ok {
		return domain.Participant{}, domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		return domain.Participant{}, domain.ErrSessionArchived(session)
	}
	if s.Status != domain.SessionRunning {
		return domain.Participant{}, domain.Conflict(domain.CodeSessionClosing, "session is "+string(s.Status))
	}
	joined, err := domain.PlanJoin(s.Participants, p, max)
	if err != nil {
		return domain.Participant{}, err
	}
	s.Participants = append(domain.CloneParticipants(s.Participants), joined)
	after := m.pos
	ev := domain.ParticipantLedgerEvent(domain.LedgerEventParticipantJoined, joined)
	m.event(session, "", 0, ev.Kind, ev.Payload, joined.JoinedAt)
	m.deliver(session, after, "")
	return joined, nil
}

func (m *Model) LeaveParticipant(ctx context.Context, session, pid string, now time.Time) (domain.Participant, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.Participant{}, err
	}
	s, ok := m.sessions[session]
	if !ok {
		return domain.Participant{}, domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		return domain.Participant{}, domain.ErrSessionArchived(session)
	}
	out, left, changed, err := domain.PlanLeave(s.Participants, pid, now)
	if err != nil {
		return domain.Participant{}, err
	}
	if changed {
		s.Participants = out
		after := m.pos
		ev := domain.ParticipantLedgerEvent(domain.LedgerEventParticipantLeft, left)
		m.event(session, "", 0, ev.Kind, ev.Payload, now)
		m.deliver(session, after, "")
	}
	return domain.CloneParticipants([]domain.Participant{left})[0], nil
}

func (m *Model) IdentifyParticipant(ctx context.Context, session, pid, subject string, aud domain.Audience, scopes []string, now time.Time) (domain.Participant, error) {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.Participant{}, err
	}
	s, ok := m.sessions[session]
	if !ok {
		return domain.Participant{}, domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		return domain.Participant{}, domain.ErrSessionArchived(session)
	}
	out, p, changed, identified, err := domain.PlanIdentify(s.Participants, pid, subject, aud, scopes)
	if err != nil {
		return domain.Participant{}, err
	}
	if changed {
		s.Participants = out
	}
	if identified {
		after := m.pos
		ev := domain.ParticipantLedgerEvent(domain.LedgerEventParticipantIdentified, p)
		m.event(session, "", 0, ev.Kind, ev.Payload, now)
		m.deliver(session, after, "")
	}
	return p, nil
}

// ---- Inbox ----------------------------------------------------------------------

func (m *Model) InsertMessage(ctx context.Context, msg domain.Message, now time.Time) (int64, bool, error) {
	defer m.endWrites(m.pos)
	if err := domain.CheckMessageID(msg); err != nil {
		return 0, false, err
	}
	if err := dead(ctx); err != nil {
		return 0, false, err
	}
	to, ok := m.agents[msg.ToAgent]
	if s := m.sessions[msg.SessionID]; !ok && s != nil && s.Status == domain.SessionArchived {
		return 0, false, domain.ErrSessionArchived(s.ID)
	}
	if !ok {
		return 0, false, domain.NotFound("agent", msg.ToAgent)
	}
	if to.Status == domain.AgentClosed {
		m.coverAnswerAfterKill(to, msg)
		return 0, false, domain.Conflict(domain.CodeAgentClosed, fmt.Sprintf("agent %q is closed", to.ID)).WithRetryable(false)
	}
	if to.Status == domain.AgentClosing {
		return 0, false, domain.ErrAgentClosing(to.ID)
	}
	if from, ok := m.agents[msg.FromAgent]; ok && msg.FromAgent != "" && !domain.Holds(*from, *to) {
		return 0, false, domain.NotAddressable(msg.FromAgent, domain.Address(to.ID))
	}
	n := 0
	for _, x := range m.msgs {
		if x.ToAgent == to.ID && x.ProcessedAt == nil {
			n++
		}
	}
	if n >= domain.MaxInbox {
		return 0, false, domain.ErrInboxFull(to.ID)
	}
	return m.insert(msg, now), true, nil
}

func (m *Model) MessageByID(ctx context.Context, session, id string) (domain.Message, bool, error) {
	if err := dead(ctx); err != nil {
		return domain.Message{}, false, err
	}
	for _, x := range m.msgs {
		if x.ID == id && x.SessionID == session {
			return copyMsg(*x), true, nil
		}
	}
	return domain.Message{}, false, nil
}

func (m *Model) PeekDue(_ context.Context, agent string, now time.Time) ([]domain.Message, error) {
	if _, ok := m.agents[agent]; !ok {
		return nil, domain.NotFound("agent", agent)
	}
	return m.due(agent, now), nil
}

// ---- Bindings --------------------------------------------------------------------

func (m *Model) ListBindings(ctx context.Context, session string) ([]domain.Binding, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	if _, ok := m.sessions[session]; !ok {
		return nil, domain.NotFound("session", session)
	}
	var out []domain.Binding
	for _, b := range m.binds {
		if b.Session == session {
			out = append(out, domain.CloneBinding(b.Binding))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// streamOf is the stream binding carrying outbox row o (lowest id), or nil.
func (m *Model) streamOf(o *domain.OutboxEvent) *mBinding {
	src := m.agents[o.AgentID]
	if src == nil {
		return nil
	}
	e := domain.BoundEntry{Pos: o.Pos, Source: o.AgentID, Entry: domain.BoundOutbox, Type: o.Kind}
	var found *mBinding
	for _, b := range m.binds {
		if !b.IsStream() || b.Session != src.SessionID {
			continue
		}
		if _, ok := m.matches(b, e); ok && (found == nil || b.ID < found.ID) {
			found = b
		}
	}
	return found
}

func (m *Model) StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error) {
	if err := q.Check(); err != nil {
		return nil, err
	}
	if err := dead(ctx); err != nil {
		return nil, err
	}
	var out []domain.StreamEntry
	last := map[string]int64{} // a stream binding's previous row, delivered or not
	for _, o := range m.outbox {
		if o.For == domain.ForNone {
			continue
		}
		b := m.streamOf(o)
		if b == nil {
			continue
		}
		if q.Skips(b.ID) {
			continue
		}
		prev := last[b.ID]
		last[b.ID] = o.Pos
		if (o.PumpedAt != nil && !q.Delivered) || (!q.OlderThan.IsZero() && !o.CreatedAt.Before(q.OlderThan)) ||
			(q.Session != "" && b.Session != q.Session) || (q.Stream != "" && b.Target.Stream != q.Stream) || o.Pos <= q.After {
			continue
		}
		out = append(out, domain.StreamEntry{Binding: b.ID, SessionID: b.Session, Stream: b.Target.Stream, Pos: o.Pos, Kind: o.Kind,
			Payload: copyRaw(o.Payload), For: o.For, TraceContext: o.TraceContext, CreatedAt: o.CreatedAt, Prev: prev})
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, nil
}

func (m *Model) MarkDelivered(ctx context.Context, binding string, pos int64, now time.Time) error {
	if err := dead(ctx); err != nil {
		return err
	}
	b, ok := m.binds[binding]
	if !ok {
		return domain.NotFound("binding", binding)
	}
	for _, o := range m.outbox {
		if o.Pos == pos && o.PumpedAt == nil {
			t := now
			o.PumpedAt = &t
		}
	}
	if pos > b.Position {
		b.Position = pos
	}
	return nil
}

func (m *Model) OutsideSince(ctx context.Context, session string, after int64, limit int) ([]domain.OutsideEntry, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	if _, ok := m.sessions[session]; !ok {
		return nil, domain.NotFound("session", session)
	}
	var out []domain.OutsideEntry
	for _, o := range m.outbox {
		if o.Pos <= after || o.For == domain.ForNone {
			continue
		}
		if b := m.streamOf(o); b != nil && b.Session == session {
			out = append(out, domain.OutsideEntry{Pos: o.Pos, Entry: domain.OutsideEmitted, Agent: o.AgentID, Kind: o.Kind, Payload: copyRaw(o.Payload), For: o.For, At: o.CreatedAt})
		}
	}
	for _, x := range m.msgs {
		if x.SessionID == session && x.Seq > after && x.FromAgent == "" && x.Via == nil && domain.OutsidePostKind(x.Kind) {
			out = append(out, domain.OutsideEntry{Pos: x.Seq, Entry: domain.OutsidePosted, Agent: x.ToAgent, Kind: string(x.Kind), Payload: copyRaw(x.Payload), At: x.CreatedAt, Speaker: domain.CloneSpeaker(x.Speaker), MessageID: x.ID})
		}
	}
	for _, e := range m.events {
		if e.Session == session && e.Pos > after && e.Agent == "" && domain.IsSessionFact(e.Kind) {
			out = append(out, domain.OutsideEntry{Pos: e.Pos, Entry: domain.OutsideFact, Kind: e.Kind, Payload: copyRaw(e.Payload), At: e.At})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ---- Claims ----------------------------------------------------------------------

func (m *Model) claim(a *domain.Agent, node string, ttl time.Duration, now time.Time) (domain.Claim, bool) {
	if a.Status == domain.AgentClosed || (a.LeaseLive(now) && a.LeaseHolder != node) {
		return domain.Claim{}, false
	}
	resume := m.openTurn(a)
	if m.backoffHolds(a, resume, now) {
		return domain.Claim{}, false // an open turn waits its backoff (domain.OpenTurnBackoff)
	}
	if a.LeaseHolder != "" && a.LeaseHolder != node && a.LeaseExpiresAt != nil {
		m.cover.saw(SitClaimAfterLapse) // the lease named another node and is not live
		if a.LeaseExpiresAt.Equal(now) {
			m.cover.saw(SitClaimAtExpiry)
		}
	}
	if last := m.lastNode[a.ID]; len(resume) > 0 && last != "" && last != node {
		m.cover.saw(SitResumedByAnotherNode)
	}
	if len(resume) > 0 && a.Status != domain.AgentParked {
		a.FailedTurns++ // a parked agent's open turn is a stop's cut, not a crash
	}
	a.Epoch++
	a.LeaseHolder = node
	exp := domain.LeaseEnd(now, ttl)
	a.LeaseExpiresAt = &exp
	due := m.due(a.ID, now)
	if m.handed[a.ID] == nil {
		m.handed[a.ID] = map[int64]int64{}
	}
	again := false
	for _, x := range due {
		if e, ok := m.handed[a.ID][x.Seq]; ok && e < a.Epoch {
			again = true
		} else if !ok {
			m.handed[a.ID][x.Seq] = a.Epoch
		}
	}
	if again {
		m.cover.saw(SitDueHandedAgain)
	}
	return domain.Claim{Agent: copyAgent(*a), Due: due, Resume: resume}, true
}

func (m *Model) ClaimAgent(ctx context.Context, agent, node string, ttl time.Duration, now time.Time) (domain.Claim, bool, error) {
	if err := dead(ctx); err != nil {
		return domain.Claim{}, false, err
	}
	a, ok := m.agents[agent]
	if !ok {
		return domain.Claim{}, false, domain.NotFound("agent", agent)
	}
	if domain.ParkHolds(*a, m.due(a.ID, now)) {
		return domain.Claim{}, false, nil // parked: claimed only to close or to come back
	}
	c, won := m.claim(a, node, ttl, now)
	return c, won, nil
}

// ClaimCandidates is what a ClaimDue at now may claim, in the kernel's
// order (domain.ClaimDueOrder): an unfinished turn first, then by oldest
// due message, then by id; a parked agent only for a terminate or an
// unpark, never because its turn is unfinished (a cap's stop leaves it so;
// the unpark resumes it).
func (m *Model) ClaimCandidates(now time.Time) []domain.DueCandidate {
	var out []domain.DueCandidate
	for _, a := range m.allAgents() {
		if a.Status == domain.AgentClosed || a.LeaseLive(now) {
			continue
		}
		due := m.due(a.ID, now)
		if domain.ParkHolds(*a, due) {
			continue
		}
		if m.backoffHolds(a, m.openTurn(a), now) {
			continue
		}
		c := domain.DueCandidate{AgentID: a.ID, Unfinished: m.unfinished(a)}
		if len(due) > 0 {
			c.Oldest = due[0].Seq
		} else if !c.Unfinished {
			continue
		}
		out = append(out, c)
	}
	domain.ClaimDueOrder(out)
	return out
}

func (m *Model) ClaimDue(ctx context.Context, node string, ttl time.Duration, limit int, now time.Time) ([]domain.Claim, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	cands := m.ClaimCandidates(now)
	pick := make([]string, 0, len(cands))
	for _, c := range cands {
		pick = append(pick, c.AgentID)
	}
	if limit > 0 && len(pick) > limit {
		pick = pick[:limit]
	}
	var out []domain.Claim
	for _, id := range pick {
		if c, ok := m.claim(m.agents[id], node, ttl, now); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

func (m *Model) RenewLeases(ctx context.Context, node string, ids []string, ttl time.Duration, now time.Time) ([]string, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		a, ok := m.agents[id]
		if !ok || a.LeaseHolder != node || a.Status == domain.AgentClosed {
			continue
		}
		exp := domain.LeaseEnd(now, ttl)
		a.LeaseExpiresAt = &exp
		out = append(out, id)
	}
	return out, nil
}

func (m *Model) ReleaseLease(ctx context.Context, agent string, epoch int64) error {
	if err := dead(ctx); err != nil {
		return err
	}
	a, ok := m.agents[agent]
	if !ok {
		return domain.NotFound("agent", agent)
	}
	if a.Epoch != epoch {
		return domain.Conflict(domain.CodeStaleEpoch, "stale epoch")
	}
	a.LeaseHolder, a.LeaseExpiresAt = "", nil
	return nil
}

func (m *Model) WatchWork(ctx context.Context) (<-chan domain.WorkNotice, error) {
	ch := make(chan domain.WorkNotice)
	go func() { <-ctx.Done(); close(ch) }()
	return ch, nil
}

func (m *Model) WatchEvict(ctx context.Context) (<-chan domain.EvictNotice, error) {
	ch := make(chan domain.EvictNotice)
	go func() { <-ctx.Done(); close(ch) }()
	return ch, nil
}

// ---- Steps ------------------------------------------------------------------------

// CommitStep is the commit, checked then applied in the kernel's order
// (model.md §2.4 "What the commit checks").
func (m *Model) CommitStep(ctx context.Context, c domain.StepCommit, now time.Time) error {
	if err := domain.CommitPlaced(c); err != nil {
		return err
	}
	defer m.endWrites(m.pos)
	if err := domain.CheckCommitShape(c); err != nil {
		return err
	}
	if err := dead(ctx); err != nil {
		return err
	}
	a, ok := m.agents[c.AgentID]
	if !ok {
		return domain.NotFound("agent", c.AgentID)
	}
	switch {
	case a.Status == domain.AgentClosed:
		return domain.Conflict(domain.CodeAgentClosed, "closed")
	case a.Epoch != c.Epoch:
		m.cover.saw(SitFencedCommit)
		return domain.Conflict(domain.CodeStaleEpoch, "stale epoch")
	case a.LeaseHolder == "":
		// no claim behind the commit: never claimed (epoch 0) or released
		return domain.Conflict(domain.CodeStaleEpoch, "no claim")
	}
	k := skey(a.ID, c.Epoch)
	prev := m.steps[k]
	if len(prev) > 0 && prev[len(prev)-1].Final {
		return domain.Conflict(domain.CodeTurnFinal, "final")
	}
	if c.Step != len(prev)+1 {
		return domain.Conflict(domain.CodeStepOrder, "order")
	}
	if err := domain.CheckNotCut(*a, c.Step); err != nil {
		return err
	}
	out := c.Out
	if domain.TerminateOvertakes(a.Status, out.Status) {
		out.Status = ""
	}
	if out.Status != "" && out.Status != a.Status && !domain.ValidAgentTransition(a.Status, out.Status) {
		return domain.Conflict(domain.CodeInvalidTransition, "transition")
	}
	sends, err := domain.ExpandEndSession(*a, c.Epoch, c.Step, slices.Clone(out.Send), func() ([]domain.Agent, error) {
		return m.ListAgents(ctx, a.SessionID)
	})
	if err != nil {
		return err
	}
	spawned := map[string]bool{}
	for _, x := range sends {
		if x.Spawn != nil {
			spawned[string(x.To)] = true
		}
	}
	if len(spawned) > 0 && domain.DepthOf(a.Path)+1 > domain.MaxTreeDepth {
		return domain.ErrTreeTooDeep(a.Path)
	}
	for id := range spawned {
		if _, ok := m.agents[id]; ok {
			return domain.New(domain.CodeDuplicate, "agent exists")
		}
	}
	var binds []domain.Binding
	for _, x := range sends {
		if x.Spawn == nil {
			continue
		}
		binds = append(binds, domain.SpawnBinding(domain.Agent{ID: string(x.To)}, *a, x.Spawn))
		for _, b := range x.Spawn.Bindings {
			b.Session, b.Target = a.SessionID, domain.BindingTarget{Actor: string(x.To)}
			binds = append(binds, b)
		}
	}
	known := func(id string) bool { return spawned[id] }
	if err := m.checkBindings(a.SessionID, binds, known); err != nil {
		return err
	}
	lookup := func(id string) (*domain.Agent, error) {
		if x, ok := m.agents[id]; ok {
			cp := copyAgent(*x)
			return &cp, nil
		}
		return nil, nil
	}
	sameSession := func(id string) (*domain.Agent, error) {
		if x, ok := m.agents[id]; ok && x.SessionID == a.SessionID {
			cp := copyAgent(*x)
			return &cp, nil
		}
		return nil, nil
	}
	for _, b := range out.Subscribe {
		b.Session = a.SessionID
		if err := domain.CheckSubscribe(*a, b, domain.WithSpawned(*a, sends, sameSession)); err != nil {
			return err
		}
	}
	if err := m.checkBindings(a.SessionID, append(slices.Clone(binds), out.Subscribe...), known); err != nil {
		return err
	}
	if err := domain.CheckSends(*a, sends, lookup); err != nil {
		return err
	}
	for _, seq := range out.Consumed {
		switch x := m.message(seq); {
		case x == nil || x.ToAgent != a.ID:
			return domain.NotConsumable(a.ID, seq, "not its")
		case x.ProcessedAt != nil:
			return domain.NotConsumable(a.ID, seq, "consumed")
		case x.DeliverAt.After(now):
			return domain.NotConsumable(a.ID, seq, "not due")
		}
	}
	var withdraw []*domain.Message
	for _, wid := range domain.WithdrawIDs(out.Withdraw) {
		for _, x := range m.msgs {
			if x.SessionID != a.SessionID || x.ID != wid {
				continue
			}
			ok, err := domain.CheckWithdrawal(a.ID, *x)
			if err != nil {
				return err
			}
			if ok && !slices.Contains(withdraw, x) {
				withdraw = append(withdraw, x)
			}
		}
	}

	// apply
	wrote := map[string]bool{} // the kinds of the step's own rows
	own := func(entry string, pos int64) {
		wrote[entry] = true
		a.LedgerHead++
		m.index[a.ID] = append(m.index[a.ID], domain.ActorIndexRow{AgentID: a.ID, Index: a.LedgerHead, Pos: pos, Entry: entry, Epoch: c.Epoch, Step: c.Step})
	}
	after := m.pos
	for _, seq := range out.Consumed {
		if x := m.message(seq); x != nil && x.ToAgent == a.ID && x.ProcessedAt == nil {
			t := now
			x.ProcessedAt, x.ProcessedEpoch, x.ProcessedPos = &t, c.Epoch, m.next()
			own("processed", x.ProcessedPos)
			if a.Status == domain.AgentParked && x.Kind == domain.KindUnpark {
				m.cover.saw(SitUnpark)
			}
		}
	}
	stepPos := m.next()
	own(domain.EntryStep, stepPos)
	m.lastNode[a.ID] = c.Node
	for _, x := range withdraw {
		if x.ProcessedAt == nil {
			m.cover.saw(SitWithdraw)
			t := now
			x.ProcessedAt, x.ProcessedEpoch, x.ProcessedPos, x.Withdrawn = &t, c.Epoch, m.next(), true
			own(domain.EntryWithdrawn, x.ProcessedPos)
		}
	}
	heldBefore, _ := domain.HeldOf(a.State)
	if out.State != nil {
		a.State = copyRaw(out.State)
	}
	m.coverHeld(a, heldBefore, out.Consumed)
	if out.Projection != nil {
		a.Projection = copyRaw(out.Projection)
	}
	added := out.Meter.Plus(domain.Meter{domain.CounterSteps: 1})
	s := m.sessions[a.SessionID]
	var ancestors []*domain.Agent
	for _, id := range domain.AncestorIDs(*a) {
		if x := m.agents[id]; x != nil {
			ancestors = append(ancestors, x)
		}
	}
	status := out.Status
	if status == "" {
		status = a.Status
	}
	capSends, held := m.crossings(a, ancestors, s, added, status, c.Step)
	sends = append(sends, capSends...)
	if held {
		out.Status = domain.AgentParked
	}
	a.Meter, a.Subtree = a.Meter.Plus(added), a.Subtree.Plus(added)
	for _, x := range ancestors {
		x.Subtree = x.Subtree.Plus(added)
	}
	// the step's number among its session's: the counter before this commit, plus one
	sessionStep := s.Meter.Get(domain.CounterSteps) + 1
	s.Meter = s.Meter.Plus(added)
	a.LastSessionStep = sessionStep
	notes := out.Notes
	if len(notes) == 0 {
		notes = nil
	}
	epochs := map[int64]bool{c.Epoch: true}
	for _, st := range m.openTurn(a) {
		epochs[st.Epoch] = true
	}
	if len(epochs) >= 3 {
		m.cover.saw(SitTurnThreeEpochs)
	}
	if domain.DepthOf(a.Path) >= 2 {
		m.cover.saw(SitDeepMeter)
	}
	m.steps[k] = append(prev, copyStep(domain.TurnStep{AgentID: a.ID, Epoch: c.Epoch, Step: c.Step, Pos: stepPos, SessionStep: sessionStep,
		Entries: out.Recorded, Processed: out.Consumed, Meter: added, Final: out.Done, CommittedAt: now, Notes: notes, Projection: copyRaw(out.Projection)}))
	for i, x := range sends {
		switch {
		case x.Spawn != nil:
			child := copyAgent(x.Spawn.Agent)
			child.ID, child.SessionID, child.ParentID = string(x.To), a.SessionID, a.ID
			child.Granted = slices.Clone(x.Grant)
			if child.Status == "" {
				child.Status = domain.AgentInitializing
			}
			child.Path = a.Path + "/" + child.ID
			child.Meter, child.Subtree = nil, nil
			child.SpawnedSessionStep, child.LastSessionStep = sessionStep, 0
			child.InitialProjection = copyRaw(child.Projection)
			m.agents[child.ID] = &child
			caps := child.Caps
			if caps == nil {
				caps = []domain.Cap{}
			}
			granted := child.Granted
			if granted == nil {
				granted = []domain.Address{}
			}
			payload, _ := json.Marshal(map[string]any{"child": child.ID, "definition": child.DefinitionURN, "caps": caps, "granted": granted})
			own(domain.EntryEvent, m.event(a.SessionID, a.ID, c.Epoch, domain.LedgerEventSpawn, payload, now))
			own("message", m.insert(domain.SendMessage(*a, c.Epoch, c.Step, i, x, now), now))
		case x.To.IsActor():
			msg := domain.SendMessage(*a, c.Epoch, c.Step, i, x, now)
			if to := m.agents[msg.ToAgent]; to != nil && (to.Status == domain.AgentClosed || to.Status == domain.AgentClosing) {
				// not stored for a closed or closing actor; bounced to its sender, a
				// row of the kernel's (domain.Bounces)
				if domain.BouncesTo(msg, a) {
					m.cover.saw(SitSendToClosingBounces)
					m.insert(domain.BounceOf(msg, *to, domain.UndeliverableClosed, now), now)
				}
				continue
			}
			own("message", m.insert(msg, now))
		case x.To.IsOutside():
			if strings.HasPrefix(string(x.For), "participant:") && len(domain.ParticipantsOf(*s)) >= 2 {
				m.cover.saw(SitWhisper)
			}
			o := &domain.OutboxEvent{AgentID: x.To.OutsideActor(a.ID), Epoch: c.Epoch, For: x.For, Kind: x.Type,
				Payload: copyRaw(x.Body), TraceContext: x.Trace, CreatedAt: now, Pos: m.next()}
			if o.AgentID != a.ID {
				o.Epoch = m.agents[o.AgentID].Epoch
			}
			m.outbox = append(m.outbox, o)
			own("outbox", o.Pos)
		default:
			own(domain.EntryEvent, m.event(a.SessionID, a.ID, c.Epoch, x.Type, x.Body, now))
		}
	}
	// after every row of the step: the grants, in the order sent; then the
	// kernel's close of each child a terminate went to
	for _, x := range sends {
		if x.Spawn != nil || !x.To.IsActor() {
			continue
		}
		to := m.agents[string(x.To)]
		if to != nil && (to.Status == domain.AgentClosed || to.Status == domain.AgentClosing) {
			continue // not delivered: its grants with it
		}
		for _, g := range x.Grant {
			if to != nil && !slices.Contains(to.Granted, g) {
				to.Granted = append(to.Granted, g)
			}
		}
	}
	var closed []string // the actors this commit closes by a terminate (domain.NoteClosed)
	for _, x := range sends {
		to := m.agents[string(x.To)]
		if x.Spawn != nil || to == nil || !domain.Terminates(*a, *to, x) {
			continue
		}
		if !to.Status.Live() {
			live := false
			for _, d := range m.subtree(to) {
				live = live || (d != to && d.Status.Live())
			}
			if !live {
				m.cover.saw(SitTerminateEndedNone)
			}
		}
		for _, d := range m.subtree(to) {
			switch {
			case !d.Status.Live():
			case d == to:
				d.Status = domain.AgentClosing
				closed = append(closed, d.ID)
			default:
				m.closing(d, now, domain.EndReasonTerminated)
				closed = append(closed, d.ID)
			}
		}
	}
	// a closing actor's spawns are born closing (its terminate reaches them)
	if a.Status == domain.AgentClosing {
		for _, x := range sends {
			if child := m.agents[string(x.To)]; x.Spawn != nil && child != nil && child.Status == domain.AgentInitializing {
				m.cover.saw(SitClosingSpawns)
				m.closing(child, now, domain.EndReasonTerminated)
				closed = append(closed, child.ID)
			}
		}
	}
	if len(out.Labels) > 0 {
		if s.Labels == nil {
			s.Labels = map[string]string{}
		}
		for k, v := range out.Labels {
			s.Labels[k] = v
		}
	}
	if out.Done {
		a.TurnCount++
		a.FailedTurns = 0
		a.FinalEpoch = c.Epoch
		t := now
		a.LastTurnAt = &t
		a.StateRelease = s.Release
	}
	if out.Status != "" && out.Status != a.Status {
		// a commit that moves its actor to closing ends its live
		// descendants in the same commit, after the actor's own transition:
		// parents first, level by level, oldest first (an actor's own close
		// ends its subtree, as a terminate does)
		var ended []*domain.Agent
		if out.Status == domain.AgentClosing {
			for _, d := range m.subtree(a) {
				if d != a && d.Status.Live() {
					ended = append(ended, d)
				}
			}
		}
		if out.Status == domain.AgentClosing && domain.TerminatesItself(a.ID, out.Send) {
			a.Status = domain.AgentClosing // its own terminate is the one (domain.TerminatesItself)
		} else {
			m.transition(a, out.Status, now, domain.EndReasonTerminated, stepPos)
		}
		if len(ended) > 0 {
			m.cover.saw(SitOwnCloseEndsChildren)
		}
		for _, d := range ended {
			if d.ParentID == a.ID && d.Status == domain.AgentParked {
				m.cover.saw(SitOwnCloseParked)
			}
			if d.ParentID == a.ID && slices.ContainsFunc(sends, func(x domain.Send) bool { return x.Spawn != nil && string(x.To) == d.ID }) {
				m.cover.saw(SitOwnCloseSpawn)
			}
			m.closing(d, now, domain.EndReasonTerminated)
			closed = append(closed, d.ID)
		}
	}
	if len(closed) > 0 {
		// the step says what it closed, last among its notes
		st := &m.steps[k][len(m.steps[k])-1]
		st.Notes = domain.WithClosed(st.Notes, closed)
	}
	m.deliver(a.SessionID, after, "")
	for _, b := range binds {
		m.addBinding(b)
	}
	for _, b := range out.Subscribe {
		b.Session = a.SessionID
		m.addBinding(b)
		if b.StartNow {
			m.cover.saw(SitStartNow)
		}
		if a.Status == domain.AgentClosed && b.Target.Actor == a.ID {
			m.madeClosing[b.ID] = true
			m.cover.saw(SitMadeClosing)
		}
	}
	if wrote["processed"] && wrote[domain.EntryWithdrawn] && wrote["message"] {
		m.cover.saw(SitEveryEntryKind)
	}
	return nil
}

// crossings is the meter's rule, written out (model.md §2.7): every scope
// the commit counts in (the actor's own, its subtree, each ancestor's
// subtree nearest first, the session), every cap of that scope, every
// threshold the sum passes (before < At <= after) is reached; a stop at or
// past which the commit adds to its counter holds a running or
// initializing actor. What the commit writes after its own sends: one
// cap_reached per threshold reached, and for a hold, a cap_reached per stop
// not newly reached, then the park fact.
func (m *Model) crossings(a *domain.Agent, ancestors []*domain.Agent, s *domain.Session, added domain.Meter, status domain.AgentStatus, step int) ([]domain.Send, bool) {
	type scope struct {
		scope domain.CapScope
		actor string
		spent domain.Meter
		caps  []domain.Cap
	}
	scopes := []scope{{domain.CapActor, a.ID, a.Meter, domain.CapsOf(a.Caps, domain.CapActor)}, {domain.CapSubtree, a.ID, a.Subtree, domain.CapsOf(a.Caps, domain.CapSubtree)}}
	for _, x := range ancestors {
		scopes = append(scopes, scope{domain.CapSubtree, x.ID, x.Subtree, domain.CapsOf(x.Caps, domain.CapSubtree)})
	}
	scopes = append(scopes, scope{domain.CapSession, "", s.Meter, domain.CapsOf(s.Caps, domain.CapSession)})
	var reached, stops []domain.CapReached
	for _, sc := range scopes {
		for _, cp := range sc.caps {
			add := added[cp.Counter]
			before := sc.spent[cp.Counter]
			after := before + add
			for _, t := range cp.Thresholds {
				r := domain.CapReached{Counter: cp.Counter, Scope: sc.scope, Actor: sc.actor, At: t.At, Spent: after, Action: t.Action}
				if before < t.At && t.At <= after {
					reached = append(reached, r)
					switch sc.scope {
					case domain.CapSubtree:
						m.cover.saw(SitSubtreeCapReached)
					case domain.CapSession:
						m.cover.saw(SitSessionCapReached)
					}
					if t.Action == domain.CapNotify {
						m.cover.saw(SitCapNotify)
					}
				}
				if t.Action == domain.CapStop && add > 0 && after >= t.At {
					stops = append(stops, r)
				}
			}
		}
	}
	var sends []domain.Send
	for _, r := range reached {
		sends = append(sends, domain.CapReachedSend(r))
	}
	if len(stops) == 0 || (status != domain.AgentRunning && status != domain.AgentInitializing) {
		return sends, false
	}
	for _, st := range stops {
		if !slices.Contains(reached, st) {
			sends = append(sends, domain.CapReachedSend(st))
		}
	}
	m.cover.saw(SitCapStop)
	park, _ := json.Marshal(map[string]any{"reason": domain.ParkReasonCapReached, "step": step,
		"error": fmt.Sprintf("the %s cap on %s was reached", stops[0].Scope, stops[0].Counter)})
	return append(sends, domain.Send{To: domain.ToNoOne, Type: domain.LedgerEventPark, Body: park}), true
}

// MarkPartitionErasing is Sessions.MarkPartitionErasing: the later until
// kept, a zero one clearing.
func (m *Model) MarkPartitionErasing(ctx context.Context, app, partition string, until time.Time) error {
	if err := domain.ValidPartitionMark(app, partition); err != nil {
		return err
	}
	if err := dead(ctx); err != nil {
		return err
	}
	k := [2]string{app, partition}
	if until.IsZero() {
		delete(m.erasing, k)
		return nil
	}
	if m.erasing == nil {
		m.erasing = map[[2]string]time.Time{}
	}
	if have, ok := m.erasing[k]; !ok || until.After(have) {
		m.erasing[k] = until
	}
	return nil
}

// AdvanceClock is Sessions.AdvanceClock: the session's messages due later
// than now moved earlier by by, its offset grown, a clock_advanced fact
// (the model keeps no notices).
func (m *Model) AdvanceClock(ctx context.Context, session string, by time.Duration, now time.Time) (domain.ClockAdvance, error) {
	if err := domain.ValidClockAdvance(by); err != nil {
		return domain.ClockAdvance{}, err
	}
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return domain.ClockAdvance{}, err
	}
	s, ok := m.sessions[session]
	if !ok {
		return domain.ClockAdvance{}, domain.NotFound("session", session)
	}
	if s.Status == domain.SessionArchived {
		return domain.ClockAdvance{}, domain.ErrSessionArchived(session)
	}
	n := 0
	for _, x := range m.msgs {
		if x.SessionID != session || x.ProcessedAt != nil || !x.DeliverAt.After(now) {
			continue
		}
		m.cover.saw(SitAdvanceMoves)
		if x.DeliverAt = x.DeliverAt.Add(-by); !x.DeliverAt.After(now) {
			n++
		}
	}
	s.ClockOffset += by
	after := m.pos
	ev := domain.ClockAdvancedEvent(by, s.ClockOffset, n)
	m.event(session, "", 0, ev.Kind, ev.Payload, now)
	m.deliver(session, after, "")
	return domain.ClockAdvance{Offset: s.ClockOffset, Due: n}, nil
}

func (m *Model) AppendEvents(ctx context.Context, session string, evs []domain.LedgerEvent, now time.Time) error {
	defer m.endWrites(m.pos)
	if err := dead(ctx); err != nil {
		return err
	}
	if s, ok := m.sessions[session]; !ok {
		return domain.NotFound("session", session)
	} else if s.Status == domain.SessionArchived {
		return domain.ErrSessionArchived(session)
	}
	for _, e := range evs {
		if e.AgentID == "" {
			continue
		}
		if a, ok := m.agents[e.AgentID]; !ok || a.SessionID != session {
			return domain.NotFound("agent", e.AgentID)
		}
	}
	after := m.pos
	for _, e := range evs {
		m.event(session, e.AgentID, 0, e.Kind, e.Payload, now)
	}
	m.deliver(session, after, "")
	return nil
}

func (m *Model) LoadSteps(_ context.Context, agent string, epoch int64) ([]domain.TurnStep, error) {
	if _, ok := m.agents[agent]; !ok {
		return nil, domain.NotFound("agent", agent)
	}
	var out []domain.TurnStep
	for _, st := range m.steps[skey(agent, epoch)] {
		out = append(out, copyStep(st))
	}
	return out, nil
}

// ---- Ledger -----------------------------------------------------------------------

func (m *Model) LedgerSince(_ context.Context, session string, after int64, limit int) ([]domain.LedgerEntry, error) {
	var out []domain.LedgerEntry
	for _, x := range m.msgs {
		if x.SessionID != session {
			continue
		}
		if x.Seq > after {
			out = append(out, domain.LedgerEntry{Pos: x.Seq, Entry: "message", Kind: string(x.Kind), FromAgent: x.FromAgent, ToAgent: x.ToAgent, Seq: x.Seq,
				Payload: copyRaw(x.Payload), At: x.CreatedAt, Epoch: x.ProcessedEpoch, TraceContext: x.TraceContext, DeliverAt: domain.DueLater(x.DeliverAt, x.CreatedAt)})
		}
		if x.ProcessedPos > after && x.ProcessedAt != nil {
			out = append(out, domain.LedgerEntry{Pos: x.ProcessedPos, Entry: domain.ProcessedEntry(*x), Kind: string(x.Kind), FromAgent: x.FromAgent, ToAgent: x.ToAgent, Seq: x.Seq,
				Payload: copyRaw(x.Payload), At: *x.ProcessedAt, Epoch: x.ProcessedEpoch, TraceContext: x.TraceContext})
		}
	}
	for _, o := range m.outbox {
		if a := m.agents[o.AgentID]; a != nil && a.SessionID == session && o.Pos > after {
			out = append(out, domain.LedgerEntry{Pos: o.Pos, Entry: "outbox", Kind: o.Kind, FromAgent: o.AgentID, Payload: copyRaw(o.Payload), At: o.CreatedAt, Epoch: o.Epoch, TraceContext: o.TraceContext, For: o.For})
		}
	}
	for _, e := range m.events {
		if e.Session == session && e.Pos > after {
			out = append(out, domain.LedgerEntry{Pos: e.Pos, Entry: domain.EntryEvent, Kind: e.Kind, FromAgent: e.Agent, Payload: copyRaw(e.Payload), At: e.At, Epoch: e.Epoch})
		}
	}
	for _, st := range m.allSteps(session) {
		if st.Pos > after {
			sc := copyStep(st)
			out = append(out, domain.LedgerEntry{Pos: st.Pos, Entry: domain.EntryStep, FromAgent: st.AgentID, At: st.CommittedAt, Epoch: st.Epoch, Step: &sc})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	for i := range out {
		out[i].OriginPos, out[i].ForkPoint = m.origin[out[i].Pos], m.forkPoint(session, out[i].Pos)
	}
	return out, nil
}

func (m *Model) allSteps(session string) []domain.TurnStep {
	var out []domain.TurnStep
	for _, st := range m.steps {
		for _, x := range st {
			if a := m.agents[x.AgentID]; a != nil && a.SessionID == session {
				out = append(out, x)
			}
		}
	}
	return out
}

func (m *Model) LedgerEvents(_ context.Context, session string, kinds []string, after int64, limit int) ([]domain.LedgerEntry, error) {
	var out []domain.LedgerEntry
	for _, e := range m.events {
		if e.Session != session || e.Pos <= after || (len(kinds) > 0 && !slices.Contains(kinds, e.Kind)) {
			continue
		}
		out = append(out, domain.LedgerEntry{Pos: e.Pos, Entry: domain.EntryEvent, Kind: e.Kind, FromAgent: e.Agent, Payload: copyRaw(e.Payload), At: e.At, Epoch: e.Epoch, OriginPos: m.origin[e.Pos], ForkPoint: m.forkPoint(session, e.Pos)})
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// sessionSteps is the snapshot's read of the steps of session by position:
// those committed after since (zero: any time), at most limit.
func (m *Model) sessionSteps(session string, since time.Time, limit int) []domain.TurnStep {
	var out []domain.TurnStep
	for _, st := range m.allSteps(session) {
		if since.IsZero() || st.CommittedAt.After(since) {
			out = append(out, copyStep(st))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:] // the newest
	}
	return out
}

func (m *Model) ActorLedger(ctx context.Context, session, agent string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	a, ok := m.agents[agent]
	if !ok || a.SessionID != session {
		return nil, nil
	}
	rows := m.index[agent]
	var out []domain.ActorEntry
	add := func(i int) bool {
		out = append(out, m.actorEntry(rows[i]))
		return limit <= 0 || len(out) < limit
	}
	if backward {
		i := len(rows) - 1
		if from > 0 && from <= int64(len(rows)) {
			i = int(from) - 1
		}
		for ; i >= 0 && add(i); i-- {
		}
		return out, nil
	}
	if from < 1 {
		from = 1
	}
	for i := int(from) - 1; i < len(rows) && add(i); i++ {
	}
	return out, nil
}

func (m *Model) actorEntry(r domain.ActorIndexRow) domain.ActorEntry {
	e := domain.ActorEntry{Index: r.Index, Kind: domain.ActorEntryKindOf(r.Entry), Entry: r.Entry, Epoch: r.Epoch, Step: r.Step, Pos: r.Pos}
	switch r.Entry {
	case "processed", domain.EntryWithdrawn, "message":
		for _, x := range m.msgs {
			if (r.Entry == "message" && x.Seq == r.Pos) || (r.Entry != "message" && x.ProcessedPos == r.Pos && x.ToAgent == r.AgentID) {
				e.Type, e.Seq, e.From, e.To, e.Body, e.At = string(x.Kind), x.Seq, x.FromAgent, x.ToAgent, copyRaw(x.Payload), x.CreatedAt
				if r.Entry != "message" && x.ProcessedAt != nil {
					e.At = *x.ProcessedAt
				}
				break
			}
		}
	case domain.EntryStep:
		for _, st := range m.steps[skey(r.AgentID, r.Epoch)] {
			if st.Step == r.Step {
				sc := copyStep(st)
				sc.Projection = nil // the ledger shows a step without its projection (every store's ledger read does)
				e.Type, e.From, e.Body, e.At, e.Recorded = domain.EntryStep, st.AgentID, sc.Entries, st.CommittedAt, &sc
				break
			}
		}
	case "outbox":
		for _, o := range m.outbox {
			if o.Pos == r.Pos {
				e.Type, e.From, e.At, e.Body = o.Kind, o.AgentID, o.CreatedAt, copyRaw(o.Payload)
				break
			}
		}
	case domain.EntryEvent:
		for _, x := range m.events {
			if x.Pos == r.Pos {
				e.Type, e.From, e.At, e.Body = x.Kind, x.Agent, x.At, copyRaw(x.Payload)
				break
			}
		}
	}
	return e
}

// SessionSnapshot is every part the query asks for of every session it names,
// read one after the other: the model is single-threaded, so they are one
// snapshot. The ids that name no session are absent, and none naming one is
// not_found.session (domain.SnapshotQuery).
func (m *Model) SessionSnapshot(ctx context.Context, q domain.SnapshotQuery) ([]domain.SessionSnapshot, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	ids, err := q.Sessions()
	if err != nil {
		return nil, err
	}
	var all []domain.SessionSnapshot
	for _, id := range ids {
		out, err := m.sessionSnapshot(ctx, id, q)
		if domain.HasCode(err, "not_found.session") {
			continue
		}
		if err != nil {
			return nil, err
		}
		all = append(all, out)
	}
	if len(all) == 0 {
		return nil, domain.NotFound("session", ids[0])
	}
	return all, nil
}

// sessionSnapshot is one session's snapshot on q.
func (m *Model) sessionSnapshot(ctx context.Context, id string, q domain.SnapshotQuery) (domain.SessionSnapshot, error) {
	var out domain.SessionSnapshot
	var err error
	if out.Session, err = m.GetSession(ctx, id); err != nil {
		return out, err
	}
	out.Agents, _ = m.ListAgents(ctx, id)
	out.Head = m.head(id)
	if q.Ledger {
		out.Entries, _ = m.LedgerSince(ctx, id, q.AfterPos, q.Limit)
	}
	switch {
	case q.Steps && q.Ledger:
		out.Steps = q.StepsOfRows(out.Entries)
	case q.Steps:
		out.Steps = m.sessionSteps(id, q.StepsCommittedSince, q.StepLimit)
	}
	if len(q.EventKinds) > 0 {
		out.Events, _ = m.LedgerEvents(ctx, id, q.EventKinds, 0, 0)
	}
	if q.Wakes {
		for _, x := range m.msgs {
			if x.SessionID == id && x.Kind == domain.KindWake && x.ProcessedAt == nil {
				out.Wakes = append(out.Wakes, copyMsg(*x))
			}
		}
	}
	if q.Outside {
		if out.Outside, err = m.OutsideSince(ctx, id, q.OutsideAfter, q.OutsideLimit); err != nil {
			return out, err
		}
	}
	if q.Bindings {
		out.Bindings, _ = m.ListBindings(ctx, id)
	}
	return out, nil
}

// head is a session's ledger head: the highest position a row of it holds,
// an actor's close included.
func (m *Model) head(session string) int64 {
	var head int64
	for _, x := range m.msgs {
		if x.SessionID == session {
			head = max(head, x.Seq, x.ProcessedPos)
		}
	}
	for _, o := range m.outbox {
		if a := m.agents[o.AgentID]; a != nil && a.SessionID == session {
			head = max(head, o.Pos)
		}
	}
	for _, e := range m.events {
		if e.Session == session {
			head = max(head, e.Pos)
		}
	}
	for _, st := range m.allSteps(session) {
		head = max(head, st.Pos)
	}
	for _, a := range m.agents {
		if a.SessionID == session {
			head = max(head, a.ClosedPos)
		}
	}
	return head
}

// ---- the lifecycle calls owed to the resource modules ------------------------------

// usesOf is the modules a session's pinned params say its app uses: the
// keys of params.uses, in name order.
func usesOf(s domain.Session) []string {
	var p struct {
		Uses map[string]json.RawMessage `json:"uses"`
	}
	_ = json.Unmarshal(s.Params, &p)
	names := make([]string, 0, len(p.Uses))
	for n := range p.Uses {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// owe is a lifecycle change's owed calls (model.md §2, docs/2026-10-04-design-resource.md
// §1): one per module the app uses, carrying the session as it is; a
// deleted call supersedes the session's other owed calls.
func (m *Model) owe(s domain.Session, call string, renames map[string]string) {
	names := usesOf(s)
	if len(names) == 0 {
		return
	}
	if call == domain.ModuleSessionDeleted {
		kept := []domain.LifecycleCall{}
		for _, c := range m.owed {
			if c.Session != s.ID || c.Call == domain.ModuleSessionPurged {
				kept = append(kept, c)
			}
		}
		m.owed = kept
	}
	for _, n := range names {
		m.lastCall++
		c := domain.LifecycleCall{ID: m.lastCall, Session: s.ID, App: s.App, Partition: s.Partition, Revision: s.Revision, Module: n, Call: call}
		if call == domain.ModuleSessionForked {
			c.From, c.At, c.Actors = s.ForkedFrom.Session, s.ForkedFrom.At, map[string]string{}
			for k, v := range renames {
				c.Actors[k] = v
			}
		}
		m.owed = append(m.owed, c)
	}
}

func (m *Model) OwedLifecycleCalls(ctx context.Context, session string, limit int) ([]domain.LifecycleCall, error) {
	if err := dead(ctx); err != nil {
		return nil, err
	}
	out := []domain.LifecycleCall{}
	for _, c := range domain.OwedOrder(m.owed) {
		if session != "" && c.Session != session {
			continue
		}
		if c.AttemptedAt != nil {
			at := *c.AttemptedAt
			c.AttemptedAt = &at
		}
		if limit > 0 && len(out) >= limit {
			break
		}
		if c.Actors != nil {
			a := map[string]string{}
			for k, v := range c.Actors {
				a[k] = v
			}
			c.Actors = a
		}
		out = append(out, c)
	}
	return out, nil
}

func (m *Model) DeferLifecycleCall(ctx context.Context, sessionID string, id int64, at time.Time) error {
	if err := dead(ctx); err != nil {
		return err
	}
	for i := range m.owed {
		if m.owed[i].ID == id && m.owed[i].Session == sessionID {
			t := at
			m.owed[i].AttemptedAt = &t
			break
		}
	}
	return nil
}

func (m *Model) AckLifecycleCall(ctx context.Context, sessionID string, id int64) error {
	if err := dead(ctx); err != nil {
		return err
	}
	for i, c := range m.owed {
		if c.ID == id && c.Session == sessionID {
			m.owed = append(m.owed[:i:i], m.owed[i+1:]...)
			m.cover.saw(SitOwedAcked)
			break
		}
	}
	return nil
}
