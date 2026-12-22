package usecase

import (
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// The states of a held call in the calls read (WaitingCall.State).
const (
	// CallWaiting: no answer to it has landed.
	CallWaiting = "waiting"
	// CallAnswered: an answer landed (pending in the inbox, recorded by a
	// pass, or decided by the answering turn) and the call has not left
	// the actor's state yet.
	CallAnswered = "answered"
)

// CallAnswerID is the message id of an answer to held call c of agent: the
// agent, the call and its hold (the hold's timeout wake, a fresh id each
// time a call is held, or its request time for a record written without
// one).
func CallAnswerID(agentID string, c domain.HeldCall) string {
	hold := c.Wake
	if hold == "" {
		hold = fmt.Sprintf("t%d", c.RequestedAt.UnixNano())
	}
	return fmt.Sprintf("%s:call_answer:%s:%s", agentID, c.CallID, hold)
}
