package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The step (docs/2026-10-04-design-kernel.md §3): what one step of an actor commits,
// atomically. Five slots: the messages it consumed, the result it recorded,
// what it sent, the pending messages it withdrew (Withdraw), and its new
// state (with its status, the session labels it changed, and whether the
// turn ends here). Everything a step sends is one
// Send, in one list, in the order the step staged it: that order is the
// order of the actor's own ledger indexes (ActorEntry).

// Step is what one step commits.
type Step struct {
	// Consumed are the inbox seqs of the messages this step consumed: each
	// is marked processed with the commit, and never handed out again.
	Consumed []int64
	// Recorded is the result this step recorded: the behavior's own entries
	// (the loop's items, a host's transcript lines). Opaque to the kernel.
	Recorded json.RawMessage
	// Notes are typed records the behavior keeps beside Recorded
	// (docs/core-model.md "Replay": each recorded entry carries a type the
	// behavior chooses, and the kernel ignores it): the loop's notes about
	// its turn (loop.context_compacted, loop.model_failure, ...). Stored
	// with the step row (TurnStep.Notes) and read back through the actor's
	// ledger reader; nothing is matched or delivered from them.
	Notes []Note
	// Send is everything this step sends, in order (Send).
	Send []Send
	// Withdraw are the ids (Send.ID, Message.ID) of pending messages this
	// step takes back: a timer it set and no longer wants (a held call's
	// timeout once the call is answered). Each leaves the inbox with the
	// commit, in its transaction, and stays in the record: its message
	// row is marked withdrawn (Message.Withdrawn) at a position of this
	// commit, after the step's own row and before its sends, and the
	// actor's own ledger indexes it (EntryWithdrawn). Only a message the
	// actor sent itself may be withdrawn (a message another actor sent,
	// or one addressed to another actor, refuses the commit:
	// conflict.not_withdrawable); one already consumed or withdrawn, and
	// an id the session does not know, are no error and change nothing,
	// so a retried step repeats its withdrawal (CheckWithdrawal).
	Withdraw []string
	// State is the actor's new state, the behavior's bytes, kept as given;
	// nil or empty = unchanged.
	State json.RawMessage
	// Projection is what the actor shows of itself (docs/core-model.md
	// "What a step commits"): opaque JSON, stored on the actor row with the
	// step (Agent.Projection) and read without touching the state; nil =
	// unchanged. A failed or stale commit leaves the previous one.
	Projection json.RawMessage
	// Status is the actor's new status; "" = unchanged. Only forward
	// transitions are allowed.
	Status AgentStatus
	// Labels are session label upserts (model.md §5): the behavior validated
	// them against the declared label schema; the store applies them as given.
	Labels map[string]string
	// Meter is what this step adds to named counters (the cost counters,
	// cost.go; anything a behavior counts): the kernel adds it and
	// CounterSteps to the actor's, its ancestors' subtree and the
	// session's sums in the commit and evaluates their caps there.
	Meter Meter
	// Done ends the turn with this step.
	Done bool
	// Subscribe are bindings this step makes (a subscription,
	// docs/2026-10-04-design-kernel.md §5): each targets the actor itself and watches a
	// source it holds an address for (CheckSubscribe).
	Subscribe []Binding
}

// NoteState is the note the runtime keeps with every step that changes the
// actor's state (StateNote): the state is a snapshot on the actor row, so
// the step keeps what it became as a hash, the fourth slot a compare reads
// (model.md §2.12 "Compare").
const NoteState = "arbor.state"

// StateNote is the NoteState note of a step committing state: its SHA-256
// over the state's canonical JSON (keys sorted), {"sha256": hex}.
func StateNote(state json.RawMessage) Note {
	return Note{Type: NoteState, Body: json.RawMessage(`{"sha256":"` + StateHash(state) + `"}`)}
}

