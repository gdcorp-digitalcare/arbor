package domain

import "time"

// Clock is the only source of time in domain code. Leases, heartbeats,
// debounce windows, and deliver_at timers all read it, which is what lets
// tests drive time without sleeping.
type Clock interface {
	Now() time.Time
}

// IDGen is the only source of new identifiers in domain code.
type IDGen interface {
	NewID() string
}
