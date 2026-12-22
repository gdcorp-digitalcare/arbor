package outbound

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Cursor is one ingress's delivery of one session's stream: where it is in the
// root's stream and how its latest attempts went. The module's own
// row (outbound_cursor), never the kernel's.
type Cursor struct {
	Session string
	Ingress string // the ingress's name (domain.OutboundPin.Ingress)
	App     string
	Agent   string // the exposed root it follows, by name
	Actor   string // the root's actor id: the stream is domain.OutboxStreamKey(Session, Actor)
	// Target is the target as the session pinned it, references kept; a
	// run-time target's as its registrar gave it, every value a literal.
	Target domain.OutboundTarget
	// Runtime says an edge registered the target while the session runs
	// (a client's webhook for one actor's stream, Module.AddTarget), never
	// pinned at the open: its values are literals the module never resolves
	// as references, and it ends at the entry its formatter calls final.
	Runtime bool
	// Format names the formatter the root hands the module
	// (Deps.Formats) that makes an entry's request body; "" is the
	// module's own Body.
	Format string
	// Position is the stream position delivered through: every entry at or
	// below it was delivered, dead-lettered, or not one the target wants.
	Position int64
	// Attempts are the failed attempts on the entry after Position (0 when
	// the last one went through); LastError the latest failure's.
	Attempts      int
	LastError     string
	LastAttemptAt time.Time
	// NextAt is when the next attempt may go (the backoff after a failure);
	// zero: now.
	NextAt time.Time
	// Delivered and DeadLetters count the entries delivered and the ones
	// given up on (a 4xx other than 429).
	Delivered   int64
	DeadLetters int64
	// Closing is set when the session closed: the module delivers what is
	// left, then marks the cursor Done.
	Closing bool
	Done    bool
	// Owner is the node delivering it, until LeaseUntil: another node takes
	// it over only after the lease ran out (Claim).
	Owner      string
	LeaseUntil time.Time
	CreatedAt  time.Time
	UpdatedAt  time.Time
}

// Attempt is one failed attempt to deliver an entry (outbound_attempt): a
// retry, or the dead letter that gave up on it.
type Attempt struct {
	Session string
	Ingress string
	Pos     int64
	At      time.Time
	// Status is the receiver's HTTP status; 0 when none came (the network,
	// the guard, a credential that did not resolve).
	Status int
	Error  string
	Dead   bool
}

// CursorQuery narrows Cursors: one session's (Session set, done ones
// included), or every cursor not done (Session "").
type CursorQuery struct {
	Session string
}

// Store is the outbound module's storage: a memory, a SQLite and a
// Postgres implementation, held to one contract (storetest).
type Store interface {
	// Open records c unless the session already has a cursor for its
	// ingress: an existing one is kept as it is (opening is idempotent).
	Open(ctx context.Context, c Cursor) error
	// Cursors lists cursors by (session, ingress).
	Cursors(ctx context.Context, q CursorQuery) ([]Cursor, error)
	// Claim makes node the cursor's owner until until, when it owns it
	// already, nobody does, or the owner's lease ran out by now; it says
	// whether node owns it now. A cursor that does not exist is
	// not_found.outbound_cursor.
	Claim(ctx context.Context, session, ingress, node string, until, now time.Time) (bool, error)
	// Advance moves the cursor to pos, the entries up to it handled:
	// attempts, the last error and the backoff cleared, Delivered up by
	// delivered (0 for entries the target does not want). A pos at or
	// below the position changes nothing (a delivery made again).
	Advance(ctx context.Context, session, ingress string, pos int64, delivered int64, at time.Time) error
	// Fail records a failed attempt: a row in the log, and on the cursor
	// the attempts up by one, the error, LastAttemptAt and NextAt; with
	// a.Dead the cursor moves past the entry (position a.Pos, attempts
	// cleared, DeadLetters up by one). An attempt at or below the
	// position is logged and changes the cursor nothing.
	Fail(ctx context.Context, a Attempt, next time.Time) error
	// Close marks the session's cursors closing.
	Close(ctx context.Context, session string, at time.Time) error
	// Finish marks one cursor done (closing, and nothing left).
	Finish(ctx context.Context, session, ingress string, at time.Time) error
	// Attempts is the session's log, oldest first, the last limit of it
	// (0: all).
	Attempts(ctx context.Context, session string, limit int) ([]Attempt, error)
	// Remove deletes one cursor and its log, and says whether there was one.
	Remove(ctx context.Context, session, ingress string) (bool, error)
	// DeleteSession removes the session's cursors and log.
	DeleteSession(ctx context.Context, session string) error
	// SessionsAfter is the distinct sessions that hold a cursor, in session
	// order, at most limit of those after the session after ("" starts):
	// the consistency checker's sweep, read from the primary key.
	SessionsAfter(ctx context.Context, after string, limit int) ([]string, error)
	// DeadLetters is the dead attempts at or after since (zero: every
	// one) across sessions, grouped by their cursor's app and the
	// ingress, by app then ingress: how many, across how many sessions,
	// the first and the last, the last one's error and status.
	DeadLetters(ctx context.Context, since time.Time) ([]DeadLetterGroup, error)
}

// DeadLetterGroup is the dead letters to one app's ingress (Store.DeadLetters).
type DeadLetterGroup struct {
	App        string
	Ingress    string
	Count      int64
	Sessions   int64
	FirstAt    time.Time
	LastAt     time.Time
	LastError  string
	LastStatus int
}

// CodeCursorNotFound is a cursor the store does not have.
const CodeCursorNotFound = "not_found.outbound_cursor"

// CursorNotFound is the error for (session, ingress).
func CursorNotFound(session, ingress string) error {
	return domain.New(CodeCursorNotFound, "no outbound cursor for ingress "+ingress+" of session "+session)
}
