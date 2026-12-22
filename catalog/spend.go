package catalog

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// SpendRecord is the final meter of one ended session, as the node records
// it when the session ends (docs/2026-10-05-design-rollout.md §6): what its app, revision,
// and ingress cost, kept after the session's rows are archived or purged,
// and when it was spent (Spent: by the hour its steps committed in), so a
// day's money is the day it was spent, whenever the session opened.
type SpendRecord struct {
	Session  string
	App      string
	Revision int
	// Ingress is the ingress the session was opened through (its label
	// "arbor.ingress", docs/2026-10-23-design-ingress.md §3.3); "" for a session no
	// ingress opened (an explicit open, a replay).
	Ingress string
	// Opened is when the session was created: the day its session count
	// is under.
	Opened      time.Time
	ModelMicros int64
	ToolMicros  int64
	// Spent is the session's money by the UTC hour it was spent in
	// (SpendHoursOf its steps); none puts the totals above on the day it
	// opened.
	Spent []SpendHour
}

// SpendHour is what a session spent in one UTC hour: the hour, the first
// commit in it (the instant a reader counts it at), the money, the tokens
// and the calls.
type SpendHour struct {
	Hour        time.Time
	At          time.Time
	ModelMicros int64
	ToolMicros  int64
	TokensIn    int64
	TokensOut   int64
	Calls       int64
}

// SpendHourRow is one session's hour as a read returns it, with what the
// session ran.
type SpendHourRow struct {
	Session  string
	App      string
	Revision int
	Ingress  string
	SpendHour
}

// SpendHoursOf is what steps spent by the UTC hour they committed in,
// oldest first; an hour that spent nothing is left out.
func SpendHoursOf(steps []domain.TurnStep) []SpendHour {
	by := map[time.Time]*SpendHour{}
	for _, st := range steps {
		sp := domain.SpendOf(st.Meter)
		if sp.LLMMicros == 0 && sp.ToolMicros == 0 {
			continue
		}
		at := st.CommittedAt.UTC()
		h := at.Truncate(time.Hour)
		x := by[h]
		if x == nil {
			x = &SpendHour{Hour: h, At: at}
			by[h] = x
		}
		if at.Before(x.At) {
			x.At = at
		}
		x.ModelMicros += sp.LLMMicros
		x.ToolMicros += sp.ToolMicros
		x.TokensIn += st.Meter.Get(domain.CounterTokensIn)
		x.TokensOut += st.Meter.Get(domain.CounterTokensOut)
		x.Calls += sp.Calls
	}
	out := make([]SpendHour, 0, len(by))
	for _, x := range by {
		out = append(out, *x)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Hour.Before(out[j].Hour) })
	return out
}

// SpendDays is where a record's money goes: by the day of each hour it
// was spent in, or the day it opened when it says no hours.
func (r SpendRecord) SpendDays() map[string][2]int64 {
	out := map[string][2]int64{}
	if len(r.Spent) == 0 {
		out[SpendDay(r.Opened)] = [2]int64{r.ModelMicros, r.ToolMicros}
		return out
	}
	for _, h := range r.Spent {
		d := SpendDay(h.Hour)
		v := out[d]
		out[d] = [2]int64{v[0] + h.ModelMicros, v[1] + h.ToolMicros}
	}
	return out
}

// SpendDay is the UTC date of t, "2006-01-02": the day a record's money
// is counted under (an hour's), and its session (the day it opened).
func SpendDay(opened time.Time) string { return opened.UTC().Format("2006-01-02") }

// SpendRow is the sum of the recorded sessions of one (app, revision,
// ingress) on one day: the sessions opened that day, and the money spent
// that day.
type SpendRow struct {
	App         string
	Revision    int
	Ingress     string
	Day         string // "2006-01-02", UTC
	Sessions    int
	ModelMicros int64
	ToolMicros  int64
	TotalMicros int64
}

// Spend is the catalog's record of what ended sessions cost, by day, which
// outlives the sessions' rows (a purge removes them). Every method is
// atomic on its own; a done context is refused as unavailable.
type Spend interface {
	// RecordSpend adds the session's final meter to its (app, revision,
	// ingress, day) row, once: a session already recorded is a no-op
	// (recorded false), so a delivery that is made again counts nothing
	// twice.
	RecordSpend(ctx context.Context, r SpendRecord) (recorded bool, err error)
	// ReadSpend lists the rows of an app ("" every app) on or after the UTC
	// day of since (zero: every day), ordered by app, revision, ingress,
	// day. A caller groups them by what it is asked for (by revision, by
	// ingress) by summing.
	ReadSpend(ctx context.Context, app string, since time.Time) ([]SpendRow, error)
	// SpendRecorded is which of the sessions have been recorded (the
	// others, ended or not, are not in the rows ReadSpend sums).
	SpendRecorded(ctx context.Context, sessions []string) (map[string]bool, error)
	// ReadSpendHours lists the recorded sessions' hours of an app (""
	// every app) from the UTC hour of since on (zero: every hour), ordered
	// by hour, then session: what a spend page counts for a session whose
	// steps it can no longer read (archived, purged).
	ReadSpendHours(ctx context.Context, app string, since time.Time) ([]SpendHourRow, error)
}
