package stress

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Store is what the stress test drives: the kernel's eight interfaces.
type Store interface {
	domain.Sessions
	domain.Actors
	domain.Participants
	domain.Inbox
	domain.Bindings
	domain.Claims
	domain.Steps
	domain.Ledger
}

// Snapshot is everything observable about the sessions a run made, through
// every read method of the eight interfaces, normalized (Normalize) so that
// a store and the model compare field by field.
type Snapshot struct {
	Sessions map[string]*SessionView `json:"sessions"`
	// Gone are the agents of deleted sessions: each must read not_found.
	Gone map[string]string `json:"gone,omitempty"`
	// Find is FindSessions under a few filters, as session ids.
	Find map[string][]string `json:"find"`
	// Partitions is ListPartitions of the app.
	Partitions []domain.PartitionSummary `json:"partitions"`
	// Owed is every lifecycle call owed to the resource modules, oldest
	// first (OwedLifecycleCalls of every session).
	Owed []domain.LifecycleCall `json:"owed,omitempty"`
}

// SessionView is one session as every read sees it. A nil view is a
// session that reads not_found (deleted).
type SessionView struct {
	Session  domain.Session                 `json:"session"`
	Agents   []domain.Agent                 `json:"agents"`
	Bindings []domain.Binding               `json:"bindings"`
	Ledger   []domain.LedgerEntry           `json:"ledger"`
	Events   []domain.LedgerEntry           `json:"events"`
	Facts    []domain.LedgerEntry           `json:"facts"` // LedgerEvents narrowed to a few kinds
	Steps    []domain.TurnStep              `json:"steps"`
	Outside  []domain.OutsideEntry          `json:"outside"`
	Backlog  []domain.StreamEntry           `json:"backlog"`
	Due      map[string][]domain.Message    `json:"due"`
	Own      map[string][]domain.ActorEntry `json:"own"`
	Back     map[string][]domain.ActorEntry `json:"back"`
	Turn     map[string][]domain.TurnStep   `json:"turn"` // LoadSteps at the agent's current epoch
	Head     int64                          `json:"head"` // SessionSnapshot's ledger head
}

// App is the one app the stress world's sessions belong to.
const App = "stress"

var factKinds = []string{domain.LedgerEventSpawn, domain.TypeCapReached, domain.LedgerEventPark, string(domain.KindChildEvent)}

// Observe reads sessions (and the agents of gone ones) from s at now. A
// read that fails is returned as an error (a store that cannot be read is
// a failure of its own).
func Observe(ctx context.Context, s Store, sessions []string, gone map[string]string, now time.Time) (*Snapshot, error) {
	snap, err := ObserveSessions(ctx, s, sessions, now)
	if err != nil {
		return nil, err
	}
	if len(gone) > 0 {
		snap.Gone = map[string]string{}
		for agent := range gone {
			_, err := s.GetAgent(ctx, agent)
			_, perr := s.PeekDue(ctx, agent, now)
			snap.Gone[agent] = domain.CodeOf(err) + "/" + domain.CodeOf(perr)
		}
	}
	filters := map[string]domain.SessionFilter{
		"app":      {App: App, Limit: 1000},
		"running":  {App: App, Status: domain.SessionRunning, Limit: 1000},
		"closed":   {App: App, Status: domain.SessionClosed, Limit: 1000},
		"archived": {App: App, Status: domain.SessionArchived, Limit: 1000},
		"phase-a":  {App: App, Labels: map[string]string{"phase": "a"}, Limit: 1000},
		"part-x":   {App: App, Partition: "x", Limit: 1000},
		"subj-u1":  {App: App, Participant: "u1", Limit: 1000},
		"top2":     {App: App, Limit: 2},
	}
	for name, f := range filters {
		found, err := s.FindSessions(ctx, f)
		if err != nil {
			return nil, fmt.Errorf("find %s: %w", name, err)
		}
		ids := []string{}
		for _, x := range found {
			ids = append(ids, x.ID)
		}
		snap.Find[name] = ids
	}
	parts, err := s.ListPartitions(ctx, App)
	if err != nil {
		return nil, fmt.Errorf("partitions: %w", err)
	}
	snap.Partitions = parts
	if snap.Owed, err = s.OwedLifecycleCalls(ctx, "", 0); err != nil {
		return nil, fmt.Errorf("owed lifecycle calls: %w", err)
	}
	return snap, nil
}

