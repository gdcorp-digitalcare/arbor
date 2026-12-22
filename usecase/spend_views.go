package usecase

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The spend pages (docs/2026-11-08-design-console-views.md §3, §4, §6.1 "Environment
// Spend", "App Spend"): store-backed like the home's figures, from the
// committed steps of the sessions active over the span read (each step's
// cost records at its commit time; ActivitySessions sessions and a
// session's ActivitySteps steps at most, Truncated past them). A session
// whose steps are gone (archived, purged) counts from the catalog's spend
// record, by the hour it spent in (spendScan.recorded): its money in the
// strip, the rate, the chart and the cuts by app, revision and ingress,
// never in the cuts by actor, model, tool or partition, which the record
// does not keep (an hour keeps its calls as a count).

// SpendWindows are the windows a spend page reads, with their chart's
// bucket: an hour for 24h, three for 72h, six for 7d, twelve for 14d, a
// day for 1m.
var spendWindows = []struct {
	Name   string
	Span   time.Duration
	Bucket time.Duration
}{
	{"24h", 24 * time.Hour, time.Hour},
	{"72h", 72 * time.Hour, 3 * time.Hour},
	{"7d", 7 * 24 * time.Hour, 6 * time.Hour},
	{"14d", 14 * 24 * time.Hour, 12 * time.Hour},
	{"1m", 30 * 24 * time.Hour, 24 * time.Hour},
}

// SpendQuery names the window (default 24h) and the operator's day.
type SpendQuery struct {
	DayQuery
	Window string
}

// SpendStrip is one window's spend and its prior equal span's.
type SpendStrip struct {
	Window      string `json:"window"`
	SpentMicros int64  `json:"spent_micros"`
	PriorMicros int64  `json:"prior_micros"`
}

// SpendRate is the burn: per hour over the last three whole hours, the
// month so far, the month projected at the last seven days' daily mean,
// and last month whole.
type SpendRate struct {
	PerHourMicros        int64 `json:"per_hour_micros"`
	MonthToDateMicros    int64 `json:"month_to_date_micros"`
	MonthProjectedMicros int64 `json:"month_projected_micros"`
	LastMonthMicros      int64 `json:"last_month_micros"`
}

// SpendSeries is one series of the chart: its buckets and the prior
// span's.
type SpendSeries struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Buckets []int64 `json:"buckets"`
	Prior   []int64 `json:"prior"`
}

// SpendChart is the chosen window's chart: from Start, BucketMS a bucket,
// the last still filling.
type SpendChart struct {
	Start    time.Time     `json:"start"`
	BucketMS int64         `json:"bucket_ms"`
	Series   []SpendSeries `json:"series"`
}

// SpendKeyed is a key's spend in the window and the prior span.
type SpendKeyed struct {
	Name        string `json:"name"`
	SpentMicros int64  `json:"spent_micros"`
	PriorMicros int64  `json:"prior_micros"`
}

// SpendModel is a model's spend in the window and the prior span.
type SpendModel struct {
	// Provider is the fleet's provider record the model config named
	// (docs/2026-10-08-design-providers.md); absent for a config that says everything
	// itself. API is the kind of API that served it (responses, chat,
	// anthropic, or another the node registers).
	Provider    string `json:"provider,omitempty"`
	API         string `json:"api,omitempty"`
	Model       string `json:"model"`
	SpentMicros int64  `json:"spent_micros"`
	PriorMicros int64  `json:"prior_micros"`
}

// EnvSpend is views/spend.
type EnvSpend struct {
	Env       string       `json:"env,omitempty"`
	AsOf      time.Time    `json:"as_of"`
	Window    string       `json:"window"`
	Strip     []SpendStrip `json:"strip"`
	Rate      SpendRate    `json:"rate"`
	Unpriced  int64        `json:"unpriced"`
	Chart     SpendChart   `json:"chart"`
	Apps      []SpendKeyed `json:"apps"`
	Models    []SpendModel `json:"models"`
	Truncated bool         `json:"truncated,omitempty"`
}

// spendCall is one priced call of a step.
type spendCall struct {
	kind, name, provider string
	api                  string
	micros               int64
	tokensIn, tokensOut  int64
}

