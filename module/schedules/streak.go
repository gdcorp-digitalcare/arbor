package schedules

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Failing schedules (docs/2026-11-08-design-console-views.md §3, views/attention): a
// schedule whose newest firings failed, counted back through its log.

// streakLog is how far back a streak is counted.
const streakLog = 100

// Streak is a schedule's failing streak: how many of its newest firings
// failed in a row (0: the newest did not), the first of them and the
// newest, and the newest's error.
type Streak struct {
	App, Name string
	Count     int
	Since     time.Time
	LastAt    time.Time
	LastError string
	// Attempts is the failed attempts at the tick due now (Run.Attempts).
	Attempts int
}

// FailingStreak reads the streak off a schedule's firings, newest first.
func FailingStreak(firings []Firing) (n int, since, last time.Time, lastErr string) {
	for _, f := range firings {
		if f.Outcome != domain.ScheduleFailed {
			break
		}
		if n == 0 {
			last, lastErr = f.At, f.Error
		}
		n++
		since = f.At
	}
	return n, since, last, lastErr
}

// Failing is every app's schedules whose newest firing failed, with
// their streaks, by app and name.
func (m *Module) Failing(ctx context.Context) ([]Streak, error) {
	runs, err := m.d.Store.Runs(ctx, "")
	if err != nil {
		return nil, err
	}
	var out []Streak
	for _, r := range runs {
		if r.LastOutcome != domain.ScheduleFailed {
			continue
		}
		fs, err := m.d.Store.Firings(ctx, r.App, r.Name, streakLog)
		if err != nil {
			return nil, err
		}
		n, since, last, lastErr := FailingStreak(fs)
		if n == 0 {
			continue
		}
		out = append(out, Streak{App: r.App, Name: r.Name, Count: n, Since: since, LastAt: last, LastError: lastErr, Attempts: r.Attempts})
	}
	return out, nil
}