// ObserveSessions is Observe of the sessions alone: what one operation on
// them can change (no deleted agents, no finds, no partitions).
func ObserveSessions(ctx context.Context, s Store, sessions []string, now time.Time) (*Snapshot, error) {
	return ObserveAgents(ctx, s, sessions, nil, now)
}

// ObserveAgents is ObserveSessions with each agent's own reads (what is
// due, its own ledger, its turn) made only for the agents in only (nil:
// every agent): the session-wide reads still see every row.
func ObserveAgents(ctx context.Context, s Store, sessions []string, only map[string]bool, now time.Time) (*Snapshot, error) {
	snap := &Snapshot{Sessions: map[string]*SessionView{}, Find: map[string][]string{}}
	for _, id := range sessions {
		v, err := observeSession(ctx, s, id, only, now)
		if err != nil {
			return nil, fmt.Errorf("session %s: %w", id, err)
		}
		snap.Sessions[id] = v
	}
	return snap, nil
}

func observeSession(ctx context.Context, s Store, id string, only map[string]bool, now time.Time) (*SessionView, error) {
	ses, err := s.GetSession(ctx, id)
	if domain.HasCode(err, "not_found") {
		// gone: every read of it must agree
		if _, err := s.ListAgents(ctx, id); !domain.HasCode(err, "not_found") {
			return nil, fmt.Errorf("GetSession is not_found but ListAgents says %v", err)
		}
		if l, err := s.LedgerSince(ctx, id, 0, 0); err != nil || len(l) > 0 {
			return nil, fmt.Errorf("a gone session's ledger reads %d rows (%v)", len(l), err)
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	v := &SessionView{Session: ses, Due: map[string][]domain.Message{}, Own: map[string][]domain.ActorEntry{},
		Back: map[string][]domain.ActorEntry{}, Turn: map[string][]domain.TurnStep{}}
	if v.Agents, err = s.ListAgents(ctx, id); err != nil {
		return nil, err
	}
	if v.Bindings, err = s.ListBindings(ctx, id); err != nil {
		return nil, err
	}
	if v.Ledger, err = s.LedgerSince(ctx, id, 0, 0); err != nil {
		return nil, err
	}
	if v.Events, err = s.LedgerEvents(ctx, id, nil, 0, 0); err != nil {
		return nil, err
	}
	if v.Facts, err = s.LedgerEvents(ctx, id, factKinds, 0, 0); err != nil {
		return nil, err
	}
	// every step of the session, the snapshot's own read of them (no ledger
	// read), which snapshotAgrees holds against the steps of the ledger's
	// step rows
	steps, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{id}, Steps: true})
	if err != nil {
		return nil, err
	}
	v.Steps = steps.Steps
	if v.Outside, err = s.OutsideSince(ctx, id, 0, 0); err != nil {
		return nil, err
	}
	if v.Backlog, err = s.StreamBacklog(ctx, domain.StreamQuery{Session: id}); err != nil {
		return nil, err
	}
	if v.Head, err = snapshotAgrees(ctx, s, v); err != nil {
		return nil, err
	}
	for _, a := range v.Agents {
		if only != nil && !only[a.ID] {
			continue
		}
		if v.Due[a.ID], err = s.PeekDue(ctx, a.ID, now); err != nil {
			return nil, err
		}
		if v.Own[a.ID], err = s.ActorLedger(ctx, id, a.ID, 0, 0, false); err != nil {
			return nil, err
		}
		if v.Back[a.ID], err = s.ActorLedger(ctx, id, a.ID, 0, 3, true); err != nil {
			return nil, err
		}
		if a.Epoch > 0 {
			if v.Turn[a.ID], err = s.LoadSteps(ctx, a.ID, a.Epoch); err != nil {
				return nil, err
			}
		}
	}
	return v, nil
}

