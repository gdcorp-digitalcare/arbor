package domain

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Fork and replay (model.md §20): development and evaluation only. A fork
// copies a session's ledger up to a position into a new, ordinary session,
// so a turn can be retried, judged or A/B'd from exactly that point. It is
// running unless every actor it copies had closed by then: then it is born
// closed (PlanFork).

// Ledger event kinds a fork writes.
const (
	// LedgerEventFork is written on the origin when a fork is taken
	// (ForkPayload): the origin's ledger says where its forks branched.
	LedgerEventFork = "fork"
	// LedgerEventForked is the fork's first ledger row (ForkedPayload).
	LedgerEventForked = "forked"
)

// ForkOrigin is where a forked session came from: the origin session and
// the ledger position (inclusive) the copy stops at, and AsOf, the time of
// the origin's ledger entry at that position (ForkCmd.AsOf): what a
// resource module copies is what it held then (Module.SessionForked). Zero
// when the fork named none: a module copies what it holds when told.
type ForkOrigin struct {
	Session string    `json:"session"`
	At      int64     `json:"at"`
	AsOf    time.Time `json:"as_of,omitzero"`
}

// ForkStepCount counts, in a fork's ledger rows (in position order), the
// steps copied from the origin up to the fork point at (inclusive, an
// origin position): the number of steps the origin had committed there,
// the fork point as a step (the console's "step N"). done says the copy
// ended within rows (a step of the fork's own follows it), so a reader
// paging the ledger may stop.
func ForkStepCount(rows []LedgerEntry, at int64) (n int, done bool) {
	for _, e := range rows {
		if e.Entry != EntryStep {
			continue
		}
		if e.OriginPos == 0 {
			return n, true
		}
		if e.OriginPos <= at {
			n++
		}
	}
	return n, false
}

// ForkPayload is a fork event's payload, on the origin.
type ForkPayload struct {
	Fork string `json:"fork"`
	At   int64  `json:"at"`
}

// ForkedPayload is a forked event's payload, the fork's first row.
type ForkedPayload struct {
	From string `json:"from"`
	At   int64  `json:"at"`
}

// ForkCmd is one Sessions.ForkSession. The caller (the use case)
// allocates every id, so the store mints none: NewID for the session, one
// new id per origin agent (forks never collide with their origin or each
// other) and per origin subscription.
type ForkCmd struct {
	From string // the origin session
	// At is where the copy stops, inclusive: the end of a write of the
	// origin (LedgerEntry.ForkPoint), else the fork is refused
	// (ErrForkPosition).
	At    int64
	NewID string // the fork's session id
	// AgentIDs maps origin agent id → fork agent id. It must name every
	// agent the fork copies (the roots, and every child spawned at or
	// before At); extra entries are ignored.
	AgentIDs map[string]string
	// BindingIDs maps origin binding id → fork binding id, for every
	// binding the fork copies (ForkBindingCopied) but the kernel's own (a
	// root's stream binding and a child's spawn binding, whose ids follow
	// from the fork's agent ids when absent here).
	BindingIDs map[string]string
	// States optionally overrides the state a fork agent starts from, by
	// origin agent id, in origin terms (the store re-keys the ids in it).
	// Absent: the origin's current state. Agent state is a snapshot, not
	// journaled per step, so a caller that knows what came after At can
	// drop it here. (The park is not in the state: the fork's status is
	// parked when the origin's last park event at or before At parked it.)
	States map[string]json.RawMessage
	// StateHashes maps the hash of each state document a copied step's
	// arbor.state note names (its sha256 and its before) to the hash of the
	// same document re-keyed to the fork's ids, for each document the
	// re-key changes: the fork re-keys the actors' states, so the notes
	// that name them name the re-keyed documents (RekeyStateNote). A hash
	// absent is kept; nil or empty changes no note. The caller keeps the
	// re-keyed documents under the new hashes in the fork's home.
	StateHashes map[string]string `json:",omitempty"`
	// Params is the fork's params; nil keeps the origin's.
	Params json.RawMessage
	// Definition, when set, is the pinned definition the fork runs instead
	// of the origin's (a fork onto another revision, model.md §2.12): its
	// release, revision, build and manifest; the app and the partition stay
	// the origin's, and the params are Params. nil keeps the origin's.
	Definition *Definition
	// Kind is the fork's kind: replay forks as a replay; "" or live keeps
	// the origin's (a fork of a replay is a replay).
	Kind SessionKind
	// Caps are session caps the fork adds after the origin's, which it
	// keeps (an until's stop on CounterSteps, model.md §2.12 "An until"):
	// written in the fork's transaction, so the fork never runs a step
	// without them. Validated as session caps (ValidateCaps); nil adds
	// none.
	Caps []Cap
	// By is the subject forking: every subject principal of the origin's
	// grants is replaced by it (the operator's grants, not the customer's).
	By string
	// AsOf is the time of the origin's ledger entry at At (the fork use
	// case reads it): the fork's ForkedFrom carries it to the modules'
	// fork calls (LifecycleCall.AsOf). Zero: the modules copy what they
	// hold when told.
	AsOf time.Time
}

