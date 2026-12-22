package usecase

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// CodePartitionRunning refuses a partition's erase while a session of it
// has not ended.
const CodePartitionRunning = "conflict.partition_running"

// CodePartitionOpening refuses a partition's erase that still finds new
// sessions after eraseRounds listings: its traffic has not stopped.
const CodePartitionOpening = "conflict.partition_opening"

// eraseRounds bounds how many times the erase lists the partition again
// after purging, to catch the sessions opened while it ran.
const eraseRounds = 5

// PartitionEraser removes what the resource modules keep across one
// partition of an app, beyond its sessions (the artifacts module's
// partition instances and their content, the memory module's partition
// notes). The root adapts the module registry to it; the use cases never
// import a module.
type PartitionEraser interface {
	DeletePartition(ctx context.Context, app, partition string) error
}

// PartitionQuiescer asks the modules to end their own work in a partition
// before the erase looks for sessions that have not ended
// (module.PartitionQuiescer; the root adapts the registry).
type PartitionQuiescer interface {
	QuiescePartition(ctx context.Context, app, partition string) error
}

// ScopeEraser is the secret plane as an erase reaches it: a scope's
// secrets removed and its key destroyed (the root adapts secrets.Plane;
// docs/configuration-model.md §7, erase is key destruction).
type ScopeEraser interface {
	Erase(ctx context.Context, scope domain.ScopeKey) (domain.ScopeErased, error)
}

// SessionPurger is PurgeSession as the erase calls it.
type SessionPurger interface {
	Do(ctx context.Context, c domain.Caller, sessionID string) (PurgeSessionResult, error)
}

// ErasePartition erases one partition of an app whole (docs/model.md §2.13
// "Erase by partition"; docs/2026-11-07-design-placement.md §5, the partition as the
// tenant): an operator's action (POST /v1/admin/apps/{app}/partitions/{key}/erase,
// `arbor admin partition erase`). In order, so a failure leaves something a
// second call finishes:
//
//  0. the modules end their own work in the partition (PartitionQuiescer:
//     the quality module cancels the runs that hold it);
//  1. every session of the partition is listed, archived and replays
//     included, and so is every import of its archives (a session in no
//     partition of its own whose rows are a copy of the partition's ledger,
//     found by the origin it recorded: Session.OriginApp, OriginPartition;
//     a quality replay of a case is one); one that has not ended (closed or
//     archived) refuses the erase, CodePartitionRunning naming it, with
//     nothing removed;
//  2. each is purged through the purge path (PurgeSession: its spend
//     recorded, its keys, its rows, its modules' session state, its blobs,
//     its archive file); a failure stops here, and the sessions already
//     purged stay purged;
//  3. the modules remove what they keep across the partition
//     (PartitionEraser);
//  4. the secret plane removes the partition's secrets and destroys its
//     key, so whatever a backup or an archive still holds sealed under it
//     never opens again (ScopeEraser).
//
// The partition is listed again after each round of purges until a listing
// finds nothing, which narrows the window and does not close it: a session
// opened while the erase ran, its row written before the last listing, is
// purged too (one still running then refuses as in step 1, the earlier
// purges kept; one that keeps coming past eraseRounds refuses with
// CodePartitionOpening).
//
// Before its first listing the erase marks the partition
// (Sessions.MarkPartitionErasing) and clears the mark when it ends, on
// every path: CreateSession refuses an open into it in the write that
// would store its row (conflict.partition_erasing, retryable), so no
// session is written after the last listing, and the re-listing is a belt.
// The mark is renewed as the erase goes (ErasingMarkFor) and lapses on its
// own after a crashed erase. The result names the sessions it purged, the
// partition's own (Sessions) and the imports of its archives (ImportedSessions)
// apart. An import of the partition's archive made after the last listing is
// not stopped (an import takes no partition's mark: it is in none), and a
// later erase finds it.
// Erasing a partition with nothing left runs step 3 again and succeeds.
type ErasePartition struct {
	Coord   domain.Sessions
	Clock   domain.Clock
	Purge   SessionPurger
	Modules PartitionEraser // nil: no module keeps partition state
	// Quiesce asks the modules to end their own work in the partition (the
	// quality module's runs), after the schedules are paused and before the
	// first listing (nil: none does work there).
	Quiesce PartitionQuiescer
	Secrets ScopeEraser // nil: the node has no secret plane
	// Schedules pauses the schedules that fire into the partition, before
	// anything is purged (nil: the node has no schedules module).
	Schedules SchedulePauses
}

