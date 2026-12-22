package usecase

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The admin views (model.md §11 "Metrics and views"): page projections the
// operator UI renders as they come, one per page, so the UI does no
// aggregation of its own. Every view but sessions reads the instruments:
// this node's in-memory metric store (scope node) or the account every
// fresh node publishes in its reflection (scope fleet). Sessions reads the
// coordination store: a session's rollups are the ledger's, not metrics'.
const (
	ViewProcess  = "process"
	ViewRuntime  = "runtime"
	ViewLLM      = "llm"
	ViewTools    = "tools"
	ViewSessions = "sessions"
)

// Scopes of a view.
const (
	ScopeNode  = "node"
	ScopeFleet = "fleet"
)

// Instrument names and attribute keys the views read. The instrument names
// are the telemetry package's (telemetry/facets.go), the same constants the
// node's reflection carries them by (telemetry.ReflectedBy); the attribute
// keys mirror its facets, and a view test fails when they drift.
const (
	mProcessCPU     = telemetry.MetricProcessCPU
	mProcessRSS     = telemetry.MetricProcessRSS
	mProcessHeap    = telemetry.MetricProcessHeap
	mProcessGo      = telemetry.MetricProcessGoroutines
	mProcessGCPause = telemetry.MetricProcessGCPause
	mProcessFDs     = telemetry.MetricProcessFDs
	mClaims         = telemetry.MetricRuntimeClaims
	mTurns          = telemetry.MetricRuntimeTurns
	mHibernates     = telemetry.MetricRuntimeHibernates
	mParks          = telemetry.MetricRuntimeParks
	mLeaseLost      = telemetry.MetricRuntimeLeaseLost
	mResidents      = telemetry.MetricRuntimeResidents
	mTurnTime       = telemetry.MetricRuntimeTurnTime
	mLLMCalls       = telemetry.MetricLLMCalls
	mLLMCost        = telemetry.MetricLLMCostMicros
	mLLMUnpriced    = telemetry.MetricLLMUnpriced
	mLLMTokens      = telemetry.MetricLLMTokens
	mLLMLatency     = telemetry.MetricLLMLatency
	mToolCalls      = telemetry.MetricToolCalls
	mToolLatency    = telemetry.MetricToolLatency

	aNode         = "node.id"
	aApp          = "bundle.app"
	aDefinition   = "agent.definition_urn"
	aProvider     = "llm.provider"
	aModel        = "llm.model"
	aRequestModel = "llm.request_model"
	aOutcome      = "llm.outcome"
	aDirection    = "llm.token.direction"
	aTool         = "gen_ai.tool.name"
	aToolOutcome  = "tool.outcome"
	aExit         = "turn.exit"
	aParkReason   = "park.reason"
)

// ViewSpec is one view as the UI's switcher lists it: the dimensions it
// groups by (the first is the default), the scopes it answers, the values
// its rows carry and the series it draws (node scope).
type ViewSpec struct {
	View   string
	Dims   []string
	Scopes []string
	Values []string
	Series []string
}

