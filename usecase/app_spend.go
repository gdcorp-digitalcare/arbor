package usecase

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An app's spend (docs/2026-11-08-design-console-views.md §4 view/spend, §6.1 "App Spend"):
// the environment's spend engine scoped to one app (usecase/spend_views.go)
// and cut by actor, model, revision, ingress, partition or quality
// component, with the unit economics, the quality components' spend, the
// cap lines its sessions reached, the limits latest pins, the split
// between model and tool money, the tools, and the costliest sessions.
// Operators only (the route's).

// The cuts of an app's spend.
var spendCuts = []string{"actor", "model", "revision", "ingress", "partition", "quality"}

// AppSpendQuery is the window, the cut (default actor) and the
// operator's day.
type AppSpendQuery struct {
	SpendQuery
	Cut string
}

// QualityComponentSpend is a quality component's spend in the window and
// its prior span (the quality module's hub reads it).
type QualityComponentSpend struct {
	Name        string `json:"name"`
	SpentMicros int64  `json:"spent_micros"`
	PriorMicros int64  `json:"prior_micros"`
}

// SpendValue is a figure and its prior span's.
type SpendValue struct {
	Value int64 `json:"value"`
	Prior int64 `json:"prior"`
}

// AppSpendUnit is the unit economics: per session the median and p95 of
// what it spent in the window, per turn the mean, and the sessions and
// turns counted.
type AppSpendUnit struct {
	Median   SpendValue `json:"median_micros"`
	P95      SpendValue `json:"p95_micros"`
	PerTurn  SpendValue `json:"per_turn_micros"`
	Sessions SpendValue `json:"sessions"`
	Turns    SpendValue `json:"turns"`
}

// AppSpendQuality is the quality components' spend, beside the app's
// total and never in it: the total (the strip, the rate, the rows of every
// cut but quality) is what the app's live sessions spent, and the quality
// module spends in sessions of its own (an eval's judge in arbor-quality's,
// a run's arms in replays, which a live listing leaves out). A share of
// the total is beside_micros / (total + beside_micros), never over the
// total alone.
type AppSpendQuality struct {
	BesideMicros      int64                   `json:"beside_micros"`
	BesidePriorMicros int64                   `json:"beside_prior_micros"`
	Components        []QualityComponentSpend `json:"components"`
}

// AppCapHit is a cap line the window's sessions reached: its kind,
// counter, scope's definition, limit, and how many sessions reached it.
type AppCapHit struct {
	Kind     string `json:"kind"`
	Counter  string `json:"counter"`
	Actor    string `json:"actor,omitempty"`
	Limit    int64  `json:"limit"`
	Sessions int    `json:"sessions"`
}

// AppCapHits is the cap lines reached and how many sessions reached any.
type AppCapHits struct {
	Lines    []AppCapHit `json:"lines"`
	Sessions int         `json:"sessions"`
}

// AppSpendLimits is what latest's revision pins: the budget, the steps
// cap, the session caps and each actor's.
type AppSpendLimits struct {
	Revision int                     `json:"revision,omitempty"`
	Budget   *domain.BudgetConfig    `json:"budget,omitempty"`
	Steps    *domain.StepsConfig     `json:"steps,omitempty"`
	Caps     []domain.Cap            `json:"caps"`
	Actors   map[string][]domain.Cap `json:"actors"`
}

// AppSpendSplit is the model and tool money in the window.
type AppSpendSplit struct {
	ModelMicros int64 `json:"model_micros"`
	ToolMicros  int64 `json:"tool_micros"`
}

// AppSpendRow is one key of the cut.
type AppSpendRow struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	SpentMicros int64  `json:"spent_micros"`
	PriorMicros int64  `json:"prior_micros"`
	TokensIn    int64  `json:"tokens_in"`
	TokensOut   int64  `json:"tokens_out"`
	Calls       int64  `json:"calls"`
}

// AppSpendTool is a tool's calls and spend in the window.
type AppSpendTool struct {
	Name        string `json:"name"`
	Calls       int64  `json:"calls"`
	SpentMicros int64  `json:"spent_micros"`
}