// ErasePartitionCmd names the partition.
type ErasePartitionCmd struct {
	App, Partition string
}

// ErasePartitionResult is what went: the sessions purged, how many blobs
// left the blob store with them, what the secret plane destroyed (nil
// on a node with none), and the sessions whose spans and records the
// trace store did not erase (PurgeSessionResult.TracesError: purge each
// again to finish), and those whose per-actor keys stay
// (PurgeSessionResult.KeysError: nothing a second purge can do).
type ErasePartitionResult struct {
	App       string
	Partition string
	Sessions  []string
	// ImportedSessions are the imports of the partition's archives the erase
	// purged with it (Session.OriginApp, OriginPartition): sessions in no
	// partition of their own, each a copy of the partition's ledger, named
	// apart from Sessions.
	ImportedSessions []string
	Blobs            int
	Secrets          *domain.ScopeErased
	TracesKept       []string
	// KeysKept are the sessions whose per-actor ephemeral keys the purge
	// could not name and did not remove (PurgeSessionResult.KeysError).
	KeysKept []string
	// SchedulesPaused are the schedules the erase paused, each a schedule
	// of the app whose partition it was: a paused schedule fires nothing
	// into the erased partition, and stays paused until an operator
	// resumes it.
	SchedulesPaused []PausedSchedule
	// SchedulesAlreadyPaused are the schedules that fire into the
	// partition and were paused before the erase (by the environment's
	// settings, or an earlier erase): not counted as the erase's.
	SchedulesAlreadyPaused []PausedSchedule
	// ModuleFailures are the purge-only calls to a module that failed for
	// a purged session (PurgeSessionResult.Modules), or that could not be
	// confirmed (the lifecycle itself as the module): each stays owed and
	// the node's sweep makes it again.
	ModuleFailures []ErasedModuleFailure
	// Complete says every session's purge-only calls to the modules
	// succeeded: false when any is in ModuleFailures, which the erase does
	// not retry itself (the sweep does), so the answer is not a success an
	// operator can mistake. The CLI exits non-zero on it.
	Complete bool
}

// ErasedModuleFailure names one module's failed purge call for one
// session of an erase.
type ErasedModuleFailure struct {
	Session string
	Module  string
	Error   string
}

// PausedSchedule names a schedule a partition's erase paused.
type PausedSchedule struct {
	App  string `json:"app"`
	Name string `json:"name"`
}

// ErasingMarkFor is how long one setting of the partition's erasing mark
// holds (Sessions.MarkPartitionErasing): sized for a crashed erase, not a
// whole one. The erase renews it before every listing, every purge and
// each module and secret step, so a mark stands only as long as the
// longest single step of the erase plus this; a long erase of a big
// partition never outlives it, and an erase that crashes (a killed node,
// a lost connection) leaves a mark that blocks the partition's opens for
// at most these minutes. Past it opens are admitted again; what the
// crashed erase purged stays purged, and a re-run of it finishes the
// job. Long enough to ride over one slow purge or a store's retry
// backoff, short enough that a crash is an annoyance of minutes.
const ErasingMarkFor = 5 * time.Minute

// erasePage is how many sessions one listing reads.
const erasePage = 500

// Do runs the command as the identity in ctx. An error that comes after the
// schedules were paused carries them (namePaused): the answer of a refused
// erase is the error envelope, which has no result.
func (u ErasePartition) Do(ctx context.Context, cmd ErasePartitionCmd) (ErasePartitionResult, error) {
	res, err := u.erase(ctx, cmd)
	if err != nil {
		err = namePaused(res, err)
	}
	return res, err
}

