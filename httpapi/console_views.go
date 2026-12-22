package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The console's page views (docs/2026-11-08-design-console-views.md §3, §4, §5;
// docs/console-handoff.md "Console views of 2026-11-09"): one call per
// page, each a use case that composes the reads (usecase/session_views.go,
// usecase/env_views.go) and returns the page's shape, which the handler
// writes as it comes.

// ConsoleViews are the views' use cases; nil (or a nil view) = their
// routes answer unavailable.views.
type ConsoleViews struct {
	Session interface {
		Overview(ctx context.Context, c domain.Caller) (usecase.SessionOverview, error)
		Topology(ctx context.Context, c domain.Caller) (usecase.SessionTopology, error)
		Ledger(ctx context.Context, c domain.Caller, q usecase.LedgerViewQuery) (usecase.SessionLedgerView, error)
		Step(ctx context.Context, c domain.Caller, step int64) (usecase.SessionStepView, error)
		Activity(ctx context.Context, c domain.Caller, q usecase.ActivityViewQuery) (usecase.SessionActivityView, error)
		ActivityCount(ctx context.Context, c domain.Caller, q usecase.ActivityCountQuery) (usecase.SessionActivityCount, error)
		Chat(ctx context.Context, c domain.Caller, q usecase.ChatViewQuery) (usecase.SessionChat, error)
		Diagnostics(ctx context.Context, c domain.Caller, q usecase.DiagnosticsQuery) (usecase.SessionDiagnostics, error)
		Trace(ctx context.Context, c domain.Caller, traceID string) (usecase.DiagTrace, error)
		Actor(ctx context.Context, c domain.Caller, name string) (usecase.SessionActorView, error)
		Quality(ctx context.Context, c domain.Caller) (usecase.SessionQualityView, error)
	}
	Env interface {
		Home(ctx context.Context, q usecase.DayQuery) (usecase.EnvHome, error)
		Attention(ctx context.Context) (usecase.EnvAttention, error)
		AppsList(ctx context.Context, q usecase.EnvAppsQuery) (usecase.EnvApps, error)
		NodesList(ctx context.Context, q usecase.EnvNodesQuery) (usecase.EnvNodes, error)
		Spend(ctx context.Context, q usecase.SpendQuery) (usecase.EnvSpend, error)
		SettingsView(ctx context.Context) (usecase.EnvSettings, error)
	}
	App interface {
		Overview(ctx context.Context, app string, q usecase.DayQuery) (usecase.AppOverview, error)
		Sessions(ctx context.Context, app string, q usecase.AppSessionsQuery) (usecase.AppSessionsView, error)
		Deployments(ctx context.Context, app string, q usecase.DeploymentsQuery) (usecase.AppDeployments, error)
		Spend(ctx context.Context, app string, q usecase.AppSpendQuery) (usecase.AppSpend, error)
		Revisions(ctx context.Context, app string) (usecase.RevisionsView, error)
		Compare(ctx context.Context, app string, q usecase.RevisionCompareQuery) (usecase.RevisionCompareView, error)
		SettingsView(ctx context.Context, app string) (usecase.AppSettingsView, error)
	}
}

func (s *Server) consoleViews() *ConsoleViews {
	if s.deps.ConsoleViews == nil {
		return &ConsoleViews{}
	}
	return s.deps.ConsoleViews
}

