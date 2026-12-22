package usecase

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The environment's console views (docs/2026-11-08-design-console-views.md §3): views/home,
// the hub's numbers, and views/attention, the failures that belong to no
// session. Each composes the reads (the apps, the nodes' reflections, the
// day's activity, the catalog's publishes and ingress moves, the outbound
// module's dead letters, the schedules' streaks) into the page's shape;
// operators only (the routes'). The day begins at midnight in the
// reader's zone (DayQuery.Zone; none: UTC).

// DayQuery is a view's day: the zone whose midnight begins it.
type DayQuery struct {
	Zone *time.Location
}

func (q DayQuery) start(now time.Time) time.Time {
	z := q.Zone
	if z == nil {
		z = time.UTC
	}
	l := now.In(z)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, z)
}

// EnvViews are the environment's views over their reads.
type EnvViews struct {
	// ActivitySteps bounds the steps one session's day figures read (its
	// newest of the window); 0 = ActivitySteps.
	ActivitySteps int
	Apps          func(ctx context.Context) ([]AppSummary, error)
	Nodes         func(ctx context.Context) ([]NodeStatus, error)
	Coord         ActivityCoord
	// Answers reads which held calls an answer has landed for: each need
	// the views list that is a held call carries its State, read for the
	// agents that hold a call a listed need names, no more; the zero
	// value: none does.
	Answers CallAnswers
	// Catalog reads the publishes and the ingress moves.
	Catalog catalog.Store
	// Webhooks is the outbound module's dead letters since a time,
	// grouped by app and ingress; nil: none (the module is off).
	Webhooks func(ctx context.Context, since time.Time) ([]DeadLetterGroup, error)
	// Schedules is the schedules failing now with their streaks; nil:
	// none (the module is off).
	Schedules func(ctx context.Context) ([]FailingSchedule, error)
	// Sheet is an app's capability sheet (CapabilitySheet); nil leaves
	// it out.
	Sheet func(ctx context.Context, app string) (Sheet, error)
	// Events is a node's runtime events (ReadNodeEvents); nil leaves
	// views/nodes' events out.
	Events func(ctx context.Context, q ReadNodeEventsQuery) (ReadNodeEventsResult, error)
	// Settings is views/settings' reads.
	Settings EnvSettingsReads
	// Tunables is the fleet's set tunables by key (domain.Tunables.All);
	// nil leaves views/attention's tunable_drift items out.
	Tunables func(ctx context.Context) (map[string]domain.TunableValue, error)
	// Series is the metrics component (views/nodes' process.series); nil
	// leaves the series out.
	Series SeriesReader
	// Name is the environment's name (arbor.WithEnvironmentName); ""
	// none.
	Name string
	// PublicURL is the node's base URL as the outside reaches it
	// (--public-url); "" when unset (the edge uses the request's host).
	PublicURL string
	Clock     domain.Clock
}

// origin is the node's public origin as the views carry it: PublicURL
// without a trailing slash; "" for none.
func (u EnvViews) origin() string { return strings.TrimRight(u.PublicURL, "/") }

// DeadLetterGroup is the outbound module's dead letters to one app's
// ingress: how many, across how many sessions, the first and the last,
// and the last one's error and status.
type DeadLetterGroup struct {
	App        string    `json:"app"`
	Ingress    string    `json:"ingress"`
	Count      int64     `json:"count"`
	Sessions   int64     `json:"sessions"`
	FirstAt    time.Time `json:"first_at"`
	LastAt     time.Time `json:"last_at"`
	LastError  string    `json:"last_error,omitempty"`
	LastStatus int       `json:"last_status,omitempty"`
}

// FailingSchedule is a schedule whose firings fail tick after tick: how
// many in a row, since when, and the last error.
type FailingSchedule struct {
	App       string    `json:"app"`
	Name      string    `json:"name"`
	Streak    int       `json:"streak"`
	Since     time.Time `json:"since"`
	LastAt    time.Time `json:"last_at"`
	LastError string    `json:"last_error,omitempty"`
	Attempts  int       `json:"attempts"` // the current tick's failed attempts
}