// AppSpendTop is one of the costliest sessions in the window.
type AppSpendTop struct {
	ID         string  `json:"id"`
	ExternalID string  `json:"external_id,omitempty"`
	Revision   int     `json:"revision"`
	Actors     int     `json:"actors"`
	Steps      int     `json:"steps"`
	Spent      int64   `json:"spent_micros"`
	Capped     bool    `json:"capped"`
	Live       bool    `json:"live"`
	PerStep    []int64 `json:"per_step_micros"`
	// Labels is the session's labels as the session list's row carries
	// them (labelsOf); a session whose rows are gone (archived, purged:
	// read from the spend record) has its ingress alone.
	Labels []SessionLabel `json:"labels"`
}

// AppSpend is view/spend of an app.
type AppSpend struct {
	AsOf      time.Time       `json:"as_of"`
	Head      AppSpendHead    `json:"head"`
	Window    string          `json:"window"`
	Cut       string          `json:"cut"`
	Strip     []SpendStrip    `json:"strip"`
	Rate      SpendRate       `json:"rate"`
	Unit      AppSpendUnit    `json:"unit"`
	Quality   AppSpendQuality `json:"quality"`
	CapHits   AppCapHits      `json:"cap_hits"`
	Limits    AppSpendLimits  `json:"limits"`
	Split     AppSpendSplit   `json:"split"`
	Unpriced  int64           `json:"unpriced"`
	Chart     SpendChart      `json:"chart"`
	Rows      []AppSpendRow   `json:"rows"`
	Tools     []AppSpendTool  `json:"tools"`
	Top       []AppSpendTop   `json:"top"`
	Truncated bool            `json:"truncated,omitempty"`
}

// AppSpendHead is the page's head.
type AppSpendHead struct {
	Env  string `json:"env,omitempty"`
	Name string `json:"name"`
}

// topSessions is how many sessions top lists.
const topSessions = 10

// spendItem is a share of spend under a key at an instant.
type spendItem struct {
	at                  time.Time
	key, label          string
	micros              int64
	tokensIn, tokensOut int64
	calls               int64
}

