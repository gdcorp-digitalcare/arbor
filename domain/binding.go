package domain

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Bindings (docs/2026-10-04-design-kernel.md §5, core-model "Sending"): an actor sends
// to an address, or emits to its own outbox. A binding watches an outbox,
// matches by type, and pushes each match to a target, at least once. Events
// are pub/sub: a subscriber is a binding, and nobody reads another actor's
// ledger.
//
// One push mechanism, three makers:
//
//   - spawn makes the child-to-parent binding (the child's report and its
//     child_event notices, ChildSpec.Report);
//   - the definition makes each root's binding to its stream (what clients
//     read), the bindings a definition declares (today's wiretap module) and
//     the roots' binding to the session's own facts (participants joining
//     and leaving);
//   - a behavior makes a subscription (Step.Subscribe), for a source it
//     holds an address for.
//
// Emitted entries are logically one outbox: the outbox rows and the
// actor-attributed event rows (a published fact, ToNoOne, is an outbox
// entry addressed to no member: For none) are matched alike, by type. The
// binder runs inside every store write that adds entries (a commit, a
// kernel close, a participant joining, an operator's event): each new entry
// is matched against the session's bindings and delivered, to an actor as
// one inbox message per (binding, entry), idempotent on that pair, or left
// for its stream, which the node's pump appends to the stream clients read
// (the ephemeral stream cannot share the store's transaction).

// BindingSourceKind is what a binding watches.
type BindingSourceKind string

const (
	// BindActor watches one actor (Source.Actor), and with Descendants
	// everything spawned under it.
	BindActor BindingSourceKind = "actor"
	// BindDefinition watches every root instance of a definition
	// (Source.Definition, the root's definition name), the ones opened
	// later included, and with Descendants their subtrees.
	BindDefinition BindingSourceKind = "definition"
	// BindForest watches every root of the session but Source.Actor (the
	// target's own root), and with Descendants their subtrees: today's
	// wiretap "*".
	BindForest BindingSourceKind = "forest"
	// BindSession watches the facts the kernel writes with no actor
	// (participant_joined, participant_left, ...).
	BindSession BindingSourceKind = "session"
)

// BindingSource is what a binding watches.
type BindingSource struct {
	Kind BindingSourceKind `json:"kind"`
	// Actor is the watched actor (BindActor), or the root whose tree a
	// forest binding leaves out (BindForest).
	Actor string `json:"actor,omitempty"`
	// Definition is the root definition's name (BindDefinition).
	Definition  string `json:"definition,omitempty"`
	Descendants bool   `json:"descendants,omitempty"`
	// Roles, on a session source, are the participant roles whose facts it
	// delivers (a fact's payload "role"): a root's session-facts binding
	// names the roles the root admits, so it hears no join of a role it
	// does not admit. Empty delivers every fact; only a session source
	// names roles.
	Roles []string `json:"roles,omitempty"`
}

// BindingTarget is where a binding pushes: an actor's inbox, or a stream
// (the stream the outside reads).
type BindingTarget struct {
	Actor string `json:"actor,omitempty"`
	// Stream is the actor whose stream it is (a root;
	// the stream key is OutboxStreamKey(session, Stream)).
	Stream string `json:"stream,omitempty"`
}

// BindingMaker says who made a binding.
type BindingMaker string

const (
	MadeBySpawn      BindingMaker = "spawn"
	MadeByDefinition BindingMaker = "definition"
	MadeByBehavior   BindingMaker = "behavior"
)