// Views lists the views.
func Views() []ViewSpec {
	both := []string{ScopeNode, ScopeFleet}
	return []ViewSpec{
		{View: ViewProcess, Dims: []string{"node"}, Scopes: both,
			Values: []string{"cpu_pct", "rss_bytes", "heap_bytes", "goroutines", "gc_pause_pct", "fds"},
			Series: []string{"cpu_pct", "rss_bytes", "heap_bytes", "goroutines", "gc_pause_pct", "fds"}},
		{View: ViewRuntime, Dims: []string{"definition", "app", "node"}, Scopes: both,
			Values: []string{"claims", "claims_per_s", "turns", "turns_per_s", "turns.<exit>", "residents", "hibernates", "parks", "parks.<reason>", "lease_lost", "turn_p50", "turn_p95"},
			Series: []string{"claims_per_s", "turns_per_s"}},
		{View: ViewLLM, Dims: []string{"model", "provider", "app", "definition", "node"}, Scopes: both,
			Values: []string{"calls", "calls_per_s", "errors", "error_rate", "tokens_in", "tokens_out", "tokens_cache_read", "tokens_cache_write", "cost_micros", "unpriced", "latency_p50", "latency_p95", "latency_p99"},
			Series: []string{"calls_per_s", "tokens_per_s", "cost_micros_per_s"}},
		{View: ViewTools, Dims: []string{"tool", "app", "definition", "node"}, Scopes: both,
			Values: []string{"calls", "calls_per_s", "ok", "error", "blocked", "denied", "ok_rate", "error_rate", "blocked_rate", "latency_p50", "latency_p95"},
			Series: []string{"calls_per_s"}},
		{View: ViewSessions, Dims: []string{"app"}, Scopes: both,
			Values: []string{"spent_micros", "spent_total_micros", "budget_micros", "calls", "llm_calls", "tool_calls", "tokens_in", "tokens_out", "tokens_cached", "steps", "last_active_ms"}},
	}
}

// ViewQuery selects a view. Empty fields take defaults: window 15m, the
// view's first dimension, scope node.
type ViewQuery struct {
	View   string
	Window string // one of telemetry.MetricWindows()
	By     string
	App    string // keep only this app's series (not process)
	Scope  string // node | fleet
}

// ViewResult is a view: rows for its table, series for its sparklines
// (node scope only).
type ViewResult struct {
	View, Window, By, Scope string
	AsOf                    time.Time
	Rows                    []ViewRow
	Series                  []ViewSeries
}

// ViewRow is one group: its dimension values and its numbers. In fleet
// scope a latency quantile is the largest of the nodes' and its name says
// so (latency_p95_max).
type ViewRow struct {
	Key    map[string]string
	Values map[string]float64
}

// ViewSeries is one sparkline: a value over the window, oldest first.
type ViewSeries struct {
	Name   string
	Points []telemetry.ViewPoint
}

// MetricsReader is this node's in-memory metric store, as the views read
// it.
type MetricsReader interface {
	Window(ctx context.Context, d time.Duration) ([]telemetry.MetricSample, error)
	Series(ctx context.Context, name string, since time.Time) ([]telemetry.ViewSeries, error)
}

// FleetReader lists the nodes' reflections (ListNodes is one).
type FleetReader interface {
	Do(ctx context.Context) ([]NodeStatus, error)
}

// ReadView answers the admin views. Store is this node's metrics (nil:
// node scope answers unavailable), Fleet the nodes' reflections (nil:
// fleet scope answers unavailable), Coord the sessions view's source.
// It is an operator's view: the edge admits it by coarse scope.
type ReadView struct {
	Store MetricsReader
	Fleet FleetReader
	Coord interface {
		domain.Sessions
		domain.Ledger
	}
	Clock domain.Clock
	Node  string // this node's id: the node of a node-scope series that names none
	// MaxSessions bounds the sessions view's rows; 0 = 200.
	MaxSessions int
	// MaxSteps bounds the steps one session's row reads (its newest of the
	// window); 0 = 10,000.
	MaxSteps int
}