// ---- views/home ---------------------------------------------------------------

// EnvHome is views/home.
type EnvHome struct {
	AsOf     time.Time       `json:"as_of"`
	Head     EnvHead         `json:"head"`
	Apps     []EnvApp        `json:"apps"`
	Sessions EnvSessions     `json:"sessions"`
	NeedsMe  []SessionNeedIn `json:"needs_me"`
	// NeedsMeTotal is every need of every app's sessions; NeedsMe is the
	// NeedsListed newest of them.
	NeedsMeTotal int `json:"needs_me_total"`
	DayFigures
	Nodes  []EnvNode   `json:"nodes"`
	Recent []EnvChange `json:"recent"`
	// New says the environment has no app yet: the getting-started state.
	New bool `json:"new"`
}

// EnvHead is the environment's head: the version its nodes run (the
// newest when they differ), its health (healthy: every node fresh and
// every store reachable; degraded otherwise), its stores as the freshest
// node probed them, and when the oldest fresh node started.
type EnvHead struct {
	Name      string             `json:"name,omitempty"` // the environment's name
	Version   string             `json:"version"`
	Health    string             `json:"health"`
	Stores    []domain.NodeStore `json:"stores"`
	StartedAt *time.Time         `json:"started_at,omitempty"`
}

// EnvApp is one app as the hub lists it.
type EnvApp struct {
	Name  string `json:"name"`
	State string `json:"state"` // serving | unpublished
	Live  int    `json:"live"`
	// NeedsMe is the items waiting on a human in the app's sessions (a
	// session with two held calls counts two); NeedsMeSessions the
	// sessions with at least one, as view/sessions' counts.needs_me
	// counts them (sessionNeeds).
	NeedsMe         int    `json:"needs_me"`
	NeedsMeSessions int    `json:"needs_me_sessions"`
	SpentMicros     int64  `json:"spent_today_micros"`
	Ingress         string `json:"ingress"` // the default ingress (latest)
	Revision        int    `json:"revision,omitempty"`
	Release         string `json:"release,omitempty"`
}

// EnvSessions is the live sessions and how many opened today;
// Truncated says the day's figures met their bound (ActivitySessions).
type EnvSessions struct {
	Live        int  `json:"live"`
	OpenedToday int  `json:"opened_today"`
	Truncated   bool `json:"truncated,omitempty"`
}

// EnvNode is one node as the hub's table shows it.
type EnvNode struct {
	ID        string    `json:"id"`
	State     string    `json:"state"` // up | stale
	Version   string    `json:"version"`
	Sessions  int       `json:"sessions"`
	Claims    int       `json:"claims"`
	Seen      time.Time `json:"seen"`
	StartedAt time.Time `json:"started_at"`
}

// EnvChange is one change of an app: a revision published, or an
// ingress moved (its target after the move).
type EnvChange struct {
	App      string                 `json:"app"`
	Kind     string                 `json:"kind"` // publish | deploy
	Ingress  string                 `json:"ingress,omitempty"`
	Target   *catalog.IngressTarget `json:"target,omitempty"`
	Revision int                    `json:"revision,omitempty"`
	Release  string                 `json:"release,omitempty"`
	At       time.Time              `json:"at"`
	By       string                 `json:"by,omitempty"`
}

// recentChanges is how many changes a view lists.
const recentChanges = 10