// namePaused adds to err a detail per schedule the erase paused (field
// schedules_paused, the schedule's name the value, the command that resumes
// it the message), whatever the error is: the code, the retryable hint and
// the details it had, and its message, stay.
func namePaused(res ErasePartitionResult, err error) error {
	if len(res.SchedulesPaused) == 0 {
		return err
	}
	ds := make([]domain.Detail, 0, len(res.SchedulesPaused))
	for _, p := range res.SchedulesPaused {
		ds = append(ds, domain.Detail{Field: "schedules_paused", Code: "paused", Value: p.Name,
			Message: fmt.Sprintf("schedule %s of %s is paused and stays paused until an operator resumes it: arbor schedule resume %s --app %s", p.Name, p.App, p.Name, p.App)})
	}
	de := domain.As(err)
	if de == nil {
		return domain.Internal(err.Error(), err).WithDetails(ds...)
	}
	if de == err { //nolint:errorlint // the very value, not a wrapper around it
		return de.WithDetails(ds...)
	}
	// a wrapped error: its whole message is the reason, its code and hint stay
	out := &domain.Error{Code: de.Code, Reason: err.Error(), Retryable: de.Retryable}
	out.Details = append(append(out.Details, de.Details...), ds...)
	return out
}

// erase is Do's work.
func (u ErasePartition) erase(ctx context.Context, cmd ErasePartitionCmd) (ErasePartitionResult, error) {
	app, partition := strings.TrimSpace(cmd.App), strings.TrimSpace(cmd.Partition)
	var details []domain.Detail
	if app == "" {
		details = append(details, domain.FieldDetail("app", "required", "the app whose partition to erase"))
	}
	if partition == "" {
		details = append(details, domain.FieldDetail("partition", "required", "the partition to erase; the app's sessions outside a partition are purged one by one"))
	}
	if len(details) > 0 {
		return ErasePartitionResult{}, domain.Invalid("invalid erase", details...)
	}
	id := domain.IdentityFrom(ctx)
	if err := id.StandsIn(partition); err != nil {
		return ErasePartitionResult{}, err
	}
	res := ErasePartitionResult{App: app, Partition: partition, Sessions: []string{}}
	if err := u.mark(ctx, app, partition); err != nil {
		return res, err
	}
	// cleared on every path, even a cancelled context's: a failed clear
	// leaves the mark to lapse at its until
	defer func() {
		_ = u.Coord.MarkPartitionErasing(context.WithoutCancel(ctx), app, partition, time.Time{})
	}()
	if u.Schedules != nil {
		// first: a tick that fired into the partition after its erase would
		// open a session there and bring it back; the schedule stays paused
		// (the module's own state, never the configuration) until an
		// operator resumes it
		paused, already, err := u.Schedules.PausePartition(ctx, app, partition)
		res.SchedulesPaused, res.SchedulesAlreadyPaused = paused, already
		if err != nil {
			return res, fmt.Errorf("erase partition %s of %s: pause its schedules (erase it again to finish): %w", partition, app, err)
		}
	}
	if u.Quiesce != nil {
		// what a module started in the partition (a quality run's replays)
		// would refuse the check below as sessions that have not ended
		if err := u.Quiesce.QuiescePartition(ctx, app, partition); err != nil {
			return res, fmt.Errorf("erase partition %s of %s: end the modules' work in it (erase it again to finish): %w", partition, app, err)
		}
	}
	for round := 0; ; round++ {
		if err := u.mark(ctx, app, partition); err != nil {
			return res, err
		}
		sessions, err := u.sessions(ctx, app, partition)
		if err != nil {
			return res, err
		}
		if len(sessions) == 0 {
			break
		}
		if round == eraseRounds {
			return res, domain.Conflict(CodePartitionOpening, fmt.Sprintf("partition %s of %s keeps getting new sessions; stop its traffic and erase it again", partition, app))
		}
		var running []domain.Detail
		for _, s := range sessions {
			if s.Status != domain.SessionClosed && s.Status != domain.SessionArchived {
				running = append(running, domain.Detail{Field: "sessions", Code: string(s.Status), Value: s.ID, Message: fmt.Sprintf("session %s is %s: terminate it first", s.ID, s.Status)})
			}
		}
		if len(running) > 0 {
			msg := fmt.Sprintf("partition %s of %s has %d session(s) that have not ended; nothing was erased", partition, app, len(running))
			if round > 0 {
				msg = fmt.Sprintf("partition %s of %s has %d session(s) opened during the erase that have not ended; the sessions listed before them were purged (erase it again to finish)", partition, app, len(running))
			}
			return res, domain.Conflict(CodePartitionRunning, msg).WithDetails(running...)
		}
		for _, s := range sessions {
			if err := u.mark(ctx, app, partition); err != nil {
				return res, err
			}
			c := domain.SessionCaller(id, s)
			c.AnonymousOK = domain.ParamsOf(s).Anonymous
			p, err := u.Purge.Do(ctx, c, s.ID)
			if err != nil {
				return res, fmt.Errorf("erase partition %s of %s: purge %s (erase it again to finish): %w", partition, app, s.ID, err)
			}
			if p.Purged {
				if s.Partition == partition {
					res.Sessions = append(res.Sessions, s.ID)
				} else { // found by its origin: an import of the partition's archive, in no partition
					res.ImportedSessions = append(res.ImportedSessions, s.ID)
				}
			}
			res.Blobs += p.Blobs
			if p.TracesError != "" {
				res.TracesKept = append(res.TracesKept, s.ID)
			}
			if p.KeysError != "" {
				res.KeysKept = append(res.KeysKept, s.ID)
			}
			for _, mo := range p.Modules {
				if !mo.OK {
					res.ModuleFailures = append(res.ModuleFailures, ErasedModuleFailure{Session: s.ID, Module: mo.Module, Error: mo.Error})
				}
			}
		}
	}
	if err := u.mark(ctx, app, partition); err != nil {
		return res, err
	}
	if u.Modules != nil {
		if err := u.Modules.DeletePartition(ctx, app, partition); err != nil {
			return res, fmt.Errorf("erase partition %s of %s: its sessions are purged, the modules' partition state is not (erase it again to finish): %w", partition, app, err)
		}
	}
	if err := u.mark(ctx, app, partition); err != nil {
		return res, err
	}
	if u.Secrets != nil {
		out, err := u.Secrets.Erase(ctx, domain.PartitionScope(app, partition))
		if err != nil {
			return res, fmt.Errorf("erase partition %s of %s: its sessions and the modules' state are gone, its secrets and key are not (erase it again to finish): %w", partition, app, err)
		}
		res.Secrets = &out
	}
	res.Complete = len(res.ModuleFailures) == 0
	return res, nil
}