// Do runs the query.
func (u ReadView) Do(ctx context.Context, q ViewQuery) (ViewResult, error) {
	var spec *ViewSpec
	for _, s := range Views() {
		if s.View == q.View {
			spec = &s
		}
	}
	if spec == nil {
		return ViewResult{}, domain.NotFound("view", q.View)
	}
	if q.Window == "" {
		q.Window = "15m"
	}
	d, ok := telemetry.MetricWindow(q.Window)
	if !ok {
		return ViewResult{}, domain.Invalid("unknown window", domain.FieldDetail("window", "enum", q.Window+" (5m|15m|1h|24h)"))
	}
	if q.By == "" {
		q.By = spec.Dims[0]
	}
	if !contains(spec.Dims, q.By) {
		return ViewResult{}, domain.Invalid("the view cannot group by that", domain.FieldDetail("by", "enum", q.By+" ("+strings.Join(spec.Dims, "|")+")"))
	}
	if q.Scope == "" {
		q.Scope = ScopeNode
	}
	if !contains(spec.Scopes, q.Scope) {
		return ViewResult{}, domain.Invalid("unknown scope", domain.FieldDetail("scope", "enum", q.Scope+" (node|fleet)"))
	}
	now := u.Clock.Now()
	res := ViewResult{View: q.View, Window: q.Window, By: q.By, Scope: q.Scope, AsOf: now, Rows: []ViewRow{}}
	if q.View == ViewSessions {
		rows, err := u.sessions(ctx, q.App, now.Add(-d))
		if err != nil {
			return ViewResult{}, err
		}
		res.Rows = rows
		return res, nil
	}
	samples, err := u.samples(ctx, q, d)
	if err != nil {
		return ViewResult{}, err
	}
	fleet := q.Scope == ScopeFleet
	res.Rows = aggregate(q.View, q.By, samples, d.Seconds(), fleet)
	if !fleet {
		if res.Series, err = u.series(ctx, q, now.Add(-d)); err != nil {
			return ViewResult{}, err
		}
	}
	return res, nil
}

// samples are the window's samples in scope, filtered by app, each naming
// its node.
func (u ReadView) samples(ctx context.Context, q ViewQuery, d time.Duration) ([]telemetry.MetricSample, error) {
	var out []telemetry.MetricSample
	keep := func(s telemetry.MetricSample, node string) {
		if q.App != "" && q.View != ViewProcess && s.Attrs[aApp] != q.App {
			return
		}
		if s.Attrs[aNode] == "" {
			attrs := make(map[string]string, len(s.Attrs)+1)
			for k, v := range s.Attrs {
				attrs[k] = v
			}
			attrs[aNode] = node
			s.Attrs = attrs
		}
		out = append(out, s)
	}
	if q.Scope == ScopeFleet {
		if u.Fleet == nil {
			return nil, domain.New("unavailable.fleet", "this node has no fleet view")
		}
		nodes, err := u.Fleet.Do(ctx)
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if n.Stale {
				continue
			}
			for _, s := range telemetry.DecodeMetricSamples(n.Metrics, q.Window) {
				keep(s, n.ID)
			}
		}
		return out, nil
	}
	if u.Store == nil {
		return nil, domain.New("unavailable.metrics", "this node keeps no metrics in memory")
	}
	ss, err := u.Store.Window(ctx, d)
	if err != nil {
		return nil, err
	}
	for _, s := range ss {
		keep(s, u.Node)
	}
	return out, nil
}

// dimAttr reads a sample's value for a view dimension.
func dimAttr(s telemetry.MetricSample, dim string) string {
	switch dim {
	case "node":
		return s.Attrs[aNode]
	case "app":
		return s.Attrs[aApp]
	case "definition":
		return s.Attrs[aDefinition]
	case "provider":
		return s.Attrs[aProvider]
	case "model":
		if m := s.Attrs[aModel]; m != "" {
			return modelFamily(m)
		}
		return modelFamily(s.Attrs[aRequestModel]) // a sample from before the gateway stamped llm.model on every series (the soak rerun, 2026-10-02)
	case "tool":
		return s.Attrs[aTool]
	}
	return ""
}

// datedSnapshot matches a provider's dated snapshot suffix, e.g. the
// "-2025-04-14" in "gpt-4.1-mini-2025-04-14".
var datedSnapshot = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)

// modelFamily is a model name with any dated snapshot suffix stripped, so
// the alias a caller asked for (gpt-4.1-mini) groups with the dated
// snapshot that served it (gpt-4.1-mini-2025-04-14): one row, not two. The
// gateway now stamps every llm series with the same llm.model (what
// served), but a node's in-memory samples from before that fix, or a
// provider's own mixed naming, still need this to land on one row.
func modelFamily(m string) string {
	return datedSnapshot.ReplaceAllString(m, "")
}