// spendStep is one committed step as the spend pages read it.
type spendStep struct {
	at                 time.Time
	session            *activitySession
	agent              string
	final              bool
	cost, model, tool  int64
	unpriced           int64
	tokensIn, tokensOt int64
	calls              []spendCall
	// recorded is a recorded hour's calls (spendScan.recorded), which it
	// keeps as a count, not one by one
	recorded int64
}

// spendScan is the steps of the sessions of app ("" every app) active
// since since.
type spendScan struct {
	sessions  []activitySession
	steps     []spendStep
	truncated bool
}

func scanSpend(ctx context.Context, coord ActivityCoord, spend catalog.Spend, app string, since time.Time, stepLimit int) (spendScan, error) {
	ss, truncated, err := gatherActivity(ctx, coord, app, since, stepLimit)
	if err != nil {
		return spendScan{}, err
	}
	out := spendScan{sessions: ss, truncated: truncated}
	if err := out.recorded(ctx, spend, app, since); err != nil {
		return spendScan{}, err
	}
	for i := range out.sessions {
		s := &out.sessions[i]
		for _, st := range s.steps {
			if st.CommittedAt.Before(since) {
				continue
			}
			x := spendStep{at: st.CommittedAt, session: s, agent: st.AgentID, final: st.Final, cost: st.Meter.Get(domain.CounterCostMicros),
				model: st.Meter.Get(domain.CounterModelMicros), tool: st.Meter.Get(domain.CounterToolMicros), unpriced: st.Meter.Get(domain.CounterUnpricedCalls),
				tokensIn: st.Meter.Get(domain.CounterTokensIn), tokensOt: st.Meter.Get(domain.CounterTokensOut)}
			providers := providersOf(st.Entries)
			for _, c := range domain.StepCallsOf(st.Entries, st.Notes) {
				served := providers[c.Name]
				sc := spendCall{kind: c.Kind, name: c.Name, provider: served.Record, api: served.Provider, micros: c.Cost.Total}
				if c.Usage != nil {
					sc.tokensIn, sc.tokensOut = c.Usage.Input+c.Usage.CacheRead+c.Usage.CacheWrite, c.Usage.Output
				}
				x.calls = append(x.calls, sc)
			}
			out.steps = append(out.steps, x)
		}
	}
	return out, nil
}

// recorded adds the spend record's hours of the sessions whose steps the
// scan did not read (archived: their rows are in the archive file;
// purged: gone), each hour one step at its first commit, carrying its
// money and what its session ran (app, revision, ingress), so a page reads
// the same totals before and after an archive or a purge. What the record
// does not keep (each call, the actor, the partition, the turns) is not
// there for those sessions.
func (s *spendScan) recorded(ctx context.Context, spend catalog.Spend, app string, since time.Time) error {
	if spend == nil {
		return nil
	}
	hours, err := spend.ReadSpendHours(ctx, app, since)
	if err != nil {
		return err
	}
	read := map[string]bool{}
	for _, x := range s.sessions {
		if x.session.Status != domain.SessionArchived {
			read[x.session.ID] = true
		}
	}
	by := map[string]*activitySession{}
	var order []string
	for _, h := range hours {
		if read[h.Session] {
			continue
		}
		if by[h.Session] == nil {
			ses := domain.Session{ID: h.Session, Status: domain.SessionClosed, Definition: domain.Definition{App: h.App, Revision: h.Revision}}
			if h.Ingress != "" {
				ses.Labels = map[string]string{domain.LabelIngress: h.Ingress}
			}
			by[h.Session] = &activitySession{session: ses}
			order = append(order, h.Session)
		}
	}
	// the sessions first, so the steps point into a slice that no longer grows
	base := len(s.sessions)
	for _, id := range order {
		s.sessions = append(s.sessions, *by[id])
	}
	at := map[string]*activitySession{}
	for i, id := range order {
		at[id] = &s.sessions[base+i]
	}
	for _, h := range hours {
		x := at[h.Session]
		if x == nil || h.At.Before(since) {
			continue
		}
		s.steps = append(s.steps, spendStep{at: h.At, session: x, cost: h.ModelMicros + h.ToolMicros, model: h.ModelMicros, tool: h.ToolMicros,
			tokensIn: h.TokensIn, tokensOt: h.TokensOut, recorded: h.Calls})
	}
	return nil
}