// StateNoteAfter is the NoteState note of a step committing state over an
// actor whose state hashed before ("" when it had none): {"sha256": hex,
// "before": hex}, so whether the step changed the state, and what it
// changed it from, is read off the step itself (StateChangeOf), never by
// reading the actor's steps before it.
func StateNoteAfter(state json.RawMessage, before string) Note {
	body := `{"sha256":"` + StateHash(state) + `"`
	if before != "" {
		body += `,"before":"` + before + `"`
	}
	return Note{Type: NoteState, Body: json.RawMessage(body + "}")}
}

// StateChange is what a step's NoteState note says: the hash the state
// became, the hash it was (Before, "" when the actor had none or the note
// does not say), and whether the two differ.
type StateChange struct {
	SHA256  string
	Before  string
	Changed bool
}

// StateChangeOf is what a step's notes record of its state; ok is false
// when the step left the state unchanged (no NoteState note).
func StateChangeOf(notes []Note) (StateChange, bool) {
	for _, n := range notes {
		if n.Type != NoteState {
			continue
		}
		var b struct {
			SHA256 string `json:"sha256"`
			Before string `json:"before"`
		}
		if json.Unmarshal(n.Body, &b) == nil && b.SHA256 != "" {
			return StateChange{SHA256: b.SHA256, Before: b.Before, Changed: b.SHA256 != b.Before}, true
		}
	}
	return StateChange{}, false
}

// StateMIME is the media type of a state document in a session's home in
// the blob store (StateDocument).
const StateMIME = "application/vnd.arbor.state+json"

// StateDocCreatedBy is who a state document is recorded as created by: the
// kernel, so a participant's blob read never reaches it
// (Caller.ReadsBlob).
const StateDocCreatedBy = "arbor.state"

// StateDocument is the bytes a state is kept as in the blob store: its
// canonical JSON (keys sorted, as StateHash hashes it), or the state as
// written when it is not JSON. Its content address (ArtifactRef) is
// StateRef(StateHash(state)): the hash the step's note records names the
// document, so a step's state is kept once per distinct hash.
func StateDocument(state json.RawMessage) []byte {
	var v any
	if json.Unmarshal(state, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			return b
		}
	}
	return append([]byte(nil), state...)
}

// StateRef is the blob store ref of the state document whose hash is
// sha256 (a StateHash).
func StateRef(sha256 string) string { return "art_" + sha256 }

// StateHash is the SHA-256 of a state's canonical JSON (keys sorted,
// spacing aside), hex; a state that is not JSON is hashed as written.
func StateHash(state json.RawMessage) string {
	sum := sha256.Sum256(StateDocument(state))
	return hex.EncodeToString(sum[:])
}

// StateHashOf is the state hash a step's notes record ("" when the step
// left the state unchanged).
func StateHashOf(notes []Note) string {
	for _, n := range notes {
		if n.Type != NoteState {
			continue
		}
		var b struct {
			SHA256 string `json:"sha256"`
		}
		if json.Unmarshal(n.Body, &b) == nil {
			return b.SHA256
		}
	}
	return ""
}

// NoteLabels is the note the runtime keeps with every step that sets
// session labels (LabelsNote): the session row holds only each label's
// latest value, so the step keeps what it set, the ledger's record of where
// a label was set (an eval's label_set condition reads it,
// docs/2026-11-08-design-eval-v2.md §4).
const NoteLabels = "arbor.labels"

// LabelsNote is the NoteLabels note of a step setting labels: the labels
// as the step set them, a JSON object of key to value.
func LabelsNote(labels map[string]string) Note {
	body, _ := json.Marshal(labels)
	return Note{Type: NoteLabels, Body: body}
}

// LabelsOf is the labels a step's notes record it set (nil when it set
// none).
func LabelsOf(notes []Note) map[string]string {
	for _, n := range notes {
		if n.Type != NoteLabels {
			continue
		}
		var labels map[string]string
		if json.Unmarshal(n.Body, &labels) == nil && len(labels) > 0 {
			return labels
		}
	}
	return nil
}

// Note is one typed record a step keeps beside its recorded entries
// (Step.Notes): a type the behavior chooses (namespaced by the behavior:
// the loop's are "loop.<kind>") and a body. The kernel stores and returns
// it and reads neither.
type Note struct {
	Type string          `json:"type"`
	Body json.RawMessage `json:"body,omitempty"`
}