// group accumulates one row: counters and gauges add, histograms merge.
type group struct {
	key   string
	n     map[string]float64
	hists map[string][]telemetry.MetricSample
}

func (g *group) add(name string, v float64) { g.n[name] += v }

// aggregate groups the samples by the dimension and computes the view's
// values. secs is the window's length; fleet names merged quantiles _max.
func aggregate(view, by string, samples []telemetry.MetricSample, secs float64, fleet bool) []ViewRow {
	groups := map[string]*group{}
	get := func(k string) *group {
		g := groups[k]
		if g == nil {
			g = &group{key: k, n: map[string]float64{}, hists: map[string][]telemetry.MetricSample{}}
			groups[k] = g
		}
		return g
	}
	for _, s := range samples {
		if !feeds(view, s.Name) {
			continue
		}
		g := get(dimAttr(s, by))
		switch s.Name {
		case mProcessCPU:
			g.add("cpu_seconds", s.Value)
		case mProcessGCPause:
			g.add("gc_pause_seconds", s.Value)
		case mProcessRSS:
			g.add("rss_bytes", s.Value)
		case mProcessHeap:
			g.add("heap_bytes", s.Value)
		case mProcessGo:
			g.add("goroutines", s.Value)
		case mProcessFDs:
			g.add("fds", s.Value)
		case mClaims:
			g.add("claims", s.Value)
		case mTurns:
			g.add("turns", s.Value)
			g.add("turns."+s.Attrs[aExit], s.Value)
		case mHibernates:
			g.add("hibernates", s.Value)
		case mParks:
			g.add("parks", s.Value)
			g.add("parks."+s.Attrs[aParkReason], s.Value)
		case mLeaseLost:
			g.add("lease_lost", s.Value)
		case mResidents:
			g.add("residents", s.Value)
		case mLLMCalls:
			g.add("calls", s.Value)
			if s.Attrs[aOutcome] == "failed" {
				g.add("errors", s.Value)
			}
		case mLLMCost:
			g.add("cost_micros", s.Value)
		case mLLMUnpriced:
			g.add("unpriced", s.Value)
		case mLLMTokens:
			dir := s.Attrs[aDirection]
			if dir == "input" {
				dir = "in"
			} else if dir == "output" {
				dir = "out"
			}
			g.add("tokens_"+dir, s.Value)
		case mToolCalls:
			g.add("calls", s.Value)
			g.add(s.Attrs[aToolOutcome], s.Value)
		case mTurnTime, mLLMLatency, mToolLatency:
			g.hists[s.Name] = append(g.hists[s.Name], s)
		}
	}
	rows := make([]ViewRow, 0, len(groups))
	for _, g := range groups {
		rows = append(rows, ViewRow{Key: map[string]string{by: g.key}, Values: finish(view, g, secs, fleet)})
	}
	primary := map[string]string{ViewProcess: "", ViewRuntime: "turns", ViewLLM: "calls", ViewTools: "calls"}[view]
	sort.Slice(rows, func(i, j int) bool {
		if a, b := rows[i].Values[primary], rows[j].Values[primary]; primary != "" && a != b {
			return a > b
		}
		return rows[i].Key[by] < rows[j].Key[by]
	})
	return rows
}

// feeds says whether an instrument belongs to a view.
func feeds(view, name string) bool {
	switch view {
	case ViewProcess:
		return strings.HasPrefix(name, "arbor.process.")
	case ViewRuntime:
		return strings.HasPrefix(name, "arbor.runtime.")
	case ViewLLM:
		return strings.HasPrefix(name, "arbor.llm.")
	case ViewTools:
		return strings.HasPrefix(name, "arbor.tool.")
	}
	return false
}

