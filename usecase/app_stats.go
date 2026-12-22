package usecase

import (
	"context"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The stats (docs/2026-10-05-design-rollout.md §6, model.md §5 "Stats"): what an app's
// revisions, an app's ingresses, the apps themselves, an
// app's actors or the models have done over a window.
//
// Revision, ingress and app are store-backed (ingress by the
// sessions' arbor.ingress and the spend record's ingress): the kernel's session rows give
// the session counts and the spend of the sessions not yet ended; the
// catalog's spend record (catalog.Spend, written when a session ends) gives
// the spend of every ended session, purged or not; this node's metric
// windows give the turns, steps and errors, faceted by revision, ingress
// and app.
//
// Actor and model are metric-backed: a session row's meter is the session's
// and the record keeps no actor or model, so these rows are summed from the
// instruments (the meter's arbor.meter.<counter> by agent.definition_urn,
// the model gateway's arbor.llm.* by llm.provider and llm.model), across the
// fleet as the nodes reflect them (the views' fleet scope), or this node's
// store when there is no fleet to read. They are bounded by the windows a
// node keeps: a node reflects a day at most (telemetry.MetricWindows), so a
// wider window reads the day (StatsResult.MetricWindow says which), and a
// node gone stale takes its account with it. Only the session count (spend
// per session) is the store's, over the window the metrics cover.
const (
	StatsByRevision = "revision"
	StatsByIngress  = "ingress" // the ingress a session was opened through (docs/2026-10-23-design-ingress.md §6)
	StatsByApp      = "app"
	StatsByActor    = "actor" // an app's actors by definition name (metric-backed)
	StatsByModel    = "model" // the models, provider/model (metric-backed)

	// Where a result's rows come from (StatsResult.Source).
	StatsSourceStore   = "store"
	StatsSourceMetrics = "metrics"

	// StatsNoIngress is the key of the sessions no ingress opened (an
	// explicit open), and StatsIngressLabel the session label naming the
	// ingress one was opened through.
	StatsNoIngress    = "(none)"
	StatsIngressLabel = domain.LabelIngress

	statsFindLimit = 100_000

	// statsRecordedBatch bounds the sessions asked about in one call of
	// Spend.SpendRecorded.
	statsRecordedBatch = 500

	// the metric facets the stats read beyond the views' (telemetry.KeyBundleRevision,
	// KeyIngress) and the meter's counters (telemetry.MetricMeterPrefix +
	// a domain.Counter*)
	aRevision   = "bundle.revision"
	aIngress    = "session.ingress"
	aKind       = "session.kind" // telemetry.KeySessionKind: a replay's series count in no stats
	mMeterSteps = telemetry.MetricMeterSteps
	mMeter      = telemetry.MetricMeterPrefix
)

// statsWindows are the windows by name; 0 is every session and every
// metric the node still holds.
var statsWindows = map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "all": 0}

// StatsQuery selects the stats: By is revision, ingress or actor of one
// App, or app or model of every app (App then keeps only that app); Window
// is 1h, 24h, 7d or all (empty: 24h).
type StatsQuery struct {
	App    string
	By     string
	Window string
}

// StatsSessions counts the sessions of a group: opened in the window,
// running now, ended (closed, archived and purged ones included), and
// archived.
type StatsSessions struct {
	Opened, Running, Closed, Archived int
}

// StatsErrors counts what went wrong in the window: turns parked, turns
// that crashed, model calls that failed, tool calls a guardrail refused.
type StatsErrors struct {
	Parks, Crashes, ModelFailures, GuardrailDenials int64
}

// StatsSpend is what the group's sessions cost, in micros of the currency
// unit; PerSessionMicros is the total over the sessions opened (for an
// actor or a model: over the sessions the app, or every app, opened in the
// window the metrics cover, StatsResult.Sessions).
type StatsSpend struct {
	ModelMicros, ToolMicros, TotalMicros, PerSessionMicros int64
}

// StatsCalls counts a metric-backed group's calls: an actor's model and
// tool calls (its meter's), a model's calls (every attempt).
type StatsCalls struct {
	Model, Tool int64
}

