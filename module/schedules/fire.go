package schedules

import (
	"context"
	"log/slog"
	"time"

	"github.com/loaapp/arbor/domain"
)

type runKey struct{ app, name string }

// Pass arms every armed schedule's run, disarms the rest and fires every
// tick that is due; it returns when the next one is (zero: none armed). A
// store or source failure holds the passes back for one poll; a failure of
// one schedule stops that schedule only.
func (m *Module) Pass(ctx context.Context) time.Time {
	m.passMu.Lock()
	defer m.passMu.Unlock()
	now := m.d.Clock.Now()
	m.mu.Lock()
	held := m.hold
	m.mu.Unlock()
	if now.Before(held) {
		return held
	}
	scheds, err := m.d.Source.Schedules(ctx)
	if err != nil {
		return m.holdBack(ctx, now, "read the schedules", err)
	}
	runs, err := m.d.Store.Runs(ctx, "")
	if err != nil {
		return m.holdBack(ctx, now, "list the runs", err)
	}
	byKey := make(map[runKey]Run, len(runs))
	for _, r := range runs {
		byKey[runKey{r.App, r.Name}] = r
	}
	var due time.Time
	soonest := func(t time.Time) {
		if !t.IsZero() && (due.IsZero() || t.Before(due)) {
			due = t
		}
	}
	armed := map[runKey]bool{}
	for _, s := range scheds {
		if ctx.Err() != nil {
			return due
		}
		if !s.Armed {
			continue
		}
		spec, err := domain.ParseScheduleSpec(s.Spec)
		if err != nil {
			continue // SchedulesOf arms only a spec that parses
		}
		k := runKey{s.App, s.Name}
		armed[k] = true
		soonest(m.schedule(ctx, s, spec, byKey[k]))
	}
	for k, r := range byKey {
		if armed[k] || r.Spec == "" {
			continue
		}
		if _, err := m.d.Store.Arm(ctx, r.App, r.Name, "", time.Time{}, m.d.Clock.Now()); err != nil {
			m.d.Logger.WarnContext(ctx, "schedules: disarm a schedule failed; the next pass retries", slog.String("bundle.app", r.App), slog.String("schedule.name", r.Name), slog.Any("error", err))
		}
	}
	return due
}

// schedule arms one schedule's run when it is not armed with this spec,
// fires its tick when due, and returns when it is due next.
func (m *Module) schedule(ctx context.Context, s domain.Schedule, spec domain.ScheduleSpec, r Run) time.Time {
	now := m.d.Clock.Now()
	log := m.d.Logger.With(slog.String("bundle.app", s.App), slog.String("schedule.name", s.Name))
	if r.Spec != spec.String() || r.NextAt.IsZero() {
		var err error
		if r, err = m.d.Store.Arm(ctx, s.App, s.Name, spec.String(), spec.Next(now), now); err != nil {
			log.WarnContext(ctx, "schedules: arm the schedule failed; the next pass retries", slog.Any("error", err))
			return now.Add(m.d.Poll)
		}
	}
	tick := r.NextAt
	if now.Before(r.DueAt()) {
		return r.DueAt()
	}
	if s.Paused || r.PausedReason != "" {
		// its tick passes: the next run is still shown, nothing fires
		next := spec.Next(now)
		if err := m.d.Store.Advance(ctx, s.App, s.Name, tick, next, now); err != nil {
			log.WarnContext(ctx, "schedules: move a paused schedule on failed; the next pass retries", slog.Any("error", err))
			return now.Add(m.d.Poll)
		}
		return next
	}
	ok, err := m.d.Store.Claim(ctx, s.App, s.Name, tick, m.d.Node, now.Add(m.d.LeaseTTL), now)
	if err != nil {
		log.WarnContext(ctx, "schedules: claim the tick failed; the next pass retries", slog.Any("error", err))
		return now.Add(m.d.Poll)
	}
	if !ok {
		// another node holds it (or fired it since the runs were read)
		if r.LeaseUntil.After(now) {
			return r.LeaseUntil
		}
		return now.Add(m.d.Poll)
	}
	return m.fire(ctx, s, spec, r, log)
}

