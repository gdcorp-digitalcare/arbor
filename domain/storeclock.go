package domain

import (
	"context"
	"time"
)

// StoreClock is the coordination store's own clock: the time the store
// itself reads, as against the time its callers pass in (every store call
// takes `now` from the caller, so a lease's end is written by its holder's
// clock and judged by a claimant's). A node reads it at each renewal and
// reports its own clock against it (docs/wake-path.md §2, W20: two nodes
// never run a turn of one actor at once only while their clocks differ by
// less than LeaseTTL/12).
//
// It is not one of the kernel's eight interfaces and not a method of
// CoordinationStore: a store implements it beside them, and a consumer that
// wants it asks for it by type. A store that cannot answer returns its usual
// unavailable error (a done context included). Memory, SQLite and Postgres
// implement it; the routed store does not, so a routed node compares nothing
// (no production path builds one).
type StoreClock interface {
	StoreNow(ctx context.Context) (time.Time, error)
}