// StatsTokens counts a metric-backed group's tokens in and out.
type StatsTokens struct {
	In, Out int64
}

// StatsRow is one group: key is "r12", an ingress's name (StatsNoIngress
// for none), an app, an actor's
// definition name ("narrator") or a model
// ("cf/llama-3.3"). Share is its part of the result's TotalMicros (0..1).
// Sessions is zero on a metric-backed row (a metric names no session);
// Calls and Tokens are zero on a store-backed one.
type StatsRow struct {
	Key      string
	Sessions StatsSessions
	Turns    int64
	Steps    int64
	Errors   StatsErrors
	Spend    StatsSpend
	Calls    StatsCalls
	Tokens   StatsTokens
	Share    float64
}

// StatsResult is the rows of one query. Source says where they come from
// (StatsSourceStore: revision, ingress, app; StatsSourceMetrics: actor,
// model). A metric-backed result also says the window its metrics cover
// (MetricWindow: the stats window, or the widest a node reflects when the
// stats window is wider) and how many sessions opened in it (Sessions, the
// per-session denominator). TotalMicros is the rows' spend together.
type StatsResult struct {
	Window       string
	By           string
	Source       string
	MetricWindow string
	Sessions     int
	TotalMicros  int64
	Rows         []StatsRow
}

// AppStats answers the stats query. Coord is the session rows' source,
// Spend the catalog's record of ended sessions' spend, Metrics this node's
// metric store (nil: the activity counts are zero), Fleet the nodes'
// reflections the metric-backed groupings sum (nil: this node's Metrics).
// It is an operator's read: the edge admits it by coarse scope.
type AppStats struct {
	Coord   domain.Sessions
	Spend   catalog.Spend
	Metrics MetricsReader
	Fleet   FleetReader
	Clock   domain.Clock
}

// Do runs the query.
func (u AppStats) Do(ctx context.Context, q StatsQuery) (StatsResult, error) {
	if q.Window == "" {
		q.Window = "24h"
	}
	d, ok := statsWindows[q.Window]
	if !ok {
		return StatsResult{}, domain.Invalid("unknown window", domain.FieldDetail("window", "enum", q.Window+" (1h|24h|7d|all)"))
	}
	switch q.By {
	case StatsByRevision, StatsByIngress, StatsByActor:
		if q.App == "" {
			return StatsResult{}, domain.Invalid("this grouping needs an app", domain.FieldDetail("app", "required", ""))
		}
	case StatsByApp, StatsByModel:
	default:
		return StatsResult{}, domain.Invalid("cannot group by that", domain.FieldDetail("by", "enum", q.By+" (revision|ingress|app|actor|model)"))
	}
	if q.By == StatsByActor || q.By == StatsByModel {
		return u.metricBacked(ctx, q, d)
	}
	now := u.Clock.Now()
	var since time.Time
	if d > 0 {
		since = now.Add(-d)
	}
	key := func(app string, revision int, ingress string) string {
		switch q.By {
		case StatsByRevision:
			return catalog.RevisionName(revision)
		case StatsByIngress:
			if ingress == "" {
				return StatsNoIngress
			}
			return ingress
		}
		return app
	}
	groups, err := u.sessionRows(ctx, q.App, since, key)
	if err != nil {
		return StatsResult{}, err
	}
	row := groupRow(groups)

	if u.Metrics != nil {
		window := d
		if window == 0 {
			window = now.Sub(time.Unix(0, 0))
		}
		samples, err := u.Metrics.Window(ctx, window)
		if err != nil {
			return StatsResult{}, err
		}
		for _, s := range samples {
			if q.App != "" && s.Attrs[aApp] != q.App || ofAReplay(s) {
				continue
			}
			if k := storeKey(s, q.By); k != "" {
				countActivity(s, func() *StatsRow { return row(k) })
			}
		}
	}

	out := StatsResult{Window: q.Window, By: q.By, Source: StatsSourceStore, Rows: make([]StatsRow, 0, len(groups))}
	for _, r := range groups {
		r.Spend.TotalMicros = r.Spend.ModelMicros + r.Spend.ToolMicros
		if r.Sessions.Opened > 0 {
			r.Spend.PerSessionMicros = r.Spend.TotalMicros / int64(r.Sessions.Opened)
		}
		out.TotalMicros += r.Spend.TotalMicros
		out.Rows = append(out.Rows, *r)
	}
	shares(out.Rows, out.TotalMicros)
	sort.Slice(out.Rows, func(i, j int) bool { return statsLess(q.By, out.Rows[i].Key, out.Rows[j].Key) })
	return out, nil
}