// Home runs views/home.
func (u EnvViews) Home(ctx context.Context, q DayQuery) (EnvHome, error) {
	now := u.Clock.Now()
	day := q.start(now)
	out := EnvHome{AsOf: now, Apps: []EnvApp{}, NeedsMe: []SessionNeedIn{}, Nodes: []EnvNode{}, Recent: []EnvChange{}}
	apps, err := u.Apps(ctx)
	if err != nil {
		return EnvHome{}, err
	}
	out.New = len(apps) == 0
	nodes, err := u.Nodes(ctx)
	if err != nil {
		return EnvHome{}, err
	}
	out.Head, out.Nodes = envHead(nodes), envNodes(nodes)
	out.Head.Name = u.Name
	ss, truncated, err := gatherActivity(ctx, u.Coord, "", day.Add(-24*time.Hour), u.ActivitySteps)
	if err != nil {
		return EnvHome{}, err
	}
	out.DayFigures = dayFigures(ss, day, now)
	out.Sessions.Truncated = truncated
	byApp := map[string][]activitySession{}
	for _, s := range ss {
		byApp[s.session.App] = append(byApp[s.session.App], s)
		if s.session.Status == domain.SessionRunning {
			out.Sessions.Live++
		}
		if !s.session.CreatedAt.Before(day) {
			out.Sessions.OpenedToday++
		}
	}
	if out.NeedsMe, out.NeedsMeTotal, err = u.needsIn(ctx, ss); err != nil {
		return EnvHome{}, err
	}
	for _, a := range apps {
		row := EnvApp{Name: a.App, State: appState(a), Ingress: catalog.LabelLatest, Revision: a.LatestRevision, Release: a.LatestVersion}
		mine := byApp[a.App]
		for _, s := range mine {
			if s.session.Status == domain.SessionRunning {
				row.Live++
			}
			if n := len(sessionNeeds(s.session, s.agents, s.parks, nil)); n > 0 {
				row.NeedsMe += n
				row.NeedsMeSessions++
			}
		}
		row.SpentMicros = dayFigures(mine, day, now).Spend.SpentMicros
		out.Apps = append(out.Apps, row)
	}
	if out.Recent, err = u.changes(ctx, ""); err != nil {
		return EnvHome{}, err
	}
	return out, nil
}

// appState is serving when the latest label names a revision.
func appState(a AppSummary) string {
	if a.LatestRevision > 0 {
		return "serving"
	}
	return "unpublished"
}

// NeedsListed is how many needs a view that lists every need of many
// sessions lists: the newest, with the total beside them.
const NeedsListed = 50

// needsIn is what waits on a human across the sessions not ended
// (sessionNeeds), each naming its session and app with the session's
// labels: the NeedsListed newest (by when the need began: the hold's time,
// else the park's), newest first, and the total of them all. whether the
// reader (the context's identity) may answer a held call is judged against
// each session, as the session's view judges it. A held call's state is
// read for the listed needs only.
func (u EnvViews) needsIn(ctx context.Context, ss []activitySession) ([]SessionNeedIn, int, error) {
	out := []SessionNeedIn{}
	id := domain.IdentityFrom(ctx)
	agents := map[string]domain.Agent{}
	for _, s := range ss {
		for _, n := range sessionNeeds(s.session, s.agents, s.parks, domain.SessionCaller(id, s.session).MayAnswer) {
			out = append(out, SessionNeedIn{SessionNeed: n, Session: s.session.ID, ExternalID: s.session.ExternalID, App: s.session.App, Labels: labelsOf(s.session.Labels)})
			if n.Kind == "held" {
				for _, a := range s.agents {
					if a.ID == n.Agent {
						agents[a.ID] = a
					}
				}
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return needSince(out[i].SessionNeed).After(needSince(out[j].SessionNeed)) })
	total := len(out)
	if total > NeedsListed {
		out = out[:NeedsListed]
	}
	cache := map[string]map[string]bool{}
	for i := range out {
		if err := u.Answers.Mark(ctx, agents, cache, &out[i].SessionNeed); err != nil {
			return nil, 0, err
		}
	}
	return out, total, nil
}

func envHead(nodes []NodeStatus) EnvHead {
	h := EnvHead{Health: "healthy", Stores: []domain.NodeStore{}}
	var freshest time.Time
	for _, n := range nodes {
		if n.Stale {
			h.Health = "degraded"
			continue
		}
		if v := n.Version.Version; v > h.Version {
			h.Version = v
		}
		if h.StartedAt == nil || n.StartedAt.Before(*h.StartedAt) {
			at := n.StartedAt
			h.StartedAt = &at
		}
		if n.Seen.After(freshest) && len(n.Stores) > 0 {
			freshest, h.Stores = n.Seen, n.Stores
		}
		for _, s := range n.Stores {
			if !s.Reachable {
				h.Health = "degraded"
			}
		}
	}
	return h
}

func envNodes(nodes []NodeStatus) []EnvNode {
	out := []EnvNode{}
	for _, n := range nodes {
		state := "up"
		if n.Stale {
			state = "stale"
		}
		out = append(out, EnvNode{ID: n.ID, State: state, Version: n.Version.Version, Sessions: n.Sessions, Claims: n.Claims, Seen: n.Seen, StartedAt: n.StartedAt})
	}
	return out
}

// changes is app's ("" every app's) newest publishes and ingress moves.
func (u EnvViews) changes(ctx context.Context, app string) ([]EnvChange, error) {
	out := []EnvChange{}
	if u.Catalog == nil {
		return out, nil
	}
	revs, err := u.Catalog.ListRevisions(ctx, app)
	if err != nil {
		return nil, err
	}
	for _, r := range revs {
		out = append(out, EnvChange{App: r.App, Kind: "publish", Revision: r.Number, Release: r.ReleaseVersion, At: r.CreatedAt, By: r.CreatedBy})
	}
	moves, err := u.moves(ctx, app)
	if err != nil {
		return nil, err
	}
	out = append(out, moves...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })
	if len(out) > recentChanges {
		out = out[:recentChanges]
	}
	return out, nil
}