// snapshotAgrees reads the session whole (SessionSnapshot) and says where
// it disagrees with the parts v read one call at a time (nothing writes
// between them here), returning its head; its steps, the steps of the
// ledger's step rows, are held against the snapshot's read of every step
// (v.Steps). A part a store pages (LedgerSince, and the steps, at 1000
// when no limit is given) is compared when it is shorter than a page.
func snapshotAgrees(ctx context.Context, s Store, v *SessionView) (int64, error) {
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{v.Session.ID}, Ledger: true, Steps: true, EventKinds: factKinds, Outside: true, Bindings: true})
	if err != nil {
		return 0, fmt.Errorf("snapshot: %w", err)
	}
	parts := []struct {
		name      string
		got, want any
		paged     int
	}{
		{"session", snap.Session, v.Session, 0}, {"agents", snap.Agents, v.Agents, 0}, {"bindings", snap.Bindings, v.Bindings, 0},
		{"facts", snap.Events, v.Facts, 0}, {"outside", snap.Outside, v.Outside, 0},
		{"ledger", snap.Entries, v.Ledger, len(v.Ledger)}, {"steps", snap.Steps, v.Steps, len(v.Steps)},
	}
	for _, x := range parts {
		if x.paged >= 1000 {
			continue
		}
		// compact first: equal compact JSON is equal indented JSON, and the
		// indented diff is only made for a part that differs
		w, _ := json.Marshal(x.want)
		g, _ := json.Marshal(x.got)
		if bytes.Equal(w, g) {
			continue
		}
		if d := Diff(JSON(x.want), JSON(x.got), 3); d != "" {
			return 0, fmt.Errorf("SessionSnapshot's %s disagrees with its own read:\n%s", x.name, d)
		}
	}
	var head int64
	for _, e := range v.Ledger {
		head = max(head, e.Pos)
	}
	for _, a := range v.Agents {
		head = max(head, a.ClosedPos)
	}
	if len(v.Ledger) < 1000 && snap.Head != head {
		return 0, fmt.Errorf("SessionSnapshot's head is %d, its last row or close %d", snap.Head, head)
	}
	return snap.Head, nil
}

// ---- normalization ------------------------------------------------------------

// Positions is the normalizer of ledger positions. Positions are a store's
// own numbers (Postgres draws them from a sequence that skips, and all
// three share one sequence between sessions), so they are compared by
// their place among the points that exist: the rows, and the positions
// actors closed at (domain.Agent.ClosedPos). A root killed closes at a
// position of its own that no row holds, and two roots killed one after
// the other close at two such positions with no row between: they are
// points, so the one that closed first stays first (the bounce rule asks
// who closed first, and a fork reads a close by its place). Every store
// closes in the same order the model does, so the points of a store and of
// the model match one for one. The k-th point is 2k, a value between the
// k-th and the (k+1)-th point is 2k+1 (a position a store's sequence
// skipped, say, which only its place among the points can name), 0 stays
// 0.
type Positions struct{ rows []int64 }

// PositionsOf is the normalizer over every row and every close of snap's
// sessions.
func PositionsOf(snap *Snapshot) Positions {
	seen := map[int64]bool{}
	for _, v := range snap.Sessions {
		if v == nil {
			continue
		}
		for _, e := range v.Ledger {
			seen[e.Pos] = true
		}
		for _, a := range v.Agents {
			if a.ClosedPos > 0 {
				seen[a.ClosedPos] = true
			}
		}
	}
	p := Positions{}
	for x := range seen {
		p.rows = append(p.rows, x)
	}
	sort.Slice(p.rows, func(i, j int) bool { return p.rows[i] < p.rows[j] })
	return p
}

// Of is p's normal form.
func (p Positions) Of(pos int64) int64 {
	if pos <= 0 {
		return pos
	}
	k := sort.Search(len(p.rows), func(i int) bool { return p.rows[i] >= pos })
	if k < len(p.rows) && p.rows[k] == pos {
		return 2 * int64(k+1)
	}
	return 2*int64(k) + 1
}

var deliveryID = regexp.MustCompile(`^bind:(.*):(\d+)$`)
var terminateID = regexp.MustCompile(`^terminate-(.*)-\d+$`)