// groupRow is the row of a key in groups, made on first use.
func groupRow(groups map[string]*StatsRow) func(string) *StatsRow {
	return func(k string) *StatsRow {
		r := groups[k]
		if r == nil {
			r = &StatsRow{Key: k}
			groups[k] = r
		}
		return r
	}
}

// sessionRows reads the session rows and the spend record into groups by
// key: the sessions running now, the ended ones opened since (zero: every
// one), and their spend.
func (u AppStats) sessionRows(ctx context.Context, app string, since time.Time, key func(app string, revision int, ingress string) string) (map[string]*StatsRow, error) {
	groups := map[string]*StatsRow{}
	row := groupRow(groups)

	// the session rows: running ones now, the ended ones opened in the window
	type ended struct {
		key   string
		meter domain.Meter
	}
	liveEnded := map[string]ended{} // by session id
	for _, status := range []domain.SessionStatus{"", domain.SessionArchived} {
		ss, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: status, Limit: statsFindLimit})
		if err != nil {
			return nil, err
		}
		for _, s := range ss {
			inWindow := since.IsZero() || !s.CreatedAt.Before(since)
			k := key(s.App, s.Revision, s.Labels[StatsIngressLabel])
			switch s.Status {
			case domain.SessionRunning, domain.SessionClosing:
				r := row(k)
				r.Sessions.Running++
				if inWindow {
					r.Sessions.Opened++
					r.Spend.ModelMicros += s.Meter.Get(domain.CounterModelMicros)
					r.Spend.ToolMicros += s.Meter.Get(domain.CounterToolMicros)
				}
			default:
				if !inWindow {
					continue
				}
				liveEnded[s.ID] = ended{k, s.Meter}
				if s.Status == domain.SessionArchived {
					row(k).Sessions.Archived++
				}
			}
		}
	}

	// the spend record: every recorded ended session, purged or not (a
	// recorded session is the record's, never counted from its row)
	recorded := map[string]bool{}
	if u.Spend != nil {
		rows, err := u.Spend.ReadSpend(ctx, app, since)
		if err != nil {
			return nil, err
		}
		for _, sr := range rows {
			r := row(key(sr.App, sr.Revision, sr.Ingress))
			r.Sessions.Closed += sr.Sessions
			r.Sessions.Opened += sr.Sessions
			r.Spend.ModelMicros += sr.ModelMicros
			r.Spend.ToolMicros += sr.ToolMicros
		}
		ids := make([]string, 0, len(liveEnded))
		for id := range liveEnded {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for len(ids) > 0 {
			n := min(len(ids), statsRecordedBatch)
			got, err := u.Spend.SpendRecorded(ctx, ids[:n])
			if err != nil {
				return nil, err
			}
			for id := range got {
				recorded[id] = true
			}
			ids = ids[n:]
		}
	}
	// an ended session the record has not caught up with counts from its row
	for id, e := range liveEnded {
		if recorded[id] {
			continue
		}
		r := row(e.key)
		r.Sessions.Closed++
		r.Sessions.Opened++
		r.Spend.ModelMicros += e.meter.Get(domain.CounterModelMicros)
		r.Spend.ToolMicros += e.meter.Get(domain.CounterToolMicros)
	}
	return groups, nil
}