// Binding is one push from an outbox to a target.
type Binding struct {
	ID      string
	Session string
	Source  BindingSource
	// Types are the emitted types to match; empty matches every type. A
	// binding watches what its source emits, never what it received: an
	// agent others listen to emits what it heard (TypeHeard).
	Types  []string
	Target BindingTarget
	Made   BindingMaker
	// Position is the session ledger position the binding has delivered
	// through: an actor target's highest delivered entry; a stream's
	// highest entry appended to its stream.
	Position int64
	// Created is the ledger position the binding was made at: the last
	// position the ledger had given when the store wrote it (a write's own
	// rows come first, so a binding made in a write is past the end of the
	// write before it). The store sets it; a fork keeps only a binding made
	// at or before its point (ForkBindingCopied), and maps it as it maps
	// Position. A fact of the row, never moved by a delivery.
	Created int64
	// StartNow, on creation, starts the binding at the current ledger
	// position: it delivers nothing that already happened. Without it a
	// binding made with Position 0 delivers the source's history at
	// creation. A creation-time instruction, not a stored attribute.
	StartNow bool
}

// IsStream says the binding's target is a stream.
func (b Binding) IsStream() bool { return b.Target.Stream != "" }

// Validate checks a binding's shape (req.invalid).
func (b Binding) Validate() error {
	switch {
	case b.ID == "":
		return Invalid("a binding needs an id")
	case (b.Target.Actor == "") == (b.Target.Stream == ""):
		return Invalid(fmt.Sprintf("binding %s: a target is one actor or one stream", b.ID))
	}
	switch b.Source.Kind {
	case BindActor, BindForest:
		if b.Source.Actor == "" {
			return Invalid(fmt.Sprintf("binding %s: a %s source names an actor", b.ID, b.Source.Kind))
		}
	case BindDefinition:
		if b.Source.Definition == "" {
			return Invalid(fmt.Sprintf("binding %s: a definition source names the definition", b.ID))
		}
	case BindSession:
	default:
		return Invalid(fmt.Sprintf("binding %s: unknown source kind %q", b.ID, b.Source.Kind))
	}
	if len(b.Source.Roles) > 0 && b.Source.Kind != BindSession {
		return Invalid(fmt.Sprintf("binding %s: only a session source names roles", b.ID))
	}
	if b.Source.Kind == BindActor && b.Target.Actor != "" && b.Source.Actor == b.Target.Actor && !b.Source.Descendants {
		return Invalid(fmt.Sprintf("binding %s: an actor does not bind its own outbox to itself", b.ID))
	}
	return nil
}

// CloneBinding deep-copies b.
func CloneBinding(b Binding) Binding {
	b.Types = slices.Clone(b.Types)
	b.Source.Roles = slices.Clone(b.Source.Roles)
	return b
}

// Entry kinds a binding matches (Delivery.Entry).
const (
	BoundOutbox = "outbox" // an outbox row (ToOutside)
	BoundEvent  = "event"  // an event row: a published fact (ToNoOne), or the kernel's
)

// TypeHeard is the entry an agent others listen to emits for each inbound
// message it consumed (the SDK's agent().heard(kinds), docs/2026-10-04-design-agent.md
// 3d): for no participant (ToNoOne), its body HeardBody, so a listener binds
// to its outbox like any other source's.
const TypeHeard = "heard"

// HeardType is the binding type that matches a heard entry of the
// consumed message kind kind alone ("heard:<kind>"): a listener's binding
// names the inbound kinds it declared, so two listeners of one source
// with different inbound kinds each hear their own (docs/model.md §7.3).
// TypeHeard itself matches every heard entry.
func HeardType(kind string) string { return TypeHeard + ":" + kind }

// HeardBody is a heard entry's body: the consumed message's type, sender
// (the sending actor, "" for the outside; and the participant who posted
// it, when one did) and body.
type HeardBody struct {
	Type   string          `json:"type"`
	From   string          `json:"from,omitempty"`
	Sender json.RawMessage `json:"sender,omitempty"`
	Body   json.RawMessage `json:"body"`
}

// BoundEntry is one entry a binding may match: an emitted entry of a
// source actor (Source "" for a session fact).
type BoundEntry struct {
	Pos    int64
	Source string // the emitting actor; "" = the session's own fact
	Entry  string // BoundOutbox | BoundEvent
	Type   string
	Body   json.RawMessage
	For    EntryFor
	Trace  string
	At     time.Time
	// Speaker is the outbox row's (OutboxEvent.Speaker); nil for an event
	// row and a session fact
	Speaker *Speaker
}

