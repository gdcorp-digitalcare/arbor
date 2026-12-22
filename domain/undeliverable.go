package domain

import (
	"encoding/json"
	"fmt"
	"time"
)

// The bounce (docs/model.md §2.2 "The bounce": every message is consumed, refused or
// bounced): a message an actor's step sent that its addressee will never
// take comes back to its sender as an undeliverable message, in the same
// write that decided it (after Erlang's monitors: the sender's commit is
// never refused for it). Two writes decide it: a commit whose send goes to
// an actor that is closed at that commit (the send is not stored for it),
// and a close that finds such a message still unread in the closing
// actor's inbox (the message is marked processed as now). The memory and
// SQLite stores and the stress model call Bounces and BounceOf; the
// Postgres procedures mirror them (_bounces, _bounce) and the contract
// suite holds all four to the same rows.

// KindUndeliverable is the bounce's kind: reserved to the kernel (an
// actor's send of it is refused, CheckSendShape; a client never posts it).
const KindUndeliverable MessageKind = "undeliverable"

// UndeliverableClosed is the reason of a bounce whose addressee is closed.
// Reasons are an open set: a reader must not assume it is the only one.
const UndeliverableClosed = "closed"

// Undeliverable is a bounce's payload: why, who did not take it, and the
// message itself (its id, its kind and its payload as sent).
type Undeliverable struct {
	Reason  string          `json:"reason"`
	To      UndeliverableTo `json:"to"`
	ID      string          `json:"id"`
	Kind    MessageKind     `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// UndeliverableTo is the addressee that did not take a message: its id and
// its definition's name (DefinitionName; "" when its urn is malformed).
type UndeliverableTo struct {
	ID         string `json:"id"`
	Definition string `json:"definition"`
}

// UndeliverableID is the id of the bounce of the message with id original:
// one per message, so a commit or a close writes it once.
func UndeliverableID(original string) string { return "undeliverable:" + original }

// Bounces says m comes back to its sender when its addressee will not take
// it: a message an actor sent to another actor. Never a bounce, a
// terminate, a wake or an unpark, a spawn's first message (known by its
// place, SpawnMessageID, whatever its kind; a root's boot comes from
// outside), a message an actor sent itself, a binding's delivery (Via: a
// subscription is not a send), or anything from outside (no sender).
func Bounces(m Message) bool {
	if m.FromAgent == "" || m.FromAgent == m.ToAgent || m.Via != nil || IsSpawnMessage(m) {
		return false
	}
	switch m.Kind {
	case KindUndeliverable, KindTerminate, KindWake, KindUnpark:
		return false
	}
	return true
}

// BouncesTo says a bounce of m is written: m bounces and its sender is
// there to tell (an actor of m's session that is not closed; a closing
// sender still gets it, and its own close consumes it).
func BouncesTo(m Message, sender *Agent) bool {
	return Bounces(m) && sender != nil && sender.ID == m.FromAgent && sender.SessionID == m.SessionID && sender.Status != AgentClosed
}

// BounceOf is the bounce of m, which to did not take for reason: to m's
// sender, from to, due at now, with m's speaker and trace context (the turn
// it wakes runs as whoever caused the send, docs/model.md §4.1).
func BounceOf(m Message, to Agent, reason string, now time.Time) Message {
	return Message{
		ID: UndeliverableID(m.ID), SessionID: m.SessionID, ToAgent: m.FromAgent, FromAgent: to.ID,
		Kind: KindUndeliverable, Payload: UndeliverablePayload(m, to, reason),
		DeliverAt: now, CreatedAt: now, TraceContext: m.TraceContext, Speaker: CloneSpeaker(m.Speaker),
	}
}

// UndeliverablePayload is the Undeliverable of m, which to did not take for
// reason, as JSON.
func UndeliverablePayload(m Message, to Agent, reason string) json.RawMessage {
	payload := m.Payload
	if len(payload) == 0 {
		payload = json.RawMessage(`null`)
	}
	raw, _ := json.Marshal(Undeliverable{Reason: reason, To: UndeliverableTo{ID: to.ID, Definition: DefinitionName(to)},
		ID: m.ID, Kind: m.Kind, Payload: payload})
	return raw
}

// ParseUndeliverable reads a bounce's payload.
func ParseUndeliverable(raw json.RawMessage) (Undeliverable, error) {
	var u Undeliverable
	if err := json.Unmarshal(raw, &u); err != nil {
		return Undeliverable{}, Invalid("an undeliverable payload is {reason, to: {id, definition}, id, kind, payload}")
	}
	return u, nil
}

// ErrAgentClosing refuses a message for a closing actor in its insert
// (defect pass P6, docs/model.md §2.2 "The bounce"): under the closed
// actor's code, with a detail saying closing. A closing actor's close
// consumes nothing unread, because nothing lands after the terminate.
func ErrAgentClosing(id string) *Error {
	return Conflict(CodeAgentClosed, fmt.Sprintf("agent %q is closing", id)).
		WithDetails(Detail{Field: "agent", Code: "closing", Message: "the actor is closing: its close takes nothing more", Value: id}).
		WithRetryable(false)
}

// ErrSessionEnding refuses a root instance opened while every root of its
// session is closing or closed (defect pass P7): an end's targets are
// decided in its commit (ExpandEndSession), so a root opened after it would
// be one nothing terminates, and the session would never close.
func ErrSessionEnding(sessionID string) *Error {
	return Conflict(CodeSessionClosing, fmt.Sprintf("session %s is ending: every root is closing; no instance opens in it", sessionID)).WithRetryable(false)
}

// ErrActorMoved refuses an insert made on a head the actor has left
// (Message.IfLedgerHead): retryable, since the caller's read is what is
// stale, not the message.
func ErrActorMoved(id string) *Error {
	return Conflict(CodeActorMoved, fmt.Sprintf("agent %q committed a step since it was read; read it again", id)).
		WithDetails(Detail{Field: "agent", Code: "moved", Message: "the actor's ledger head is not the one the insert was made on", Value: id}).
		WithRetryable(true)
}