// CloneNotes deep-copies ns (nil stays nil).
func CloneNotes(ns []Note) []Note {
	if ns == nil {
		return nil
	}
	out := make([]Note, len(ns))
	for i, n := range ns {
		out[i] = Note{Type: n.Type, Body: append(json.RawMessage(nil), n.Body...)}
	}
	return out
}

// Address is where a Send goes: an actor (its id), the sender's own outbox
// (ToOutside), or no one (ToNoOne, a published fact). An actor may send only
// to addresses it holds (Holds): its own, its parent's, each child's, and
// those granted to it (Agent.Granted).
type Address string

const (
	// ToOutside is the sender's own outbox: what it says to whoever listens
	// (today's outbox rows).
	ToOutside Address = "@outside"
	// ToNoOne is a published fact (today's ledger events): an outbox entry
	// addressed to no member (For none, Send.Audience): recorded and
	// matched by bindings, never shown at a stream. Its row stays an
	// event row until steps 2 and 3 move the readers of events by kind.
	ToNoOne Address = "@none"
	// AddressSession reaches every actor of the holder's session. Only a
	// session's definition grants it, to its supervisor (model.md §7.8), which
	// watches and heals the whole forest.
	AddressSession Address = "@session"
	// AddressEndSession is held by a root whose definition declares that
	// it ends its own session (AgentDef.EndsSession, model.md §7.5): it
	// reaches every actor of its session with a terminate, which closes
	// that actor and its subtree, and with nothing else. Only the
	// session's open grants it; nobody hands it on. A terminate sent to it
	// (EndSessionSend) is the end: the commit turns it into a terminate to
	// each live root and child the session has in that commit's
	// transaction (ExpandEndSession).
	AddressEndSession Address = "@end-session"
)

const (
	outsidePrefix = "@outside:"
	peersPrefix   = "@peers:"
	rootPrefix    = "@root:"
)

// RootAddress is a root definition's address (model.md §2.1 "Peer
// edges"): every root row of that definition in the holder's session, the
// singleton's or each open instance's, whatever its key. A bundle's peer
// edge grants it (Manifest.PeerGrants) to every row of the sending
// definition; it is held, never sent to (a definition is not an addressee:
// a sender sends to each row), and never handed on.
func RootAddress(definition string) Address { return Address(rootPrefix + definition) }

// RootDefinition is the definition a RootAddress names; ok is false for any
// other address.
func (a Address) RootDefinition() (string, bool) {
	def, ok := strings.CutPrefix(string(a), rootPrefix)
	return def, ok && def != ""
}

// OutsideOf is another actor's outbox. Only the session's supervisor writes one
// (a reply for a parked root, model.md §7.8): it holds AddressSession, and
// the actor is a root of its session. Transitional with the supervisor.
func OutsideOf(actorID string) Address { return Address(outsidePrefix + actorID) }

// PeersAddress is a peer group's address (model.md §7.3b): a parent grants
// it to children it spawns into the group, and every child of one parent
// holding it may reach every other that does. A group is a name, so a
// sibling spawned later joins by name.
func PeersAddress(group string) Address { return Address(peersPrefix + group) }

// ActorAddress is an actor's address: its id.
func ActorAddress(id string) Address { return Address(id) }

// IsActor says the address is an actor's (an id, not one of the reserved
// forms, which all start with "@").
func (a Address) IsActor() bool { return a != "" && !strings.HasPrefix(string(a), "@") }

// IsOutside says the address is an outbox: the sender's own (ToOutside) or
// another actor's (OutsideOf).
func (a Address) IsOutside() bool {
	return a == ToOutside || strings.HasPrefix(string(a), outsidePrefix)
}

// OutsideActor is whose outbox an outside address is: self for ToOutside,
// the named actor for OutsideOf.
func (a Address) OutsideActor(self string) string {
	if a == ToOutside {
		return self
	}
	if id, ok := strings.CutPrefix(string(a), outsidePrefix); ok {
		return id
	}
	return ""
}