// providersOf is what served each model a step's items name: the API and
// the fleet's provider record.
func providersOf(entries json.RawMessage) map[string]domain.Served {
	var items []domain.Item
	out := map[string]domain.Served{}
	if json.Unmarshal(entries, &items) != nil {
		return out
	}
	for _, it := range items {
		if it.Arbor != nil && it.Arbor.Served != nil {
			out[it.Arbor.Served.Model] = *it.Arbor.Served
		}
	}
	return out
}

// sum is the cost of the steps in [from, to) that keep says.
func (s spendScan) sum(from, to time.Time, keep func(spendStep) bool) int64 {
	var n int64
	for _, st := range s.steps {
		if !st.at.Before(from) && st.at.Before(to) && (keep == nil || keep(st)) {
			n += st.cost
		}
	}
	return n
}

// spendFrame is a page's frame: its window, its span and its chart's
// buckets, counted from the operator's midnight.
type spendFrame struct {
	name                 string
	span, bucket         time.Duration
	now                  time.Time
	from, to             time.Time // the window: [now-span, now]
	chartStart, chartEnd time.Time
	n                    int
	since                time.Time // the earliest instant any part reads
	monthStart, lastMon  time.Time
}

func frameOf(q SpendQuery, now time.Time) (spendFrame, error) {
	name := q.Window
	if name == "" {
		name = "24h"
	}
	f := spendFrame{name: name, now: now}
	ok := false
	for _, w := range spendWindows {
		if w.Name == name {
			f.span, f.bucket, ok = w.Span, w.Bucket, true
		}
	}
	if !ok {
		return f, domain.Invalid("the window is one of 24h, 72h, 7d, 14d, 1m", domain.FieldDetail("window", "enum", "24h | 72h | 7d | 14d | 1m"))
	}
	f.from, f.to = now.Add(-f.span), now.Add(time.Nanosecond)
	day := q.start(now)
	k := max(int((now.Sub(day)+f.bucket-1)/f.bucket), 1)
	f.chartEnd = day.Add(time.Duration(k) * f.bucket)
	f.chartStart = f.chartEnd.Add(-f.span)
	f.n = int(f.span / f.bucket)
	loc := time.UTC
	if q.Zone != nil {
		loc = q.Zone
	}
	local := now.In(loc)
	f.monthStart = time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, loc)
	f.lastMon = f.monthStart.AddDate(0, -1, 0)
	f.since = now.Add(-2 * 30 * 24 * time.Hour)
	if f.lastMon.Before(f.since) {
		f.since = f.lastMon
	}
	if s := f.chartStart.Add(-f.span); s.Before(f.since) {
		f.since = s
	}
	return f, nil
}

func (f spendFrame) strip(s spendScan, keep func(spendStep) bool) []SpendStrip {
	out := []SpendStrip{}
	for _, w := range spendWindows {
		from := f.now.Add(-w.Span)
		out = append(out, SpendStrip{Window: w.Name, SpentMicros: s.sum(from, f.to, keep), PriorMicros: s.sum(from.Add(-w.Span), from, keep)})
	}
	return out
}

func (f spendFrame) rate(s spendScan, keep func(spendStep) bool) SpendRate {
	hour := f.now.Truncate(time.Hour)
	r := SpendRate{PerHourMicros: s.sum(hour.Add(-3*time.Hour), hour, keep) / 3, MonthToDateMicros: s.sum(f.monthStart, f.to, keep),
		LastMonthMicros: s.sum(f.lastMon, f.monthStart, keep)}
	daily := float64(s.sum(f.now.Add(-7*24*time.Hour), f.to, keep)) / 7
	left := f.monthStart.AddDate(0, 1, 0).Sub(f.now).Hours() / 24
	r.MonthProjectedMicros = r.MonthToDateMicros + int64(daily*left)
	return r
}