// viewSessionOverview answers GET /v1/apps/{app}/sessions/{id}/view/overview.
func (s *Server) viewSessionOverview(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Overview(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionTopology answers GET /v1/apps/{app}/sessions/{id}/view/topology.
func (s *Server) viewSessionTopology(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Topology(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// dayQuery reads ?tz=<IANA zone>: the zone whose midnight begins the
// view's day (none: UTC).
func dayQuery(r *http.Request) (usecase.DayQuery, error) {
	raw := r.URL.Query().Get("tz")
	if raw == "" {
		return usecase.DayQuery{}, nil
	}
	z, err := time.LoadLocation(raw)
	if err != nil {
		return usecase.DayQuery{}, domain.Invalid("tz is an IANA time zone", domain.FieldDetail("tz", "format", raw))
	}
	return usecase.DayQuery{Zone: z}, nil
}

// viewEnvHome answers GET /v1/admin/views/home[?tz=]: the environment's hub.
func (s *Server) viewEnvHome(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().Env
	if v == nil {
		return viewsUnavailable()
	}
	q, err := dayQuery(r)
	if err != nil {
		return err
	}
	res, err := v.Home(r.Context(), q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewEnvAttention answers GET /v1/admin/views/attention: what failed
// outside any session.
func (s *Server) viewEnvAttention(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().Env
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Attention(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewAppOverview answers GET /v1/admin/apps/{app}/view/overview[?tz=].
func (s *Server) viewAppOverview(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	q, err := dayQuery(r)
	if err != nil {
		return err
	}
	res, err := v.Overview(r.Context(), r.PathValue("app"), q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// queryInt reads ?name= as a non-negative integer (absent: 0).
func queryInt(r *http.Request, name string) (int64, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return 0, domain.Invalid(name+" is a non-negative integer", domain.FieldDetail(name, "format", raw))
	}
	return n, nil
}

// viewSessionLedger answers GET
// /v1/apps/{app}/sessions/{id}/view/ledger[?before_step=&limit=|?after=&state=&limit=|?around_step=&limit=][&at_least=]:
// the session's steps from now backwards, limit steps a page, read forward
// past the ledger position after (S17), or the page holding the session
// step around_step (S16); a ledger reader's.
func (s *Server) viewSessionLedger(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	beforeStep, limit, err := pageQuery(r)
	if err != nil {
		return err
	}
	q := usecase.LedgerViewQuery{BeforeStep: beforeStep, Limit: limit}
	if r.URL.Query().Has("around_step") {
		if r.URL.Query().Has("before_step") || r.URL.Query().Has("after") {
			return domain.Invalid("around_step, after and before_step are three cursors: give one", domain.FieldDetail("around_step", "exclusive", "before_step, after"))
		}
		n, err := queryInt(r, "around_step")
		if err != nil {
			return err
		}
		q.AroundStep = &n
	}
	if r.URL.Query().Has("after") {
		if r.URL.Query().Has("before_step") {
			return domain.Invalid("after and before_step are two cursors: give one", domain.FieldDetail("after", "exclusive", "before_step"))
		}
		after, err := queryInt(r, "after")
		if err != nil {
			return err
		}
		q.After = &after
	}
	if q.State, q.AtLeast, err = stateQuery(r); err != nil {
		return err
	}
	res, err := v.Ledger(r.Context(), c, q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionStep answers GET /v1/apps/{app}/sessions/{id}/view/ledger/{step}: the
// step's drawer, one session step whole.
func (s *Server) viewSessionStep(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	step, err := strconv.ParseInt(r.PathValue("step"), 10, 64)
	if err != nil || step < 1 {
		return domain.Invalid("step is a session step", domain.FieldDetail("step", "format", r.PathValue("step")))
	}
	res, err := v.Step(r.Context(), c, step)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionActivity answers GET
// /v1/apps/{app}/sessions/{id}/view/activity[?before_activity=&limit=&actor=|?after=&state=&limit=&actor=[&count=true]][&at_least=]:
// the session told as activities and acts (docs/2026-11-10-design-activity.md), paged
// by activities, newest last, or read forward past the ledger position
// after (S17); a ledger reader's, as view/ledger is.
func (s *Server) viewSessionActivity(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	q := usecase.ActivityViewQuery{BeforeActivity: r.URL.Query().Get("before_activity"),
		Limit: int(min(limit, 1<<20)), Actor: r.URL.Query().Get("actor")}
	if r.URL.Query().Has("after") {
		if r.URL.Query().Has("before_activity") {
			return domain.Invalid("after and before_activity are two cursors: give one", domain.FieldDetail("after", "exclusive", "before_activity"))
		}
		after, err := queryInt(r, "after")
		if err != nil {
			return err
		}
		q.After = &after
	}
	if q.State, q.AtLeast, err = stateQuery(r); err != nil {
		return err
	}
	if r.URL.Query().Has("count") {
		var count bool
		switch raw := r.URL.Query().Get("count"); raw {
		case "true":
			count = true
		case "false":
		default:
			return domain.Invalid("count is true or false", domain.FieldDetail("count", "format", raw))
		}
		if count {
			res, err := v.ActivityCount(r.Context(), c, q)
			if err != nil {
				return err
			}
			writeJSON(w, http.StatusOK, res)
			return nil
		}
	}
	res, err := v.Activity(r.Context(), c, q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// stateQuery reads a view's ?state= (the print of a forward read's cursor,
// newer.state: with after alone) and ?at_least= (a ledger position, the
// seq a write of the caller's got back).
func stateQuery(r *http.Request) (state string, atLeast *int64, err error) {
	qs := r.URL.Query()
	if qs.Has("state") && !qs.Has("after") {
		return "", nil, domain.Invalid("state is the print of a forward read's cursor: send it with after", domain.FieldDetail("state", "requires", "after"))
	}
	if qs.Has("at_least") {
		n, err := queryInt(r, "at_least")
		if err != nil {
			return "", nil, err
		}
		atLeast = &n
	}
	return qs.Get("state"), atLeast, nil
}

// pageQuery reads ?before_step=&limit= (a journal view's page, in steps).
func pageQuery(r *http.Request) (beforeStep int64, limit int, err error) {
	if beforeStep, err = queryInt(r, "before_step"); err != nil {
		return
	}
	var l int64
	if l, err = queryInt(r, "limit"); err != nil {
		return
	}
	return beforeStep, int(min(l, 1<<20)), nil
}

// viewSessionChat answers GET
// /v1/apps/{app}/sessions/{id}/view/chat[?before_step=&limit=]: the board, paged as
// view/ledger is, a ledger reader's.
func (s *Server) viewSessionChat(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	beforeStep, limit, err := pageQuery(r)
	if err != nil {
		return err
	}
	res, err := v.Chat(r.Context(), c, usecase.ChatViewQuery{BeforeStep: beforeStep, Limit: limit})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionDiagnostics answers GET
// /v1/apps/{app}/sessions/{id}/view/diagnostics[?after=&limit=]: the turns, the log
// lines (paged by after), the exchanges and the deliveries.
func (s *Server) viewSessionDiagnostics(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	res, err := v.Diagnostics(r.Context(), c, usecase.DiagnosticsQuery{After: r.URL.Query().Get("after"), Limit: int(min(limit, 1<<20))})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionTrace answers GET
// /v1/apps/{app}/sessions/{id}/view/diagnostics/turns/{trace_id}: one turn's spans.
func (s *Server) viewSessionTrace(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Trace(r.Context(), c, r.PathValue("trace_id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionActor answers GET /v1/apps/{app}/sessions/{id}/view/topology/actors/{name}:
// one actor whole, a session reader's (the journal's parts a ledger
// reader's).
func (s *Server) viewSessionActor(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Actor(r.Context(), c, r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// openedWithin are view/sessions' windows.
var openedWithin = map[string]time.Duration{"24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour, "30d": 30 * 24 * time.Hour}

// viewAppSessions answers GET /v1/admin/apps/{app}/view/sessions with its
// filters (state, needs_me, replays, ingress, revision, partition,
// outcome, opened_within, text), id for one row, limit and after.
func (s *Server) viewAppSessions(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	qs := r.URL.Query()
	q := usecase.AppSessionsQuery{NeedsMe: qs.Get("needs_me") == "true", Replays: qs.Get("replays") == "true", Ingress: qs.Get("ingress"),
		Partition: qs.Get("partition"), Outcome: qs.Get("outcome"), Text: qs.Get("text"), ID: qs.Get("id"), After: qs.Get("after")}
	if raw := qs.Get("state"); raw != "" {
		q.States = strings.Split(raw, ",")
	}
	rev, err := queryInt(r, "revision")
	if err != nil {
		return err
	}
	limit, err := queryInt(r, "limit")
	if err != nil {
		return err
	}
	q.Revision, q.Limit = int(min(rev, 1<<30)), int(min(limit, 1<<20))
	if raw := qs.Get("opened_within"); raw != "" {
		d, ok := openedWithin[raw]
		if !ok {
			return domain.Invalid("opened_within is 24h, 7d or 30d", domain.FieldDetail("opened_within", "enum", "24h, 7d, 30d"))
		}
		q.OpenedWithin = d
	}
	res, err := v.Sessions(r.Context(), r.PathValue("app"), q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewEnvApps answers GET /v1/admin/views/apps[?app=][&tz=]: every app by
// name, or one with its items.
func (s *Server) viewEnvApps(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().Env
	if v == nil {
		return viewsUnavailable()
	}
	day, err := dayQuery(r)
	if err != nil {
		return err
	}
	res, err := v.AppsList(r.Context(), usecase.EnvAppsQuery{DayQuery: day, App: r.URL.Query().Get("app")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewEnvNodes answers GET /v1/admin/views/nodes[?events_limit=]: the
// nodes, the stores, the placements, the events merged.
func (s *Server) viewEnvNodes(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().Env
	if v == nil {
		return viewsUnavailable()
	}
	n, err := queryInt(r, "events_limit")
	if err != nil {
		return err
	}
	res, err := v.NodesList(r.Context(), usecase.EnvNodesQuery{EventsLimit: int(min(n, 1<<20))})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// spendQuery reads ?window=&tz=.
func spendQuery(r *http.Request) (usecase.SpendQuery, error) {
	day, err := dayQuery(r)
	return usecase.SpendQuery{DayQuery: day, Window: r.URL.Query().Get("window")}, err
}

// viewEnvSpend answers GET /v1/admin/views/spend[?window=][&tz=].
func (s *Server) viewEnvSpend(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().Env
	if v == nil {
		return viewsUnavailable()
	}
	q, err := spendQuery(r)
	if err != nil {
		return err
	}
	res, err := v.Spend(r.Context(), q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewEnvSettings answers GET /v1/admin/views/settings.
func (s *Server) viewEnvSettings(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().Env
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.SettingsView(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewAppDeployments answers GET
// /v1/admin/apps/{app}/view/deployments[?window=][&tz=].
func (s *Server) viewAppDeployments(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	q, err := spendQuery(r)
	if err != nil {
		return err
	}
	res, err := v.Deployments(r.Context(), r.PathValue("app"), usecase.DeploymentsQuery{DayQuery: q.DayQuery, Window: q.Window})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewAppSpend answers GET
// /v1/admin/apps/{app}/view/spend[?window=][&cut=][&tz=].
func (s *Server) viewAppSpend(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	q, err := spendQuery(r)
	if err != nil {
		return err
	}
	res, err := v.Spend(r.Context(), r.PathValue("app"), usecase.AppSpendQuery{SpendQuery: q, Cut: r.URL.Query().Get("cut")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewAppRevisions answers GET /v1/admin/apps/{app}/view/revisions.
func (s *Server) viewAppRevisions(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Revisions(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewAppCompare answers GET /v1/admin/apps/{app}/view/compare?a=&b=.
func (s *Server) viewAppCompare(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	a, err := queryInt(r, "a")
	if err != nil {
		return err
	}
	b, err := queryInt(r, "b")
	if err != nil {
		return err
	}
	res, err := v.Compare(r.Context(), r.PathValue("app"), usecase.RevisionCompareQuery{A: int(min(a, 1<<30)), B: int(min(b, 1<<30))})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewAppSettings answers GET /v1/admin/apps/{app}/view/settings.
func (s *Server) viewAppSettings(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	v := s.consoleViews().App
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.SettingsView(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}

// viewSessionQuality answers GET /v1/apps/{app}/sessions/{id}/view/quality: the
// session's quality, a ledger reader's.
func (s *Server) viewSessionQuality(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	v := s.consoleViews().Session
	if v == nil {
		return viewsUnavailable()
	}
	res, err := v.Quality(r.Context(), c)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