// PeersGroup is the group of a peer address; ok is false for any other.
func (a Address) PeersGroup() (string, bool) {
	return strings.CutPrefix(string(a), peersPrefix)
}

// Send is one thing a step sends.
type Send struct {
	To   Address
	Type string // a message kind, an outbox kind, or an event kind
	Body json.RawMessage
	// At is when an actor addressee receives it; zero = now. Later than now
	// to the sender itself is a timer.
	At time.Time
	// For is an outside entry's audience (EntryFor): every participant
	// (the zero value), one participant, a role, or none. A stream delivers the
	// entry only to listeners it admits; an actor-target binding delivers
	// it by type whatever it says.
	For EntryFor
	// Spawn, on an actor addressee, creates that actor as the sender's child
	// (its row, its binding to the parent and its own bindings), then
	// delivers this send as its boot. The child's id is To, chosen by the
	// sender, so the sender holds it at once.
	Spawn *ChildSpec
	// Grant, on an actor addressee, hands it addresses the sender holds; a
	// spawn's grant is the child's first set.
	Grant []Address
	Trace string // W3C trace context

	// ID is the message's id when the sender chose one (actor addressee);
	// the store makes one from the commit otherwise (SendID).
	ID string
	// Speaker is the sending turn's speaker, set by the runtime on every
	// send to an actor or an outbox (never by the behavior's code): the
	// message's (Message.Speaker) or the outbox row's (OutboxEvent.Speaker).
	Speaker *Speaker
}

// ChildSpec is the child a spawn send creates: its row, the types its
// binding to the parent delivers, and the bindings it holds. The row's id,
// session, parent and path are the store's to set from the send and the
// sender.
type ChildSpec struct {
	Agent Agent
	// Report are the types of the child's outbox the parent wants (its
	// spawn binding, SpawnBinding); empty = DefaultReportTypes.
	Report []string
	// Bindings are the child's own (a subscription its definition
	// declares): each targets the child.
	Bindings []Binding
}

// StepCommit is a Step with its envelope: whose, which claim, which step.
// It is applied atomically iff the epoch still matches.
type StepCommit struct {
	AgentID string
	Epoch   int64
	Step    int    // 1-based, must be the previous step + 1 within the epoch
	Node    string // committing node; becomes the hint on spawn notices
	Out     Step
}

// CommittedStep is the step row a store keeps for c, committed at now
// (TurnStep), but for its Pos, which the store allocates and the committer
// does not learn: the step's entries, the seqs it consumed, what it added to
// the counters (Step.Committed), whether it ended its turn, its notes.
func CommittedStep(c StepCommit, now time.Time) TurnStep {
	st := TurnStep{AgentID: c.AgentID, Epoch: c.Epoch, Step: c.Step, Meter: c.Out.Committed(), Final: c.Out.Done, CommittedAt: now}
	if len(c.Out.Recorded) > 0 {
		st.Entries = append(json.RawMessage(nil), c.Out.Recorded...)
	}
	st.Processed = append([]int64(nil), c.Out.Consumed...)
	if len(c.Out.Notes) > 0 {
		st.Notes = append([]Note(nil), c.Out.Notes...)
	}
	return st
}

// Sends is every send the commit writes, in order.
func (c StepCommit) Sends() []Send { return c.Out.Send }

// SendID is the id a store gives the i-th send (0-based) of a commit that
// left it blank: unique, and the same in every store.
func SendID(agentID string, epoch int64, step, i int) string {
	return fmt.Sprintf("%s:%d:%d:%d", agentID, epoch, step, i)
}

// SendMessage is the inbox row an actor send writes: from the sender, to
// the addressee, at At (zero: now).
func SendMessage(from Agent, epoch int64, step, i int, s Send, now time.Time) Message {
	id := s.ID
	if id == "" {
		id = SendID(from.ID, epoch, step, i)
	}
	at := s.At
	if at.IsZero() {
		at = now
	}
	body := s.Body
	if len(body) == 0 {
		body = json.RawMessage(`null`)
		if s.Type == string(KindTerminate) {
			body = json.RawMessage(`{"reason":"` + EndReasonTerminated + `"}`)
		}
	}
	return Message{ID: id, SessionID: from.SessionID, ToAgent: string(s.To), FromAgent: from.ID, Kind: MessageKind(s.Type),
		Payload: body, DeliverAt: at, TraceContext: s.Trace, CreatedAt: now, Speaker: CloneSpeaker(s.Speaker)}
}