// metricBacked answers by actor or by model from the instruments: the
// fleet's reflections at the stats window (the widest a node reflects when
// the stats window is wider), else this node's store over the window.
func (u AppStats) metricBacked(ctx context.Context, q StatsQuery, d time.Duration) (StatsResult, error) {
	now := u.Clock.Now()
	out := StatsResult{Window: q.Window, By: q.By, Source: StatsSourceMetrics, MetricWindow: q.Window, Rows: []StatsRow{}}
	covered := d // the metrics' window; 0 = all the store holds
	var samples []telemetry.MetricSample
	switch {
	case u.Fleet != nil:
		ws := telemetry.MetricWindows()
		widest := ws[len(ws)-1]
		covered, out.MetricWindow = widest.D, widest.Name
		if w, ok := telemetry.MetricWindow(q.Window); ok {
			covered, out.MetricWindow = w, q.Window
		}
		nodes, err := u.Fleet.Do(ctx)
		if err != nil {
			return StatsResult{}, err
		}
		for _, n := range nodes {
			if !n.Stale {
				samples = append(samples, telemetry.DecodeMetricSamples(n.Metrics, out.MetricWindow)...)
			}
		}
	case u.Metrics != nil:
		window := d
		if window == 0 {
			window = now.Sub(time.Unix(0, 0))
		}
		ss, err := u.Metrics.Window(ctx, window)
		if err != nil {
			return StatsResult{}, err
		}
		samples = ss
	}

	groups := map[string]*StatsRow{}
	row := groupRow(groups)
	for _, s := range samples {
		if q.App != "" && s.Attrs[aApp] != q.App || ofAReplay(s) {
			continue
		}
		var k string
		if q.By == StatsByActor {
			k = actorKey(s)
		} else {
			k = modelKey(s)
		}
		if k == "" {
			continue
		}
		r := func() *StatsRow { return row(k) }
		countActivity(s, r)
		if q.By == StatsByActor {
			countMeter(s, r)
		} else {
			countModel(s, r)
		}
	}

	// the sessions opened in the window the metrics cover: the per-session
	// denominator, the store's
	var since time.Time
	if covered > 0 {
		since = now.Add(-covered)
	}
	opened, err := u.sessionRows(ctx, q.App, since, func(string, int, string) string { return "" })
	if err != nil {
		return StatsResult{}, err
	}
	if all := opened[""]; all != nil {
		out.Sessions = all.Sessions.Opened
	}

	for _, r := range groups {
		if r.Spend.TotalMicros == 0 {
			r.Spend.TotalMicros = r.Spend.ModelMicros + r.Spend.ToolMicros
		}
		if out.Sessions > 0 {
			r.Spend.PerSessionMicros = r.Spend.TotalMicros / int64(out.Sessions)
		}
		out.TotalMicros += r.Spend.TotalMicros
		out.Rows = append(out.Rows, *r)
	}
	shares(out.Rows, out.TotalMicros)
	sort.Slice(out.Rows, func(i, j int) bool {
		if a, b := out.Rows[i].Spend.TotalMicros, out.Rows[j].Spend.TotalMicros; a != b {
			return a > b
		}
		return out.Rows[i].Key < out.Rows[j].Key
	})
	return out, nil
}

// ofAReplay says a series is a replay session's (session.kind=replay, model.md
// §2.12 "Replays"): an experiment on the app, never its traffic.
func ofAReplay(s telemetry.MetricSample) bool { return s.Attrs[aKind] == string(domain.SessionReplay) }

// actorKey is the definition name a sample's agent.definition_urn names
// ("" for a series no actor stamped).
func actorKey(s telemetry.MetricSample) string {
	_, name, _, err := domain.ParseDefinitionURN(s.Attrs[aDefinition])
	if err != nil {
		return ""
	}
	return name
}

// modelKey is provider/model of a model gateway's sample, the model's dated
// snapshot folded into its family as the llm view does ("" for any other).
func modelKey(s telemetry.MetricSample) string {
	if !strings.HasPrefix(s.Name, "arbor.llm.") {
		return ""
	}
	m := s.Attrs[aModel]
	if m == "" {
		return ""
	}
	return s.Attrs[aProvider] + "/" + modelFamily(m)
}