// BindingTypeMatches is a binding's type rule: an entry of type typ with
// body matches types when they name none, name typ, or, for a heard entry,
// name the heard message's kind (HeardType of the body's type).
func BindingTypeMatches(types []string, typ string, body json.RawMessage) bool {
	if len(types) == 0 || slices.Contains(types, typ) {
		return true
	}
	if typ != TypeHeard {
		return false
	}
	var h struct {
		Type string `json:"type"`
	}
	return json.Unmarshal(body, &h) == nil && h.Type != "" && slices.Contains(types, HeardType(h.Type))
}

// FactRoleMatches says a session fact with body is of one of roles (its
// payload's "role"): every fact when roles is empty; otherwise none
// without a role.
func FactRoleMatches(roles []string, body json.RawMessage) bool {
	if len(roles) == 0 {
		return true
	}
	var p struct {
		Role string `json:"role"`
	}
	if json.Unmarshal(body, &p) != nil || p.Role == "" {
		return false
	}
	return slices.Contains(roles, p.Role)
}

// pathSegments is an agent path's ids, root first.
func pathSegments(path string) []string {
	return strings.Split(strings.Trim(path, "/"), "/")
}

// MatchBinding says binding b matches entry e, and at what depth below the
// watched actor: src is the entry's actor (nil for a session fact), root
// the root of src's tree (src itself for a root). An actor target never
// hears its own entries, and nothing reaches a closed target (the caller
// checks the target's row). A stream hears a descendant only when it is
// exposed (IsExposed: an exposed child speaks to the clients itself, at the
// stream of the root above it); an unexposed child's outbox is its
// parent's business.
func MatchBinding(b Binding, e BoundEntry, src, root *Agent) (int, bool) {
	if !BindingTypeMatches(b.Types, e.Type, e.Body) {
		return 0, false
	}
	if b.Source.Kind == BindSession {
		return 0, src == nil && FactRoleMatches(b.Source.Roles, e.Body)
	}
	if src == nil || src.SessionID != b.Session {
		return 0, false
	}
	if b.Target.Actor != "" && src.ID == b.Target.Actor {
		return 0, false
	}
	segs := pathSegments(src.Path)
	if len(segs) == 0 || segs[0] == "" {
		segs = []string{src.ID}
	}
	var depth int
	switch b.Source.Kind {
	case BindActor:
		i := slices.Index(segs, b.Source.Actor)
		if i < 0 {
			return 0, false
		}
		depth = len(segs) - 1 - i
	case BindDefinition:
		if root == nil || root.ParentID != "" || root.Template() != b.Source.Definition {
			return 0, false
		}
		depth = len(segs) - 1
	case BindForest:
		if segs[0] == b.Source.Actor {
			return 0, false
		}
		depth = len(segs) - 1
	default:
		return 0, false
	}
	if depth > 0 && (!b.Source.Descendants || (b.IsStream() && !IsExposed(*src))) {
		return 0, false
	}
	return depth, true
}

// Delivery is what an inbox message delivered by a binding carries
// (Message.Via): which binding, what entry of the source, and where the
// source sits under what the binding watches.
type Delivery struct {
	Binding   string       `json:"binding"`
	Made      BindingMaker `json:"made"`
	Entry     string       `json:"entry"` // BoundOutbox | BoundEvent
	Pos       int64        `json:"pos"`   // the entry's session ledger position
	Depth     int          `json:"depth,omitempty"`
	SourceURN string       `json:"source_urn,omitempty"`
}

// DeliveryID is the inbox message id of binding's delivery of the entry at
// pos: one per (binding, entry), so a repeat is a no-op.
func DeliveryID(binding string, pos int64) string {
	return fmt.Sprintf("bind:%s:%d", binding, pos)
}