// IsTerminate says the send is a terminate to another actor (a terminate
// to oneself is an ordinary message: the agent ending itself commits
// closing).
func (s Send) IsTerminate(self string) bool {
	return s.Type == string(KindTerminate) && s.To.IsActor() && string(s.To) != self && s.Spawn == nil
}

// Terminates says send s from from closes to and its subtree (model.md
// §7.6): a terminate to a child, or to any actor of the session from the
// holder of AddressSession (the supervisor) or from a root that ends its
// session (AddressEndSession). A terminate anyone else sends (a child to
// its parent, a peer to a peer) is an ordinary message.
func Terminates(from, to Agent, s Send) bool {
	return s.IsTerminate(from.ID) && to.ID == string(s.To) && MayTerminate(from, to)
}

// MayTerminate says a terminate from from to to is the kernel's close of
// to and its subtree: to is from's child, or from reaches the whole
// session (AddressSession, AddressEndSession) and to is of it.
func MayTerminate(from, to Agent) bool {
	if to.ID == from.ID {
		return false
	}
	if to.ParentID == from.ID {
		return true
	}
	return to.SessionID == from.SessionID && (slices.Contains(from.Granted, AddressSession) || from.EndsSession())
}

// TerminatesItself says sends hold a terminate the actor self sends
// itself (an actor ending itself: its reason, resolved, is the one its
// final turn and the session's outcome read). A commit that moves self to
// closing with one writes no terminate of the kernel's beside it, so the
// actor's ledger holds one.
func TerminatesItself(self string, sends []Send) bool {
	for _, s := range sends {
		if s.To == Address(self) && s.Type == string(KindTerminate) && s.Spawn == nil {
			return true
		}
	}
	return false
}

// MessageSend is the send of an inbox message: to m.ToAgent, its kind, its
// payload, due at m.DeliverAt, with its id and trace. The sender, session
// and creation time are the commit's.
func MessageSend(m Message) Send {
	return Send{To: Address(m.ToAgent), Type: string(m.Kind), Body: m.Payload, At: m.DeliverAt, ID: m.ID, Trace: m.TraceContext, Speaker: CloneSpeaker(m.Speaker)}
}

// MessageSends is MessageSend over ms.
func MessageSends(ms []Message) []Send {
	if len(ms) == 0 {
		return nil
	}
	out := make([]Send, len(ms))
	for i, m := range ms {
		out[i] = MessageSend(m)
	}
	return out
}

// SpawnSend creates child and delivers boot to it as its first message.
func SpawnSend(child Agent, boot Message, bindings ...Binding) Send {
	s := MessageSend(boot)
	s.ID = SpawnMessageID(child.ID) // known by its place, whatever its kind (Bounces)
	s.To = Address(child.ID)
	if s.Type == "" {
		s.Type = string(KindBoot)
	}
	s.Spawn = &ChildSpec{Agent: child, Bindings: bindings}
	return s
}

// SpawnMessageID is the id of a spawn's first message to child: its
// place, not its kind, says it is the spawn's (IsSpawnMessage), so a
// child closed before it reads it bounces nothing to its parent, whatever
// the kind the spawn sent.
func SpawnMessageID(child string) string { return spawnMessagePrefix + child }

const spawnMessagePrefix = "spawn:"

// IsSpawnMessage says m is a spawn's first message (SpawnMessageID).
func IsSpawnMessage(m Message) bool { return strings.HasPrefix(m.ID, spawnMessagePrefix) }