// countMeter adds one of the meter's counters to an actor's row (made only
// for a series it counts).
func countMeter(s telemetry.MetricSample, row func() *StatsRow) {
	if !strings.HasPrefix(s.Name, mMeter) {
		return
	}
	n := int64(s.Value)
	var r StatsRow
	switch strings.TrimPrefix(s.Name, mMeter) {
	case domain.CounterCostMicros:
		r.Spend.TotalMicros += n
	case domain.CounterModelMicros:
		r.Spend.ModelMicros += n
	case domain.CounterToolMicros:
		r.Spend.ToolMicros += n
	case domain.CounterModelCalls:
		r.Calls.Model += n
	case domain.CounterToolCalls:
		r.Calls.Tool += n
	case domain.CounterTokensIn:
		r.Tokens.In += n
	case domain.CounterTokensOut:
		r.Tokens.Out += n
	default:
		return
	}
	addRow(row(), r)
}

// addRow adds the spend, calls and tokens of d to r.
func addRow(r *StatsRow, d StatsRow) {
	r.Spend.TotalMicros += d.Spend.TotalMicros
	r.Spend.ModelMicros += d.Spend.ModelMicros
	r.Spend.ToolMicros += d.Spend.ToolMicros
	r.Calls.Model += d.Calls.Model
	r.Calls.Tool += d.Calls.Tool
	r.Tokens.In += d.Tokens.In
	r.Tokens.Out += d.Tokens.Out
}

// countModel adds one of the model gateway's series to a model's row (made
// only for a series it counts).
func countModel(s telemetry.MetricSample, row func() *StatsRow) {
	n := int64(s.Value)
	var r StatsRow
	switch s.Name {
	case mLLMCost:
		r.Spend.ModelMicros += n
		r.Spend.TotalMicros += n
	case mLLMCalls:
		r.Calls.Model += n
	case mLLMTokens:
		switch s.Attrs[aDirection] {
		case "input":
			r.Tokens.In += n
		case "output":
			r.Tokens.Out += n
		default:
			return
		}
	default:
		return
	}
	addRow(row(), r)
}

// storeKey is the group of a store-backed grouping a metric sample belongs
// to ("" for a series it has no group for).
func storeKey(s telemetry.MetricSample, by string) string {
	switch by {
	case StatsByIngress:
		if s.Attrs[aApp] == "" {
			return ""
		}
		if k := s.Attrs[aIngress]; k != "" {
			return k
		}
		return StatsNoIngress
	case StatsByRevision:
		if s.Attrs[aRevision] == "" {
			return "" // a series no session's turn stamped
		}
		n, _ := strconv.Atoi(s.Attrs[aRevision])
		return catalog.RevisionName(n)
	}
	return s.Attrs[aApp]
}

// countActivity adds one metric sample's turns, steps and errors to a row
// (made only for a series it counts).
func countActivity(s telemetry.MetricSample, row func() *StatsRow) {
	n := int64(s.Value)
	switch s.Name {
	case mTurns:
		r := row()
		r.Turns += n
		if s.Attrs[aExit] == domain.TurnEndCrash {
			r.Errors.Crashes += n
		}
	case mMeterSteps:
		row().Steps += n
	case mParks:
		row().Errors.Parks += n
	case mLLMLatency:
		if s.Attrs[aOutcome] == "failed" {
			row().Errors.ModelFailures += n
		}
	case mToolCalls:
		if s.Attrs[aToolOutcome] == telemetry.ToolBlocked {
			row().Errors.GuardrailDenials += n
		}
	}
}

// shares sets each row's part of total.
func shares(rows []StatsRow, total int64) {
	if total <= 0 {
		return
	}
	for i := range rows {
		rows[i].Share = float64(rows[i].Spend.TotalMicros) / float64(total)
	}
}

// statsLess orders the rows: revisions by number, the rest by key.
func statsLess(by, a, b string) bool {
	if by == StatsByRevision {
		x, _ := strconv.Atoi(strings.TrimPrefix(a, "r"))
		y, _ := strconv.Atoi(strings.TrimPrefix(b, "r"))
		return x < y
	}
	return a < b
}
