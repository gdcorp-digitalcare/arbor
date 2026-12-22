package stress

import (
	"bytes"
	"slices"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Held calls, at the kernel's level (docs/model.md, the loop's held.go): a
// held call is not a store concept. The loop holds one by committing a
// step whose state carries the record (domain.WithHeld, domain.HoldState),
// whose sends carry a call_waiting entry to the outside and a timer to the
// actor itself for the call's timeout (a wake due at the call's expiry, its
// id kept in the record); the answer is a client event (call_answer)
// inserted for the actor; the turn that takes the answer or the timeout
// clears the record, withdraws the timer it did not take and tells the
// outside the call is settled (call_settled). The harness models exactly
// that, with the ordinary operations: its steps (gen.go, held_gen.go) and
// its posts, and the situations below counted off the model's state.

// coverHeld counts what a commit did to a's held calls: before is the
// record the commit found, consumed the messages it took.
func (m *Model) coverHeld(a *domain.Agent, before domain.HoldState, consumed []int64) {
	after, _ := domain.HeldOf(a.State)
	for _, c := range after.Calls {
		if _, ok := before.Find(c.CallID); !ok {
			m.cover.saw(SitCallHeld)
		}
	}
	for _, c := range before.Calls {
		if _, still := after.Find(c.CallID); still {
			continue
		}
		for _, seq := range consumed {
			x := m.message(seq)
			if x == nil || !domain.ResolvesCall(c.CallID, *x) {
				continue
			}
			if _, ok := domain.IsCallAnswer(*x); ok {
				m.cover.saw(SitHeldCallAnswered)
			} else {
				m.cover.saw(SitHeldCallTimesOut)
			}
			break
		}
	}
}

// coverAnswerAfterKill counts msg, refused for the closed actor to, when it
// answers a call the actor held when a kill closed it.
func (m *Model) coverAnswerAfterKill(to *domain.Agent, msg domain.Message) {
	if !m.killedHolding[to.ID] {
		return
	}
	a, ok := domain.IsCallAnswer(msg)
	if !ok {
		return
	}
	if h, _ := domain.HeldOf(to.State); len(h.Calls) > 0 {
		if _, held := h.Find(a.CallID); held {
			m.cover.saw(SitAnswerAfterKill)
		}
	}
}

// holdCall makes st the step that holds call callID for a, as the loop's
// does (loop/held.go): the record in a's state (beside what the step
// otherwise sets), the call_waiting entry for the outside, and a timer to a
// itself, message wakeID due at expires, for the call's timeout. The step
// ends the turn: a held call waits between steps.
func holdCall(st *domain.Step, a *domain.Agent, callID, wakeID string, now, expires time.Time) {
	call := domain.HeldCall{CallID: callID, Tool: "ask", Reason: domain.HoldClient, Arguments: raw(`{"q":1}`),
		RequestedAt: now, ExpiresAt: expires, Wake: wakeID}
	record := domain.HoldState{Calls: []domain.HeldCall{call}}
	base := st.State
	if base == nil {
		base = a.State
	}
	st.State = domain.WithHeld(base, &record)
	st.Send = append(st.Send,
		domain.Send{To: domain.Address(a.ID), Type: string(domain.KindWake), ID: wakeID, At: expires,
			Body: raw(`{"kind":"%s","call_id":"%s","text":"nobody answered ask in time"}`, domain.WakeCallTimeout, callID)},
		domain.Send{To: domain.ToOutside, Type: domain.OutboxCallWaiting,
			Body: raw(`{"call_id":"%s","tool":"ask","reason":"client","agent_id":"%s"}`, callID, a.ID)})
	st.Done = true
}

// settleHeld makes st, a step of a that takes consumed, the step that
// settles what they answer: for each held call one of them answers or
// times out, the record is cleared (the rest of a's state as st sets it),
// the call's timer is withdrawn unless the step took it, and the outside
// is told the call is settled. A held call none of them settles stays in
// the state a step that sets one writes. A step that closes its actor
// leaves the outside and the timers to the close. Applying it twice to
// the same step changes nothing more.
func settleHeld(st *domain.Step, a *domain.Agent, consumed []domain.Message) {
	held, ok := domain.HeldOf(a.State)
	if !ok {
		return
	}
	var rest domain.HoldState
	var settled []domain.HeldCall
	for _, c := range held.Calls {
		answered := slices.ContainsFunc(consumed, func(m domain.Message) bool { return domain.ResolvesCall(c.CallID, m) })
		if answered {
			settled = append(settled, c)
		} else {
			rest.Calls = append(rest.Calls, c)
		}
	}
	if len(settled) == 0 && st.State == nil {
		return
	}
	base := st.State
	if base == nil {
		base = a.State
	}
	if len(rest.Calls) == 0 {
		st.State = domain.WithHeld(base, nil)
	} else {
		st.State = domain.WithHeld(base, &rest)
	}
	if st.Status == domain.AgentClosed {
		return
	}
	for _, c := range settled {
		if c.Wake != "" && !slices.ContainsFunc(consumed, func(m domain.Message) bool { return m.ID == c.Wake }) && !slices.Contains(st.Withdraw, c.Wake) {
			st.Withdraw = append(st.Withdraw, c.Wake)
		}
		if !slices.ContainsFunc(st.Send, func(s domain.Send) bool {
			return s.Type == domain.OutboxCallSettled && bytes.Contains(s.Body, []byte(`"`+c.CallID+`"`))
		}) {
			st.Send = append(st.Send, domain.Send{To: domain.ToOutside, Type: domain.OutboxCallSettled,
				Body: raw(`{"call_id":"%s","tool":"ask","reason":"client","agent_id":"%s","settled":"%s"}`, c.CallID, a.ID, domain.CallSettledAnswered)})
		}
	}
}

// answerMessage is the client event that answers call callID of a, posted
// from outside.
func answerMessage(id string, a *domain.Agent, callID string, at time.Time) domain.Message {
	return domain.Message{ID: id, SessionID: a.SessionID, ToAgent: a.ID, Kind: domain.KindClientEvent,
		Payload:   raw(`{"subtype":"%s","call_id":"%s","kind":"%s","result":{"ok":1}}`, domain.ClientEventCallAnswer, callID, domain.AnswerResult),
		DeliverAt: at, CreatedAt: at, TraceContext: "00-t-s-01"}
}