// OutboxSend is the send of an outbox entry: the sender's own (empty or
// own AgentID), or a root's (OutsideOf, the supervisor's).
func OutboxSend(e OutboxEvent) Send {
	to := ToOutside
	if e.AgentID != "" {
		to = OutsideOf(e.AgentID)
	}
	return Send{To: to, Type: e.Kind, Body: e.Payload, Trace: e.TraceContext, For: e.For, Speaker: CloneSpeaker(e.Speaker)}
}

// ReportSend is a child's report to its parent: an entry of its own
// outbox, which its spawn binding delivers (child_report).
func ReportSend(body json.RawMessage) Send {
	return Send{To: ToOutside, Type: string(KindChildReport), Body: body}
}

// OutboxSends is OutboxSend over es.
func OutboxSends(es []OutboxEvent) []Send {
	if len(es) == 0 {
		return nil
	}
	out := make([]Send, len(es))
	for i, e := range es {
		out[i] = OutboxSend(e)
	}
	return out
}

// EventSend is the send of a published fact (a ledger event).
func EventSend(ev LedgerEventInput) Send {
	return Send{To: ToNoOne, Type: ev.Kind, Body: ev.Payload}
}

// EventSends is EventSend over evs.
func EventSends(evs []LedgerEventInput) []Send {
	if len(evs) == 0 {
		return nil
	}
	out := make([]Send, len(evs))
	for i, ev := range evs {
		out[i] = EventSend(ev)
	}
	return out
}

// TerminateSend closes a child and its subtree (model.md §7.6): the
// message is the sender's, and the kernel closes the child's descendants.
func TerminateSend(childID string) Send {
	return Send{To: Address(childID), Type: string(KindTerminate), Body: json.RawMessage(`{"reason":"` + EndReasonTerminated + `"}`)}
}

// TerminateSends is TerminateSend over ids.
func TerminateSends(ids []string) []Send {
	if len(ids) == 0 {
		return nil
	}
	out := make([]Send, len(ids))
	for i, id := range ids {
		out[i] = TerminateSend(id)
	}
	return out
}

// Views over a list of sends, for a reader that wants one kind.

// SentMessages is the actor sends that are not spawns, as inbox messages
// (no session, sender or seq: the commit's).
func SentMessages(sends []Send) []Message {
	var out []Message
	for _, s := range sends {
		if s.To.IsActor() && s.Spawn == nil {
			out = append(out, Message{ID: s.ID, ToAgent: string(s.To), Kind: MessageKind(s.Type), Payload: s.Body, DeliverAt: s.At, TraceContext: s.Trace, Speaker: CloneSpeaker(s.Speaker)})
		}
	}
	return out
}

// SentSpawns is the spawn sends.
func SentSpawns(sends []Send) []Send {
	var out []Send
	for _, s := range sends {
		if s.Spawn != nil {
			out = append(out, s)
		}
	}
	return out
}

// SentOutbox is the outside sends, as outbox rows (AgentID empty for the
// sender's own).
func SentOutbox(sends []Send) []OutboxEvent {
	var out []OutboxEvent
	for _, s := range sends {
		if s.To.IsOutside() {
			out = append(out, OutboxEvent{AgentID: s.To.OutsideActor(""), Kind: s.Type, Payload: s.Body, TraceContext: s.Trace, For: s.For, Speaker: CloneSpeaker(s.Speaker)})
		}
	}
	return out
}

// SentEvents is the published facts, as ledger events.
func SentEvents(sends []Send) []LedgerEventInput {
	var out []LedgerEventInput
	for _, s := range sends {
		if s.To == ToNoOne {
			out = append(out, LedgerEventInput{Kind: s.Type, Payload: s.Body})
		}
	}
	return out
}

// SentTerminates is the actors the sends address with a terminate
// (IsTerminate).
func SentTerminates(self string, sends []Send) []string {
	var out []string
	for _, s := range sends {
		if s.IsTerminate(self) {
			out = append(out, string(s.To))
		}
	}
	return out
}

