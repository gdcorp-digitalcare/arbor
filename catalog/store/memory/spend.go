package memory

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
)

// spendBook is the spend record: the sessions recorded, and their rows by
// (app, revision, ingress, day). Zero value ready; guarded by
// Store.mu.
type spendBook struct {
	seen  map[string]bool
	rows  map[spendKey]*catalog.SpendRow
	hours []catalog.SpendHourRow
}

type spendKey struct {
	app     string
	rev     int
	ingress string
	day     string
}

func (s *Store) RecordSpend(ctx context.Context, r catalog.SpendRecord) (bool, error) {
	r = catalog.MicroSpend(r)
	if err := s.enter(ctx, "RecordSpend"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	b := &s.spend
	if b.seen == nil {
		b.seen, b.rows = map[string]bool{}, map[spendKey]*catalog.SpendRow{}
	}
	if b.seen[r.Session] {
		return false, nil
	}
	b.seen[r.Session] = true
	row := func(day string) *catalog.SpendRow {
		k := spendKey{r.App, r.Revision, r.Ingress, day}
		x := b.rows[k]
		if x == nil {
			x = &catalog.SpendRow{App: r.App, Revision: r.Revision, Ingress: r.Ingress, Day: day}
			b.rows[k] = x
		}
		return x
	}
	row(catalog.SpendDay(r.Opened)).Sessions++
	for day, v := range r.SpendDays() {
		x := row(day)
		x.ModelMicros += v[0]
		x.ToolMicros += v[1]
		x.TotalMicros += v[0] + v[1]
	}
	for _, h := range r.Spent {
		h.Hour, h.At = h.Hour.UTC(), h.At.UTC()
		b.hours = append(b.hours, catalog.SpendHourRow{Session: r.Session, App: r.App, Revision: r.Revision, Ingress: r.Ingress, SpendHour: h})
	}
	return true, nil
}

func (s *Store) SpendRecorded(ctx context.Context, sessions []string) (map[string]bool, error) {
	if err := s.enter(ctx, "SpendRecorded"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := map[string]bool{}
	for _, id := range sessions {
		if s.spend.seen[id] {
			out[id] = true
		}
	}
	return out, nil
}

func (s *Store) ReadSpend(ctx context.Context, app string, since time.Time) ([]catalog.SpendRow, error) {
	if err := s.enter(ctx, "ReadSpend"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	from := ""
	if !since.IsZero() {
		from = catalog.SpendDay(since)
	}
	out := []catalog.SpendRow{}
	for _, row := range s.spend.rows {
		if (app == "" || row.App == app) && row.Day >= from {
			out = append(out, *row)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.App != b.App {
			return a.App < b.App
		}
		if a.Revision != b.Revision {
			return a.Revision < b.Revision
		}
		if a.Ingress != b.Ingress {
			return a.Ingress < b.Ingress
		}
		return a.Day < b.Day
	})
	return out, nil
}

func (s *Store) ReadSpendHours(ctx context.Context, app string, since time.Time) ([]catalog.SpendHourRow, error) {
	if err := s.enter(ctx, "ReadSpendHours"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	from := since.UTC().Truncate(time.Hour)
	out := []catalog.SpendHourRow{}
	for _, h := range s.spend.hours {
		if (app == "" || h.App == app) && (since.IsZero() || !h.Hour.Before(from)) {
			out = append(out, h)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Hour.Equal(out[j].Hour) {
			return out[i].Hour.Before(out[j].Hour)
		}
		return out[i].Session < out[j].Session
	})
	return out, nil
}
