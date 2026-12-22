package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// GetMessage answers one message of the session by its id, and says whether
// a turn has consumed it yet: the post's own answer (PostMessageResult
// carries the id), read again until the position shows. A client that waits
// for the reply to its post reads it here and takes the first final reply of
// the root past ConsumedPos, never a reply of a turn that was already
// running when the post landed.
//
// Only the message's sender or an operator reads it: the sender is the
// participant who spoke the message (Message.Speaker), a message a turn sent
// is no client's. Anyone else is refused as everywhere else (the Caller's
// refusal); a message of another session is not found, since it is read in
// the caller's session alone, and one that was addressed to another actor
// than the query names is not found either.
type GetMessage struct {
	Coord domain.Inbox
}

// GetMessageQuery names the message, and optionally the actor it was
// addressed to.
type GetMessageQuery struct {
	ID      string
	AgentID string // when set, the message must have been sent to it
}

// MessageView is a message as its sender reads it: where it went, what it
// is, and where in the ledger its consumption landed.
type MessageView struct {
	ID      string
	Seq     int64
	AgentID string // the actor it was sent to
	Kind    domain.MessageKind
	At      time.Time
	// ConsumedPos is the ledger position of the step that consumed it: 0
	// until a turn has (and for a message withdrawn instead: Withdrawn).
	ConsumedPos int64
	Withdrawn   bool
}

// Do reads the message for the caller, resolved against the session.
func (u GetMessage) Do(ctx context.Context, c domain.Caller, q GetMessageQuery) (MessageView, error) {
	session, err := callerSession(c)
	if err != nil {
		return MessageView{}, err
	}
	m, ok, err := u.Coord.MessageByID(ctx, session.ID, q.ID)
	if err != nil {
		return MessageView{}, err
	}
	if !ok {
		return MessageView{}, domain.NotFound("message", q.ID)
	}
	// the gate first, so a refusal says nothing of where a message went
	if !c.Privileged() && !spokenBy(c, m) {
		return MessageView{}, c.Refuse("only the sender of a message, or an operator, reads it")
	}
	if q.AgentID != "" && m.ToAgent != q.AgentID {
		return MessageView{}, domain.NotFound("message", q.ID)
	}
	v := MessageView{ID: m.ID, Seq: m.Seq, AgentID: m.ToAgent, Kind: m.Kind, At: m.CreatedAt, Withdrawn: m.Withdrawn}
	if !m.Withdrawn {
		v.ConsumedPos = m.ProcessedPos
	}
	return v, nil
}

// spokenBy says the caller is the participant who posted m from outside.
func spokenBy(c domain.Caller, m domain.Message) bool {
	return m.FromAgent == "" && m.Speaker != nil && c.Participant != nil && m.Speaker.Participant == c.Participant.ID
}