// Validate checks the command's shape; the store checks it against the
// origin.
func (c ForkCmd) Validate() error {
	var details []Detail
	if c.From == "" {
		details = append(details, FieldDetail("from", "required", "the origin session is required"))
	}
	if c.At <= 0 {
		details = append(details, FieldDetail("at", "range.min", "a ledger position (> 0) is required"))
	}
	if c.NewID == "" {
		details = append(details, FieldDetail("new_id", "required", "the fork's session id is required"))
	}
	if c.By == "" {
		details = append(details, FieldDetail("by", "required", "the forking subject is required"))
	}
	if _, err := ParseSessionKind(string(c.Kind)); err != nil {
		details = append(details, FieldDetail("kind", "enum", string(c.Kind)))
	}
	if err := ValidateCaps(c.Caps, true, "caps"); err != nil {
		details = append(details, As(err).Details...)
	}
	if len(details) > 0 {
		return Invalid("invalid fork", details...)
	}
	return nil
}

// A write is one kernel transaction that adds rows to a session's ledger:
// a step commit (its consumptions, the step, its sends, and the facts,
// deliveries and close the same transaction makes), a post, a participant
// joining, leaving or identified, facts appended outside a step, a kill, a
// terminate, a sweep's terminate, a root instance opened, a fork's own
// event on its origin, a session created. Every writer takes the session's
// row first, so a session's writes never interleave: each is a run of its
// positions, and its end is the highest position it allocated. A store
// records each write's end in the write's own transaction (a per-session
// record of write ends), and a fork is taken only at one (ForkCmd.At): a
// fork never cuts a write, so it never sees half of one.

// Detail codes of a fork refused at a position that is no write's end: the
// nearest write end before the position and after it, each when there is
// one, as the detail's message (a decimal position), so a client can offer
// them.
const (
	DetailForkPointBefore = "fork_point.before"
	DetailForkPointAfter  = "fork_point.after"
)

// NearestForkPoints is the nearest write end before at and after it in ends
// (ascending), 0 for none.
func NearestForkPoints(ends []int64, at int64) (before, after int64) {
	i := sort.Search(len(ends), func(i int) bool { return ends[i] >= at })
	if i > 0 {
		before = ends[i-1]
	}
	for ; i < len(ends); i++ {
		if ends[i] > at {
			return before, ends[i]
		}
	}
	return before, 0
}

// IsForkPoint says at is in ends (ascending).
func IsForkPoint(ends []int64, at int64) bool {
	i := sort.Search(len(ends), func(i int) bool { return ends[i] >= at })
	return i < len(ends) && ends[i] == at
}

// ErrForkPosition is a fork at a position that is no write's end of the
// origin (req.invalid.params): a detail on at, then the nearest write end
// before it and after it (DetailForkPointBefore, DetailForkPointAfter), each
// when there is one. No position is chosen for the caller.
func ErrForkPosition(session string, at, before, after int64) error {
	details := []Detail{FieldDetail("at", "fork_point", "fork at the end of a write of the session (an entry marked fork_point)")}
	if before > 0 {
		details = append(details, FieldDetail("at", DetailForkPointBefore, strconv.FormatInt(before, 10)))
	}
	if after > 0 {
		details = append(details, FieldDetail("at", DetailForkPointAfter, strconv.FormatInt(after, 10)))
	}
	return Invalid(fmt.Sprintf("position %d is not the end of a write of session %s: a fork is taken only between writes", at, session), details...)
}

// ForkPointsOf reads the nearest write ends out of a refusal
// (ErrForkPosition), 0 for none.
func ForkPointsOf(err error) (before, after int64) {
	e := As(err)
	if e == nil {
		return 0, 0
	}
	for _, d := range e.Details {
		n, perr := strconv.ParseInt(d.Message, 10, 64)
		if perr != nil {
			continue
		}
		switch d.Code {
		case DetailForkPointBefore:
			before = n
		case DetailForkPointAfter:
			after = n
		}
	}
	return before, after
}

// ForkGrants is the fork's grants: the origin's, with every subject
// principal replaced by the forking subject, and agent scopes re-keyed.
func ForkGrants(grants []Grant, by string, agentIDs map[string]string) []Grant {
	out := make([]Grant, 0, len(grants))
	for _, g := range grants {
		c := g
		c.Actions = append([]Action(nil), g.Actions...)
		if c.Principal.Kind == PrincipalSubject {
			c.Principal.Value = by
		}
		if n, ok := agentIDs[c.AgentID]; ok && c.AgentID != "" {
			c.AgentID = n
		}
		out = append(out, c)
	}
	return out
}

// ---- id re-keying -------------------------------------------------------------

