package usecase

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An app's overview (docs/2026-11-08-design-console-views.md §4 view/overview): the head
// (its state, what is live and who published it, its revision and release
// counts and first publish), its ingresses and the roots the live release
// exposes, the first page of its live sessions with their totals, what
// waits on a human in them, the day's figures scoped to it, its recent
// deployments and its draft. Operators only (the route's).

// AppSessionsPage is how many live sessions the overview lists.
const AppSessionsPage = 20

// AppOverview is view/overview of an app.
type AppOverview struct {
	AsOf      time.Time       `json:"as_of"`
	Head      AppHead         `json:"head"`
	Ingresses []AppIngress    `json:"ingresses"`
	Roots     []string        `json:"roots"`
	Sessions  AppSessions     `json:"sessions"`
	NeedsMe   []SessionNeedIn `json:"needs_me"`
	// NeedsMeTotal is every need of the app's sessions (the sessions' items,
	// as NeedsMe lists them before the cap): NeedsMe is the NeedsListed
	// newest of them.
	NeedsMeTotal int `json:"needs_me_total"`
	DayFigures
	Deployments []EnvChange `json:"deployments"`
	Draft       *AppDraft   `json:"draft,omitempty"`
	// Sheet is the capability sheet of the release latest runs: its first
	// line and the whole as Markdown; nil when the app has none to read.
	Sheet *AppSheet `json:"sheet,omitempty"`
}

// AppSheet is an app's capability sheet on its overview.
type AppSheet struct {
	Release  string `json:"release,omitempty"`
	Revision int    `json:"revision,omitempty"`
	Line     string `json:"line"`
	Markdown string `json:"markdown"`
	// Actors is the sheet's actors in its order: each one's name, kind,
	// place, and its description when its definition declares one
	// (describe: its summary, else its description's first sentence).
	Actors []AppSheetActor `json:"actors"`
}

// AppSheetActor is one actor of the sheet.
type AppSheetActor struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Place       string `json:"place"`
	Description string `json:"description,omitempty"`
}

// sheetActors is the sheet's actors section as rows.
func sheetActors(s Sheet) []AppSheetActor {
	out := []AppSheetActor{}
	for _, sec := range s.Sections {
		if sec.Key != SheetActors {
			continue
		}
		for _, r := range sec.Rows {
			out = append(out, AppSheetActor{Name: r.Label, Kind: r.Cells["kind"], Place: r.Cells["place"], Description: r.Cells["description"]})
		}
	}
	return out
}

// AppHead is the app's head: its state, what its latest ingress resolves
// to now and that revision's publish, how many revisions and releases it
// has, and when its first revision was published.
type AppHead struct {
	Env  string `json:"env,omitempty"` // the environment's name
	Name string `json:"name"`
	// Summary is the app's short summary (AppSummaryOf): the bundle's
	// declared one, else its About's first sentence.
	Summary   string     `json:"summary,omitempty"`
	State     string     `json:"state"` // serving | unpublished
	Live      *AppLive   `json:"live,omitempty"`
	Revisions int        `json:"revisions"`
	Releases  int        `json:"releases"`
	Since     *time.Time `json:"since,omitempty"`
}

// AppLive is the revision the latest ingress resolves to now.
type AppLive struct {
	Ingress     string    `json:"ingress"`
	Revision    int       `json:"revision"`
	Release     string    `json:"release"`
	PublishedAt time.Time `json:"published_at"`
	PublishedBy string    `json:"published_by,omitempty"`
}

// AppIngress is one ingress for the Open a session verb.
type AppIngress struct {
	Name   string                `json:"name"`
	Kind   string                `json:"kind"`
	Target catalog.IngressTarget `json:"target"`
	Public bool                  `json:"public"`
}