// Spend runs view/spend for app.
func (u AppViews) Spend(ctx context.Context, app string, q AppSpendQuery) (AppSpend, error) {
	if err := requireApp(app); err != nil {
		return AppSpend{}, err
	}
	if q.Cut == "" {
		q.Cut = "actor"
	}
	if !containsString(spendCuts, q.Cut) {
		return AppSpend{}, domain.Invalid("the cut is one of actor, model, revision, ingress, partition, quality", domain.FieldDetail("cut", "enum", "actor | model | revision | ingress | partition | quality"))
	}
	e := u.Env
	if e.Apps == nil || e.Coord == nil {
		return AppSpend{}, domain.New("unavailable.views", "this node serves no app views")
	}
	now := e.Clock.Now()
	f, err := frameOf(q.SpendQuery, now)
	if err != nil {
		return AppSpend{}, err
	}
	apps, err := e.Apps(ctx)
	if err != nil {
		return AppSpend{}, err
	}
	var sum *AppSummary
	for i := range apps {
		if apps[i].App == app {
			sum = &apps[i]
		}
	}
	if sum == nil {
		return AppSpend{}, domain.NotFound("app", app)
	}
	s, err := scanSpend(ctx, e.Coord, e.Catalog, app, f.since, e.ActivitySteps)
	if err != nil {
		return AppSpend{}, err
	}
	out := AppSpend{AsOf: now, Head: AppSpendHead{Env: e.Name, Name: app}, Window: f.name, Cut: q.Cut, Strip: f.strip(s, nil), Rate: f.rate(s, nil), Unpriced: f.unpriced(s),
		Rows: []AppSpendRow{}, Tools: []AppSpendTool{}, Top: []AppSpendTop{}, Truncated: s.truncated,
		Quality: AppSpendQuality{Components: []QualityComponentSpend{}}, CapHits: AppCapHits{Lines: []AppCapHit{}},
		Limits: AppSpendLimits{Caps: []domain.Cap{}, Actors: map[string][]domain.Cap{}}}
	in := func(at time.Time) bool { return !at.Before(f.from) && at.Before(f.to) }
	prior := func(at time.Time) bool { return !at.Before(f.from.Add(-f.span)) && at.Before(f.from) }

	// the split and the tools
	tools := map[string]*AppSpendTool{}
	for _, st := range s.steps {
		if !in(st.at) {
			continue
		}
		out.Split.ModelMicros += st.model
		out.Split.ToolMicros += st.tool
		for _, c := range st.calls {
			if c.kind != domain.CostKindTool {
				continue
			}
			t := tools[c.name]
			if t == nil {
				t = &AppSpendTool{Name: c.name}
				tools[c.name] = t
			}
			t.Calls++
			t.SpentMicros += c.micros
		}
	}
	for _, t := range tools {
		out.Tools = append(out.Tools, *t)
	}
	sort.Slice(out.Tools, func(i, j int) bool {
		if out.Tools[i].SpentMicros != out.Tools[j].SpentMicros {
			return out.Tools[i].SpentMicros > out.Tools[j].SpentMicros
		}
		return out.Tools[i].Name < out.Tools[j].Name
	})

	// the quality components (the module's own spend, beside the app's)
	if u.QualitySpend != nil {
		cs, err := u.QualitySpend(ctx, app, f.name)
		if err != nil && !domain.HasCode(err, "not_found") {
			return AppSpend{}, err
		}
		for _, c := range cs {
			out.Quality.BesideMicros += c.SpentMicros
			out.Quality.BesidePriorMicros += c.PriorMicros
			out.Quality.Components = append(out.Quality.Components, c)
		}
	}

	// the cut's items: a step's cost under its key, or for the model cut
	// each model call's
	var items []spendItem
	for _, st := range s.steps {
		if q.Cut == "model" {
			for _, c := range st.calls {
				if c.kind == domain.CostKindLLM {
					items = append(items, spendItem{at: st.at, key: c.name, label: c.name, micros: c.micros, tokensIn: c.tokensIn, tokensOut: c.tokensOut, calls: 1})
				}
			}
			continue
		}
		k := cutKey(q.Cut, st)
		if k == "" {
			continue
		}
		items = append(items, spendItem{at: st.at, key: k, label: k, micros: st.cost, tokensIn: st.tokensIn, tokensOut: st.tokensOt, calls: int64(len(st.calls)) + st.recorded})
	}
	if q.Cut == "quality" {
		// the module's components have no instants: rows only
		for _, c := range out.Quality.Components {
			out.Rows = append(out.Rows, AppSpendRow{Key: c.Name, Label: c.Name, SpentMicros: c.SpentMicros, PriorMicros: c.PriorMicros})
		}
	} else {
		out.Rows = f.itemRows(items, in, prior)
	}
	out.Chart = SpendChart{Start: f.chartStart, BucketMS: f.bucket.Milliseconds(), Series: f.itemSeries(items)}

	// unit economics, the caps reached, the costliest sessions
	type perSession struct {
		s      *activitySession
		spent  int64
		steps  []int64
		turns  int
		prior  int64
		pturns int
	}
	by := map[string]*perSession{}
	var order []string
	for _, st := range s.steps {
		id := st.session.session.ID
		p := by[id]
		if p == nil {
			p = &perSession{s: st.session}
			by[id] = p
			order = append(order, id)
		}
		switch {
		case in(st.at):
			p.spent += st.cost
			p.steps = append(p.steps, st.cost)
			if st.final {
				p.turns++
			}
		case prior(st.at):
			p.prior += st.cost
			if st.final {
				p.pturns++
			}
		}
	}
	var now1, prev []int64
	var turns, pturns, spent, pspent int64
	reached := map[string]*AppCapHit{}
	var tops []AppSpendTop
	for _, id := range order {
		p := by[id]
		if len(p.steps) > 0 {
			now1 = append(now1, p.spent)
			spent += p.spent
			turns += int64(p.turns)
			lines := domain.CapLinesOf(p.s.session, p.s.agents)
			capped := false
			for _, l := range lines {
				if l.Limit <= 0 || l.Used < l.Limit {
					continue
				}
				capped = true
				actor := ""
				if l.Scope != "" {
					for _, a := range p.s.agents {
						if a.ID == l.Scope {
							actor = a.Template()
						}
					}
				}
				k := l.Kind + "|" + l.Counter + "|" + actor + "|" + strconv.FormatInt(l.Limit, 10)
				h := reached[k]
				if h == nil {
					h = &AppCapHit{Kind: l.Kind, Counter: l.Counter, Actor: actor, Limit: l.Limit}
					reached[k] = h
				}
				h.Sessions++
			}
			if capped {
				out.CapHits.Sessions++
			}
			tops = append(tops, AppSpendTop{ID: id, ExternalID: p.s.session.ExternalID, Revision: p.s.session.Revision, Actors: len(p.s.agents), Steps: len(p.steps),
				Spent: p.spent, Capped: capped, Live: p.s.session.Status == domain.SessionRunning, PerStep: p.steps, Labels: labelsOf(p.s.session.Labels)})
		}
		if p.prior > 0 || p.pturns > 0 {
			prev = append(prev, p.prior)
			pspent += p.prior
			pturns += int64(p.pturns)
		}
	}
	for _, h := range reached {
		out.CapHits.Lines = append(out.CapHits.Lines, *h)
	}
	sort.Slice(out.CapHits.Lines, func(i, j int) bool { return out.CapHits.Lines[i].Sessions > out.CapHits.Lines[j].Sessions })
	out.Unit = AppSpendUnit{Median: SpendValue{quantile(now1, 50), quantile(prev, 50)}, P95: SpendValue{quantile(now1, 95), quantile(prev, 95)},
		PerTurn: SpendValue{div(spent, turns), div(pspent, pturns)}, Sessions: SpendValue{int64(len(now1)), int64(len(prev))}, Turns: SpendValue{turns, pturns}}
	sort.SliceStable(tops, func(i, j int) bool { return tops[i].Spent > tops[j].Spent })
	if len(tops) > topSessions {
		tops = tops[:topSessions]
	}
	out.Top = append(out.Top, tops...)

	// the limits latest pins
	if e.Catalog != nil && sum.LatestRevision > 0 {
		revs, err := e.Catalog.ListRevisions(ctx, app)
		if err != nil {
			return AppSpend{}, err
		}
		for _, r := range revs {
			if r.Number != sum.LatestRevision {
				continue
			}
			set := r.Settings
			out.Limits.Revision, out.Limits.Budget, out.Limits.Steps = r.Number, set.Budget, set.Steps
			out.Limits.Caps = append(out.Limits.Caps, set.Caps...)
			for name, t := range set.Actors {
				if len(t.Caps) > 0 {
					out.Limits.Actors[name] = t.Caps
				}
			}
		}
	}
	return out, nil
}

