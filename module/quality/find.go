package quality

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// Finding matches (docs/2026-11-08-design-eval-v2.md §4 "How it is evaluated", §6):
// an eval's matcher asked of the app's history. The prefilter is a query
// on what is already a session's column (its revision, its ingress, its
// partition, its labels, open or closed, when it was created); every
// session that survives it is read (live, or from its archive file) and
// matched in Go, so the vocabulary never has to be SQL. Each hit is a
// session, a slice and a preview; an experiment's gather is this query,
// saved, and keeping a hit makes a case of it.

// Bounds are finding matches' prefilter: the sessions created in the
// window (Since, Until; zero Since: DefaultGatherWindow back from now),
// of a revision, through an ingress, in a partition, with labels, open or
// closed (nil: both); at most Limit hits a page (0: DefaultGatherLimit),
// after a hit's key (After, a page's next).
type Bounds struct {
	Since     time.Time         `json:"since"`
	Until     time.Time         `json:"until"`
	Revision  int               `json:"revision"`
	Ingress   string            `json:"ingress"`
	Partition string            `json:"partition"`
	Labels    map[string]string `json:"labels"`
	Open      *bool             `json:"open"`
	Limit     int               `json:"limit"`
	After     string            `json:"after"`
}

// MatchesBody is what POST …/evals/{eval}/matches takes: the bounds, the
// window as {since, until}.
type MatchesBody struct {
	Window struct {
		Since time.Time `json:"since"`
		Until time.Time `json:"until"`
	} `json:"window"`
	Revision  int               `json:"revision"`
	Ingress   string            `json:"ingress"`
	Partition string            `json:"partition"`
	Labels    map[string]string `json:"labels"`
	Open      *bool             `json:"open"`
	Limit     int               `json:"limit"`
	After     string            `json:"after"`
}

// Bounds is the body's bounds.
func (b MatchesBody) Bounds() Bounds {
	return Bounds{Since: b.Window.Since, Until: b.Window.Until, Revision: b.Revision, Ingress: b.Ingress, Partition: b.Partition,
		Labels: b.Labels, Open: b.Open, Limit: b.Limit, After: b.After}
}

// Hit is one moment an eval's matcher found in a session: the session
// (its revision, its ingress, whether it is open), the slice, when the
// moment ended, and a preview (the texts in its window, cut short).
type Hit struct {
	Eval      string      `json:"eval"`
	Version   int         `json:"version"`
	Session   string      `json:"session"`
	Revision  int         `json:"revision,omitempty"`
	Ingress   string      `json:"ingress,omitempty"`
	Open      bool        `json:"open"`
	Slice     match.Slice `json:"slice"`
	MatchedAt time.Time   `json:"matched_at"`
	Preview   string      `json:"preview"`
}

// Key is the hit's key: its session and its slice's start (a MatchRef).
func (h Hit) Key() string { return h.Session + "/" + strconv.FormatInt(h.Slice.From, 10) }

// Ref is the hit as an experiment remembers it.
func (h Hit) Ref() MatchRef { return MatchRef{Session: h.Session, From: h.Slice.From} }

// MaxPreview bounds a hit's preview.
const MaxPreview = 240

// FindMatches finds app's eval's moments in the sessions the bounds admit,
// newest session first, each session's moments in order, a page at a
// time (skip leaves out the hits it holds: an experiment's kept and
// skipped).
func (m *Module) FindMatches(ctx context.Context, app, eval string, b Bounds, skip func(Hit) bool) (Page[Hit], error) {
	if m.d.Sessions == nil || m.d.Host == nil {
		return Page[Hit]{}, domain.New(CodeRunUnavailable, "this node finds no matches: the module was built without the sessions' read")
	}
	var ds []domain.Detail
	switch {
	case b.Limit < 0 || b.Limit > MaxGatherLimit:
		ds = append(ds, domain.FieldDetail("limit", "range", fmt.Sprintf("1 to %d (%d by default)", MaxGatherLimit, DefaultGatherLimit)))
	case b.Limit == 0:
		b.Limit = DefaultGatherLimit
	}
	if b.Revision < 0 {
		ds = append(ds, domain.FieldDetail("revision", "range.min", "a revision is 1 or more"))
	}
	if !b.Until.IsZero() && !b.Since.IsZero() && !b.Until.After(b.Since) {
		ds = append(ds, domain.FieldDetail("window.until", "range", "the window's until is after its since"))
	}
	if len(ds) > 0 {
		return Page[Hit]{}, domain.Invalid("the bounds are malformed", ds...)
	}
	e, err := m.d.Store.GetEval(ctx, app, eval, 0)
	if err != nil {
		return Page[Hit]{}, err
	}
	if b.Since.IsZero() {
		b.Since = m.d.Clock.Now().UTC().Add(-DefaultGatherWindow)
	}
	ss, err := m.d.Sessions.List(ctx, app, SessionQuery{Revision: b.Revision, Ingress: b.Ingress, Partition: b.Partition, Labels: b.Labels,
		Open: b.Open, Since: b.Since, Until: b.Until})
	if err != nil {
		return Page[Hit]{}, err
	}
	out := Page[Hit]{Items: []Hit{}}
	started := b.After == ""
	for _, s := range ss {
		if s.Kind.OrLive() != domain.SessionLive {
			continue
		}
		rd, err := m.d.Host.Snapshot(ctx, s.ID)
		if domain.HasCode(err, "not_found") {
			continue
		}
		if err != nil {
			return Page[Hit]{}, err
		}
		snap := rd.Snapshot
		for _, sl := range e.Matcher.Match(match.ActorsOf(snap.Agents), snap.Entries, rd.Closed()) {
			h := hitOf(e, snap, sl, !rd.Closed())
			if !started {
				started = h.Key() == b.After
				continue
			}
			if skip != nil && skip(h) {
				continue
			}
			if len(out.Items) == b.Limit {
				out.Next = out.Items[len(out.Items)-1].Key()
				return out, nil
			}
			out.Items = append(out.Items, h)
		}
	}
	if !started {
		return Page[Hit]{}, domain.Invalid("after names no hit of the listing", domain.FieldDetail("after", "unknown", "a next of a page before"))
	}
	return out, nil
}