// AppSessions is the app's live sessions: how many, how many opened
// today, and the first page, most recent activity first.
type AppSessions struct {
	Count       int             `json:"count"`
	OpenedToday int             `json:"opened_today"`
	Rows        []AppSessionRow `json:"rows"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// AppSessionRow is one live session as the overview lists it.
type AppSessionRow struct {
	ID           string     `json:"id"`
	ExternalID   string     `json:"external_id,omitempty"`
	State        string     `json:"state"` // running | waiting | idle | parked
	Waiting      int        `json:"waiting"`
	Participants int        `json:"participants"`
	SpentMicros  int64      `json:"spent_micros"`
	CreatedAt    time.Time  `json:"created_at"`
	LastActivity *time.Time `json:"last_activity_at,omitempty"`
	// Labels is the session's labels, as view/sessions' rows carry them.
	Labels []SessionLabel `json:"labels"`
}

// AppDraft is the app's draft: how many changes it holds, who staged it
// and when.
type AppDraft struct {
	Version  int       `json:"version"`
	Changes  int       `json:"changes"`
	StagedBy string    `json:"staged_by,omitempty"`
	StagedAt time.Time `json:"staged_at"`
}

// AppViews are an app's views over their reads.
type AppViews struct {
	Env EnvViews
	// Review is the draft's review (its changes); not_found.draft when
	// the app has none.
	Review func(ctx context.Context, app string) (DraftReview, error)
	// Coord is what view/sessions reads of the kernel's store; nil: it
	// answers unavailable.views.
	Coord SessionsCoord
	// Schedules is the app's schedules with their runs (ReadSchedules);
	// nil leaves them out.
	Schedules func(ctx context.Context, app string) (ReadSchedulesResult, error)
	// QualitySpend is the quality module's spend by component over a
	// window (the hub's); nil leaves it out.
	QualitySpend func(ctx context.Context, app, window string) ([]QualityComponentSpend, error)
	// Capabilities is the capabilities view (the app's Settings' reading
	// of declared against granted); nil leaves it out.
	Capabilities func(ctx context.Context, q CapabilitiesQuery) (CapabilitiesView, error)
}

// Overview runs view/overview for app.
func (u AppViews) Overview(ctx context.Context, app string, q DayQuery) (AppOverview, error) {
	if err := requireApp(app); err != nil {
		return AppOverview{}, err
	}
	e := u.Env
	now := e.Clock.Now()
	day := q.start(now)
	apps, err := e.Apps(ctx)
	if err != nil {
		return AppOverview{}, err
	}
	var sum *AppSummary
	for i := range apps {
		if apps[i].App == app {
			sum = &apps[i]
		}
	}
	if sum == nil {
		return AppOverview{}, domain.NotFound("app", app)
	}
	out := AppOverview{AsOf: now, Ingresses: []AppIngress{}, Roots: []string{}, NeedsMe: []SessionNeedIn{}, Deployments: []EnvChange{}}
	out.Head = AppHead{Env: e.Name, Name: app, State: appState(*sum)}
	for _, x := range sum.Exposed {
		out.Roots = append(out.Roots, x.Root)
	}
	revs, err := e.Catalog.ListRevisions(ctx, app)
	if err != nil {
		return AppOverview{}, err
	}
	rels, err := e.Catalog.ListReleases(ctx, app)
	if err != nil {
		return AppOverview{}, err
	}
	out.Head.Revisions, out.Head.Releases = len(revs), len(rels)
	for _, r := range revs {
		if out.Head.Since == nil || r.CreatedAt.Before(*out.Head.Since) {
			at := r.CreatedAt
			out.Head.Since = &at
		}
		if r.Number == sum.LatestRevision {
			out.Head.Live = &AppLive{Ingress: catalog.LabelLatest, Revision: r.Number, Release: r.ReleaseVersion, PublishedAt: r.CreatedAt, PublishedBy: r.CreatedBy}
		}
	}
	ins, err := e.Catalog.ListIngresses(ctx, app)
	if err != nil {
		return AppOverview{}, err
	}
	for _, in := range ins {
		kind := in.Kind
		if kind == "" {
			kind = catalog.IngressHTTP
		}
		out.Ingresses = append(out.Ingresses, AppIngress{Name: in.Name, Kind: kind, Target: in.Target, Public: in.Public})
	}
	ss, truncated, err := gatherActivity(ctx, e.Coord, app, day.Add(-24*time.Hour), e.ActivitySteps)
	if err != nil {
		return AppOverview{}, err
	}
	out.DayFigures = dayFigures(ss, day, now)
	if out.NeedsMe, out.NeedsMeTotal, err = e.needsIn(ctx, ss); err != nil {
		return AppOverview{}, err
	}
	out.Sessions = appSessions(ss, day, now)
	out.Sessions.Truncated = truncated
	moves, err := e.moves(ctx, app)
	if err != nil {
		return AppOverview{}, err
	}
	sort.SliceStable(moves, func(i, j int) bool { return moves[i].At.After(moves[j].At) })
	if len(moves) > recentChanges {
		moves = moves[:recentChanges]
	}
	out.Deployments = append(out.Deployments, moves...)
	if out.Draft, err = u.draft(ctx, app); err != nil {
		return AppOverview{}, err
	}
	if e.Sheet != nil && sum.LatestRevision > 0 {
		sheet, err := e.Sheet(ctx, app)
		if err != nil && !domain.HasCode(err, "not_found") {
			return AppOverview{}, err
		}
		if err == nil {
			out.Sheet = &AppSheet{Release: sheet.Release, Revision: sheet.Revision, Line: SheetLine(sheet), Markdown: sheet.Markdown, Actors: sheetActors(sheet)}
			out.Head.Summary = AppSummaryOf(sum.Summary, sheet)
		}
	}
	if out.Head.Summary == "" {
		out.Head.Summary = AppSummaryOf(sum.Summary, Sheet{})
	}
	return out, nil
}

func appSessions(ss []activitySession, day, now time.Time) AppSessions {
	out := AppSessions{Rows: []AppSessionRow{}}
	for _, s := range ss {
		if s.session.Status != domain.SessionRunning {
			continue
		}
		out.Count++
		if !s.session.CreatedAt.Before(day) {
			out.OpenedToday++
		}
		row := AppSessionRow{ID: s.session.ID, ExternalID: s.session.ExternalID, State: sessionStateOf(s.session, s.agents, now),
			Waiting: len(needsOf(s.agents, s.parks, nil)), SpentMicros: s.session.Meter.Get(domain.CounterCostMicros), CreatedAt: s.session.CreatedAt,
			Labels: labelsOf(s.session.Labels)}
		for _, p := range s.session.Participants {
			if p.Present() {
				row.Participants++
			}
		}
		var last time.Time
		for _, st := range s.steps {
			if st.CommittedAt.After(last) {
				last = st.CommittedAt
			}
		}
		for _, a := range s.agents {
			if a.LastTurnAt != nil && a.LastTurnAt.After(last) {
				last = *a.LastTurnAt
			}
		}
		if !last.IsZero() {
			row.LastActivity = &last
		}
		out.Rows = append(out.Rows, row)
	}
	sort.SliceStable(out.Rows, func(i, j int) bool { return lastOf(out.Rows[i]).After(lastOf(out.Rows[j])) })
	if len(out.Rows) > AppSessionsPage {
		out.Rows = out.Rows[:AppSessionsPage]
	}
	return out
}

func lastOf(r AppSessionRow) time.Time {
	if r.LastActivity != nil {
		return *r.LastActivity
	}
	return r.CreatedAt
}

func (u AppViews) draft(ctx context.Context, app string) (*AppDraft, error) {
	if u.Env.Catalog == nil {
		return nil, nil
	}
	d, err := u.Env.Catalog.GetDraft(ctx, app)
	if domain.HasCode(err, "not_found") {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := &AppDraft{Version: d.Version, StagedBy: d.UpdatedBy, StagedAt: d.UpdatedAt}
	if u.Review != nil {
		rev, err := u.Review(ctx, app)
		if err != nil && !domain.HasCode(err, "not_found") {
			return nil, err
		}
		out.Changes = len(rev.Changes)
	}
	return out, nil
}