// moves is every ingress move of app ("" every app), as changes.
func (u EnvViews) moves(ctx context.Context, app string) ([]EnvChange, error) {
	ins, err := u.Catalog.ListIngresses(ctx, app)
	if err != nil {
		return nil, err
	}
	var out []EnvChange
	for _, in := range ins {
		log, err := u.Catalog.IngressLog(ctx, in.App, in.Name)
		if err != nil {
			return nil, err
		}
		for _, m := range log {
			c := EnvChange{App: m.App, Kind: "deploy", Ingress: m.Name, At: m.At, By: m.By}
			if m.After != nil {
				t := m.After.Target
				c.Target, c.Revision = &t, t.Revision
			}
			out = append(out, c)
		}
	}
	return out, nil
}

// ---- views/attention -----------------------------------------------------------

// AttentionWindow is how far back views/attention reads dead letters.
const AttentionWindow = 7 * 24 * time.Hour

// EnvAttention is views/attention: what failed outside any session,
// oldest first.
type EnvAttention struct {
	Env   string          `json:"env,omitempty"`
	AsOf  time.Time       `json:"as_of"`
	Items []AttentionItem `json:"items"`
}

// AttentionItem is one failure no session's needs-me reaches, by where
// its fact lives (Kind): webhook (the outbound module's dead letters to
// an app's ingress), schedule (a schedule failing tick after tick),
// provider (a model circuit open on a node), node (a node's warning about
// itself), store (a store a node cannot reach), tunable_drift (a tunable
// the fleet's nodes do not agree on), unpriced (model calls no price
// covered, from the metrics). The structure is the item's; the console
// writes the sentence.
type AttentionItem struct {
	Kind      string     `json:"kind"`
	App       string     `json:"app,omitempty"`
	Since     time.Time  `json:"since"`
	Count     int64      `json:"count,omitempty"`
	LastAt    *time.Time `json:"last_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	// webhook
	Ingress    string `json:"ingress,omitempty"`
	Sessions   int64  `json:"sessions,omitempty"`
	LastStatus int    `json:"last_status,omitempty"`
	// schedule
	Schedule string `json:"schedule,omitempty"`
	// provider
	Circuit string `json:"circuit,omitempty"`
	State   string `json:"state,omitempty"`
	// node, provider, store: the nodes that say so
	Nodes []string `json:"nodes,omitempty"`
	// node
	Code   string `json:"code,omitempty"`
	Reason string `json:"reason,omitempty"`
	// store
	Store   string `json:"store,omitempty"`
	Backend string `json:"backend,omitempty"`
	// tunable_drift: the key, the fleet's value and who put it when set,
	// and every fresh node's effective value (Nodes the ones that differ)
	Key    string            `json:"key,omitempty"`
	Value  string            `json:"value,omitempty"`
	Set    bool              `json:"set,omitempty"`
	By     string            `json:"by,omitempty"`
	Values map[string]string `json:"values,omitempty"`
	// unpriced: the calls by provider record and model
	Models []AttentionModel `json:"models,omitempty"`
}

// AttentionModel is one model's unpriced calls: the provider record that
// served it (model.provider) and the model as served (llm.model), the
// keys of Settings › Prices' rows.
type AttentionModel struct {
	Provider string `json:"provider,omitempty"`
	Model    string `json:"model"`
	Count    int64  `json:"count"`
}

// Attention runs views/attention.
func (u EnvViews) Attention(ctx context.Context) (EnvAttention, error) {
	now := u.Clock.Now()
	out := EnvAttention{Env: u.Name, AsOf: now, Items: []AttentionItem{}}
	if u.Webhooks != nil {
		groups, err := u.Webhooks(ctx, now.Add(-AttentionWindow))
		if err != nil {
			return EnvAttention{}, err
		}
		for _, g := range groups {
			last := g.LastAt
			out.Items = append(out.Items, AttentionItem{Kind: "webhook", App: g.App, Ingress: g.Ingress, Since: g.FirstAt, LastAt: &last, Count: g.Count,
				Sessions: g.Sessions, LastError: g.LastError, LastStatus: g.LastStatus})
		}
	}
	if u.Schedules != nil {
		failing, err := u.Schedules(ctx)
		if err != nil {
			return EnvAttention{}, err
		}
		for _, f := range failing {
			last := f.LastAt
			out.Items = append(out.Items, AttentionItem{Kind: "schedule", App: f.App, Schedule: f.Name, Since: f.Since, LastAt: &last, Count: int64(f.Streak), LastError: f.LastError})
		}
	}
	var nodes []NodeStatus
	if u.Nodes != nil {
		var err error
		if nodes, err = u.Nodes(ctx); err != nil {
			return EnvAttention{}, err
		}
		out.Items = append(out.Items, nodeItems(nodes)...)
	}
	if u.Tunables != nil {
		// the fleet's values unreadable: no drift items, and the view is
		// still served (an operator reads it when a store is down)
		if values, err := u.Tunables(ctx); err == nil {
			out.Items = append(out.Items, driftItems(values, nodes)...)
		}
	}
	if it, ok := u.unpriced(ctx, now); ok {
		out.Items = append(out.Items, it)
	}
	sort.SliceStable(out.Items, func(i, j int) bool { return out.Items[i].Since.Before(out.Items[j].Since) })
	return out, nil
}

// nodeItems is the fresh nodes' open circuits, warnings and unreachable
// stores, one item per circuit, warning code and store, the nodes that
// say so named, since the earliest of them.
func nodeItems(nodes []NodeStatus) []AttentionItem {
	var out []AttentionItem
	idx := map[string]int{}
	add := func(key string, it AttentionItem, node string) {
		if i, ok := idx[key]; ok {
			if it.Since.Before(out[i].Since) {
				out[i].Since = it.Since
			}
			out[i].Count += it.Count
			out[i].Nodes = append(out[i].Nodes, node)
			return
		}
		idx[key] = len(out)
		it.Nodes = []string{node}
		out = append(out, it)
	}
	for _, n := range nodes {
		if n.Stale {
			continue
		}
		for _, c := range n.Circuits {
			if c.State == "closed" {
				continue
			}
			add("provider:"+c.Key, AttentionItem{Kind: "provider", Circuit: c.Key, State: c.State, Since: c.Since}, n.ID)
		}
		for _, w := range n.Warnings {
			since := w.Since
			if since.IsZero() {
				since = n.StartedAt
			}
			add("node:"+w.Code, AttentionItem{Kind: "node", Code: w.Code, Reason: w.Reason, Since: since}, n.ID)
		}
		for _, s := range n.Stores {
			if s.Reachable {
				continue
			}
			add("store:"+s.Kind, AttentionItem{Kind: "store", Store: s.Kind, Backend: s.Backend, Since: s.Since, Count: s.Errors, LastError: s.LastError}, n.ID)
		}
	}
	return out
}