// finish turns a group's sums into the view's values.
func finish(view string, g *group, secs float64, fleet bool) map[string]float64 {
	v := g.n
	rate := func(n string) float64 { return v[n] / secs }
	ratio := func(a, b string) float64 {
		if v[b] == 0 {
			return 0
		}
		return v[a] / v[b]
	}
	quantiles := func(name, prefix string, qs ...string) {
		h := telemetry.MergeHistograms(g.hists[name])
		suffix := ""
		if fleet {
			suffix = "_max"
		}
		for _, q := range qs {
			p := map[string]float64{"p50": 0.5, "p95": 0.95, "p99": 0.99}[q]
			v[prefix+"_"+q+suffix] = h.Quantile(p)
		}
	}
	switch view {
	case ViewProcess:
		v["cpu_pct"] = rate("cpu_seconds") * 100
		v["gc_pause_pct"] = rate("gc_pause_seconds") * 100
		delete(v, "cpu_seconds")
		delete(v, "gc_pause_seconds")
	case ViewRuntime:
		v["claims_per_s"] = rate("claims")
		v["turns_per_s"] = rate("turns")
		quantiles(mTurnTime, "turn", "p50", "p95")
	case ViewLLM:
		v["calls_per_s"] = rate("calls")
		v["error_rate"] = ratio("errors", "calls")
		quantiles(mLLMLatency, "latency", "p50", "p95", "p99")
	case ViewTools:
		v["calls_per_s"] = rate("calls")
		v["ok_rate"] = ratio("ok", "calls")
		v["error_rate"] = ratio("error", "calls")
		v["blocked_rate"] = ratio("blocked", "calls")
		quantiles(mToolLatency, "latency", "p50", "p95")
	}
	return v
}

// viewSeries are the sparklines each view draws: a name, the instruments
// it reads, and whether it is a rate of counters (else a level).
var viewSeries = map[string][]struct {
	name    string
	metric  string
	rate    bool
	percent bool
}{
	ViewProcess: {
		{"cpu_pct", mProcessCPU, true, true}, {"rss_bytes", mProcessRSS, false, false}, {"heap_bytes", mProcessHeap, false, false},
		{"goroutines", mProcessGo, false, false}, {"gc_pause_pct", mProcessGCPause, true, true}, {"fds", mProcessFDs, false, false},
	},
	ViewRuntime: {{"claims_per_s", mClaims, true, false}, {"turns_per_s", mTurns, true, false}},
	ViewLLM:     {{"calls_per_s", mLLMCalls, true, false}, {"tokens_per_s", mLLMTokens, true, false}, {"cost_micros_per_s", mLLMCost, true, false}},
	ViewTools:   {{"calls_per_s", mToolCalls, true, false}},
}

// series reads the view's sparklines from this node's store: a rate sums
// every matching series' increase per second between consecutive samples,
// a level sums their values at each sample.
func (u ReadView) series(ctx context.Context, q ViewQuery, since time.Time) ([]ViewSeries, error) {
	out := []ViewSeries{}
	for _, def := range viewSeries[q.View] {
		ss, err := u.Store.Series(ctx, def.metric, since)
		if err != nil {
			return nil, err
		}
		at := map[time.Time]float64{}
		for _, s := range ss {
			if q.App != "" && q.View != ViewProcess && s.Attrs[aApp] != q.App {
				continue
			}
			for i, p := range s.Points {
				if p.At.Before(since) {
					continue
				}
				if !def.rate {
					at[p.At] += p.Value
					continue
				}
				if i == 0 {
					continue // no interval to read a rate over
				}
				prev := s.Points[i-1]
				if dt := p.At.Sub(prev.At).Seconds(); dt > 0 && p.Value >= prev.Value {
					r := (p.Value - prev.Value) / dt
					if def.percent {
						r *= 100
					}
					at[p.At] += r
				} else {
					at[p.At] += 0 // a reset or a coalesced pair: the point stays, adding nothing
				}
			}
		}
		pts := make([]telemetry.ViewPoint, 0, len(at))
		for t, v := range at {
			pts = append(pts, telemetry.ViewPoint{At: t, Value: v})
		}
		sort.Slice(pts, func(i, j int) bool { return pts[i].At.Before(pts[j].At) })
		out = append(out, ViewSeries{Name: def.name, Points: pts})
	}
	return out, nil
}

