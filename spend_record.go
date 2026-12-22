package arbor

import (
	"context"
	"log/slog"
	"sync"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// spendRecorder records a session's final meter into the catalog's spend
// record (catalog.Spend) once the session has ended, so what it cost
// survives its purge (docs/2026-10-05-design-rollout.md §6; a purge records it before
// it deletes and stops on a failure, RecordSpend). It rides the same
// deliveries as the resource modules' lifecycle calls, wrapping the module
// host: the node tells it a session may have closed (Closed), a session's
// rows are about to be gone (Deleted: an archive or a purge, where the row
// as it was still has its meter), and on every sweep it looks again at the
// closed sessions it has not seen (Retry), so a node that died between a
// close and the record still records it. Recording is idempotent on the
// session id, so every delivery may be made more than once; a failure is
// logged and the next delivery or sweep records it. It never fails the
// operation that told it.
type spendRecorder struct {
	*moduleHost
	coord interface {
		domain.Sessions
		domain.Ledger
	}
	// archives reads an archived session's steps (its archive file); nil
	// records an archived session by its totals alone.
	archives usecase.ArchiveReader
	spend    catalog.Spend
	log      *slog.Logger

	mu   sync.Mutex
	done map[string]bool // sessions this process has recorded (or found recorded)
}

// spendSweepBatch bounds how many closed sessions one sweep looks at.
const spendSweepBatch = 500

// spendDoneMax bounds spendRecorder.done; a full set starts over (a session
// looked at again is a no-op in the store).
const spendDoneMax = 100_000

var (
	_ runtimeLifecycle         = (*spendRecorder)(nil)
	_ usecase.SessionLifecycle = (*spendRecorder)(nil)
	_ usecase.SpendRecorder    = (*spendRecorder)(nil)
)

// runtimeLifecycle is runtime.Lifecycle (Closed, Retry), named here so the
// wrapper is checked against it without a second import.
type runtimeLifecycle interface {
	Closed(ctx context.Context, sessionID string)
	Retry(ctx context.Context)
}

func newSpendRecorder(host *moduleHost, coord interface {
	domain.Sessions
	domain.Ledger
}, archives usecase.ArchiveReader, spend catalog.Spend, logger *slog.Logger) *spendRecorder {
	return &spendRecorder{moduleHost: host, coord: coord, archives: archives, spend: spend, log: logger, done: map[string]bool{}}
}

// Closed makes the modules' calls, then records the session if it closed.
func (r *spendRecorder) Closed(ctx context.Context, sessionID string) {
	r.moduleHost.Closed(ctx, sessionID)
	s, err := r.coord.GetSession(ctx, sessionID)
	if err != nil {
		r.warn(ctx, sessionID, err)
		return
	}
	r.record(ctx, s)
}

// Deleted records the session as it was (closed, about to leave the
// kernel's tables or already out of them), then tells the modules.
func (r *spendRecorder) Deleted(ctx context.Context, s domain.Session) {
	r.Purged(ctx, s)
}

// Purged is Deleted, answering what each module said to the purge-only call.
func (r *spendRecorder) Purged(ctx context.Context, s domain.Session) []domain.ModuleOutcome {
	r.record(ctx, s)
	return r.moduleHost.Purged(ctx, s)
}

// Retry makes the modules' owed calls, then records the closed sessions
// this process has not yet.
func (r *spendRecorder) Retry(ctx context.Context) {
	r.moduleHost.Retry(ctx)
	for _, status := range []domain.SessionStatus{domain.SessionClosed, domain.SessionArchived} {
		ss, err := r.coord.FindSessions(ctx, domain.SessionFilter{Status: status, Limit: spendSweepBatch})
		if err != nil {
			r.warn(ctx, "", err)
			return
		}
		for _, s := range ss {
			r.record(ctx, s)
		}
	}
}

// record adds s's meter to the spend record when s has ended; a failure is
// logged, and the next delivery or sweep records it.
func (r *spendRecorder) record(ctx context.Context, s domain.Session) {
	if err := r.RecordSpend(ctx, s); err != nil {
		r.warn(ctx, s.ID, err)
	}
}

// RecordSpend adds s's meter to the spend record when s has ended (a replay
// or a session not ended records nothing), and says when it could not: the
// purge records before it deletes, and stops on a failure
// (usecase.PurgeSession), since no sweep finds a purged session.
func (r *spendRecorder) RecordSpend(ctx context.Context, s domain.Session) error {
	if s.Status != domain.SessionClosed && s.Status != domain.SessionArchived {
		return nil
	}
	if s.Kind == domain.SessionReplay {
		// a replay is not the app's traffic: the stats leave it out
		return nil
	}
	r.mu.Lock()
	seen := r.done[s.ID]
	r.mu.Unlock()
	if seen {
		return nil
	}
	steps, err := r.steps(ctx, s)
	if err != nil {
		return err
	}
	_, err = r.spend.RecordSpend(ctx, catalog.SpendRecord{
		Session: s.ID, App: s.App, Revision: s.Revision, Ingress: s.Labels[usecase.StatsIngressLabel], Opened: s.CreatedAt,
		ModelMicros: s.Meter.Get(domain.CounterModelMicros), ToolMicros: s.Meter.Get(domain.CounterToolMicros),
		Spent: catalog.SpendHoursOf(steps),
	})
	if err != nil {
		return err
	}
	r.mu.Lock()
	if len(r.done) >= spendDoneMax {
		r.done = map[string]bool{}
	}
	r.done[s.ID] = true
	r.mu.Unlock()
	return nil
}

// steps is every step s committed, for when each was spent: the kernel's
// rows, or an archived session's archive file. A session whose steps are
// gone (no archive reader) records its totals on the day it opened.
func (r *spendRecorder) steps(ctx context.Context, s domain.Session) ([]domain.TurnStep, error) {
	if s.Status == domain.SessionArchived {
		if r.archives == nil || s.Archive == nil {
			return nil, nil
		}
		a, err := r.archives.Read(ctx, s)
		if err != nil {
			return nil, err
		}
		var out []domain.TurnStep
		for _, e := range a.Entries {
			if e.Step != nil {
				out = append(out, *e.Step)
			}
		}
		return out, nil
	}
	snap, err := domain.SessionSnapshotOf(ctx, r.coord, domain.SnapshotQuery{SessionIDs: []string{s.ID}, Steps: true})
	if err != nil {
		return nil, err
	}
	return snap.Steps, nil
}

func (r *spendRecorder) warn(ctx context.Context, sessionID string, err error) {
	r.log.WarnContext(ctx, "spend record: the session's spend is not recorded; the next delivery or sweep records it",
		slog.String(string(telemetry.KeySessionID), sessionID), slog.Any("error", err))
}
