package stress

import (
	"fmt"
	"sort"

	"github.com/loaapp/arbor/domain"
)

// The invariants of held calls (held.go). A held call is state and two
// sends committed by one step, and what settles it a message: so what a
// store can get wrong is the atomicity of the hold, the withdrawal that
// settles it, and what a close does with the messages that would answer it.

// pagedLedger says v's ledger read stopped at a page (a store pages the
// unlimited read at a thousand rows): an invariant that pairs a row with a
// later one leaves such a session out.
func pagedLedger(v *SessionView) bool { return len(v.Ledger) >= 1000 }

// callMessage reads the held-call message a ledger row is: an answer or a
// timeout wake, and the call it settles.
func callMessage(e domain.LedgerEntry) (callID string, answer, ok bool) {
	m := domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload}
	if a, ok := domain.IsCallAnswer(m); ok {
		return a.CallID, true, true
	}
	if id, ok := domain.IsCallTimeout(m); ok {
		return id, false, true
	}
	return "", false, false
}

// settledSeqs are the messages consumed or withdrawn: the ones no step
// will take.
func settledSeqs(v *SessionView) map[int64]bool {
	out := map[int64]bool{}
	for _, e := range v.Ledger {
		if e.Entry == "processed" || e.Entry == domain.EntryWithdrawn {
			out[e.Seq] = true
		}
	}
	return out
}

// a call an open actor holds has its timeout pending, and a call it does
// not hold has none: the step that held the call committed the record and
// the timer together (a store that kept one and lost the other leaves a
// call nobody times out, or a timeout that reaches an actor with nothing
// held), and the step that settled it took the answer, cleared the record
// and withdrew the timer in one commit (a store that dropped the
// withdrawal delivers the timeout stale).
func heldCallsKeepTheirTimers(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		// a fork carries its origin's state as it is now (the harness's fork
		// command names no states), beside the messages as they were at its
		// point: the record and the timers of a fork need not agree
		if pagedLedger(v) || v.Session.ForkedFrom != nil {
			continue
		}
		settled := settledSeqs(v)
		pending := map[string]map[string]int{} // actor -> call -> unsettled timeout wakes
		for _, e := range v.Ledger {
			if e.Entry != "message" || settled[e.Seq] {
				continue
			}
			if id, answer, ok := callMessage(e); ok && !answer {
				if pending[e.ToAgent] == nil {
					pending[e.ToAgent] = map[string]int{}
				}
				pending[e.ToAgent][id]++
			}
		}
		for _, a := range v.Agents {
			if a.Status == domain.AgentClosed {
				continue
			}
			held, _ := domain.HeldOf(a.State)
			for _, c := range held.Calls {
				switch n := pending[a.ID][c.CallID]; {
				case n == 0:
					out = append(out, fmt.Sprintf("%s: %s holds call %s and its timeout is not pending: the step that held it committed the record without the timer, or the timer was taken without the record cleared",
						v.Session.ID, a.ID, c.CallID))
				case n > 1:
					out = append(out, fmt.Sprintf("%s: %s holds call %s and %d timeouts for it are pending", v.Session.ID, a.ID, c.CallID, n))
				}
			}
			var stale []string
			for id := range pending[a.ID] {
				if _, ok := held.Find(id); !ok {
					stale = append(stale, id)
				}
			}
			sort.Strings(stale)
			for _, id := range stale {
				out = append(out, fmt.Sprintf("%s: %s does not hold call %s, yet its timeout is still pending: the step that settled it did not withdraw it", v.Session.ID, a.ID, id))
			}
		}
	}
	return out
}

// a closed actor takes no answer and no timeout: a message that would
// settle a call is not stored for it once it is closed (the insert is
// refused, a send to it bounced), and what was unread at its close was
// consumed by the close, so none is due for it, however the close came (a
// kill included). The close's consumption writes no ledger row of its own
// (it is no step's), so what was left unread shows only as a message the
// store still hands out as due.
func noCallMessageAfterAClose(s *Snapshot, _ Facts) []string {
	var out []string
	for _, v := range views(s) {
		if pagedLedger(v) {
			continue
		}
		agents := agentsByID(v)
		for _, e := range v.Ledger {
			if e.Entry != "message" {
				continue
			}
			id, answer, ok := callMessage(e)
			a := agents[e.ToAgent]
			if !ok || a == nil || a.Status != domain.AgentClosed {
				continue
			}
			if a.ClosedPos > 0 && e.Pos > a.ClosedPos {
				out = append(out, fmt.Sprintf("%s: %s closed at %d, and a call's %s (call %s) was stored for it at %d", v.Session.ID, a.ID, a.ClosedPos, callWhat(answer), id, e.Pos))
			}
		}
		for _, a := range v.Agents {
			if a.Status != domain.AgentClosed {
				continue
			}
			for _, m := range v.Due[a.ID] {
				if id, answer, ok := callMessage(domain.LedgerEntry{Kind: string(m.Kind), Payload: m.Payload}); ok {
					out = append(out, fmt.Sprintf("%s: %s is closed with the %s of call %s (message %d) due and unread: its close did not consume it", v.Session.ID, a.ID, callWhat(answer), id, m.Seq))
				}
			}
		}
	}
	return out
}

func callWhat(answer bool) string {
	if answer {
		return "answer"
	}
	return "timeout"
}
