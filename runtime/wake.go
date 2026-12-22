package runtime

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// turnVia is the route that started a turn: the one dimension of the wake
// histogram (telemetry.MetricRuntimeWakeTime). It is handed down as an
// argument, from the call sites that start a turn to runTurn, and kept
// nowhere.
type turnVia string

const (
	viaNotice turnVia = "notice" // a work notice's claim (onNotice, claimOne)
	viaPoll   turnVia = "poll"   // the poll's claim, a lapsed lease's re-claim included
	// a resident's own read (nextTurn), in two: its first read after a turn
	// found work (state A, docs/wake-path.md: no waiting), or it waited in its
	// idle hold (I) for the retry timer or a wake and then read, as one
	// that was asking and was told again does
	viaResidentAsking turnVia = "resident_asking"
	viaResidentWoken  turnVia = "resident_woken"
)

// recordWake records the wait of a turn that has begun: from the later of
// the earliest due instant among the messages step 1 consumes and the end of
// the actor's previous turn (Agent.LastTurnAt; none for a first turn), to
// start. A negative wait (a poster's clock ahead) is recorded as zero. Not
// recorded: a resumed turn, a session whose clock was advanced, a turn with
// nothing to consume. batch is the claim's due messages after the boot's
// narrowing; an unpark turn measures the unpark alone.
func (n *Node) recordWake(ctx context.Context, via turnVia, c domain.Claim, ses domain.Session, batch []domain.Message, start time.Time) {
	if len(c.Resume) > 0 || ses.ClockOffset != 0 {
		return
	}
	if c.Agent.Status == domain.AgentParked && hasKind(batch, domain.KindUnpark) && !hasKind(batch, domain.KindTerminate) {
		batch = onlyKind(batch, domain.KindUnpark)
	}
	if len(batch) == 0 {
		return
	}
	from := batch[0].DeliverAt
	for _, m := range batch[1:] {
		if m.DeliverAt.Before(from) {
			from = m.DeliverAt
		}
	}
	if l := c.Agent.LastTurnAt; l != nil && l.After(from) {
		from = *l
	}
	n.d.Metrics.Woke(ctx, string(via), start.Sub(from))
}
