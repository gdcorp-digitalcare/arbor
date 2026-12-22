package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// CodeClockFixed refuses to advance the clock of a session whose time is
// the world's: a live session on a node not in development mode.
const CodeClockFixed = "conflict.clock_fixed"

// AdvanceSessionClock advances one session's clock (docs/model.md §2.11
// "The session's clock"): an operator's (the route's access, admin:write),
// on a fork or a replay's session, or any session on a node in
// development mode (Dev); a live production session's time is never
// moved (CodeClockFixed). The kernel's Sessions.AdvanceClock does it: the
// session's messages not yet due move earlier by by, so its timers fire
// as its clock passes them.
type AdvanceSessionClock struct {
	Coord domain.Sessions
	Clock domain.Clock
	Dev   bool
}

// Do advances the clock of the caller's session by by.
func (u AdvanceSessionClock) Do(ctx context.Context, c domain.Caller, by time.Duration) (domain.ClockAdvance, error) {
	session, err := callerSession(c)
	if err != nil {
		return domain.ClockAdvance{}, err
	}
	if err := domain.ValidClockAdvance(by); err != nil {
		return domain.ClockAdvance{}, err
	}
	if !u.Dev && session.ForkedFrom == nil && session.Kind != domain.SessionReplay {
		return domain.ClockAdvance{}, domain.Conflict(CodeClockFixed,
			"session "+session.ID+" is live: its clock is the world's; only a fork's, a replay's, or any on a node in development mode moves").WithRetryable(false)
	}
	return u.Coord.AdvanceClock(ctx, session.ID, by, u.Clock.Now())
}
