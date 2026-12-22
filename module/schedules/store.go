package schedules

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Run is one schedule's state on the node's database (schedules_run): the
// tick it is due at next, computed from the spec it was armed with, how
// the latest firing went, and the lease of the node firing a tick. The
// module's own row, never the kernel's.
type Run struct {
	App  string
	Name string
	// Spec is the spec NextAt was computed from, as ScheduleSpec.String
	// writes it; "" once the schedule was disarmed (no spec, or no longer
	// declared), when NextAt is zero.
	Spec string
	// NextAt is the tick due next: the time the spec names, never the
	// time a firing is made (a missed tick is made late, once).
	NextAt time.Time
	// Attempts are the failed attempts at the tick NextAt names, RetryAt
	// when the next one is due (zero: none pending, the tick is due at
	// NextAt).
	Attempts int
	RetryAt  time.Time
	// The latest firing: the tick it was for, when it was made, its
	// outcome (domain.ScheduleFired, …Skipped, …Failed), the session it
	// reached or opened (or the running one a skip deferred to), its error.
	LastTick    time.Time
	LastAt      time.Time
	LastOutcome string
	LastSession string
	LastError   string
	// Owner is the node firing NextAt's tick, until LeaseUntil: another
	// node takes the tick only after the lease ran out (Claim).
	Owner      string
	LeaseUntil time.Time
	// PausedReason is why the module itself holds the schedule paused
	// ("" when it does not): the environment's own pause (schedule.<name>.
	// paused) is the settings', never here. A paused run fires and leases
	// nothing; only Resume clears it, whatever else changes the run.
	PausedReason string
	CreatedAt    time.Time
	UpdatedAt    time.Time
}

// PausedPartitionErased is the PausedReason of a schedule paused because
// the partition it fires into was erased.
const PausedPartitionErased = "partition_erased"

// DueAt is when the run's tick is due: its retry when one is pending, else
// NextAt.
func (r Run) DueAt() time.Time {
	if !r.RetryAt.IsZero() {
		return r.RetryAt
	}
	return r.NextAt
}

// Firing is one firing of a schedule (schedules_firing): the tick it was
// for, when it was made, its outcome, the session it reached (Opened: it
// opened it) or the running session a skip deferred to, and the error a
// failure ended with.
type Firing struct {
	App     string
	Name    string
	Tick    time.Time
	At      time.Time
	Outcome string
	Session string
	Opened  bool
	Error   string
}

// Store is the schedules module's storage: a memory, a SQLite and a
// Postgres implementation, held to one contract (storetest).
type Store interface {
	// Arm makes (app, name)'s run follow spec: a run it does not have is
	// created due at next; one whose spec differs (or that was disarmed)
	// moves to next, its attempts and retry cleared; one with this spec is
	// kept as it is. spec "" disarms the run: Spec and NextAt cleared (a
	// run it does not have stays absent). It returns the run as stored
	// (the zero Run for a disarm of none).
	Arm(ctx context.Context, app, name, spec string, next, now time.Time) (Run, error)
	// Runs lists runs by (app, name); app "" lists every app's.
	Runs(ctx context.Context, app string) ([]Run, error)
	// Claim makes node the owner of the run's tick until until, when the
	// run is still due at tick (no node fired it since) and no other
	// node's lease runs past now; it says whether node holds it.
	// not_found.schedule_run for a run the store does not have.
	Claim(ctx context.Context, app, name string, tick time.Time, node string, until, now time.Time) (bool, error)
	// Record logs f (its tick f.Tick) and, when node still holds that
	// tick, ends it: a non-zero next moves the run there (attempts and
	// retry cleared), a zero next keeps the tick with its attempts up by
	// one and retry the next attempt's time; either way the lease is let
	// go and the last firing set. A firing for a tick node no longer
	// holds is logged and changes the run nothing. The schedule keeps its
	// newest keep firings (0: all).
	Record(ctx context.Context, node string, f Firing, next, retry time.Time, keep int) error
	// Advance moves a run still due at tick to next without a firing (a
	// paused schedule's tick passing), its attempts and retry cleared; a
	// run at another tick is unchanged. not_found.schedule_run.
	Advance(ctx context.Context, app, name string, tick, next, now time.Time) error
	// Pause makes the run paused for reason (creating the run, unarmed,
	// when there is none, so the pause is there when it is armed), and
	// says whether it did: false when it was paused already, whatever the
	// reason. Claim refuses a paused run. Resume clears it and says
	// whether it was paused; a run there is none of is not an error.
	Pause(ctx context.Context, app, name, reason string, now time.Time) (bool, error)
	Resume(ctx context.Context, app, name string, now time.Time) (bool, error)
	// ClearSession drops what the schedules keep of a session that was
	// purged: the session id and the error text of its firings
	// (schedules_firing) and of the runs' last firing (schedules_run). The
	// firings and runs stay, with their tick, time and outcome: the
	// schedule's history is its own, a purge takes the session out of it.
	// It says how many rows it changed; none is not an error.
	ClearSession(ctx context.Context, session string) (int, error)
	// Firings is the schedule's log, newest first, at most limit (0: all).
	Firings(ctx context.Context, app, name string, limit int) ([]Firing, error)
	// SessionsAfter is the distinct sessions the firings (FiringSessions)
	// or the runs' last firing (RunSessions) name, in session order, at
	// most limit of those after the session after ("" starts): the
	// consistency checker's sweep, read from the index on the column.
	SessionsAfter(ctx context.Context, source, after string, limit int) ([]string, error)
	// SessionRows counts the rows that name the session: its firings and
	// the runs whose last firing it is (what a purge clears).
	SessionRows(ctx context.Context, session string) (int, error)
}

// The sources of SessionsAfter.
const (
	FiringSessions = "firing"
	RunSessions    = "run"
)

// CodeRunNotFound is a run the store does not have.
const CodeRunNotFound = "not_found.schedule_run"

// RunNotFound is the error for (app, name).
func RunNotFound(app, name string) error {
	return domain.New(CodeRunNotFound, "no run of schedule "+name+" of app "+app)
}
