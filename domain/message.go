package domain

import (
	"encoding/json"
	"time"
)

// MessageKind classifies inbox messages. Modules may add kinds; these are the
// platform's.
type MessageKind string

const (
	KindBoot        MessageKind = "boot"
	KindUserMsg     MessageKind = "user_msg"
	KindChildReport MessageKind = "child_report"
	KindChildEvent  MessageKind = "child_event" // a child's abnormal or terminal transition, to its parent (§7.3a)
	KindPeerMsg     MessageKind = "peer_msg"    // an agent to its parent, a child, or a peer (§7.3b)
	KindWake        MessageKind = "wake"
	KindTerminate   MessageKind = "terminate"
	KindUnpark      MessageKind = "unpark" // returns a parked agent to service (UnparkAgent; a provider park's next message)
	KindClientEvent MessageKind = "client_event"
	// KindWiretap is how the loop and the SDK's agent() present a delivery
	// of a binding the definition declared (a listener's: .wiretap()); no
	// store writes one, and the wake policy's On matches it against such a
	// delivery (WakeKindMatches).
	KindWiretap MessageKind = "wiretap"
	KindNote    MessageKind = "note"
)

// Message is the only interaction primitive. A DeliverAt in the future makes
// it a timer.
type Message struct {
	Seq            int64 // assigned by the store; global order
	ID             string
	SessionID      string
	ToAgent        string
	FromAgent      string // empty = client edge
	Kind           MessageKind
	Payload        json.RawMessage
	DeliverAt      time.Time
	TraceContext   string
	CreatedAt      time.Time
	ProcessedAt    *time.Time
	ProcessedEpoch int64
	ProcessedPos   int64 // ledger position allocated when the consuming step committed
	// Withdrawn says the message left the inbox withdrawn by its sender
	// (Step.Withdraw), not consumed: ProcessedAt, ProcessedEpoch and
	// ProcessedPos are the withdrawing commit's, and the ledger reads the
	// row at ProcessedPos as EntryWithdrawn, never as "processed".
	Withdrawn bool
	// Via names the binding that delivered the message (Delivery); nil for
	// a message something sent.
	Via *Delivery
	// Speaker is who spoke (docs/model.md §4.1 "The identity a turn runs
	// as"), written by the platform and never by the sender's code: the
	// caller's participant on a post from outside, the sending turn's
	// speaker on everything a turn sends (Send.Speaker), the entry's on a
	// binding's delivery (BoundEntry.Speaker). Nil when nobody in
	// particular spoke. A turn runs as the speaker of what woke it.
	Speaker *Speaker
	// IfLedgerHead is an insert-time precondition of Inbox.InsertMessage,
	// never stored and never read back: when set, the message lands only
	// while the target actor's LedgerHead is still this value, else the
	// insert is refused conflict.actor_moved (ErrActorMoved) and stores
	// nothing. The client door sets it on an answer to a held call, to the
	// head of the actor row it judged the answer against, so a step that
	// committed since (a timeout's decision) cannot be missed between the
	// door's read of the steps and the insert (docs/held-calls.md H5). A
	// repeat of a held id is answered first, as always.
	IfLedgerHead *int64 `json:"-"`
}

// ProcessedEntry is the ledger entry of m's row at its processed position
// (LedgerEntry.Entry): a withdrawal (EntryWithdrawn) or a consumption
// ("processed").
func ProcessedEntry(m Message) string {
	if m.Withdrawn {
		return EntryWithdrawn
	}
	return "processed"
}

// Due reports whether the message is deliverable at now and not yet processed.
func (m Message) Due(now time.Time) bool {
	return m.ProcessedAt == nil && !m.DeliverAt.After(now)
}