// series is the chart's series, one per key the steps carry (key ""
// leaves a step out), in the order keys first appear, largest first.
func (f spendFrame) series(s spendScan, key func(spendStep) (string, string)) []SpendSeries {
	idx := map[string]int{}
	var out []SpendSeries
	add := func(st spendStep, prior bool) {
		k, label := key(st)
		if k == "" {
			return
		}
		start := f.chartStart
		if prior {
			start = start.Add(-f.span)
		}
		b := int(st.at.Sub(start) / f.bucket)
		if st.at.Before(start) || b >= f.n {
			return
		}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, SpendSeries{Key: k, Label: label, Buckets: make([]int64, f.n), Prior: make([]int64, f.n)})
		}
		if prior {
			out[i].Prior[b] += st.cost
		} else {
			out[i].Buckets[b] += st.cost
		}
	}
	for _, st := range s.steps {
		add(st, false)
		add(st, true)
	}
	total := func(x SpendSeries) (n int64) {
		for _, v := range x.Buckets {
			n += v
		}
		return
	}
	sort.SliceStable(out, func(i, j int) bool { return total(out[i]) > total(out[j]) })
	if out == nil {
		out = []SpendSeries{}
	}
	return out
}

// keyed is the window's and the prior span's spend by key, largest first.
func (f spendFrame) keyed(s spendScan, key func(spendStep) string) []SpendKeyed {
	idx := map[string]int{}
	out := []SpendKeyed{}
	for _, st := range s.steps {
		k := key(st)
		in, prior := !st.at.Before(f.from) && st.at.Before(f.to), !st.at.Before(f.from.Add(-f.span)) && st.at.Before(f.from)
		if k == "" || (!in && !prior) {
			continue
		}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, SpendKeyed{Name: k})
		}
		if in {
			out[i].SpentMicros += st.cost
		} else {
			out[i].PriorMicros += st.cost
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SpentMicros > out[j].SpentMicros })
	return out
}

// models is the window's and the prior span's model spend, by provider and
// model, largest first.
func (f spendFrame) models(s spendScan) []SpendModel {
	idx := map[[3]string]int{}
	out := []SpendModel{}
	for _, st := range s.steps {
		in, prior := !st.at.Before(f.from) && st.at.Before(f.to), !st.at.Before(f.from.Add(-f.span)) && st.at.Before(f.from)
		if !in && !prior {
			continue
		}
		for _, c := range st.calls {
			if c.kind != domain.CostKindLLM {
				continue
			}
			k := [3]string{c.provider, c.api, c.name}
			i, ok := idx[k]
			if !ok {
				i = len(out)
				idx[k] = i
				out = append(out, SpendModel{Provider: c.provider, API: c.api, Model: c.name})
			}
			if in {
				out[i].SpentMicros += c.micros
			} else {
				out[i].PriorMicros += c.micros
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SpentMicros > out[j].SpentMicros })
	return out
}

func (f spendFrame) unpriced(s spendScan) int64 {
	var n int64
	for _, st := range s.steps {
		if !st.at.Before(f.from) && st.at.Before(f.to) {
			n += st.unpriced
		}
	}
	return n
}

// Spend runs views/spend.
func (u EnvViews) Spend(ctx context.Context, q SpendQuery) (EnvSpend, error) {
	now := u.Clock.Now()
	f, err := frameOf(q, now)
	if err != nil {
		return EnvSpend{}, err
	}
	s, err := scanSpend(ctx, u.Coord, u.Catalog, "", f.since, u.ActivitySteps)
	if err != nil {
		return EnvSpend{}, err
	}
	app := func(st spendStep) string { return st.session.session.App }
	return EnvSpend{Env: u.Name, AsOf: now, Window: f.name, Strip: f.strip(s, nil), Rate: f.rate(s, nil), Unpriced: f.unpriced(s),
		Chart: SpendChart{Start: f.chartStart, BucketMS: f.bucket.Milliseconds(), Series: f.series(s, func(st spendStep) (string, string) { return app(st), app(st) })},
		Apps:  f.keyed(s, app), Models: f.models(s), Truncated: s.truncated}, nil
}
