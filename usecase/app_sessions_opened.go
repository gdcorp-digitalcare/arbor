package usecase

import (
	"time"

	"github.com/loaapp/arbor/domain"
)

// The Sessions view's strip (docs/console-asks.md A7): the matched
// sessions counted by when each was opened, in buckets of one step, for
// a histogram above the list. It covers the sessions the state counts
// cover (every filter but the states and the paging): each is in exactly
// one bucket or in Older, so the buckets' totals plus Older equal the
// total of the counts, and with Older 0 each state's buckets sum to its
// count. The closed and the archived are split again by their outcome
// (ClosedBy, ArchivedBy), each split summing to its state's count.

// AppSessionsOpenedSpan caps how far back an unbounded query's strip
// reaches; matches opened before it are counted in Older alone.
const AppSessionsOpenedSpan = 90 * 24 * time.Hour

// appSessionsOpenedBuckets is the most buckets the step ladder allows a
// span (the bucket holding as_of may make one more).
const appSessionsOpenedBuckets = 48

// openedLadder is the steps an unbounded span picks from, smallest first.
var openedLadder = []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour,
	2 * time.Hour, 4 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour, 48 * time.Hour}

// openedWindows is the step of each window the view names.
var openedWindows = map[time.Duration]time.Duration{24 * time.Hour: 30 * time.Minute, 7 * 24 * time.Hour: 4 * time.Hour, 30 * 24 * time.Hour: 24 * time.Hour}

// AppSessionOpenedCounts is a bucket's sessions by derived state (the
// chips' states, zeros included).
type AppSessionOpenedCounts struct {
	Running  int `json:"running"`
	Idle     int `json:"idle"`
	Waiting  int `json:"waiting"`
	Parked   int `json:"parked"`
	Closed   int `json:"closed"`
	Archived int `json:"archived"`
}

// AppSessionOutcomes is ended sessions by their outcome's status, as
// the view's outcome filter reads it (AppViews.outcome; an archived
// one's from its archive record): succeeded, failed, cancelled and
// closed (ended by the sweeper, domain.OutcomeClosed), and None, a
// session with no outcome, which the filter never matches. Zeros
// included; the five sum to the state's count.
type AppSessionOutcomes struct {
	Succeeded int `json:"succeeded"`
	Failed    int `json:"failed"`
	Cancelled int `json:"cancelled"`
	Closed    int `json:"closed"`
	None      int `json:"none"`
}

// add counts one session by its outcome's status (none for no outcome,
// or a status the view does not know, so the split still sums).
func (c *AppSessionOutcomes) add(status string) { c.addN(status, 1) }

// addN counts n sessions by their outcome's status.
func (c *AppSessionOutcomes) addN(status string, n int) {
	switch status {
	case domain.OutcomeSucceeded:
		c.Succeeded += n
	case domain.OutcomeFailed:
		c.Failed += n
	case domain.OutcomeCancelled:
		c.Cancelled += n
	case domain.OutcomeClosed:
		c.Closed += n
	default:
		c.None += n
	}
}

// outcomeStatus is an outcome's status, "" for none.
func outcomeStatus(o *domain.Outcome) string {
	if o == nil {
		return ""
	}
	return o.Status
}

// AppSessionOpenedBucket is the sessions opened from At for one step:
// by state, and the closed and the archived by outcome.
type AppSessionOpenedBucket struct {
	At         time.Time              `json:"at"`
	Counts     AppSessionOpenedCounts `json:"counts"`
	ClosedBy   AppSessionOutcomes     `json:"closed_by"`
	ArchivedBy AppSessionOutcomes     `json:"archived_by"`
}

// AppSessionsOpened is the strip: buckets of Step from From through the
// one holding To (the view's as_of, so the last is partial), the matches
// opened before From in Older. Exact at any size: the store's tally counts
// every match (K-16).
type AppSessionsOpened struct {
	From        time.Time                `json:"from"`
	To          time.Time                `json:"to"`
	StepSeconds int                      `json:"step_seconds"`
	Buckets     []AppSessionOpenedBucket `json:"buckets"`
	Older       int                      `json:"older"`
}

// openedPlan is the strip's window and step, planned from the as_of, the
// window and the oldest match before any bucket is counted: the store
// counts the buckets (TallyQuery From and Step), fill lays them out.
type openedPlan struct {
	asOf  time.Time
	From  time.Time
	Step  time.Duration
	N     int  // the buckets, the one holding as_of the last
	Empty bool // an unbounded strip with no match: no bucket to count
}

// planOpened plans the strip as of asOf. A named window (24h, 7d, 30d)
// starts at asOf less it and has its own step; no window starts at the
// oldest match (nil for none), at most AppSessionsOpenedSpan back, with the
// smallest ladder step that makes at most 48 buckets. Buckets are aligned
// to the step in UTC.
func planOpened(asOf time.Time, window time.Duration, oldest *time.Time) openedPlan {
	asOf = asOf.UTC()
	start := asOf.Add(-window)
	if window <= 0 {
		start = asOf
		if oldest != nil {
			start = laterOf(oldest.UTC(), asOf.Add(-AppSessionsOpenedSpan))
		}
	}
	span := max(asOf.Sub(start), 0)
	step, ok := openedWindows[window]
	if window <= 0 || !ok {
		step = openedLadder[len(openedLadder)-1]
		for _, c := range openedLadder {
			if (span+c-1)/c <= appSessionsOpenedBuckets {
				step = c
				break
			}
		}
	}
	p := openedPlan{asOf: asOf, Step: step}
	if window <= 0 && oldest == nil {
		p.From, p.Empty = asOf, true
		return p
	}
	p.From = start.Truncate(step)
	p.N = int(asOf.Sub(p.From)/step) + 1
	return p
}

// fill is the strip from the store's buckets and the matches older than
// its start. A bucket past the last (a clock ahead of as_of) is counted in
// the last.
func (p openedPlan) fill(bs []domain.SessionTallyBucket, older int) AppSessionsOpened {
	out := AppSessionsOpened{To: p.asOf, From: p.From, StepSeconds: int(p.Step / time.Second), Buckets: []AppSessionOpenedBucket{}, Older: older}
	for i := 0; i < p.N; i++ {
		out.Buckets = append(out.Buckets, AppSessionOpenedBucket{At: p.From.Add(time.Duration(i) * p.Step)})
	}
	for _, m := range bs {
		i := min(int(m.At.UTC().Sub(p.From)/p.Step), p.N-1)
		b := &out.Buckets[i]
		c := &b.Counts
		switch m.State {
		case domain.SessionChipRunning:
			c.Running += m.Count
		case domain.SessionChipIdle:
			c.Idle += m.Count
		case domain.SessionChipWaiting:
			c.Waiting += m.Count
		case domain.SessionChipParked:
			c.Parked += m.Count
		case domain.SessionChipClosed:
			c.Closed += m.Count
			b.ClosedBy.addN(m.Outcome, m.Count)
		case domain.SessionChipArchived:
			c.Archived += m.Count
			b.ArchivedBy.addN(m.Outcome, m.Count)
		}
	}
	return out
}

func laterOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
