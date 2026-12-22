package usecase

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// openedAt is one matched session of the strip's tests: when it opened,
// its chip and its outcome's status.
type openedAt struct {
	at      time.Time
	state   string
	outcome string
}

// openedStrip is the strip over matches held in memory: the plan from the
// oldest, the buckets the way a store counts them (domain.BucketIndex),
// laid out by fill.
func openedStrip(asOf time.Time, window time.Duration, ms []openedAt) AppSessionsOpened {
	var oldest *time.Time
	for _, m := range ms {
		if oldest == nil || m.at.Before(*oldest) {
			at := m.at
			oldest = &at
		}
	}
	plan := planOpened(asOf, window, oldest)
	var bs []domain.SessionTallyBucket
	older := 0
	if !plan.Empty {
		for _, m := range ms {
			i := domain.BucketIndex(m.at, plan.From, plan.Step)
			if i < 0 {
				older++
				continue
			}
			bs = append(bs, domain.SessionTallyBucket{At: plan.From.Add(time.Duration(i) * plan.Step), State: m.state, Outcome: m.outcome, Count: 1})
		}
	}
	return plan.fill(bs, older)
}

var openedNow = time.Date(2026, 11, 13, 10, 17, 30, 0, time.UTC)

func sumOf(c AppSessionOpenedCounts) int {
	return c.Running + c.Idle + c.Waiting + c.Parked + c.Closed + c.Archived
}

func total(o AppSessionsOpened) int {
	n := o.Older
	for _, b := range o.Buckets {
		n += sumOf(b.Counts)
	}
	return n
}

// A named window has its own step, aligned in UTC, with every bucket
// present from the one holding the window's start through the one
// holding as_of.
func TestTheOpenedStripOfANamedWindowHasItsStepAndBuckets(t *testing.T) {
	for _, c := range []struct {
		window, step time.Duration
		min, max     int
	}{
		{24 * time.Hour, 30 * time.Minute, 48, 49},
		{7 * 24 * time.Hour, 4 * time.Hour, 42, 43},
		{30 * 24 * time.Hour, 24 * time.Hour, 30, 31},
	} {
		got := openedStrip(openedNow, c.window, []openedAt{{openedNow.Add(-time.Minute), "running", ""}})
		assert.Equal(t, int(c.step.Seconds()), got.StepSeconds)
		assert.GreaterOrEqual(t, len(got.Buckets), c.min, c.window)
		assert.LessOrEqual(t, len(got.Buckets), c.max, c.window)
		assert.Equal(t, openedNow, got.To)
		assert.Equal(t, got.From, got.Buckets[0].At)
		assert.True(t, got.From.Equal(got.From.Truncate(c.step)), "aligned to the step")
		assert.False(t, got.From.After(openedNow.Add(-c.window)))
		for i := 1; i < len(got.Buckets); i++ {
			assert.Equal(t, c.step, got.Buckets[i].At.Sub(got.Buckets[i-1].At))
		}
		last := got.Buckets[len(got.Buckets)-1]
		assert.False(t, last.At.After(openedNow))
		assert.True(t, openedNow.Before(last.At.Add(c.step)), "the last holds as_of")
		assert.Equal(t, 1, last.Counts.Running, "opened a minute ago")
		assert.Equal(t, 1, total(got), "zeros everywhere else")
	}
}

// Without a window the strip starts at the oldest match and takes the
// smallest ladder step that makes at most 48 buckets.
func TestTheOpenedStripOfAnUnboundedSpanPicksTheSmallestLadderStep(t *testing.T) {
	for _, c := range []struct {
		age  time.Duration
		step time.Duration
	}{
		{10 * time.Minute, time.Minute},
		{47 * time.Minute, time.Minute},
		{48*time.Minute + time.Second, 5 * time.Minute},
		{24 * time.Hour, 30 * time.Minute},
		{3 * 24 * time.Hour, 2 * time.Hour},
		{30 * 24 * time.Hour, 24 * time.Hour},
		{89 * 24 * time.Hour, 48 * time.Hour},
	} {
		got := openedStrip(openedNow, 0, []openedAt{{openedNow.Add(-c.age), "closed", ""}, {openedNow, "idle", ""}})
		assert.Equal(t, int(c.step.Seconds()), got.StepSeconds, c.age)
		assert.LessOrEqual(t, len(got.Buckets), 49, c.age)
		assert.Equal(t, got.Buckets[0].Counts.Closed, 1, "the oldest is in the first bucket")
		assert.Zero(t, got.Older)
		assert.Equal(t, 2, total(got))
		assert.Equal(t, 1, got.Buckets[len(got.Buckets)-1].Counts.Idle)
	}
}

// The strip reaches back 90 days at most: older matches are counted in
// Older and in no bucket.
func TestTheOpenedStripCapsItsSpanAndCountsTheOlderMatches(t *testing.T) {
	got := openedStrip(openedNow, 0, []openedAt{{openedNow.Add(-200 * 24 * time.Hour), "archived", ""}, {openedNow.Add(-91 * 24 * time.Hour), "closed", ""}, {openedNow.Add(-time.Hour), "idle", ""}})
	assert.Equal(t, 2, got.Older)
	assert.Equal(t, 48*3600, got.StepSeconds)
	assert.Equal(t, 3, total(got))
	assert.False(t, got.From.Before(openedNow.Add(-AppSessionsOpenedSpan).Add(-48*time.Hour)))
	assert.LessOrEqual(t, len(got.Buckets), 49)
	for _, b := range got.Buckets {
		assert.Zero(t, b.Counts.Archived+b.Counts.Closed)
	}
}

// With no match and no window there is nothing to span.
func TestTheOpenedStripWithNoMatchesIsEmpty(t *testing.T) {
	got := openedStrip(openedNow, 0, nil)
	assert.Equal(t, openedNow, got.From)
	assert.Equal(t, openedNow, got.To)
	assert.Equal(t, 60, got.StepSeconds)
	require.NotNil(t, got.Buckets)
	assert.Empty(t, got.Buckets)
	assert.Zero(t, got.Older)
	// a window with none still draws its zeros
	w := openedStrip(openedNow, 24*time.Hour, nil)
	assert.Len(t, w.Buckets, 49)
	assert.Zero(t, total(w))
}

// A match opened before a named window's first bucket (a filter admitted
// it) is counted in Older.
func TestTheOpenedStripCountsWhatPrecedesItsFirstBucketAsOlder(t *testing.T) {
	got := openedStrip(openedNow, 24*time.Hour, []openedAt{{openedNow.Add(-30 * time.Hour), "closed", ""}})
	assert.Equal(t, 1, got.Older)
}
