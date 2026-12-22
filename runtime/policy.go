package runtime

import (
	"time"

	"github.com/loaapp/arbor/domain"
)

// WakePolicy decides when a notice becomes a claim. Linger is how long to
// wait after a notice before claiming (debounce); ShouldClaim is evaluated
// against the due inbox once the linger has elapsed, against the mid-turn
// merge before each later step, and against what ClaimDue handed the poll
// (a declined poll claim is held, see Node.hold). inbox is every
// unprocessed message of the actor, due or future-dated (the node's one
// read of it; nil when the caller could not read it): what a pending join
// waits on is read off it (domain.JoinedChildren).
type WakePolicy interface {
	Linger(agent domain.Agent, cfg domain.WakeConfig, due []domain.Message) time.Duration
	ShouldClaim(agent domain.Agent, cfg domain.WakeConfig, due, inbox []domain.Message, now time.Time) bool
}

// DefaultPolicy debounces by turn count and claims whenever anything is
// due, subject to the config's predicates (On: which kinds wake; Batch:
// fan-in by count or age). It reads the inbox and the actor's row, never the
// actor's state (docs/2026-10-04-design-agent.md decision 1): waiting for several
// things (every joined child's report, every held call's answer) is the
// behavior's, which passes a batch that does not meet what it waits for. A
// boot, a terminate, or the actor's own timer wake claims whatever the
// predicates say; so does a held call's answer or timeout wake, at once
// (no linger: the turn ended to wait for it). A parked actor (status
// parked, domain.ParkHolds) is claimed by nothing but a terminate or an
// unpark. A client_event whose subtype the wake config lists as Immediate
// passes the On and Batch predicates on its own, and so does a report or
// an event from a child a pending join waits on (domain.WakesJoin, the
// children named by the join's deadline wake still in the inbox: the turn
// ended to wait for it, as for a held call's answer; field report
// 2026-10-28, finding 11). A pending retry wake holds
// the actor too, but that is read off the inbox, which the policy is not
// handed: the node applies it (domain.RetryHolds, peekBatch).
type DefaultPolicy struct{}

// Linger returns DebounceInitial while the agent has completed at most
// DebounceAfterTurns turns and the due batch holds someone waiting on a
// reply (a user message, or the boot: wantsFastReply), and Debounce
// otherwise. Fast first replies, batched later ones; events alone (a
// participant joining, a client event, a report) never take the fast path,
// so a burst of them arriving together is one turn (found by the live RPG
// evening, tasks 29a: two joins 22 ms apart after the boot were two turns
// and the same narration twice). A batch that answers a held call (its
// answer or its timeout wake) lingers not at all: the turn that held it
// ended to wait for exactly this. A closing actor lingers not at all
// either: the kernel's terminate made it closing in its own write, and its
// inbox takes nothing more (an insert to it is refused), so a debounce
// would only delay its close. A running actor's own terminate (a send to
// itself leaves it running) keeps the debounce.
func (DefaultPolicy) Linger(a domain.Agent, cfg domain.WakeConfig, due []domain.Message) time.Duration {
	if answersHeld(due) || a.Status == domain.AgentClosing {
		return 0
	}
	if a.TurnCount <= cfg.DebounceAfterTurns && wantsFastReply(due) {
		return cfg.DebounceInitial.D()
	}
	return cfg.Debounce.D()
}

// answersHeld reports whether the batch holds a held call's answer or its
// timeout wake (domain.IsHeldCallMessage: read off the message).
func answersHeld(due []domain.Message) bool {
	for _, m := range due {
		if domain.IsHeldCallMessage(m) {
			return true
		}
	}
	return false
}

// wantsFastReply reports whether the batch holds a message someone waits
// on a reply to: a user message or the boot.
func wantsFastReply(due []domain.Message) bool {
	for _, m := range due {
		if m.Kind == domain.KindUserMsg || m.Kind == domain.KindBoot {
			return true
		}
	}
	return false
}

// ShouldClaim claims iff at least one message is due, the agent is not
// parked (or a terminate or an unpark is due), and the config's predicates
// pass.
func (DefaultPolicy) ShouldClaim(a domain.Agent, cfg domain.WakeConfig, due, inbox []domain.Message, now time.Time) bool {
	if len(due) == 0 {
		return false
	}
	// A parked agent is not claimable: only a terminate claims it, to close
	// (domain.ParkHolds, model.md §7.2).
	if domain.ParkHolds(a, due) {
		return false
	}
	return predicatesPass(cfg, due, domain.JoinedChildren(inbox), now)
}

// predicatesPass applies On and Batch. A message that always wakes (boot,
// terminate, the agent's own timer, a held call's answer, a report or event
// from a child a pending join waits on) passes both on its own.
func predicatesPass(cfg domain.WakeConfig, due []domain.Message, joined map[string]bool, now time.Time) bool {
	for _, m := range due {
		if domain.AlwaysWakes(m) || cfg.WakesImmediately(m) || domain.IsHeldCallMessage(m) || domain.WakesJoin(m, joined) {
			return true
		}
	}
	if !onPasses(cfg, due) {
		return false
	}
	if b := cfg.Batch; b != nil && (b.Count > 0 || b.Within > 0) {
		if b.Count > 0 && len(due) >= b.Count {
			return true
		}
		if b.Within > 0 {
			oldest := due[0].DeliverAt
			for _, m := range due[1:] {
				if m.DeliverAt.Before(oldest) {
					oldest = m.DeliverAt
				}
			}
			return !now.Before(oldest.Add(b.Within.D()))
		}
		return false
	}
	return true
}

// onPasses applies On: with no On every kind wakes; otherwise some due
// message must be of a listed kind (domain.WakeKindMatches).
func onPasses(cfg domain.WakeConfig, due []domain.Message) bool {
	if len(cfg.On) == 0 {
		return true
	}
	for _, m := range due {
		for _, k := range cfg.On {
			if domain.WakeKindMatches(m, k) {
				return true
			}
		}
	}
	return false
}

// BatchDeadline is when a held batch would pass on age alone: the oldest
// due message plus Within, or zero when no batch age applies (no Within,
// nothing due, or nothing of a kind On lists, which no age would wake).
func BatchDeadline(cfg domain.WakeConfig, due []domain.Message) time.Time {
	if cfg.Batch == nil || cfg.Batch.Within <= 0 || len(due) == 0 || !onPasses(cfg, due) {
		return time.Time{}
	}
	oldest := due[0].DeliverAt
	for _, m := range due[1:] {
		if m.DeliverAt.Before(oldest) {
			oldest = m.DeliverAt
		}
	}
	return oldest.Add(cfg.Batch.Within.D())
}