func (p Positions) msgID(id string) string {
	if m := deliveryID.FindStringSubmatch(id); m != nil {
		n, _ := strconv.ParseInt(m[2], 10, 64)
		return fmt.Sprintf("bind:%s:@%d", m[1], p.Of(n))
	}
	// the kernel's own terminate rows: each store numbers them its own way
	if m := terminateID.FindStringSubmatch(id); m != nil {
		return "terminate-" + m[1] + "-#"
	}
	return id
}

func tm(t time.Time) time.Time {
	if t.IsZero() {
		return time.Time{}
	}
	return t.UTC().Truncate(time.Microsecond)
}

func tmp(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	x := tm(*t)
	return &x
}

// Canon is raw JSON in canonical form (keys sorted, no whitespace); nil
// for nothing, null or an empty document. Positions inside the documents
// the kernel writes with them (fork marks) are normalized by the caller.
func Canon(raw json.RawMessage) json.RawMessage {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	canonMu.Lock()
	c, ok := canonCache[string(raw)]
	canonMu.Unlock()
	if ok {
		return c
	}
	c = canon(raw)
	canonMu.Lock()
	if len(canonCache) > 200_000 {
		canonCache = map[string]json.RawMessage{}
	}
	canonCache[string(raw)] = c
	canonMu.Unlock()
	return c
}

// canonCache holds the canonical form of documents already seen: the same
// payloads are read again after every operation.
var (
	canonMu    sync.Mutex
	canonCache = map[string]json.RawMessage{}
)

func canon(raw json.RawMessage) json.RawMessage {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return json.RawMessage(strconv.Quote("!invalid json: " + string(raw)))
	}
	if v == nil {
		return nil
	}
	out, _ := json.Marshal(v)
	return out
}

func (p Positions) payload(kind string, raw json.RawMessage) json.RawMessage {
	c := Canon(raw)
	if kind != domain.LedgerEventFork && kind != domain.LedgerEventForked {
		return c
	}
	var v map[string]any
	if json.Unmarshal(c, &v) != nil {
		return c
	}
	if at, ok := v["at"].(float64); ok {
		v["at"] = fmt.Sprintf("@%d", p.Of(int64(at)))
	}
	out, _ := json.Marshal(v)
	return out
}

func meter(m domain.Meter) domain.Meter { return m.Clone() }

func (p Positions) Session(s domain.Session) domain.Session {
	s.Params, s.Manifest = Canon(s.Params), Canon(s.Manifest)
	if len(s.Labels) == 0 {
		s.Labels = nil
	}
	if len(s.Grants) == 0 {
		s.Grants = nil
	}
	if len(s.Caps) == 0 {
		s.Caps = nil
	}
	s.Meter = meter(s.Meter)
	s.CreatedAt, s.ClosedAt = tm(s.CreatedAt), tmp(s.ClosedAt)
	if s.ForkedFrom != nil {
		f := *s.ForkedFrom
		f.At = p.Of(f.At)
		s.ForkedFrom = &f
	}
	if len(s.Participants) == 0 {
		s.Participants = nil
	}
	ps := domain.CloneParticipants(s.Participants)
	for i := range ps {
		ps[i].JoinedAt, ps[i].LeftAt = tm(ps[i].JoinedAt), tmp(ps[i].LeftAt)
	}
	s.Participants = ps
	return s
}

// LifecycleCall is an owed call without its id (a store's own number: the
// list's order says which is older) and with its fork position normalized.
func (p Positions) LifecycleCall(c domain.LifecycleCall) domain.LifecycleCall {
	c.ID = 0
	c.At = p.Of(c.At)
	return c
}

func (p Positions) Agent(a domain.Agent) domain.Agent {
	if len(a.Modules) == 0 {
		a.Modules = nil
	} else {
		mods := map[string]json.RawMessage{}
		for k, v := range a.Modules {
			mods[k] = Canon(v)
		}
		a.Modules = mods
	}
	a.State, a.Projection = Canon(a.State), Canon(a.Projection)
	a.Meter, a.Subtree = meter(a.Meter), meter(a.Subtree)
	if len(a.Caps) == 0 {
		a.Caps = nil
	}
	if len(a.Granted) == 0 {
		a.Granted = nil
	}
	a.LeaseExpiresAt, a.LastTurnAt, a.ClosedAt = tmp(a.LeaseExpiresAt), tmp(a.LastTurnAt), tmp(a.ClosedAt)
	a.MaxLifetimeAt, a.CreatedAt = tm(a.MaxLifetimeAt), tm(a.CreatedAt)
	a.ClosedPos = p.Of(a.ClosedPos)
	return a
}