// mark sets the partition's erasing mark for ErasingMarkFor from now, as
// the first mark and as each renewal (the later until wins at the store).
func (u ErasePartition) mark(ctx context.Context, app, partition string) error {
	if err := u.Coord.MarkPartitionErasing(ctx, app, partition, u.Clock.Now().Add(ErasingMarkFor)); err != nil {
		return fmt.Errorf("erase partition %s of %s: mark it erasing: %w", partition, app, err)
	}
	return nil
}

// sessions is every session of the partition and every import of its
// archives: the live and the replays, the archived among them, page by page,
// the partition's own first (an import is in no partition, so it is found by
// its origin, Session.OriginApp and OriginPartition, and listed once).
func (u ErasePartition) sessions(ctx context.Context, app, partition string) ([]domain.Session, error) {
	var out []domain.Session
	seen := map[string]bool{}
	for _, f := range []domain.SessionFilter{{App: app, Partition: partition}, {OriginApp: app, OriginPartition: partition}} {
		for _, status := range []domain.SessionStatus{"", domain.SessionArchived} {
			f := f
			f.Status, f.Kind, f.Limit = status, domain.SessionKindAny, erasePage
			for {
				page, err := u.Coord.FindSessions(ctx, f)
				if err != nil {
					return nil, err
				}
				for _, s := range page {
					if !seen[s.ID] {
						seen[s.ID] = true
						out = append(out, s)
					}
				}
				if len(page) < erasePage {
					break
				}
				c := domain.CursorOf(page[len(page)-1])
				f.After = &c
			}
		}
	}
	return out, nil
}
