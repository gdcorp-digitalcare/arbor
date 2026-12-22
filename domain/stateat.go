package domain

import (
	"context"
	"encoding/json"
)

// An actor's state at a point of its session, read from its steps' NoteState
// notes (StateChangeOf): the state the last step at or before the point
// committed, else the state the first step after it changed from (its
// Before: the state it had at the point, since no step between changed it,
// "" when it had none), else, with no note at all, the state it has now.
// That last is exact, not a fallback: a state changes only by a step that
// writes it (Step.State), and only such a step carries the note (the
// runtime's one commit site), so an actor none of whose steps noted a state
// (an echo, a root that only calls tools) has the state it was born with.
// A fork or a case's replay starts each actor from this, never from the
// state the origin reached later.

// StateAt is an actor's state at a point as its notes tell it: the hash of
// the document, "" when the actor had no state then. Told is false when no
// step of the actor ever noted its state: its state now is its state then.
type StateAt struct {
	SHA256 string
	Told   bool
	// Later says a step after the point noted the state too; when none did,
	// the actor's state now must be the state at the point (Check).
	Later bool
}

// Check holds the rule's one impossible shape: with no note after the
// point, the actor's state now is its state at the point, so a state now
// whose hash differs was written outside a step (internal, naming the actor
// and both hashes).
func (st StateAt) Check(agentID string, now json.RawMessage) error {
	if !st.Told || st.Later {
		return nil
	}
	var have string
	if len(now) > 0 {
		have = StateHash(now)
	}
	if have == st.SHA256 {
		return nil
	}
	return Internal("the state of "+agentID+" is not the state its last step noted: written outside a step", nil).
		WithDetails(Detail{Field: "agent", Message: "the actor", Value: agentID},
			Detail{Field: "noted", Message: "the hash its last step noted", Value: st.SHA256},
			Detail{Field: "now", Message: "the hash of its state now", Value: have})
}

// stateAtWalk is the rule over one actor's notes, fed newest first.
type stateAtWalk struct {
	at        int64
	firstPast *StateChange // the oldest note seen past the point so far
	done      bool
	result    StateAt
}

// see takes one step row of the actor (its position and notes), newest
// first; done once the answer is known.
func (w *stateAtWalk) see(pos int64, notes []Note) {
	if w.done {
		return
	}
	ch, ok := StateChangeOf(notes)
	if !ok {
		return
	}
	if pos <= w.at {
		w.result, w.done = StateAt{SHA256: ch.SHA256, Told: true, Later: w.firstPast != nil}, true
		return
	}
	c := ch
	w.firstPast = &c
}

// end is the answer once the walk has seen every row it will.
func (w *stateAtWalk) end() StateAt {
	if w.done {
		return w.result
	}
	if w.firstPast != nil {
		return StateAt{SHA256: w.firstPast.Before, Told: true, Later: true}
	}
	return StateAt{}
}

// StatesAt is every actor's state at at, from a session's rows in position
// order (an archive's entries): the actors whose steps noted their state,
// by actor id.
func StatesAt(entries []LedgerEntry, at int64) map[string]StateAt {
	walks := map[string]*stateAtWalk{}
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if e.Entry != EntryStep || e.Step == nil {
			continue
		}
		w := walks[e.Step.AgentID]
		if w == nil {
			w = &stateAtWalk{at: at}
			walks[e.Step.AgentID] = w
		}
		w.see(e.Pos, e.Step.Notes)
	}
	out := make(map[string]StateAt, len(walks))
	for id, w := range walks {
		if st := w.end(); st.Told {
			out[id] = st
		}
	}
	return out
}

// stateAtPage is how many entries ActorStateAt reads at a time.
const stateAtPage = 200

// ActorStateAt is agentID's state at at in sessionID, read from its own
// ledger back from its head: the rows past the point and back to the last
// step at or before it that noted its state.
func ActorStateAt(ctx context.Context, r ActorLedgers, sessionID, agentID string, at int64) (StateAt, error) {
	w := &stateAtWalk{at: at}
	var from int64
	for !w.done {
		page, err := r.ActorLedger(ctx, sessionID, agentID, from, stateAtPage, true)
		if err != nil {
			return StateAt{}, err
		}
		for _, e := range page {
			if e.Kind == ActorRecorded && e.Recorded != nil {
				w.see(e.Pos, e.Recorded.Notes)
			}
		}
		if len(page) < stateAtPage {
			break
		}
		if from = page[len(page)-1].Index - 1; from < 1 {
			break
		}
	}
	return w.end(), nil
}

// ErrStateNotKept is the refusal of a fork or an import whose actor's state
// at its point is a document no home holds (a put that failed at its
// commit): the fork never starts that actor from another state.
func ErrStateNotKept(agentID, sha256 string) error {
	return New("not_found.state", "the state of "+agentID+" at the point is not kept ("+sha256+")").
		WithDetails(Detail{Field: "agent", Message: "the actor whose state at the point is not kept", Value: agentID},
			Detail{Field: "sha256", Message: "the hash of its state at the point", Value: sha256})
}

// stateDocAt is an actor's state at a point: nil for "no state"; its state
// now when that is the one (the same hash: a state is its hash's document,
// whatever home kept it, and a step that wrote back the state it had notes
// a hash whose document no put carried, the runtime's keepState); else the
// document doc found for its hash.
func stateDocAt(agentID string, st StateAt, now json.RawMessage, doc func(sha256 string) (json.RawMessage, bool, error)) (json.RawMessage, error) {
	if st.SHA256 == "" {
		return nil, nil
	}
	if len(now) > 0 && StateHash(now) == st.SHA256 {
		return now, nil
	}
	d, ok, err := doc(st.SHA256)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrStateNotKept(agentID, st.SHA256)
	}
	return d, nil
}

// StatesForFork is ForkCmd.States for agents at at: each one whose steps
// noted its state, its document at the point (doc reads one by hash; a
// document no home holds refuses with ErrStateNotKept, an error reading one
// is returned as it is).
func StatesForFork(ctx context.Context, r ActorLedgers, sessionID string, agents []Agent, at int64, doc func(sha256 string) (json.RawMessage, bool, error)) (map[string]json.RawMessage, error) {
	out := map[string]json.RawMessage{}
	for _, a := range agents {
		st, err := ActorStateAt(ctx, r, sessionID, a.ID, at)
		if err != nil {
			return nil, err
		}
		if !st.Told {
			continue
		}
		if err := st.Check(a.ID, a.State); err != nil {
			return nil, err
		}
		d, err := stateDocAt(a.ID, st, a.State, doc)
		if err != nil {
			return nil, err
		}
		out[a.ID] = d
	}
	return out, nil
}