func (p Positions) Message(m domain.Message) domain.Message {
	m.ID = p.msgID(m.ID)
	m.Seq, m.ProcessedPos = p.Of(m.Seq), p.Of(m.ProcessedPos)
	m.Payload = Canon(m.Payload)
	m.DeliverAt, m.CreatedAt, m.ProcessedAt = tm(m.DeliverAt), tm(m.CreatedAt), tmp(m.ProcessedAt)
	if m.Via != nil {
		v := *m.Via
		v.Pos = p.Of(v.Pos)
		m.Via = &v
	}
	return m
}

func (p Positions) Step(st domain.TurnStep) domain.TurnStep {
	st.Pos = p.Of(st.Pos)
	st.Entries = Canon(st.Entries)
	var seqs []int64
	for _, s := range st.Processed {
		seqs = append(seqs, p.Of(s))
	}
	st.Processed = seqs
	st.Meter = meter(st.Meter)
	st.CommittedAt = tm(st.CommittedAt)
	if len(st.Notes) == 0 {
		st.Notes = nil
	} else {
		ns := domain.CloneNotes(st.Notes)
		for i := range ns {
			ns[i].Body = Canon(ns[i].Body)
		}
		st.Notes = ns
	}
	return st
}

func (p Positions) Ledger(e domain.LedgerEntry) domain.LedgerEntry {
	e.Pos, e.Seq, e.OriginPos = p.Of(e.Pos), p.Of(e.Seq), p.Of(e.OriginPos)
	e.Payload = p.payload(e.Kind, e.Payload)
	e.At = tm(e.At)
	if e.Step != nil {
		st := p.Step(*e.Step)
		e.Step = &st
	}
	return e
}

func (p Positions) Actor(e domain.ActorEntry) domain.ActorEntry {
	e.Pos, e.Seq = p.Of(e.Pos), p.Of(e.Seq)
	e.Body = p.payload(e.Type, e.Body)
	e.At = tm(e.At)
	if e.Recorded != nil {
		st := p.Step(*e.Recorded)
		e.Recorded = &st
	}
	return e
}

func (p Positions) Binding(b domain.Binding) domain.Binding {
	b.Position = p.Of(b.Position)
	if len(b.Types) == 0 {
		b.Types = nil
	}
	b.StartNow = false
	return b
}

func (p Positions) Stream(g domain.StreamEntry) domain.StreamEntry {
	g.Pos, g.Prev = p.Of(g.Pos), p.Of(g.Prev)
	g.Payload = Canon(g.Payload)
	g.CreatedAt = tm(g.CreatedAt)
	return g
}

func (p Positions) Outside(o domain.OutsideEntry) domain.OutsideEntry {
	o.Pos = p.Of(o.Pos)
	o.Payload = Canon(o.Payload)
	o.At = tm(o.At)
	return o
}

func (p Positions) Claim(c domain.Claim) domain.Claim {
	c.Agent = p.Agent(c.Agent)
	var due []domain.Message
	for _, m := range c.Due {
		due = append(due, p.Message(m))
	}
	c.Due = due
	var res []domain.TurnStep
	for _, st := range c.Resume {
		res = append(res, p.Step(st))
	}
	c.Resume = res
	return c
}

func mapSlice[T any](in []T, f func(T) T) []T {
	if len(in) == 0 {
		return nil
	}
	out := make([]T, len(in))
	for i, x := range in {
		out[i] = f(x)
	}
	return out
}

