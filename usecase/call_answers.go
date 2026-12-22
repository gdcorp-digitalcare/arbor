package usecase

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// CallAnswers reads which of an actor's held calls an answer has landed
// for: the one reading of it, shared by the calls listing (ListCalls: a
// call's state) and the views that list a need (SessionNeed.State), so the
// two never disagree.
type CallAnswers struct {
	// Coord reads the actor's inbox and its ledger since the hold
	Coord interface {
		domain.Inbox
		domain.Ledger
	}
	// Clock is the now the inbox is read at; nil reads no inbox (an
	// answer pending there is not seen)
	Clock domain.Clock
}

// Of is the calls of a's record an answer has landed for: one pending in
// its inbox, one a pass recorded (HoldState.Answers), or one the steps
// since the hold decided (domain.DecidedCalls: an answer or a timeout;
// either way the call takes no other answer). It reads the actor's state,
// so a is the actor as the store keeps it. An actor holding no call reads
// nothing from the store.
func (u CallAnswers) Of(ctx context.Context, a domain.Agent) (map[string]bool, error) {
	out := map[string]bool{}
	hs, ok := domain.HeldOf(a.State)
	if !ok {
		return out, nil
	}
	for _, rec := range hs.Answers {
		if ans, ok := domain.IsCallAnswer(rec.Message()); ok {
			out[ans.CallID] = true
		}
	}
	steps, err := domain.StepsSinceHeld(ctx, domain.NewLedgerReader(u.Coord, a.SessionID, a.ID), a.ID, hs)
	if err != nil {
		return nil, err
	}
	for id := range domain.DecidedCalls(steps) {
		out[id] = true
	}
	if u.Clock != nil {
		due, err := u.Coord.PeekDue(ctx, a.ID, u.Clock.Now())
		if err != nil {
			return nil, err
		}
		for _, m := range due {
			if ans, ok := domain.IsCallAnswer(m); ok {
				out[ans.CallID] = true
			}
		}
	}
	return out, nil
}

// State says needs' held calls waiting or answered (CallWaiting,
// CallAnswered), by the agents they are held in (agents as the store keeps
// them): the reading of the calls listing, made once for each agent that
// holds a call a need names. A need that is not a held call keeps no
// state. With no Coord (a node that serves no such read) no need gets one.
func (u CallAnswers) State(ctx context.Context, agents []domain.Agent, needs []SessionNeed) error {
	if u.Coord == nil {
		return nil
	}
	byID := make(map[string]domain.Agent, len(agents))
	for _, a := range agents {
		byID[a.ID] = a
	}
	cache := map[string]map[string]bool{}
	for i := range needs {
		if err := u.Mark(ctx, byID, cache, &needs[i]); err != nil {
			return err
		}
	}
	return nil
}

// Mark is State for one need: n's agent is looked up in byID, and cache
// keeps what Of read for the agents already asked, so an agent holding
// several calls is read once across the needs a caller marks.
func (u CallAnswers) Mark(ctx context.Context, byID map[string]domain.Agent, cache map[string]map[string]bool, n *SessionNeed) error {
	if u.Coord == nil || n.Kind != "held" {
		return nil
	}
	a, ok := byID[n.Agent]
	if !ok {
		return nil
	}
	got, done := cache[a.ID]
	if !done {
		var err error
		if got, err = u.Of(ctx, a); err != nil {
			return err
		}
		cache[a.ID] = got
	}
	n.State = CallWaiting
	if got[n.CallID] {
		n.State = CallAnswered
	}
	return nil
}
