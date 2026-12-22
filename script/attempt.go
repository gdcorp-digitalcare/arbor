package script

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// A tool handler's effects on a retried call (docs/2026-10-04-design-agent.md "Retry
// on a tool"): a handler stages what it sends, spawns, labels and sets on
// the step's effects, beside the other handlers and hooks of the step,
// not on its call's handle. When the loop drops a failed attempt it tries
// again, it says so on the attempt's handle (domain.DroppableCall), and
// what the handler staged in that attempt is taken back out, so a retried
// tool that sent before it failed sends once. Each effect is undone by
// what it added or changed, never by restoring the effects whole: the
// calls of one response run their handlers at once, and another call's
// effects stay.

// fxMark is what a call's effect may change, as it stood before the effect.
type fxMark struct {
	sends, subscriptions, notes int
	withdraw, unsent            int
	labels                      map[string]string
	state                       json.RawMessage
	shown                       map[string]json.RawMessage
	inbox                       *domain.InboxState
	inboxStaged                 bool
	inboxBy                     string
	closing                     bool
}

func (e *effects) mark() fxMark {
	return fxMark{sends: len(e.sends), subscriptions: len(e.subscriptions), notes: len(e.notes), withdraw: len(e.withdraw), unsent: len(e.unsent),
		labels: maps.Clone(e.labels), state: e.state, shown: maps.Clone(e.shown),
		inbox: e.inbox, inboxStaged: e.inboxStaged, inboxBy: e.inboxBy, closing: e.closing}
}

// undoSince is the undo of what changed since m: what was added is taken
// out, and what was changed is put back unless something else changed it
// since.
func (e *effects) undoSince(m fxMark) func() {
	sends := slices.Clone(e.sends[m.sends:])
	withdrawn := slices.Clone(e.withdraw[m.withdraw:])
	unsent := slices.Clone(e.unsent[m.unsent:])
	subscriptions := slices.Clone(e.subscriptions[m.subscriptions:])
	notes := slices.Clone(e.notes[m.notes:])
	labels := map[string]string{}
	for k, v := range e.labels {
		if old, ok := m.labels[k]; !ok || old != v {
			labels[k] = v
		}
	}
	shown := map[string]json.RawMessage{}
	for k, v := range e.shown {
		if old, ok := m.shown[k]; !ok || !bytes.Equal(old, v) || (old == nil) != (v == nil) {
			shown[k] = v
		}
	}
	state, closing := e.state, e.closing
	inbox, inboxStaged, inboxBy := e.inbox, e.inboxStaged, e.inboxBy
	return func() {
		for _, s := range sends {
			e.sends = removeOne(e.sends, s)
		}
		for _, id := range withdrawn {
			e.withdraw = removeOne(e.withdraw, id)
		}
		for _, s := range unsent {
			e.unsent = removeOne(e.unsent, s)
			e.sends = append(e.sends, s)
		}
		for _, b := range subscriptions {
			e.subscriptions = removeOne(e.subscriptions, b)
		}
		for _, n := range notes {
			e.notes = removeOne(e.notes, n)
		}
		for k, v := range labels {
			if cur, ok := e.labels[k]; !ok || cur != v {
				continue
			}
			if old, ok := m.labels[k]; ok {
				e.labels[k] = old
			} else {
				delete(e.labels, k)
			}
		}
		for k, v := range shown {
			if cur, ok := e.shown[k]; !ok || !bytes.Equal(cur, v) || (cur == nil) != (v == nil) {
				continue
			}
			if old, ok := m.shown[k]; ok {
				e.shown[k] = old
			} else {
				delete(e.shown, k)
			}
		}
		if !bytes.Equal(state, m.state) && bytes.Equal(e.state, state) {
			e.state = m.state
		}
		if (inbox != m.inbox || inboxStaged != m.inboxStaged || inboxBy != m.inboxBy) && e.inbox == inbox && e.inboxBy == inboxBy {
			e.inbox, e.inboxStaged, e.inboxBy = m.inbox, m.inboxStaged, m.inboxBy
		}
		if closing && !m.closing {
			e.closing = false
		}
	}
}

// removeOne is s without its last element equal to v.
func removeOne[T any](s []T, v T) []T {
	for i := len(s) - 1; i >= 0; i-- {
		if reflect.DeepEqual(s[i], v) {
			return slices.Delete(s, i, i+1)
		}
	}
	return s
}

// staged runs f, an effect of the call scope's handler, on e and keeps its
// undo on the scope; outside a call, f alone.
func (e *effects) staged(scope *callScope, f func() error) error {
	if scope == nil {
		return f()
	}
	m := e.mark()
	err := f()
	scope.take(e, m)
	// a refused effect may have staged part of itself (a send to a group
	// refused at its second member): its undo is kept as well
	scope.undo = append(scope.undo, e.undoSince(m))
	return err
}

// dropped undoes, newest first, what the scope's handler staged: the loop
// dropped its attempt. Called with the activation's lock held.
func (s *callScope) dropped() {
	for i := len(s.undo) - 1; i >= 0; i-- {
		s.undo[i]()
	}
	s.undo = nil
	for _, sd := range s.sent {
		s.fx.handed = removeOne(s.fx.handed, sd)
	}
	s.sent = nil
}

// A script tool's sends ride its call's checkpoint (domain.SendingCall):
// what the handler sends to another actor (a message, a spawn, a close)
// or emits outside for a participant is taken out of the step's effects
// as it is staged and handed to the call's handle when the handler
// returns, so it commits with the call's result, as a platform tool's
// does, not with the turn's final step. A reply, a report, an outcome,
// the session's end and what the actor sends itself stay with the step,
// which reads them (reported, the reply's journal, terminateSelf). Until
// the step resets, the handed sends are still the step's for what reads
// them (a spawn's address, a child's close: allSends).

// take moves what f staged since m that rides the call (handed) from the
// step's sends into the scope, when the call's handle takes sends.
func (s *callScope) take(e *effects, m fxMark) {
	if _, ok := s.call.(domain.SendingCall); !ok || len(e.sends) <= m.sends {
		return
	}
	self := domain.Address(e.a.tc.Agent.ID)
	kept := e.sends[:m.sends:m.sends]
	for _, sd := range e.sends[m.sends:] {
		if !handed(sd, self) {
			kept = append(kept, sd)
			continue
		}
		s.fx = e
		s.sent = append(s.sent, sd)
		e.handed = append(e.handed, sd)
	}
	e.sends = kept
}

// handed says sd rides the call that staged it (take).
func handed(sd domain.Send, self domain.Address) bool {
	switch {
	case sd.To.IsOutside():
		return sd.Type != "reply" && sd.Type != domain.KindOutcome && sd.Type != string(domain.KindChildReport)
	case sd.To == domain.ToNoOne, sd.To == domain.AddressEndSession, sd.To == self:
		return false
	}
	return true
}

// hand gives the call's handle what the scope took (take): it commits
// with the call's result. Called with the activation's lock held, once,
// when the handler returns.
func (s *callScope) hand() {
	sc, ok := s.call.(domain.SendingCall)
	if !ok {
		return
	}
	for _, sd := range s.sent {
		sc.StageSend(sd)
	}
	s.sent = nil
}

// allSends is the step's sends with those its calls handed to their
// handles: what a later effect of the step reads (a spawn's address, a
// child already closed).
func (e *effects) allSends() []domain.Send {
	if len(e.handed) == 0 {
		return e.sends
	}
	return append(slices.Clone(e.sends), e.handed...)
}