// CheckWithdrawal is what a step's withdrawal of m (a message of its
// session whose id the step names in Step.Withdraw) does: ok is true when
// m leaves the inbox with the commit (a message agentID sent itself, not
// yet consumed or withdrawn); false with no error when there is nothing
// left to withdraw (consumed or withdrawn already); a refusal
// (conflict.not_withdrawable) when m is not agentID's to withdraw.
func CheckWithdrawal(agentID string, m Message) (ok bool, err error) {
	switch {
	case m.FromAgent != agentID:
		return false, NotWithdrawable(agentID, m.ID, "it did not send it")
	case m.ToAgent != agentID:
		return false, NotWithdrawable(agentID, m.ID, "it is addressed to "+m.ToAgent+", not to itself")
	case m.ProcessedAt != nil:
		return false, nil
	}
	return true, nil
}

// WithdrawIDs is a step's Withdraw, each id once, in the order named.
func WithdrawIDs(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// CheckStepMeter refuses (req.invalid, field meter.<counter>) a meter a step
// may not carry: one that names a counter of the kernel's own
// (KernelCounters), which the commit adds itself. The commit checks it
// (CheckCommitShape); a host that takes a meter from a behavior asks it
// first, so the refusal comes before the call it declares runs.
func CheckStepMeter(m Meter) error {
	for _, counter := range KernelCounters() {
		if m.Get(counter) != 0 {
			return Invalid("a step's meter does not name "+counter+": the kernel counts it itself", FieldDetail("meter."+counter, "reserved", "a counter the kernel adds in the commit; a step's own meter holds the producers' counters"))
		}
	}
	return nil
}

// CheckCommitShape refuses a commit no store could apply (req.invalid),
// before a store reads anything, so a malformed commit is refused the same
// way whatever else is wrong with it (a stale epoch, a missing agent):
// a meter that names a counter of the kernel's own (KernelCounters),
// each send's shape (CheckSendShape), every send to a child after the send
// that spawns it (CheckSpawnOrder), then each binding a spawn makes (its
// binding to the parent, the child's own), then each subscription's.
func CheckCommitShape(c StepCommit) error {
	if err := CheckStepMeter(c.Out.Meter); err != nil {
		return err
	}
	for i, id := range c.Out.Withdraw {
		if id == "" {
			return Invalid("a withdrawal names a message by its id", FieldDetail(fmt.Sprintf("withdraw[%d]", i), "required", "the id of a message the step's actor sent itself"))
		}
	}
	ends := 0
	for _, s := range c.Out.Send {
		if err := CheckSendShape(s); err != nil {
			return err
		}
		if s.To == AddressEndSession {
			if ends++; ends > 1 {
				return Invalid("a commit ends its session once: one send to " + string(AddressEndSession))
			}
		}
	}
	if err := CheckSpawnOrder(c.Out.Send); err != nil {
		return err
	}
	for _, s := range c.Out.Send {
		if s.Spawn == nil {
			continue
		}
		if err := SpawnBinding(Agent{ID: string(s.To)}, Agent{ID: c.AgentID}, s.Spawn).Validate(); err != nil {
			return err
		}
		for _, b := range s.Spawn.Bindings {
			b.Target = BindingTarget{Actor: string(s.To)}
			if err := b.Validate(); err != nil {
				return err
			}
		}
	}
	for _, b := range c.Out.Subscribe {
		if err := b.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// CheckSpawnOrder refuses (req.invalid.params) a send addressed to an
// actor that a later send of the same list spawns: an actor may send only
// to addresses it holds, and it holds a child's address once it has
// spawned it, so within one commit the spawn comes first. (A fork point
// between such a send and its spawn would copy the rows of the commit
// around the message but not the message, whose addressee the fork does
// not have.)
func CheckSpawnOrder(sends []Send) error {
	later := map[Address]int{}
	for i, s := range sends {
		if s.Spawn != nil {
			if _, seen := later[s.To]; !seen {
				later[s.To] = i
			}
		}
	}
	for i, s := range sends {
		if s.Spawn != nil {
			continue
		}
		if j, ok := later[s.To]; ok && j > i {
			return Invalid(fmt.Sprintf("send %d to %s comes before send %d that spawns it: spawn a child before sending to it", i, s.To, j),
				FieldDetail(fmt.Sprintf("send[%d].to", i), "order", "a send to a child the same step spawns comes after the spawn"))
		}
	}
	return nil
}

// CheckSendShape refuses a send no store could apply (req.invalid): no
// addressee or type, a spawn or a grant to something that is not an actor,
// a spawn whose row names another id, a grant of an outbox, of no one or
// of a root definition (a peer edge is the bundle's to declare).
func CheckSendShape(s Send) error {
	switch {
	case s.To == "":
		return Invalid("a send needs an addressee")
	case s.Type == "":
		return Invalid(fmt.Sprintf("a send to %s needs a type", s.To))
	case s.Type == string(KindUndeliverable) && s.To.IsActor():
		return Invalid(fmt.Sprintf("%s is the kernel's (a bounce to the sender of a message its addressee will not take): an actor does not send it", KindUndeliverable),
			FieldDetail("type", "reserved", "undeliverable is the kernel's kind"))
	case s.To == AddressEndSession && (s.Type != string(KindTerminate) || s.Spawn != nil || len(s.Grant) > 0 || s.For != ForAll):
		return Invalid(fmt.Sprintf("%s takes a terminate and nothing else (EndSessionSend)", s.To))
	case s.To != ToNoOne && !s.To.IsActor() && !s.To.IsOutside() && s.To != AddressSession && s.To != AddressEndSession:
		if _, ok := s.To.RootDefinition(); ok {
			return Invalid(fmt.Sprintf("%s is a definition, not an addressee: send to each of its rows", s.To))
		}
		if _, ok := s.To.PeersGroup(); !ok {
			return Invalid(fmt.Sprintf("%q is not an address", s.To))
		}
		return Invalid(fmt.Sprintf("%s is a group, not an addressee: send to each member", s.To))
	case !s.To.IsActor() && (s.Spawn != nil || len(s.Grant) > 0):
		return Invalid(fmt.Sprintf("a spawn or a grant goes to an actor, not %s", s.To))
	case s.Spawn != nil && s.Spawn.Agent.ID != "" && s.Spawn.Agent.ID != string(s.To):
		return Invalid(fmt.Sprintf("the spawn's row is %s, the send's addressee %s", s.Spawn.Agent.ID, s.To))
	}
	if s.To == AddressSession {
		return Invalid("@session is held, not sent to")
	}
	if !s.For.Valid() {
		return Invalid(fmt.Sprintf("%q is not an audience (every participant, participant:<id>, role:<role>, or @none)", s.For))
	}
	if s.For != ForAll && !s.To.IsOutside() {
		return Invalid(fmt.Sprintf("an audience is an outbox entry's; a send to %s has none", s.To))
	}
	for _, g := range s.Grant {
		if _, root := g.RootDefinition(); g == "" || g == ToOutside || g == ToNoOne || g.IsOutside() || root {
			return Invalid(fmt.Sprintf("%q is not an address one can hand on", g))
		}
	}
	return nil
}

// NoteNoProgress is the note a step carries when it added nothing the turn
// can build on: its value is the reason ({"reason": "empty_completion"}).
// Any behavior may stamp it (the loop does on the step that journals an
// empty completion; a crash marker needs none, CrashMarkerOf); the runtime reads only
// that the step made no progress, never why. A turn's failures are counted
// since its last committed step without this note (FailuresSince).
const NoteNoProgress = "arbor.no_progress"

// NoProgressNote is the NoteNoProgress note with reason.
func NoProgressNote(reason string) Note {
	body, _ := json.Marshal(map[string]string{"reason": reason})
	return Note{Type: NoteNoProgress, Body: body}
}

// NoteRetry is the note the runtime keeps with the step that consumes a
// retry wake: the wake's attempt ({"attempt": n}), so a later claim of the
// same turn finds which attempt it is on (RetryAttemptSince).
const NoteRetry = "arbor.retry"

// RetryNote is the NoteRetry note of attempt.
func RetryNote(attempt int) Note {
	body, _ := json.Marshal(map[string]int{"attempt": attempt})
	return Note{Type: NoteRetry, Body: body}
}