// DeliveryMessage is the inbox message binding b delivers for entry e: from
// the source actor, of the entry's type, its body, dated at the entry,
// naming the binding.
func DeliveryMessage(b Binding, e BoundEntry, src *Agent, depth int) Message {
	via := &Delivery{Binding: b.ID, Made: b.Made, Entry: e.Entry, Pos: e.Pos, Depth: depth}
	if src != nil {
		via.SourceURN = src.DefinitionURN
	}
	body := e.Body
	if len(body) == 0 {
		body = json.RawMessage(`null`)
	}
	return Message{ID: DeliveryID(b.ID, e.Pos), SessionID: b.Session, ToAgent: b.Target.Actor, FromAgent: e.Source,
		Kind: MessageKind(e.Type), Payload: append(json.RawMessage(nil), body...), DeliverAt: e.At, TraceContext: e.Trace,
		CreatedAt: e.At, Via: via, Speaker: CloneSpeaker(e.Speaker)}
}

// CloneDelivery copies a message's Via.
func CloneDelivery(d *Delivery) *Delivery {
	if d == nil {
		return nil
	}
	c := *d
	return &c
}

// DefaultReportTypes is what a child's spawn binding delivers to its parent
// when the spec names nothing (ChildSpec.Report): the child's closing
// report, its child_event notices and the kernel's cap_reached (a cap
// its commit reached, docs/2026-10-04-design-kernel.md §7).
func DefaultReportTypes() []string {
	return []string{string(KindChildReport), string(KindChildEvent), TypeCapReached}
}

// SpawnBindingID is the id of the binding a spawn makes from child to
// parent: led by the child's id, so it carries the child's placement.
func SpawnBindingID(childID string) string { return childID + ":spawn" }

// StreamBindingID is the id of the binding the definition makes from a
// root to its stream: led by the root's id, so it carries its placement.
func StreamBindingID(rootID string) string { return rootID + ":stream" }

// SpawnBinding is the binding spawn makes: the child's outbox to the
// parent's inbox, for the types the spec names (DefaultReportTypes when it
// names none).
func SpawnBinding(child, parent Agent, spec *ChildSpec) Binding {
	types := DefaultReportTypes()
	if spec != nil && len(spec.Report) > 0 {
		types = spec.Report
	}
	return Binding{ID: SpawnBindingID(child.ID), Session: parent.SessionID, Source: BindingSource{Kind: BindActor, Actor: child.ID},
		Types: slices.Clone(types), Target: BindingTarget{Actor: parent.ID}, Made: MadeBySpawn, StartNow: true}
}

// StreamBinding is the binding an exposed root's definition makes (the
// store makes it for a root that IsExposed, never for an internal one,
// docs/2026-11-06-design-exposure.md D3): its outbox, and its exposed descendants'
// (MatchBinding), to its stream, every type (the stream filters by For).
func StreamBinding(root Agent) Binding {
	return Binding{ID: StreamBindingID(root.ID), Session: root.SessionID, Source: BindingSource{Kind: BindActor, Actor: root.ID, Descendants: true},
		Target: BindingTarget{Stream: root.ID}, Made: MadeByDefinition, StartNow: true}
}

// SessionFactTypes are the session facts a root's definition binds it to
// (what reached a root before as a client_event): who joins, who leaves,
// who is identified.
func SessionFactTypes() []string {
	return []string{LedgerEventParticipantJoined, LedgerEventParticipantLeft, LedgerEventParticipantIdentified}
}

