package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ListCalls lists a session's held calls the caller may answer (model.md
// §7.3c): a client that reconnects finds what waits on it, and
// @arbor/client's session.answer(callId) finds the call's holder here. A
// call is listed to a caller exactly when PostMessage would take that
// caller's answer to it without the call's token, or tell it the call is
// answered: its actor is live, the answer reaches the actor
// (answerReaches: an operator any actor; anyone else one it may post to,
// exposed unless the caller reaches an internal actor), and the caller may
// answer the call (domain.Caller.MayAnswer: an approval or a client call
// its addressee, anyone when it names none, an operator or a service any
// of them; an external call an operator or a service). Each call is listed
// with its state (WaitingCall.State): CallWaiting while no answer to it
// has landed, so PostMessage takes the caller's answer; CallAnswered once
// one has (pending in the actor's inbox, recorded by a pass, or decided by
// the answering turn) until the call leaves the actor's state, so
// PostMessage takes only the answerer's repeat of it and refuses any other
// answer conflict.no_pending_call with the detail already_answered. Live
// includes parked, and the one place the two differ on purpose: a park is
// a state that passes, so a parked actor's calls stay listed (hiding a
// waiting call from a client that reconnects is worse than offering one
// whose answer must wait), while PostMessage refuses an answer to an actor
// parked for a fault until it is unparked: conflict.parked with the detail
// {field: call_id, code: actor_parked} (parkedRefusal). A caller who may
// neither read the session nor answer on any of its actors is refused; an
// operator reads every session, so it is a reader and is never refused.
type ListCalls struct {
	// Coord reads the actors, and for an actor that holds a call its inbox
	// and its ledger since the hold (the answers landed)
	Coord interface {
		domain.Actors
		domain.Inbox
		domain.Ledger
	}
	// Clock is the now the inbox is read at; nil reads no inbox (an
	// answer pending there is not seen)
	Clock    domain.Clock
	Archives ArchiveReader // nil: an archived session is unavailable
	// Dev is a development node's, as PostMessage's: an operator there
	// posts to an internal actor (domain.Caller.ReachesInternal).
	Dev bool
}

// WaitingCall is one held call and the agent it waits in.
type WaitingCall struct {
	AgentID string
	Call    domain.HeldCall
	State   string // CallWaiting or CallAnswered
}

// Do runs the query for the caller, resolved against the session.
func (u ListCalls) Do(ctx context.Context, c domain.Caller) ([]WaitingCall, error) {
	session, err := callerSession(c)
	if err != nil {
		return nil, err
	}
	agents, err := sessionActors(ctx, u.Coord, u.Archives, session)
	if err != nil {
		return nil, err
	}
	reader := c.May(domain.ActionRead)
	out := []WaitingCall{}
	for _, a := range agents {
		reaches := answerReaches(c, a, u.Dev)
		reader = reader || reaches
		// what the agent waits on, as it shows it (its projection), never
		// its state
		held := domain.Shown(a).Held
		if len(held) == 0 || !reaches || !a.Status.Live() {
			continue
		}
		var answered map[string]bool
		for _, hc := range held {
			if !c.MayAnswer(hc) {
				continue
			}
			if answered == nil {
				if answered, err = u.answered(ctx, a); err != nil {
					return nil, err
				}
			}
			state := CallWaiting
			if answered[hc.CallID] {
				state = CallAnswered
			}
			out = append(out, WaitingCall{AgentID: a.ID, Call: hc, State: state})
		}
	}
	if !reader {
		return nil, c.Refuse("no read or post grant on this session")
	}
	return out, nil
}

// answerReaches says a caller's answer to a call held by actor a passes
// PostMessage's reach checks for a call_answer (the grant and the
// internal-actor checks, which PostMessage makes apart, either side of the
// session's status): an operator answers on any actor as itself, no post
// grant needed; anyone else reaches the actor with post, judged on its row
// (a grant on an instanced root's definition covers the caller's own
// instance, one on a relay's definition each exposed child), and the actor
// is exposed or the caller reaches an internal actor (Arbor's own
// machinery; an operator on a development node). The table test
// TestACallIsListedExactlyWhereItsAnswerIsAccepted holds the two to the
// same outcome.
func answerReaches(c domain.Caller, a domain.Agent, dev bool) bool {
	if c.Kind == domain.CallerOperator {
		return true
	}
	return c.Reaches(domain.ActionPost, a) && (domain.IsExposed(a) || c.ReachesInternal(dev))
}

// answered is the calls of a's record an answer has landed for (CallAnswers.Of).
func (u ListCalls) answered(ctx context.Context, a domain.Agent) (map[string]bool, error) {
	return CallAnswers{Coord: u.Coord, Clock: u.Clock}.Of(ctx, a)
}
