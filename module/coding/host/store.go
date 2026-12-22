package host

import (
	"context"
	"time"
)

// Wait is one held call waiting on a process (process wait): the
// workspace and the process it waits on, the condition, the agent's call
// the answer goes to, and when it times out. ID is the row's key.
type Wait struct {
	ID       string
	Actor    string
	Session  string
	Process  string
	Until    string
	Pattern  string
	Agent    string
	Call     string
	Deadline time.Time
}

// Store keeps the held waits (coding_wait). The coding module's store
// (coding.Store) is one: its memory, SQLite and Postgres implementations
// are held to one contract (module/coding/storetest), and a session's waits
// go with its rows there. Errors are read by their code through the
// envelope, whichever error type a store answers with.
type Store interface {
	// AddWait keeps w; a wait whose id is kept already is unchanged.
	AddWait(ctx context.Context, w Wait) error
	// ListWaits are the workspace actor's waits, oldest first (the order
	// they were added).
	ListWaits(ctx context.Context, actor string) ([]Wait, error)
	// RemoveWaits removes the actor's waits of those ids; an id it does not
	// have is no error.
	RemoveWaits(ctx context.Context, actor string, ids []string) error
	// DueWaits are every wait whose deadline is not after now, of any
	// actor, oldest first.
	DueWaits(ctx context.Context, now time.Time) ([]Wait, error)
	// DeleteActor removes the actor's waits and says how many.
	DeleteActor(ctx context.Context, actor string) (int, error)
}