// CheckSubscribe applies the address rule to a binding a behavior makes
// (Step.Subscribe): the target is the subscriber itself; an actor source is
// one it holds an address for (Holds); a definition, forest or session
// source needs AddressSession. lookup is the store's row of an id, nil when
// there is none.
func CheckSubscribe(from Agent, b Binding, lookup func(id string) (*Agent, error)) error {
	if err := b.Validate(); err != nil {
		return err
	}
	if b.Target.Actor != from.ID {
		return Invalid(fmt.Sprintf("binding %s: a behavior subscribes itself, not %s", b.ID, b.Target.Actor+b.Target.Stream))
	}
	if b.Source.Kind != BindActor {
		if slices.Contains(from.Granted, AddressSession) {
			return nil
		}
		return Conflict(CodeNotAddressable, fmt.Sprintf("agent %s may not bind a %s source: only the definition makes one", from.ID, b.Source.Kind)).WithRetryable(false)
	}
	src, err := lookup(b.Source.Actor)
	if err != nil {
		return err
	}
	if src == nil || !Holds(from, *src) {
		return NotAddressable(from.ID, Address(b.Source.Actor))
	}
	return nil
}

// WithSpawned is lookup, plus the children sends spawns: a row the step
// creates is the parent's to address and to bind from the same step
// (CheckSends treats a send to it the same way).
func WithSpawned(from Agent, sends []Send, lookup func(id string) (*Agent, error)) func(id string) (*Agent, error) {
	spawned := map[string]Agent{}
	for _, s := range sends {
		if s.Spawn != nil {
			child := s.Spawn.Agent
			child.ID, child.SessionID, child.ParentID, child.Granted = string(s.To), from.SessionID, from.ID, s.Grant
			spawned[child.ID] = child
		}
	}
	return func(id string) (*Agent, error) {
		if a, ok := spawned[id]; ok {
			return &a, nil
		}
		return lookup(id)
	}
}

// EntryFor is an emitted entry's audience: who among the session's
// participants a stream delivers it to. Actors are inside the forest: an actor-target
// binding delivers by type whatever For says.
type EntryFor string

const (
	// ForAll is every participant (the zero value).
	ForAll EntryFor = ""
	// ForNone is no participant: a published fact (ToNoOne), recorded and
	// matched by bindings, never shown to a listener.
	ForNone EntryFor = "@none"
)

const (
	forParticipantPrefix = "participant:"
	forRolePrefix        = "role:"
)

// ForParticipant addresses one participant (its id).
func ForParticipant(id string) EntryFor { return EntryFor(forParticipantPrefix + id) }

// ForRole addresses every participant in a role.
func ForRole(role string) EntryFor { return EntryFor(forRolePrefix + role) }

// Valid says f is one of the forms.
func (f EntryFor) Valid() bool {
	if f == ForAll || f == ForNone || f == ForEveryone {
		return true
	}
	if id, ok := strings.CutPrefix(string(f), forParticipantPrefix); ok {
		return id != ""
	}
	role, ok := strings.CutPrefix(string(f), forRolePrefix)
	return ok && role != ""
}

// Admits says a listener sees an entry addressed f: a journal reader sees
// everything but For none (which no listener sees); anyone else sees an
// entry for all, or one addressed to them as a participant (p, nil when
// the reader is no present participant) or to their role. This is the floor that
// makes a whisper safe whatever the bundle's code does.
func (f EntryFor) Admits(p *Participant, journal bool) bool {
	switch {
	case f == ForNone:
		return false
	case f == ForAll || f == ForEveryone || journal:
		return true
	case p == nil:
		return false
	}
	if id, ok := strings.CutPrefix(string(f), forParticipantPrefix); ok {
		return id == p.ID
	}
	if role, ok := strings.CutPrefix(string(f), forRolePrefix); ok {
		return role == p.Role
	}
	return false
}

// Audience is the send's audience as an emitted entry: For none for a
// published fact (ToNoOne), its For otherwise.
func (s Send) Audience() EntryFor {
	if s.To == ToNoOne {
		return ForNone
	}
	return s.For
}