// Normalize is snap in the form two kernels agree on.
func Normalize(snap *Snapshot) *Snapshot {
	p := PositionsOf(snap)
	out := &Snapshot{Sessions: map[string]*SessionView{}, Gone: snap.Gone, Find: snap.Find, Partitions: mapSlice(snap.Partitions, func(x domain.PartitionSummary) domain.PartitionSummary {
		x.LastActivity = tm(x.LastActivity)
		return x
	}), Owed: mapSlice(snap.Owed, p.LifecycleCall)}
	for id, v := range snap.Sessions {
		if v == nil {
			out.Sessions[id] = nil
			continue
		}
		n := &SessionView{Session: p.Session(v.Session), Agents: mapSlice(v.Agents, p.Agent), Bindings: mapSlice(v.Bindings, p.Binding),
			Ledger: mapSlice(v.Ledger, p.Ledger), Events: mapSlice(v.Events, p.Ledger), Facts: mapSlice(v.Facts, p.Ledger),
			Steps: mapSlice(v.Steps, p.Step), Outside: mapSlice(v.Outside, p.Outside), Backlog: mapSlice(v.Backlog, p.Stream), Head: p.Of(v.Head),
			Due: map[string][]domain.Message{}, Own: map[string][]domain.ActorEntry{}, Back: map[string][]domain.ActorEntry{}, Turn: map[string][]domain.TurnStep{}}
		for k, x := range v.Due {
			n.Due[k] = mapSlice(x, p.Message)
		}
		for k, x := range v.Own {
			n.Own[k] = mapSlice(x, p.Actor)
		}
		for k, x := range v.Back {
			n.Back[k] = mapSlice(x, p.Actor)
		}
		for k, x := range v.Turn {
			n.Turn[k] = mapSlice(x, p.Step)
		}
		out.Sessions[id] = n
	}
	return out
}

// JSON is v as indented JSON, the form snapshots are compared and diffed in.
func JSON(v any) string {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return "!" + err.Error()
	}
	return string(b)
}

// Diff is a line diff of a and b (want and got), at most max hunks' worth
// of lines, "" when they are equal.
func Diff(a, b string, max int) string {
	if a == b {
		return ""
	}
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	// trim the common head and tail, then an LCS over the middle
	i := 0
	for i < len(x) && i < len(y) && x[i] == y[i] {
		i++
	}
	jx, jy := len(x), len(y)
	for jx > i && jy > i && x[jx-1] == y[jy-1] {
		jx--
		jy--
	}
	mx, my := x[i:jx], y[i:jy]
	if len(mx)*len(my) > 4_000_000 {
		return fmt.Sprintf("@@ line %d: (too large to align)\n- %s\n+ %s", i+1, strings.Join(clip(mx, 20), "\n- "), strings.Join(clip(my, 20), "\n+ "))
	}
	lcs := make([][]int, len(mx)+1)
	for k := range lcs {
		lcs[k] = make([]int, len(my)+1)
	}
	for a := len(mx) - 1; a >= 0; a-- {
		for b := len(my) - 1; b >= 0; b-- {
			if mx[a] == my[b] {
				lcs[a][b] = lcs[a+1][b+1] + 1
			} else {
				lcs[a][b] = max2(lcs[a+1][b], lcs[a][b+1])
			}
		}
	}
	var out []string
	ctx := func(k int) string {
		if k >= 0 && k < len(x) {
			return "  " + x[k]
		}
		return ""
	}
	for k := max2(0, i-4); k < i; k++ {
		out = append(out, ctx(k))
	}
	a2, b2 := 0, 0
	for (a2 < len(mx) || b2 < len(my)) && len(out) < max {
		switch {
		case a2 < len(mx) && b2 < len(my) && mx[a2] == my[b2]:
			out = append(out, "  "+mx[a2])
			a2++
			b2++
		case b2 < len(my) && (a2 == len(mx) || lcs[a2][b2+1] >= lcs[a2+1][b2]):
			out = append(out, "+ "+my[b2])
			b2++
		default:
			out = append(out, "- "+mx[a2])
			a2++
		}
	}
	return fmt.Sprintf("@@ line %d (- model, + store)\n%s", i+1, strings.Join(out, "\n"))
}

func clip(s []string, n int) []string {
	if len(s) > n {
		return append(s[:n:n], "...")
	}
	return s
}

func max2(a, b int) int {
	if a > b {
		return a
	}
	return b
}
