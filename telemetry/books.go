package telemetry

import (
	"context"
	"sort"
)

// BookCounts is the activity books' figures as the books keep them
// (usecase.ActivityBooks): held and bytes now, evictions, oversized and
// restarts since they were made, and the activity walk's fallbacks since
// they were made by cause: Rebuilds (its fold walked again from the first
// row) and Reference (a book of the reference's walk in place of the fold),
// each keyed by its cause (BooksCause…).
type BookCounts struct {
	Held, Bytes, Evictions, Oversized, Restarts int64
	// Waiting is the assemblies queued at the books' gate now, Waits how
	// many have queued since it was made
	Waiting, Waits      int64
	Rebuilds, Reference map[string]int64
}

// MeasureBooks sets the read Sample takes of the books every tick
// (replacing any set before; nil reads none): the held and bytes gauges
// recorded as read (MetricBooksHeld, MetricBooksBytes), the evictions,
// oversized and restarts counters by what they grew since the last (a total that
// shrank is taken whole), and the rebuilds and reference counters the same,
// one series per cause (KeyBooksCause). read must be cheap and must never block.
func (m *Metrics) MeasureBooks(read func() BookCounts) {
	if m == nil {
		return
	}
	m.shared.mu.Lock()
	m.shared.booksRead, m.shared.booksLast = read, BookCounts{}
	m.shared.mu.Unlock()
}

func (m *Metrics) sampleBooks(ctx context.Context) {
	s := m.shared
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.booksRead == nil {
		return
	}
	now, last := s.booksRead(), s.booksLast
	s.booksLast = now
	opt := m.attrs(Dims{})
	s.booksHeld.Record(ctx, now.Held, opt)
	s.booksBytes.Record(ctx, now.Bytes, opt)
	s.booksEvictions.Add(ctx, growth(now.Evictions, last.Evictions), opt)
	s.booksOversized.Add(ctx, growth(now.Oversized, last.Oversized), opt)
	s.booksRestarts.Add(ctx, growth(now.Restarts, last.Restarts), opt)
	s.booksWaiting.Record(ctx, now.Waiting, opt)
	s.booksWaits.Add(ctx, growth(now.Waits, last.Waits), opt)
	for _, c := range sortedCauses(now.Rebuilds) {
		s.booksRebuilds.Add(ctx, growth(now.Rebuilds[c], last.Rebuilds[c]), m.attrs(Dims{}, KeyBooksCause.String(c)))
	}
	for _, c := range sortedCauses(now.Reference) {
		s.booksReference.Add(ctx, growth(now.Reference[c], last.Reference[c]), m.attrs(Dims{}, KeyBooksCause.String(c)))
	}
}

// sortedCauses is a count's causes in order (one sample's adds in a fixed
// order).
func sortedCauses(by map[string]int64) []string {
	out := make([]string, 0, len(by))
	for c := range by {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

// growth is how much a total grew since last; a total that shrank is
// taken whole.
func growth(now, last int64) int64 {
	if now < last {
		return now
	}
	return now - last
}
