package runtime

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// outageBook keeps, for each of the node's periodic store calls (the poll's
// ClaimDue, the renewal, the sweep, the sweeper's backlog read), whether the
// store is unavailable to it: an outage is logged once when it begins and
// once when the call next succeeds, not a line a tick. It changes only what
// is logged: every call is still made when it was, and a failure that is not
// unavailable is logged every time by its caller. The zero value is ready.
type outageBook struct {
	mu sync.Mutex
	by map[string]*outage
}

type outage struct {
	since  time.Time
	failed int
}

// observeCall records the answer of one call of kind (the call's name in its
// log line) and says whether the caller logs its own failure line: true for
// no error (nothing to log) and for an error that is not unavailable, false
// for an unavailable one, which observeCall has logged itself when it began an
// outage and counts silently while it goes on. A success after an outage
// logs the recovery.
func (n *Node) observeCall(ctx context.Context, kind string, err error) (logFailure bool) {
	now := n.d.Clock.Now()
	b := &n.outages
	b.mu.Lock()
	cur := b.by[kind]
	switch {
	case err == nil:
		if cur != nil {
			delete(b.by, kind)
		}
		b.mu.Unlock()
		if cur != nil {
			n.d.Logger.InfoContext(ctx, kind+": the store answers again",
				slog.Int("failed", cur.failed), slog.Duration("unavailable_for", now.Sub(cur.since)))
		}
		return true
	case !domain.HasCode(err, domain.CodeUnavailable):
		b.mu.Unlock()
		return true
	case cur != nil:
		cur.failed++
		b.mu.Unlock()
		return false
	}
	if b.by == nil {
		b.by = map[string]*outage{}
	}
	b.by[kind] = &outage{since: now, failed: 1}
	b.mu.Unlock()
	n.d.Logger.WarnContext(ctx, kind+" failed: the store is unavailable; further failures of this call are not logged until it answers",
		slog.Any("error", err))
	return false
}