func idChar(b byte) bool {
	return b == '-' || b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// RekeyIDs replaces every whole-token occurrence of an old id in s with its
// new id: a token is bounded by characters outside [A-Za-z0-9_-], so "a-1"
// is not rewritten inside "a-12". It is how a fork re-keys agent ids inside
// payloads, transcript entries, effects, modules and state (a spawn
// result's child id, state.children, a memory event's agent_id), so the
// fork's history names the fork's agents. Postgres implements the same rule
// with regexp_replace (_fork_rekey).
func RekeyIDs(s string, ids map[string]string) string {
	if len(ids) == 0 || s == "" {
		return s
	}
	olds := make([]string, 0, len(ids))
	for o := range ids {
		if o != "" {
			olds = append(olds, o)
		}
	}
	// longest first, so of two ids where one is a prefix the right one wins
	sort.Slice(olds, func(i, j int) bool {
		if len(olds[i]) != len(olds[j]) {
			return len(olds[i]) > len(olds[j])
		}
		return olds[i] < olds[j]
	})
	var b strings.Builder
	i := 0
	for i < len(s) {
		if i == 0 || !idChar(s[i-1]) {
			hit := ""
			for _, o := range olds {
				if strings.HasPrefix(s[i:], o) && (i+len(o) == len(s) || !idChar(s[i+len(o)])) {
					hit = o
					break
				}
			}
			if hit != "" {
				b.WriteString(ids[hit])
				i += len(hit)
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

// RekeyJSON is RekeyIDs over a JSON document; nil stays nil.
func RekeyJSON(raw json.RawMessage, ids map[string]string) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	return json.RawMessage(RekeyIDs(string(raw), ids))
}

// SpawnedChild is the child a spawn event's payload names ("" when none).
func SpawnedChild(payload json.RawMessage) string {
	var p struct {
		Child string `json:"child"`
	}
	if json.Unmarshal(payload, &p) != nil {
		return ""
	}
	return p.Child
}

// CreatedAgent is the agent a ledger event of kind created (a spawn event,
// an instance_opened event) says was made ("" for any other event or a
// payload that does not name one): ForkCopies' map is keyed by it.
func CreatedAgent(kind string, payload json.RawMessage) string {
	switch kind {
	case LedgerEventSpawn:
		return SpawnedChild(payload)
	case LedgerEventInstanceOpened:
		var p InstanceOpenedPayload
		if json.Unmarshal(payload, &p) != nil {
			return ""
		}
		return p.AgentID
	}
	return ""
}

// ForkCopies is which of a session's agents a fork at at copies: the
// roots, an instanced root only when it was opened at or before at, and
// every child whose spawn event is at or before at (created: the agent
// id → the position of the event that made it, CreatedAgent: a spawn, or an
// instance_opened). An instanced root with no such event is copied, as a
// root is. It is known from the origin before the fork is written, which is
// how the fork use case answers without a read after its write.
func ForkCopies(agents []Agent, created map[string]int64, at int64) map[string]bool {
	out := map[string]bool{}
	for _, a := range agents {
		p, ok := created[a.ID]
		if a.ParentID == "" && a.InstanceKey != "" && ok && p > at {
			continue
		}
		if a.ParentID == "" || (ok && p <= at) {
			out[a.ID] = true
		}
	}
	return out
}

// ---- the plan (the Go stores' implementation of the rule) ----------------------

// ForkEventRow is a ledger event row as a store holds it.
type ForkEventRow struct {
	Pos     int64
	AgentID string
	Epoch   int64
	Kind    string
	Payload json.RawMessage
	At      time.Time
}

// ForkSource is everything of the origin session a fork reads.
type ForkSource struct {
	Session  Session
	Agents   []Agent
	Messages []Message
	Steps    []TurnStep
	Outbox   []OutboxEvent
	Events   []ForkEventRow
	Bindings []Binding
	// Index is the session's actor index rows (every agent's own ledger,
	// ActorIndexRow), in any order.
	Index []ActorIndexRow
	// WriteEnds is the end of every write of the session, ascending.
	WriteEnds []int64
	// Rekey is the origin's own rekey-on-read (zero unless the origin is
	// itself a fork): the fork composes it with its own ids (ForkRekey).
	Rekey ForkRekey
}

// ForkPlan is the fork's rows, positions allocated, ready to insert, and
// the origin's fork event.
type ForkPlan struct {
	Session  Session
	Agents   []Agent
	Messages []Message
	Steps    []TurnStep
	Outbox   []OutboxEvent
	Events   []ForkEventRow // the forked event first
	Bindings []Binding
	// Index is the copied rows' actor index rows: each keeps its index,
	// under the fork's agent id and position; each fork agent's
	// LedgerHead is the newest of its own.
	Index []ActorIndexRow
	// OriginPos maps each copied row's fork position to its origin
	// position (LedgerEntry.OriginPos).
	OriginPos map[int64]int64
	// WriteEnds is the fork's write ends, ascending: every origin write end
	// at or before At, at its fork position (the last of them, At's, is the
	// end of the fork's own write).
	WriteEnds []int64
	// OriginEvent is the fork event to write on the origin; its Pos is
	// allocated after every fork position, and is the end of the origin's
	// write.
	OriginEvent ForkEventRow
	// Rekey is how the fork reads the step entries and outbox payloads it
	// copied: the plan's Steps and Outbox carry them re-keyed (what a read
	// of the fork returns), but a store shares the origin's bytes by
	// content address and re-keys them on read with Rekey.
	Rekey ForkRekey
}

// ForkRekey is a fork's rekey-on-read (model.md §2.12 "Fork"): a fork copies
// its origin's step entries and outbox payloads by reference (the bytes are
// stored once, by content address, and shared), so the actor ids inside
// them are the ones the bytes were written with. A row at or before Through
// (the fork's last copied position; the fork's own rows come after it) is
// read with IDs applied (RekeyJSON); a later row is read as stored. IDs
// covers every id a copied document can hold: the origin's actors, and,
// when the origin is itself a fork, the ids its own copied rows were
// written with (ComposeForkIDs).
type ForkRekey struct {
	IDs     map[string]string
	Through int64
}

// Applies says a row at pos is read re-keyed.
func (r ForkRekey) Applies(pos int64) bool { return len(r.IDs) > 0 && pos <= r.Through }

// JSON is raw, a row at pos, as the fork reads it: re-keyed when Applies.
func (r ForkRekey) JSON(pos int64, raw json.RawMessage) json.RawMessage {
	if !r.Applies(pos) {
		return raw
	}
	return RekeyJSON(raw, r.IDs)
}

// ComposeForkIDs is the rekey map of a fork whose origin read its own copied
// rows with prior (nil when the origin is not a fork) and whose own ids are
// ids (origin id -> fork id): ids, plus every key of prior mapped through
// ids (to the fork's id when the origin's actor is copied, else to the
// origin's id, as a re-key at copy time would have left it). Every value is
// a fresh id or an id no key names, so applying the map once (RekeyIDs,
// or Postgres's sequential _fork_rekey) is the two re-keys in a row.
func ComposeForkIDs(prior, ids map[string]string) map[string]string {
	if len(prior) == 0 && len(ids) == 0 {
		return nil
	}
	out := make(map[string]string, len(prior)+len(ids))
	for k, v := range ids {
		out[k] = v
	}
	for k, v := range prior {
		if n, ok := ids[v]; ok {
			out[k] = n
		} else {
			out[k] = v
		}
	}
	return out
}

// PlanFork applies the fork rule (model.md §2.12) to an origin read whole.
// At is the end of a write of the origin (else ErrForkPosition, with the
// nearest write ends), so every write is copied whole or not at all:
//
//   - agents: the roots and every child whose spawn event is at or before
//     At, under their new ids; leases cleared; epoch = the last epoch they
//     committed a step in at or before At (a fork between two steps of a
//     turn resumes it on the first claim, like a crash); status as of At
//     (closed when its close position is at or before At, 0 < ClosedPos <=
//     At, its close mapped to the fork's position for it; closing when its
//     terminate is at or before At; parked when its last park at or before
//     At parked it; running once a turn finished at or before At; else
//     initializing); spend, turn count and last turn from the steps at or
//     before At, failed turns 0; the lifetime and idle clocks restart at
//     the fork (max_lifetime_at = now + the origin's lifetime, last_turn_at
//     = now); state is the origin's current state (or cmd.States), since
//     state is not journaled per step;
//   - messages at or before At, consumed when consumed at or before At
//     (a commit's consumptions and its step are one write), else
//     unprocessed (what makes "retry from here" work), but a closed
//     agent's drained inbox;
//   - steps, outbox rows (marked pumped: nothing is delivered again) and
//     ledger events at or before At, each with its origin position, and
//     every actor index row of them, so a copy's own ledger is its origin's
//     up to At; the bindings whose target and actor source the fork copies
//     (ForkBindingCopied), each delivered through the last fork position at
//     or before min(its position, At) (a binding goes on delivering after
//     At); a delivered message names its binding and entry under the
//     fork's ids and positions (nothing is delivered again);
//   - every position is re-allocated in origin order after the fork's
//     forked event, and agent ids are re-keyed in every column and inside
//     every JSON document (RekeyIDs); the origin's write ends up to At are
//     the fork's (WriteEnds). The plan's step entries and outbox payloads
//     are re-keyed as a read of the fork returns them, but a store writes
//     the origin's bytes (shared by content address) and re-keys them on
//     read (Rekey, ForkRekey);
//   - the session: params from cmd (else the origin's), grants per
//     ForkGrants, budget the origin's, spend the copied steps' cost (the
//     fork carries the cost of the history it carries), no external id;
//   - born in the state its actors put it in: closed when every agent it
//     copies is closed as of At (ForkBornClosed), with closed_at = now. Its
//     origin closed in the write that closed its last actor, outcome
//     included, so the outcome is a copied row. The store owes the fork's
//     session_forked and then, when it is born closed, the close's
//     session_closed, in the fork's write.
//
// alloc returns the next ledger position. PlanFork reports req.invalid
// when an id is missing from the maps; the store checks for collisions.
func PlanFork(src ForkSource, cmd ForkCmd, now time.Time, alloc func() int64) (ForkPlan, error) {
	if err := cmd.Validate(); err != nil {
		return ForkPlan{}, err
	}
	at := cmd.At
	if !IsForkPoint(src.WriteEnds, at) {
		before, after := NearestForkPoints(src.WriteEnds, at)
		return ForkPlan{}, ErrForkPosition(src.Session.ID, at, before, after)
	}
	// the origin's positions up to At: every row's, and every close (a
	// killed root's has no row, and maps like the rest)
	var slots []int64
	addSlot := func(p int64) {
		if p > 0 && p <= at {
			slots = append(slots, p)
		}
	}
	for _, m := range src.Messages {
		addSlot(m.Seq)
		addSlot(m.ProcessedPos)
	}
	for _, st := range src.Steps {
		addSlot(st.Pos)
	}
	for _, e := range src.Outbox {
		addSlot(e.Pos)
	}
	for _, ev := range src.Events {
		addSlot(ev.Pos)
	}
	for _, a := range src.Agents {
		addSlot(a.ClosedPos)
	}

	// which agents the fork copies
	spawns := map[string]int64{}
	for _, ev := range src.Events {
		if child := CreatedAgent(ev.Kind, ev.Payload); child != "" {
			spawns[child] = ev.Pos
		}
	}
	copies := ForkCopies(src.Agents, spawns, at)
	copied := map[string]bool{}
	ids := map[string]string{}
	var missing []string
	for _, a := range src.Agents {
		if !copies[a.ID] {
			continue
		}
		n, ok := cmd.AgentIDs[a.ID]
		if !ok || n == "" {
			missing = append(missing, a.ID)
			continue
		}
		copied[a.ID] = true
		ids[a.ID] = n
	}
	if len(missing) > 0 {
		return ForkPlan{}, Invalid("an id for every copied agent is required",
			FieldDetail("agent_ids", "required", "no new id for "+strings.Join(missing, ", ")))
	}
	bindingID := func(b Binding) string {
		if n := cmd.BindingIDs[b.ID]; n != "" {
			return n
		}
		// the kernel's own: a root's stream, a child's spawn binding
		if b.ID == StreamBindingID(b.Target.Stream) {
			return StreamBindingID(ids[b.Target.Stream])
		}
		if b.Made == MadeBySpawn && b.ID == SpawnBindingID(b.Source.Actor) {
			return SpawnBindingID(ids[b.Source.Actor])
		}
		return ""
	}
	for _, b := range src.Bindings {
		if !ForkBindingCopied(b, copied, at) {
			continue
		}
		if bindingID(b) == "" {
			missing = append(missing, b.ID)
		}
	}
	if len(missing) > 0 {
		return ForkPlan{}, Invalid("an id for every copied binding is required",
			FieldDetail("binding_ids", "required", "no new id for "+strings.Join(missing, ", ")))
	}

	// facts about each agent as of At
	type fact struct {
		finalAt    bool // a turn finished at or before At
		terminated bool // a terminate to it at or before At
		parked     bool // its last park event at or before At parked it (no retry wake)
		parkPos    int64
		epoch      int64
		finalEpoch int64 // the epoch of its newest final step at or before At
		meter      Meter // the sums of the steps the fork carries
		lastStep   int64 // the newest session step it carries (Agent.LastSessionStep)
		turns      int
		projection json.RawMessage // what it showed at At (ProjectionAsOf)
		projPos    int64
	}
	facts := map[string]*fact{}
	for _, a := range src.Agents {
		facts[a.ID] = &fact{projection: a.InitialProjection}
	}
	f := func(id string) *fact {
		if x, ok := facts[id]; ok {
			return x
		}
		return &fact{}
	}
	var spent Meter
	for _, st := range src.Steps {
		x := f(st.AgentID)
		if st.Pos > at {
			continue
		}
		if st.Epoch > x.epoch {
			x.epoch = st.Epoch
		}
		if st.Final {
			x.finalAt = true
			x.turns++
			if st.Epoch > x.finalEpoch {
				x.finalEpoch = st.Epoch
			}
		}
		x.lastStep = max(x.lastStep, st.SessionStep)
		if st.Projection != nil && st.Pos > x.projPos {
			x.projection, x.projPos = st.Projection, st.Pos
		}
		if copied[st.AgentID] {
			x.meter = x.meter.Plus(st.Meter)
			spent = spent.Plus(st.Meter)
		}
	}
	for _, m := range src.Messages {
		if m.Seq <= at && m.Kind == KindTerminate {
			f(m.ToAgent).terminated = true
		}
	}
	for _, ev := range src.Events {
		if ev.Pos <= at && ev.AgentID != "" {
			if p, ok := ParkFromEvent(LedgerEntry{Pos: ev.Pos, Entry: EntryEvent, Kind: ev.Kind, FromAgent: ev.AgentID, Payload: ev.Payload, At: ev.At}); ok {
				if x := f(ev.AgentID); ev.Pos > x.parkPos {
					x.parked, x.parkPos = p.Final(), ev.Pos
				}
			} else if ev.Kind == LedgerEventUnpark {
				if x := f(ev.AgentID); ev.Pos > x.parkPos {
					x.parked, x.parkPos = false, ev.Pos
				}
			}
		}
	}
	// closed as of At: its close is at or before it (Agent.ClosedPos)
	closedAt := func(a Agent) bool { return a.ClosedPos > 0 && a.ClosedPos <= at }

	plan := ForkPlan{OriginPos: map[int64]int64{}}
	// positions: the forked event first, then the slots in origin order
	forkedPos := alloc()
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	newPos := map[int64]int64{}
	for _, p := range slots {
		if _, dup := newPos[p]; !dup {
			newPos[p] = alloc()
		}
	}
	// keep records a copied row's origin position
	keep := func(p int64) int64 {
		n := newPos[p]
		plan.OriginPos[n] = p
		return n
	}
	// a binding's cursor maps to the last fork position at or before it,
	// else to the forked event (before every copied row)
	mapCursor := func(c int64) int64 {
		best := forkedPos
		for _, p := range slots {
			if p > min(c, at) {
				break
			}
			best = newPos[p]
		}
		return best
	}
	rekey := func(raw json.RawMessage) json.RawMessage { return RekeyJSON(append(json.RawMessage(nil), raw...), ids) }
	mapID := func(id string) string {
		if n, ok := ids[id]; ok {
			return n
		}
		return id
	}

	// the session
	ses := src.Session
	params := cmd.Params
	if params == nil {
		params = append(json.RawMessage(nil), src.Session.Params...)
	}
	def := ses.Definition
	if cmd.Definition != nil {
		def = *cmd.Definition
		def.App, def.Partition, def.PartitionMode = ses.App, ses.Partition, ses.PartitionMode
	}
	kind := ses.Kind.OrLive()
	if cmd.Kind == SessionReplay {
		kind = SessionReplay
	}
	plan.Session = Session{
		ID:         cmd.NewID,
		Placement:  PlacementOf(cmd.NewID),
		EntryAgent: mapID(ses.EntryAgent),
		Definition: def.withParams(params),
		Status:     SessionRunning,
		Kind:       kind,
		Grants:     ForkGrants(ses.Grants, cmd.By, ids),
		Labels:     copyLabels(ses.Labels),
		Meter:      spent,
		Caps:       forkCaps(ses.Caps, cmd.Caps),
		CreatedAt:  now,
		ForkedFrom: &ForkOrigin{Session: ses.ID, At: at, AsOf: cmd.AsOf},
		// a fork of an import copies the rows the import copied: it is found
		// by the partition they came from, as the import is
		OriginApp: ses.OriginApp, OriginPartition: ses.OriginPartition,
	}

	// agents
	closedIDs := map[string]bool{}
	for _, a := range src.Agents {
		if !copied[a.ID] {
			continue
		}
		x := f(a.ID)
		n := a
		n.ID = ids[a.ID]
		n.SessionID = cmd.NewID
		n.ParentID = mapID(a.ParentID)
		segs := strings.Split(a.Path, "/")
		for i, s := range segs {
			segs[i] = mapID(s)
		}
		n.Path = strings.Join(segs, "/")
		n.Granted = nil
		for _, g := range a.Granted {
			if !g.IsActor() {
				n.Granted = append(n.Granted, g)
			} else if to, ok := ids[string(g)]; ok {
				n.Granted = append(n.Granted, Address(to))
			}
		}
		if a.Modules != nil {
			n.Modules = make(map[string]json.RawMessage, len(a.Modules))
			for k, v := range a.Modules {
				n.Modules[k] = rekey(v)
			}
		}
		state := a.State
		if s, ok := cmd.States[a.ID]; ok {
			state = s
		}
		n.State = rekey(state)
		n.Projection = rekeyOrNil(x.projection, rekey)
		n.InitialProjection = rekeyOrNil(a.InitialProjection, rekey)
		n.Epoch, n.FinalEpoch = x.epoch, x.finalEpoch
		n.LeaseHolder, n.LeaseExpiresAt = "", nil
		n.TurnCount, n.FailedTurns = x.turns, 0
		n.Meter, n.Caps = x.meter, CloneCaps(a.Caps)
		n.LastSessionStep = x.lastStep
		// the subtree: its own carried sums and every carried descendant's
		n.Subtree = nil
		for _, d := range src.Agents {
			if copied[d.ID] && (d.ID == a.ID || strings.HasPrefix(d.Path, a.Path+"/")) {
				n.Subtree = n.Subtree.Plus(f(d.ID).meter)
			}
		}
		last := now
		n.LastTurnAt = &last
		n.MaxLifetimeAt = now.Add(importedLifetime(a))
		if n.CreatedAt.IsZero() {
			// an outside archive's row has no creation time: the copy is born
			// now, so no store holds a zero-time actor and a later fork's
			// span (max minus created) is the lifetime, not the year 4052
			n.CreatedAt = now
		}
		n.ClosedAt, n.ClosedPos = nil, 0
		switch {
		case closedAt(a):
			closedIDs[a.ID] = true
			n.Status = AgentClosed
			n.ClosedPos = newPos[a.ClosedPos]
			if a.ClosedAt != nil {
				t := *a.ClosedAt
				n.ClosedAt = &t
			}
		case (a.Status == AgentClosing || a.Status == AgentClosed) && x.terminated:
			n.Status = AgentClosing
		case x.parked:
			// parked as of At: a park is a final step that sets the status
			// (§7.2), and nothing but a close leaves it
			n.Status = AgentParked
		case x.finalAt:
			n.Status = AgentRunning
		default:
			n.Status = AgentInitializing
		}
		plan.Agents = append(plan.Agents, n)
	}

	// messages, in origin order
	msgs := append([]Message(nil), src.Messages...)
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].Seq < msgs[j].Seq })
	for _, m := range msgs {
		if m.Seq > at || !copied[m.ToAgent] {
			continue
		}
		n := m
		n.Seq = keep(m.Seq)
		n.SessionID = cmd.NewID
		n.ToAgent = mapID(m.ToAgent)
		n.FromAgent = mapID(m.FromAgent)
		// an id a behavior chose may hold an actor's id (SendID): it is the
		// fork's, as the state that names it is (a delivery's is minted below)
		n.ID = RekeyIDs(m.ID, ids)
		n.Payload = rekey(m.Payload)
		switch {
		case m.ProcessedAt != nil && m.ProcessedPos > 0 && m.ProcessedPos <= at:
			t := *m.ProcessedAt
			n.ProcessedAt, n.ProcessedPos = &t, keep(m.ProcessedPos)
		case m.ProcessedAt != nil && m.ProcessedPos == 0 && closedIDs[m.ToAgent]:
			t := *m.ProcessedAt // a closed agent's drained inbox
			n.ProcessedAt, n.ProcessedPos, n.Withdrawn = &t, 0, false
		default:
			// pending at the fork point: consumed, or withdrawn, after it
			n.ProcessedAt, n.ProcessedEpoch, n.ProcessedPos, n.Withdrawn = nil, 0, 0, false
		}
		plan.Messages = append(plan.Messages, n)
	}

	// steps, in origin order
	steps := append([]TurnStep(nil), src.Steps...)
	sort.Slice(steps, func(i, j int) bool { return steps[i].Pos < steps[j].Pos })
	copiedBindings := map[string]string{}
	for _, b := range src.Bindings {
		if ForkBindingCopied(b, copied, at) {
			copiedBindings[b.ID] = bindingID(b)
		}
	}
	for _, st := range steps {
		if st.Pos > at || !copied[st.AgentID] {
			continue
		}
		n := st
		n.AgentID = ids[st.AgentID]
		n.Pos = keep(st.Pos)
		n.Entries = rekey(st.Entries)
		n.Notes = RekeyStateNote(RekeyNotes(st.Notes, ids, copiedBindings), cmd.StateHashes)
		n.Projection = rekeyOrNil(st.Projection, rekey)
		n.Processed = nil
		for _, seq := range st.Processed {
			n.Processed = append(n.Processed, newPos[seq])
		}
		n.Meter = st.Meter.Clone()
		plan.Steps = append(plan.Steps, n)
	}

	// outbox rows: history, not deliveries
	outbox := append([]OutboxEvent(nil), src.Outbox...)
	sort.Slice(outbox, func(i, j int) bool { return outbox[i].Pos < outbox[j].Pos })
	for _, e := range outbox {
		if e.Pos > at || !copied[e.AgentID] {
			continue
		}
		n := e
		n.AgentID = ids[e.AgentID]
		n.Pos = keep(e.Pos)
		n.Payload = rekey(e.Payload)
		t := now
		n.PumpedAt = &t
		plan.Outbox = append(plan.Outbox, n)
	}

	// events: forked first, then the copies
	forked, _ := json.Marshal(ForkedPayload{From: ses.ID, At: at})
	plan.Events = append(plan.Events, ForkEventRow{Pos: forkedPos, Kind: LedgerEventForked, Payload: forked, At: now})
	events := append([]ForkEventRow(nil), src.Events...)
	sort.Slice(events, func(i, j int) bool { return events[i].Pos < events[j].Pos })
	for _, ev := range events {
		if ev.Pos > at {
			continue
		}
		n := ev
		n.Pos = keep(ev.Pos)
		n.AgentID = mapID(ev.AgentID)
		n.Payload = rekey(ev.Payload)
		plan.Events = append(plan.Events, n)
	}

	// actor indexes: each copied row keeps its own
	heads := map[string]int64{}
	index := append([]ActorIndexRow(nil), src.Index...)
	sort.Slice(index, func(i, j int) bool {
		if index[i].AgentID != index[j].AgentID {
			return index[i].AgentID < index[j].AgentID
		}
		return index[i].Index < index[j].Index
	})
	for _, r := range index {
		if !copied[r.AgentID] || r.Pos > at {
			continue
		}
		n := r
		n.AgentID = ids[r.AgentID]
		n.Pos = newPos[r.Pos]
		plan.Index = append(plan.Index, n)
		heads[n.AgentID] = max(heads[n.AgentID], r.Index)
	}
	for i := range plan.Agents {
		plan.Agents[i].LedgerHead = heads[plan.Agents[i].ID]
	}

	// bindings, and what they delivered: a delivered message names its
	// binding and entry under the fork's
	binds := append([]Binding(nil), src.Bindings...)
	sort.Slice(binds, func(i, j int) bool { return binds[i].ID < binds[j].ID })
	bindIDs := map[string]string{}
	for _, b := range binds {
		if !ForkBindingCopied(b, copied, at) {
			continue
		}
		n := CloneBinding(b)
		n.ID = bindingID(b)
		bindIDs[b.ID] = n.ID
		n.Session = cmd.NewID
		n.Source.Actor = mapID(b.Source.Actor)
		n.Target.Actor = mapID(b.Target.Actor)
		n.Target.Stream = mapID(b.Target.Stream)
		n.Position = mapCursor(b.Position)
		n.Created = mapCursor(b.Created)
		n.StartNow = false
		plan.Bindings = append(plan.Bindings, n)
	}
	for i, m := range plan.Messages {
		if m.Via == nil {
			continue
		}
		via := *m.Via
		via.Pos = newPos[via.Pos] // an entry precedes its delivery
		if n, ok := bindIDs[via.Binding]; ok {
			via.Binding = n
			plan.Messages[i].ID = DeliveryID(via.Binding, via.Pos)
		} else {
			// a binding the fork did not copy: the id stays unique per fork
			plan.Messages[i].ID = m.ID + "@" + cmd.NewID
		}
		plan.Messages[i].Via = &via
	}

	// the origin's writes up to At are the fork's
	for _, e := range src.WriteEnds {
		if e <= at {
			plan.WriteEnds = append(plan.WriteEnds, newPos[e])
		}
	}

	// the copied rows read re-keyed: every one is at or before the last
	// fork position
	through := forkedPos
	for _, n := range newPos {
		through = max(through, n)
	}
	if ri := ComposeForkIDs(src.Rekey.IDs, ids); len(ri) > 0 {
		plan.Rekey = ForkRekey{IDs: ri, Through: through}
	}

	fork, _ := json.Marshal(ForkPayload{Fork: cmd.NewID, At: at})
	plan.OriginEvent = ForkEventRow{Pos: alloc(), Kind: LedgerEventFork, Payload: fork, At: now}

	// born in the state its actors put it in: when every actor it copies
	// is closed as of At, nothing would ever close it, so it is closed in
	// the same write, as a session is with its last actor
	if ForkBornClosed(plan.Agents) {
		t := now
		plan.Session.Status, plan.Session.ClosedAt = SessionClosed, &t
		plan.Session.Outcome = OutcomeOfEvents(plan.Outbox)
	}
	return plan, nil
}

// forkCaps is a fork's session caps: the origin's, then the ones the fork
// adds (ForkCmd.Caps).
func forkCaps(origin, added []Cap) []Cap {
	if len(added) == 0 {
		return CloneCaps(origin)
	}
	return append(CloneCaps(origin), CloneCaps(added)...)
}

// ForkBornClosed says a fork with these agents (as of its fork point) is
// born closed: it has at least one, and every one is closed. A fork with
// no actor row (a session of instanced roots none of which has opened) is
// born running, as its origin is: a session closes with its last actor,
// and one with no actor yet has had none to close.
func ForkBornClosed(agents []Agent) bool {
	if len(agents) == 0 {
		return false
	}
	for _, a := range agents {
		if a.Status != AgentClosed {
			return false
		}
	}
	return true
}

func copyLabels(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// ForkBindingCopied says a fork copies binding b, given the origin agents it
// copies: its target actor (or stream) and, for an actor or forest
// source, that actor are copied, and it was made at or before at (a binding
// made after the fork point is not the fork's).
func ForkBindingCopied(b Binding, copied map[string]bool, at int64) bool {
	if b.Created > at {
		return false // made after the fork point (F-11)
	}
	if t := b.Target.Actor + b.Target.Stream; !copied[t] {
		return false
	}
	if b.Source.Kind == BindActor || b.Source.Kind == BindForest {
		return copied[b.Source.Actor]
	}
	return true
}

// ForestPlaces is each actor's place in its forest, by id: its definition,
// name and instance key under its parent's place. An origin's actor and
// its fork's counterpart stand at the same place (a replay feeds and
// answers the counterpart, model.md §2.12 "Intercepts" (recorded)).
func ForestPlaces(agents []Agent) map[string]string {
	byID := make(map[string]Agent, len(agents))
	for _, a := range agents {
		byID[a.ID] = a
	}
	out := make(map[string]string, len(agents))
	// A place is the actor's own segment under at most sixty-four of its
	// parents, climbed afresh for each actor and never taken from another's
	// climb, so it depends on the forest alone, never on the order the actors
	// are listed in (a memo seeded from a cut climb made it so). The cut also
	// ends a cycle.
	for _, a := range agents {
		segs := make([]string, 0, 8)
		for cur, depth := a, 0; ; depth++ {
			segs = append(segs, "/"+cur.Template()+":"+cur.Name+":"+cur.InstanceKey)
			parent, ok := byID[cur.ParentID]
			if !ok || depth >= 64 {
				break
			}
			cur = parent
		}
		var sb strings.Builder
		for i := len(segs) - 1; i >= 0; i-- {
			sb.WriteString(segs[i])
		}
		out[a.ID] = sb.String()
	}
	return out
}

// importedLifetime is how long a copy of a lives: the origin's own span
// from creation to its max lifetime. A row that carries no such span (an
// outside archive's, with a zero time) lives the lifetime the kernel gives
// a new agent (LifetimeOf, the default when its module declares none),
// never none, which the sweep would end at its birth.
func importedLifetime(a Agent) time.Duration {
	if !a.CreatedAt.IsZero() && !a.MaxLifetimeAt.IsZero() {
		if d := a.MaxLifetimeAt.Sub(a.CreatedAt); d > 0 {
			return d
		}
	}
	if l, err := LifetimeOf(a); err == nil && l.Max.D() > 0 {
		return l.Max.D()
	}
	return DefaultLifetime().Max.D()
}

// rekeyOrNil is raw re-keyed by rekey, nil when there is none.
func rekeyOrNil(raw json.RawMessage, rekey func(json.RawMessage) json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return rekey(raw)
}