// sessions is the sessions view: every session that committed a step in
// the window (or began in it), with what it spent and used in the window
// from its steps' cost records, its total and its budget mode. The
// candidates are the running sessions and the newest ones (each listing
// bounded at 1000), so a long-closed session never costs a read.
func (u ReadView) sessions(ctx context.Context, app string, since time.Time) ([]ViewRow, error) {
	if u.Coord == nil {
		return nil, domain.New("unavailable.sessions", "this node has no coordination store")
	}
	limit := u.MaxSessions
	if limit <= 0 {
		limit = 200
	}
	stepLimit := u.MaxSteps
	if stepLimit <= 0 {
		stepLimit = 10_000
	}
	seen := map[string]bool{}
	var candidates []domain.Session
	for _, f := range []domain.SessionFilter{{App: app, Status: domain.SessionRunning, Limit: 1000}, {App: app, Limit: 1000}} {
		ss, err := u.Coord.FindSessions(ctx, f)
		if err != nil {
			return nil, err
		}
		for _, s := range ss {
			if seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			if s.Status == domain.SessionRunning || !s.CreatedAt.Before(since) || (s.ClosedAt != nil && !s.ClosedAt.Before(since)) {
				candidates = append(candidates, s)
			}
		}
	}
	rows := []ViewRow{}
	for _, s := range candidates {
		// the row (its meter) and its steps in the window, in one snapshot
		snap, err := domain.SessionSnapshotOf(ctx, u.Coord, domain.SnapshotQuery{SessionIDs: []string{s.ID}, Steps: true, StepsCommittedSince: since, StepLimit: stepLimit})
		if domain.HasCode(err, "not_found") {
			continue // deleted since the listing
		}
		if err != nil {
			return nil, err
		}
		s, steps := snap.Session, snap.Steps
		if len(steps) == 0 && s.CreatedAt.Before(since) {
			continue
		}
		v := map[string]float64{"spent_total_micros": float64(s.Meter.Get(domain.CounterCostMicros)), "budget_micros": float64(domain.BudgetOf(s).Pool()), "steps": float64(len(steps))}
		var last time.Time
		for _, st := range steps {
			if st.CommittedAt.After(last) {
				last = st.CommittedAt
			}
			m := st.Meter
			v["spent_micros"] += float64(m.Get(domain.CounterCostMicros))
			v["llm_calls"] += float64(m.Get(domain.CounterModelCalls))
			v["tool_calls"] += float64(m.Get(domain.CounterToolCalls))
			v["calls"] += float64(m.Get(domain.CounterModelCalls) + m.Get(domain.CounterToolCalls))
			v["tokens_in"] += float64(m.Get(domain.CounterTokensIn))
			v["tokens_out"] += float64(m.Get(domain.CounterTokensOut))
			v["tokens_cached"] += float64(m.Get(domain.CounterTokensCacheRead))
		}
		if !last.IsZero() {
			v["last_active_ms"] = float64(last.UnixMilli())
		}
		rows = append(rows, ViewRow{
			Key: map[string]string{"session": s.ID, "app": s.App, "status": string(s.Status),
				"mode": string(domain.BudgetOf(s).SessionMode(s))},
			Values: v,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if a, b := rows[i].Values["spent_micros"], rows[j].Values["spent_micros"]; a != b {
			return a > b
		}
		return rows[i].Values["last_active_ms"] > rows[j].Values["last_active_ms"]
	})
	if len(rows) > limit {
		rows = rows[:limit]
	}
	return rows, nil
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