// fire makes the claimed tick's firing: the overlap question under skip,
// the post, and the record.
func (m *Module) fire(ctx context.Context, s domain.Schedule, spec domain.ScheduleSpec, r Run, log *slog.Logger) time.Time {
	tick := r.NextAt
	fctx, end := m.d.Observer.Fire(ctx, s, tick)
	f := Firing{App: s.App, Name: s.Name, Tick: tick}
	var err error
	if s.Overlap != domain.ScheduleOverlapAllow {
		var running string
		var own bool
		if running, own, err = m.d.Poster.Running(fctx, s, r.LastSession, tick); err == nil && running != "" {
			if own {
				// this tick's post opened it before a node died unrecorded:
				// the tick fired, and its session is the one it opened
				f.Outcome, f.Session, f.Opened = domain.ScheduleFired, running, true
			} else {
				f.Outcome, f.Session = domain.ScheduleSkipped, running
			}
		}
	}
	if err == nil && f.Outcome == "" {
		var p Posted
		if p, err = m.d.Poster.Post(fctx, s, tick); err == nil {
			f.Outcome, f.Session, f.Opened = domain.ScheduleFired, p.Session, p.Opened
		}
	}
	now := m.d.Clock.Now()
	f.At = now
	following := spec.Next(now)
	nextTick, retry := following, time.Time{}
	if err != nil {
		f.Outcome, f.Error = domain.ScheduleFailed, err.Error()
		if at := now.Add(m.backoff(r.Attempts + 1)); retryable(err) && at.Before(following) {
			nextTick, retry = time.Time{}, at
		}
		log.WarnContext(ctx, "schedules: a firing failed", slog.Time("tick", tick), slog.Int("attempts", r.Attempts+1), slog.Time("retry", retry), slog.Any("error", err))
	}
	end(f.Outcome, f.Session, err)
	if rerr := m.d.Store.Record(ctx, m.d.Node, f, nextTick, retry, m.d.Keep); rerr != nil {
		// the lease runs out and the tick is taken again: at least once
		log.WarnContext(ctx, "schedules: record the firing failed; the tick is fired again once its lease runs out", slog.Any("error", rerr))
		return now.Add(m.d.LeaseTTL)
	}
	if !retry.IsZero() {
		return retry
	}
	return nextTick
}

// retryable says a failed post may succeed if tried again: a retryable
// error, or one that is not the request's, the caller's, a missing thing
// or a refused state (those wait for the next tick).
func retryable(err error) bool {
	e := domain.As(err)
	if e == nil || e.Retryable {
		return true
	}
	for _, prefix := range []string{"req", "auth", "not_found", "conflict"} {
		if domain.HasCode(err, prefix) {
			return false
		}
	}
	return true
}

// holdBack keeps the passes back for one poll after a failure that stops
// all of them (the source, the store's listing), so a store that is down
// is not hammered.
func (m *Module) holdBack(ctx context.Context, now time.Time, what string, err error) time.Time {
	until := now.Add(m.d.Poll)
	m.d.Logger.WarnContext(ctx, "schedules: "+what+" failed; the passes wait", slog.Any("error", err), slog.Time("until", until))
	m.mu.Lock()
	m.hold = until
	m.mu.Unlock()
	return until
}

// Run is the loop: a pass, then a wait until the next tick is due, a Kick,
// or Poll passes; until ctx ends. The wait is the timer's (After), in
// pieces of at most Poll, never a sleep: a tick is due by the clock.
func (m *Module) Run(ctx context.Context) {
	for ctx.Err() == nil {
		due := m.Pass(ctx)
		wait := m.d.Poll
		if !due.IsZero() {
			wait = min(wait, max(due.Sub(m.d.Clock.Now()), 0))
		}
		wait = max(wait, minWait)
		select {
		case <-ctx.Done():
		case <-m.wake:
		case <-m.d.Tick(wait):
		}
	}
}
