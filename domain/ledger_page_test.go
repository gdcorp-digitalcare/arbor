package domain_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// pagedLedger is an actor's ledger of n entries that records the limit of
// every read.
type pagedLedger struct {
	n      int64
	limits []int
}

func (l *pagedLedger) ActorLedger(_ context.Context, _, _ string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	l.limits = append(l.limits, limit)
	var out []domain.ActorEntry
	if backward {
		if from <= 0 || from > l.n {
			from = l.n
		}
		for i := from; i >= 1 && (limit <= 0 || len(out) < limit); i-- {
			out = append(out, domain.ActorEntry{Index: i})
		}
		return out, nil
	}
	if from <= 0 {
		from = 1
	}
	for i := from; i <= l.n && (limit <= 0 || len(out) < limit); i++ {
		out = append(out, domain.ActorEntry{Index: i})
	}
	return out, nil
}

// take is the first k entries of it (all with k < 0).
func take(t *testing.T, it domain.LedgerIterator, k int) []int64 {
	t.Helper()
	var got []int64
	for k < 0 || len(got) < k {
		e, ok, err := it.Next(context.Background())
		require.NoError(t, err)
		if !ok {
			break
		}
		got = append(got, e.Index)
	}
	return got
}

// A walk back from the head usually needs a few entries (the agent loop's
// history: its own epoch and the one before, K-60), so its first read is
// a small page and each next one doubles, up to the reader's page. A walk
// back from an index and a walk forward read whole pages from the start.
func TestABackwardWalkFromTheHeadStartsWithASmallPage(t *testing.T) {
	ctx := context.Background()

	l := &pagedLedger{n: 1000}
	got := take(t, domain.NewLedgerReader(l, "s", "a").Back(ctx, 0), 6)
	assert.Equal(t, []int64{1000, 999, 998, 997, 996, 995}, got)
	assert.Equal(t, []int{domain.LedgerFirstPage}, l.limits, "one small read for a walk that needs six")

	l = &pagedLedger{n: 1000}
	got = take(t, domain.NewLedgerReader(l, "s", "a").Back(ctx, 0), -1)
	require.Len(t, got, 1000)
	assert.Equal(t, int64(1000), got[0])
	assert.Equal(t, int64(1), got[999], "every entry, newest first, none twice")
	assert.Equal(t, []int{16, 32, 64, 128, 200, 200, 200, 200}, l.limits, "doubling to the reader's page")

	l = &pagedLedger{n: 10}
	assert.Len(t, take(t, domain.NewLedgerReader(l, "s", "a").Back(ctx, 0), -1), 10)
	assert.Equal(t, []int{16}, l.limits, "a short ledger is one read")

	l = &pagedLedger{n: 20}
	assert.Len(t, take(t, domain.NewLedgerReader(l, "s", "a").Back(ctx, 0), -1), 20)
	assert.Equal(t, []int{16, 32}, l.limits, "a full first page reads on")

	l = &pagedLedger{n: 1000}
	take(t, domain.NewLedgerReader(l, "s", "a").Back(ctx, 500), 6)
	assert.Equal(t, []int{domain.LedgerPage}, l.limits, "back from an index: a whole page")

	l = &pagedLedger{n: 1000}
	take(t, domain.NewLedgerReader(l, "s", "a").From(ctx, 1), 6)
	assert.Equal(t, []int{domain.LedgerPage}, l.limits, "forward: a whole page")

	l = &pagedLedger{n: 1000}
	take(t, domain.NewLedgerReaderPaged(l, "s", "a", 8).Back(ctx, 0), 20)
	assert.Equal(t, []int{8, 8, 8}, l.limits, "a reader's page smaller than the first page is the page")
}