// StreamEntry is one row of a stream: an emitted entry its stream binding
// carries, which the pump appends to the stream (StreamBacklog: those not
// yet appended; with StreamQuery.Delivered, those appended too).
type StreamEntry struct {
	Binding      string
	SessionID    string
	Stream       string // the stream's actor (BindingTarget.Stream)
	Pos          int64
	Kind         string
	Payload      json.RawMessage
	For          EntryFor
	TraceContext string
	CreatedAt    time.Time
	// Prev is the position of the previous row of the same stream (the
	// binding's, whoever each row is addressed to: the chain is the
	// stream's, not one reader's), delivered or not; zero for the
	// stream's first row. A tail compares it with its cursor, so a hole
	// in what it read is exact and costs nothing to find.
	Prev int64
}

// StreamQuery narrows StreamBacklog: one session (""= every session), one
// stream (Stream, the stream's actor; "" = every stream), the rows
// strictly after a position (After; 0 = from the first), entries created
// before OlderThan (zero = any age), at most Limit (0 = no limit). Without
// Delivered it is the backlog: the rows the binding has yet to deliver;
// with Delivered the rows it already delivered are read too (a stream's
// rows after a position, whatever reached the stream: a tail's heal). The
// result is in position order; a caller pages by asking again after the
// last position. Skip names stream bindings whose rows the read leaves
// out: such a row is not returned, does not count toward Limit, and its
// Prev is never searched for (Prev is per binding, so the other bindings'
// rows are returned exactly as without Skip); an id no binding has changes
// nothing. A sweep that has stopped a binding passes it, so the dead
// stream's rows do not fill the page ahead of the live ones.
type StreamQuery struct {
	Session   string
	Stream    string
	After     int64
	Delivered bool
	OlderThan time.Time
	Limit     int
	Skip      []string
}

// Skips says whether the query leaves out the rows of binding id.
func (q StreamQuery) Skips(id string) bool { return slices.Contains(q.Skip, id) }

// Check refuses the one query the model does not have: every session with
// the delivered rows included (Session "" and Delivered). It reads the whole
// outbox, a tail's heal and the pump ask for a session, and the stores would
// each answer it (docs/bugs.md); req.invalid.params, field session. Every
// store's StreamBacklog calls it first.
func (q StreamQuery) Check() error {
	if q.Session == "" && q.Delivered {
		return Invalid("a backlog read of delivered rows names its session",
			FieldDetail("session", "required", "a read with delivered rows is of one session"))
	}
	return nil
}

// StreamEntryID is the stream id a stream appends the entry at pos
// under: {pos}-0, so a listener resumes by position.
func StreamEntryID(pos int64) StreamID { return StreamID{Major: pos, Minor: 0} }

// StreamFields are the stream fields of a stream entry: OutboxFields,
// plus its audience when it has one, when it was written (what the
// outbound target's body says of the entry, as the outbox read does) and
// the previous row's position (StreamFieldPrev), always.
func StreamFields(e StreamEntry) map[string]string {
	f := OutboxFields(OutboxEvent{Kind: e.Kind, Payload: e.Payload, TraceContext: e.TraceContext})
	if e.For != ForAll {
		f[StreamFieldFor] = string(e.For)
	}
	if !e.CreatedAt.IsZero() {
		f[StreamFieldAt] = e.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	f[StreamFieldPrev] = strconv.FormatInt(e.Prev, 10)
	return f
}

// StreamPrev is the previous row's position a stream entry's fields carry
// (StreamFieldPrev), and false when they carry none or a malformed one:
// not known, which a reader never takes for "no hole".
func StreamPrev(fields map[string]string) (int64, bool) {
	raw, ok := fields[StreamFieldPrev]
	if !ok {
		return 0, false
	}
	p, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || p < 0 {
		return 0, false
	}
	return p, true
}

// StreamFieldFor is the stream field carrying a stream entry's audience;
// StreamFieldAt the time it was written (RFC 3339); StreamFieldPrev the
// position of the stream's previous row, in decimal ("0" for its first).
const (
	StreamFieldFor  = "for"
	StreamFieldAt   = "at"
	StreamFieldPrev = "prev"
)
