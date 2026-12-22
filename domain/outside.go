package domain

import (
	"encoding/json"
	"time"
)

// What a session exchanged with the outside (docs/2026-10-04-design-access.md §4
// "Decided" 1): the outbox read. A participant reads the session through
// it, never through the ledger: the entries its roots sent outside (the
// outbox rows a stream binding carries, delivered to the stream or not
// yet), what was posted to its actors from outside, and the session's own
// facts about who joined, left or was identified (the participants list is
// every reader's anyway). Each emitted entry keeps its audience (For); the
// reader's admission is the use case's (Caller.Admits).

// Outside entry kinds (OutsideEntry.Entry).
const (
	// OutsideEmitted is an outbox row a root's stream carries: Agent is
	// the stream (the root whose stream it is), For its audience (never
	// For none: a published fact is no listener's).
	OutsideEmitted = "emitted"
	// OutsidePosted is a message posted to an actor from outside (a
	// user_msg or a client_event, FromAgent ""), Agent the actor it went
	// to; Speaker is who spoke (the message's field, the one place it is
	// kept: defect pass P5), its payload who posted it as stamped.
	OutsidePosted = "posted"
	// OutsideFact is the session's own fact about a participant
	// (SessionFactTypes); Agent is "".
	OutsideFact = "fact"
)

// OutsideEntry is one entry of a session's exchange with the outside, at
// its ledger position.
type OutsideEntry struct {
	Pos     int64
	Entry   string // OutsideEmitted | OutsidePosted | OutsideFact
	Agent   string
	Kind    string
	Payload json.RawMessage
	For     EntryFor
	At      time.Time
	// Speaker is a posted entry's speaker (Message.Speaker); nil for
	// every other entry, and for a post nobody's participant made.
	Speaker *Speaker `json:",omitempty"`
	// MessageID is a posted entry's message id (Message.ID: the id a post's
	// answer carries and Inbox.MessageByID reads by); empty for every other
	// entry.
	MessageID string `json:",omitempty"`
}

// OutsidePostKind says a message kind is one a client posts (what an
// OutsidePosted entry may be).
func OutsidePostKind(k MessageKind) bool { return k == KindUserMsg || k == KindClientEvent }

// IsSessionFact says kind is a session fact a reader of the outside sees.
func IsSessionFact(kind string) bool {
	for _, t := range SessionFactTypes() {
		if t == kind {
			return true
		}
	}
	return false
}
