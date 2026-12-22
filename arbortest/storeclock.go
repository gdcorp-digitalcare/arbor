package arbortest

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// followClock is a domain.StoreClock that reads the node's injected clock:
// the harness's default (WithRealStoreClock opts out), so a node whose test
// moves its clock measures no skew against a database that keeps the wall
// time. A done context is refused unavailable, as every store's is.
type followClock struct{ c domain.Clock }

func (f followClock) StoreNow(ctx context.Context) (time.Time, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, domain.Unavailable("the store clock: the caller's context is done", err)
	}
	return f.c.Now(), nil
}