// cutKey is a step's key under a cut ("" leaves it out).
func cutKey(cut string, st spendStep) string {
	s := st.session.session
	switch cut {
	case "actor":
		for _, a := range st.session.agents {
			if a.ID == st.agent {
				return a.Template()
			}
		}
		return ""
	case "revision":
		if s.Revision > 0 {
			return catalog.RevisionName(s.Revision)
		}
	case "ingress":
		return s.Labels[domain.LabelIngress]
	case "partition":
		return s.Partition
	}
	return ""
}

func (f spendFrame) itemRows(items []spendItem, in, prior func(time.Time) bool) []AppSpendRow {
	idx := map[string]int{}
	out := []AppSpendRow{}
	for _, it := range items {
		if !in(it.at) && !prior(it.at) {
			continue
		}
		i, ok := idx[it.key]
		if !ok {
			i = len(out)
			idx[it.key] = i
			out = append(out, AppSpendRow{Key: it.key, Label: it.label})
		}
		if in(it.at) {
			out[i].SpentMicros += it.micros
			out[i].TokensIn += it.tokensIn
			out[i].TokensOut += it.tokensOut
			out[i].Calls += it.calls
		} else {
			out[i].PriorMicros += it.micros
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].SpentMicros > out[j].SpentMicros })
	return out
}

func (f spendFrame) itemSeries(items []spendItem) []SpendSeries {
	idx := map[string]int{}
	out := []SpendSeries{}
	for _, it := range items {
		for _, prior := range []bool{false, true} {
			start := f.chartStart
			if prior {
				start = start.Add(-f.span)
			}
			b := int(it.at.Sub(start) / f.bucket)
			if it.at.Before(start) || b >= f.n {
				continue
			}
			i, ok := idx[it.key]
			if !ok {
				i = len(out)
				idx[it.key] = i
				out = append(out, SpendSeries{Key: it.key, Label: it.label, Buckets: make([]int64, f.n), Prior: make([]int64, f.n)})
			}
			if prior {
				out[i].Prior[b] += it.micros
			} else {
				out[i].Buckets[b] += it.micros
			}
		}
	}
	total := func(x SpendSeries) (n int64) {
		for _, v := range x.Buckets {
			n += v
		}
		return
	}
	sort.SliceStable(out, func(i, j int) bool { return total(out[i]) > total(out[j]) })
	return out
}

// quantile is the p-th percentile of xs by nearest rank (0 for none).
func quantile(xs []int64, p int) int64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]int64(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := (p*len(s)+99)/100 - 1
	return s[max(i, 0)]
}

func div(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	return a / b
}