// hitOf is the hit of slice s of a session's reading.
func hitOf(e Eval, snap domain.SessionSnapshot, s match.Slice, open bool) Hit {
	h := Hit{Eval: e.Name, Version: e.Version, Session: snap.Session.ID, Revision: snap.Session.Revision, Ingress: snap.Session.Labels[domain.LabelIngress],
		Open: open, Slice: s}
	var texts []string
	for _, x := range snap.Entries {
		if x.Pos == s.To {
			h.MatchedAt = x.At.UTC()
		}
		if x.Pos < s.From || x.Pos > s.To || (x.Entry != "message" && x.Entry != "outbox") {
			continue
		}
		var p struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(x.Payload, &p) == nil && strings.TrimSpace(p.Text) != "" {
			texts = append(texts, strings.TrimSpace(p.Text))
		}
	}
	h.Preview = strings.Join(texts, " / ")
	if len(h.Preview) > MaxPreview {
		cut := MaxPreview
		for cut > 0 && !utf8Start(h.Preview[cut]) {
			cut--
		}
		h.Preview = h.Preview[:cut] + "…"
	}
	return h
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// GatherRun is what running an experiment's gather answers: the hits not
// already kept into the experiment or skipped, and when it ran.
type GatherRun struct {
	Items   []Hit     `json:"items"`
	Next    string    `json:"next,omitempty"`
	LastRun time.Time `json:"last_run"`
}

// RunGather runs app's experiment's saved gather: its eval's matcher over
// the sessions its bounds admit (its window back from now), the hits its
// cases hold and its skipped set left out, at most its limit; the run's
// time is recorded on the gather.
func (m *Module) RunGather(ctx context.Context, app, id string) (GatherRun, error) {
	e, err := m.d.Store.GetExperiment(ctx, app, id)
	if err != nil {
		return GatherRun{}, err
	}
	if e.Gather == nil {
		return GatherRun{}, domain.Invalid("the experiment has no gather", domain.FieldDetail("gather", "required", "PUT …/experiments/{id}/gather first"))
	}
	now := m.d.Clock.Now().UTC()
	p, err := m.gatherHits(ctx, app, e)
	if err != nil {
		return GatherRun{}, err
	}
	if _, err := m.update(ctx, app, id, func(x *Experiment) error {
		if x.Gather != nil {
			x.Gather.LastRun = &now
		}
		return nil
	}); err != nil {
		return GatherRun{}, err
	}
	return GatherRun{Items: p.Items, Next: p.Next, LastRun: now}, nil
}

// gatherHits is e's gather run now: its bounds, its window back from now,
// what its cases hold and what it skipped left out.
func (m *Module) gatherHits(ctx context.Context, app string, e Experiment) (Page[Hit], error) {
	g := *e.Gather
	kept, err := m.keptHits(ctx, app, CaseFilter{Experiment: e.ID})
	if err != nil {
		return Page[Hit]{}, err
	}
	for _, r := range e.Skipped {
		kept[r] = true
	}
	return m.FindMatches(ctx, app, g.Eval, Bounds{Since: m.d.Clock.Now().UTC().Add(-g.Window.D()), Revision: g.Revision, Ingress: g.Ingress, Labels: g.Labels,
		Open: g.Open, Limit: g.Limit}, func(h Hit) bool { return kept[h.Ref()] })
}

// keptHits is the moments the cases f holds were cut at: each case's
// session and slice start.
func (m *Module) keptHits(ctx context.Context, app string, f CaseFilter) (map[MatchRef]bool, error) {
	cs, err := m.d.Store.ListCases(ctx, app, f)
	if err != nil {
		return nil, err
	}
	out := map[MatchRef]bool{}
	for _, c := range cs {
		if c.Slice != nil && c.Origin.Session != "" {
			out[MatchRef{Session: c.Origin.Session, From: c.Slice.From}] = true
		}
		if c.Source != nil && c.Source.Hit != nil {
			out[MatchRef{Session: c.Source.Hit.Session, From: c.Source.Hit.From}] = true
		}
	}
	return out, nil
}

// SkipHit remembers a hit the author skipped on app's experiment, so its
// gather does not offer it again.
func (m *Module) SkipHit(ctx context.Context, app, id string, r MatchRef) (Experiment, error) {
	if r.Session == "" || r.From < 1 {
		return Experiment{}, domain.Invalid("a hit is a session and a slice's start", domain.FieldDetail("session", "required", "{session, from}"))
	}
	return m.update(ctx, app, id, func(e *Experiment) error {
		if err := open(e); err != nil {
			return err
		}
		if !slices.Contains(e.Skipped, r) {
			e.Skipped = append(e.Skipped, r)
		}
		return nil
	})
}

// HitRef names a hit a case was kept from: the eval whose matcher found
// it ("" none named), the session, and the slice's start and end (To 0:
// the eval's slice there).
type HitRef struct {
	Eval    string `json:"eval,omitempty"`
	Session string `json:"session"`
	From    int64  `json:"from"`
	To      int64  `json:"to,omitempty"`
}

// sliceOfHit is the slice a hit names in the session's reading: the
// eval's moment starting at From when it names an eval (not_found when the
// matcher finds none there), else From to To with the fork point the end
// of the write before From; and the session's app.
func (m *Module) sliceOfHit(ctx context.Context, app string, h HitRef) (match.Slice, domain.SessionSnapshot, error) {
	if m.d.Host == nil {
		return match.Slice{}, domain.SessionSnapshot{}, noHost()
	}
	rd, err := m.d.Host.Snapshot(ctx, h.Session)
	if err != nil {
		return match.Slice{}, domain.SessionSnapshot{}, err
	}
	snap := rd.Snapshot
	if snap.Session.App != app {
		return match.Slice{}, domain.SessionSnapshot{}, domain.NotFound("session", h.Session)
	}
	if h.Eval != "" {
		e, err := m.d.Store.GetEval(ctx, app, h.Eval, 0)
		if err != nil {
			return match.Slice{}, domain.SessionSnapshot{}, err
		}
		for _, s := range e.Matcher.Match(match.ActorsOf(snap.Agents), snap.Entries, rd.Closed()) {
			if s.From == h.From {
				return s, snap, nil
			}
		}
		return match.Slice{}, domain.SessionSnapshot{}, domain.Invalid("the eval finds no moment there",
			domain.FieldDetail("hit.from", "unknown", fmt.Sprintf("eval %s matches no slice of %s starting at %d", h.Eval, h.Session, h.From)))
	}
	if h.From < 1 || h.To < h.From {
		return match.Slice{}, domain.SessionSnapshot{}, domain.Invalid("a slice runs from a position to one at or after it", domain.FieldDetail("hit.to", "range", "from:to, from 1 or more"))
	}
	s := match.Slice{From: h.From, To: h.To}
	for _, x := range snap.Entries {
		if x.Pos < h.From && x.ForkPoint {
			s.Fork = x.Pos
		}
	}
	if s.Fork == 0 {
		return match.Slice{}, domain.SessionSnapshot{}, domain.Invalid("a slice starts past the session's first write", domain.FieldDetail("hit.from", "range", "no write ends before it"))
	}
	return s, snap, nil
}

// recordedIntercepts is the tool calls the slice's window records, as
// stubs answering them from the record: per tool, its results in order.
func recordedIntercepts(snap domain.SessionSnapshot, s match.Slice) []domain.Intercept {
	var names []string
	values := map[string][]json.RawMessage{}
	for _, x := range snap.Entries {
		if x.Entry != domain.EntryStep || x.Step == nil || x.Pos < s.From || x.Pos > s.To {
			continue
		}
		var items []domain.Item
		if json.Unmarshal(x.Step.Entries, &items) != nil {
			continue
		}
		for _, it := range items {
			if it.Kind() != domain.ItemFunctionCallResult || it.Name == "" {
				continue
			}
			if _, ok := values[it.Name]; !ok {
				names = append(names, it.Name)
			}
			values[it.Name] = append(values[it.Name], recordedValue(it.Output))
		}
	}
	var out []domain.Intercept
	for _, n := range names {
		out = append(out, domain.Intercept{Cutpoint: "tool:" + n, Mode: domain.InterceptStub, Values: values[n]})
	}
	return out
}

// recordedValue is a tool result as a stub serves it: the JSON a text
// output holds, else the output as it was.
func recordedValue(out json.RawMessage) json.RawMessage {
	var text string
	if json.Unmarshal(out, &text) == nil {
		if json.Valid([]byte(text)) {
			if cv, ok := compact(json.RawMessage(text)); ok {
				return cv
			}
		}
		return mustJSON(text)
	}
	if cv, ok := compact(out); ok {
		return cv
	}
	return mustJSON(string(out))
}
