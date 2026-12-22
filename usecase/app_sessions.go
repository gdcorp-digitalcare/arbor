package usecase

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An app's sessions (docs/2026-11-08-design-console-views.md §4 view/sessions, §6.1 "App
// Sessions"): the list filtered and paged, the states derived and counted
// under every other filter, the facets for the filter bar, and per row
// what the drawer shows. Store-backed (K-16): the counts, the total, the
// opened strip and the partitions are the store's tally under the filter
// (exact at any size), the page is the store's listing under the same
// filter and the states, and only the rows a page shows are read whole
// (one snapshot each) for their state, what waits on a human and the
// drawer's facts. A closed row's outcome is on its row. Operators only
// (the route's), narrowed to a bound caller's partition.

// DefaultAppSessionsLimit is a page's rows when the query names none.
const DefaultAppSessionsLimit = 50

// The derived states, in the chips' order.
var appSessionStates = []string{"running", "idle", "waiting", "parked", "closed", "archived"}

// SessionsCoord is what view/sessions reads of the kernel's store.
type SessionsCoord interface {
	ActivityCoord
	LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.LedgerEntry, error)
	GetSession(ctx context.Context, id string) (domain.Session, error)
	TallySessions(ctx context.Context, f domain.SessionFilter, q domain.TallyQuery) (domain.SessionTally, error)
}

// AppSessionsQuery filters and pages view/sessions. States keeps the rows
// in any of those derived states; NeedsMe the rows with something waiting
// on a human; Replays lists the replays too; Ingress, Revision, Partition
// and Outcome (an outcome's status) keep their match; OpenedWithin the
// rows opened since now less it; Text the rows whose external id or a
// label value contains it, or whose id starts with it. ID answers that
// one row whatever the filters say (the drawer's read). After is the last
// row's id of the page before.
type AppSessionsQuery struct {
	States       []string
	NeedsMe      bool
	Replays      bool
	Ingress      string
	Revision     int
	Partition    string
	Outcome      string
	OpenedWithin time.Duration
	Text         string
	ID           string
	Limit        int
	After        string
}

// AppSessionsHead is the list's head: the app, its state, what latest
// resolves to, the retention and the oldest session's open.
type AppSessionsHead struct {
	Env       string           `json:"env,omitempty"`
	Name      string           `json:"name"`
	State     string           `json:"state"`
	Live      *AppSessionsLive `json:"live,omitempty"`
	Retention AppRetention     `json:"retention"`
	Since     *time.Time       `json:"since,omitempty"`
}

// AppSessionsLive is the revision the latest ingress resolves to.
type AppSessionsLive struct {
	Ingress  string `json:"ingress"`
	Revision int    `json:"revision"`
	Release  string `json:"release"`
}

// AppRetention is the days to archive a closed session and to purge an
// archived one (absent: never).
type AppRetention struct {
	ArchiveAfterDays *float64 `json:"archive_after_days,omitempty"`
	PurgeAfterDays   *float64 `json:"purge_after_days,omitempty"`
}

// AppSessionCounts is each derived state's count under every filter but
// the states, and the rows with something waiting on a human.
type AppSessionCounts struct {
	Running  int `json:"running"`
	Idle     int `json:"idle"`
	Waiting  int `json:"waiting"`
	Parked   int `json:"parked"`
	Closed   int `json:"closed"`
	Archived int `json:"archived"`
	NeedsMe  int `json:"needs_me"`
}

// AppSessionFacets is the filter bar's choices: the app's ingresses and
// revisions (the catalog's, every one) and the partitions its sessions
// are in (at most domain.MaxFacetPartitions, sorted; MorePartitions says
// there are more).
type AppSessionFacets struct {
	Ingresses      []string `json:"ingresses"`
	Revisions      []int    `json:"revisions"`
	Partitions     []string `json:"partitions"`
	MorePartitions bool     `json:"more_partitions,omitempty"`
}

// AppSessionParticipants is a row's participants: how many are present
// and the three who joined last.
type AppSessionParticipants struct {
	Count  int      `json:"count"`
	Newest []string `json:"newest"`
}

// AppSessionFork is a fork's origin: the session, the position, when, and
// the fork point as a step of the origin (the session read's
// forked_from.step: the steps the origin had committed there, counted
// from the fork's own copies; absent on an archived fork).
type AppSessionFork struct {
	domain.ForkOrigin
	Step int `json:"step,omitempty"`
}

// AppSessionsRow is one session of the list.
type AppSessionsRow struct {
	ID           string                 `json:"id"`
	ExternalID   string                 `json:"external_id,omitempty"`
	State        string                 `json:"state"`
	Status       domain.SessionStatus   `json:"status"`
	Kind         domain.SessionKind     `json:"kind"`
	ForkedFrom   *AppSessionFork        `json:"forked_from,omitempty"`
	Outcome      *domain.Outcome        `json:"outcome,omitempty"`
	NeedsMe      []SessionNeed          `json:"needs_me"`
	Participants AppSessionParticipants `json:"participants"`
	Partition    string                 `json:"partition,omitempty"`
	Ingress      string                 `json:"ingress,omitempty"`
	Root         string                 `json:"root,omitempty"`
	Revision     int                    `json:"revision"`
	Release      string                 `json:"release"`
	Placement    string                 `json:"placement"`
	SpentMicros  int64                  `json:"spent_micros"`
	BudgetMicros int64                  `json:"budget_micros,omitempty"`
	Steps        int64                  `json:"steps"`
	CreatedAt    time.Time              `json:"created_at"`
	LastActivity *time.Time             `json:"last_activity_at,omitempty"`
	ClosedAt     *time.Time             `json:"closed_at,omitempty"`
	ArchivedAt   *time.Time             `json:"archived_at,omitempty"`
	// Labels is the session's labels, as the session views carry them
	// (the name label, LabelName, is the console's name for it).
	Labels []SessionLabel `json:"labels"`
}

// AppSessionsNext is the next page's cursor.
type AppSessionsNext struct {
	After string `json:"after"`
}

// AppSessionsView is view/sessions.
type AppSessionsView struct {
	AsOf   time.Time        `json:"as_of"`
	Head   AppSessionsHead  `json:"head"`
	Counts AppSessionCounts `json:"counts"`
	// ClosedBy and ArchivedBy split Counts.Closed and Counts.Archived by
	// outcome (AppSessionOutcomes), each summing to its count.
	ClosedBy   AppSessionOutcomes `json:"closed_by"`
	ArchivedBy AppSessionOutcomes `json:"archived_by"`
	Facets     AppSessionFacets   `json:"facets"`
	Placements int                `json:"placements"`
	Total      int                `json:"total"`
	Rows       []AppSessionsRow   `json:"rows"`
	Next       *AppSessionsNext   `json:"next,omitempty"`
	// Opened is the matched sessions counted by when they opened (absent
	// on a read of one session by id).
	Opened *AppSessionsOpened `json:"opened,omitempty"`
}

// scanned is one listed session with what the view derived of it.
type scanned struct {
	s      domain.Session
	agents []domain.Agent
	parks  map[string]domain.Park
	read   bool // agents and parks read
	state  string
	needs  []SessionNeed
}

// Sessions runs view/sessions for app.
func (u AppViews) Sessions(ctx context.Context, app string, q AppSessionsQuery) (AppSessionsView, error) {
	if err := requireApp(app); err != nil {
		return AppSessionsView{}, err
	}
	if q.Limit < 0 || q.Limit > 500 {
		return AppSessionsView{}, domain.Invalid("limit out of range", domain.FieldDetail("limit", "range", "0..500"))
	}
	for _, st := range q.States {
		if !containsString(appSessionStates, st) {
			return AppSessionsView{}, domain.Invalid("state is a derived state", domain.FieldDetail("state", "enum", strings.Join(appSessionStates, ", ")))
		}
	}
	if q.Limit == 0 {
		q.Limit = DefaultAppSessionsLimit
	}
	e := u.Env
	if u.Coord == nil || e.Apps == nil {
		return AppSessionsView{}, domain.New("unavailable.views", "this node serves no app views")
	}
	now := e.Clock.Now()
	apps, err := e.Apps(ctx)
	if err != nil {
		return AppSessionsView{}, err
	}
	var sum *AppSummary
	for i := range apps {
		if apps[i].App == app {
			sum = &apps[i]
		}
	}
	if sum == nil {
		return AppSessionsView{}, domain.NotFound("app", app)
	}
	out := AppSessionsView{AsOf: now, Rows: []AppSessionsRow{}, Facets: AppSessionFacets{Ingresses: []string{}, Revisions: []int{}, Partitions: []string{}}}
	out.Head = AppSessionsHead{Env: e.Name, Name: app, State: appState(*sum)}
	if sum.LatestRevision > 0 {
		out.Head.Live = &AppSessionsLive{Ingress: catalog.LabelLatest, Revision: sum.LatestRevision, Release: sum.LatestVersion}
	}
	if e.Catalog != nil {
		set, err := e.Catalog.GetAppSettings(ctx, app)
		if err != nil && !domain.HasCode(err, "not_found") {
			return AppSessionsView{}, err
		}
		days := func(d time.Duration) *float64 { x := d.Hours() / 24; return &x }
		if d, ok := set.ArchiveAfterFor(); ok {
			out.Head.Retention.ArchiveAfterDays = days(d)
		}
		if d, ok := set.PurgeAfterFor(); ok {
			out.Head.Retention.PurgeAfterDays = days(d)
		}
	}

	// a caller bound to a partition reads its partition's sessions only
	// (docs/2026-10-04-design-access.md §6), as the session listing narrows to it
	scopePartition := ""
	if id := domain.IdentityFrom(ctx); id.Partition != "" {
		if q.Partition != "" {
			if err := id.StandsIn(q.Partition); err != nil {
				return AppSessionsView{}, err
			}
		}
		scopePartition = id.Partition
	}
	kind := domain.SessionKind("")
	if q.Replays {
		kind = domain.SessionKindAny
	}
	// scope is what the facets and a read by id are over: the app, the
	// caller's partition and the kind
	scope := domain.SessionFilter{App: app, Status: domain.SessionStatusAll, Kind: kind, Partition: scopePartition, Now: now}
	f := scope
	if scopePartition == "" {
		f.Partition = q.Partition
	}
	f.Revision, f.Outcome, f.Text, f.NeedsMe = q.Revision, q.Outcome, q.Text, q.NeedsMe
	if q.Ingress != "" {
		f.Labels = map[string]string{domain.LabelIngress: q.Ingress}
	}
	if q.OpenedWithin > 0 {
		f.CreatedFrom = now.Add(-q.OpenedWithin)
	}

	// the filter bar's ingresses and revisions are the catalog's
	if e.Catalog != nil {
		ins, err := e.Catalog.ListIngresses(ctx, app)
		if err != nil {
			return AppSessionsView{}, err
		}
		for _, in := range ins {
			out.Facets.Ingresses = append(out.Facets.Ingresses, in.Name)
		}
		sort.Strings(out.Facets.Ingresses)
		revs, err := e.Catalog.ListRevisions(ctx, app)
		if err != nil {
			return AppSessionsView{}, err
		}
		for _, r := range revs {
			out.Facets.Revisions = append(out.Facets.Revisions, r.Number)
		}
		sort.Ints(out.Facets.Revisions)
	}

	// the counts, the total and the oldest match are the store's tally
	// under the filter (the states left to the chips); the facets are over
	// the scope, in the same call when the filter's partition is the scope's.
	// The strip is read in the same call too (one pass of the store a status
	// class, not two): a named window plans from the clock alone; an
	// unbounded one needs the oldest match first (a read of its own, which
	// the strip's step depends on), and then counts and buckets together.
	sameScope := f.Partition == scope.Partition
	var plan openedPlan
	tq := domain.TallyQuery{Counts: q.ID == "", Facets: sameScope}
	if q.ID == "" {
		if q.OpenedWithin > 0 {
			plan = planOpened(now, q.OpenedWithin, nil)
			tq.From, tq.Step = plan.From, plan.Step
		} else {
			first, err := u.Coord.TallySessions(ctx, f, domain.TallyQuery{Oldest: true})
			if err != nil {
				return AppSessionsView{}, err
			}
			plan = planOpened(now, 0, first.Oldest)
			if !plan.Empty {
				tq.From, tq.Step = plan.From, plan.Step
			}
		}
	}
	tally, err := u.Coord.TallySessions(ctx, f, tq)
	if err != nil {
		return AppSessionsView{}, err
	}
	facets := tally
	if !sameScope {
		if facets, err = u.Coord.TallySessions(ctx, scope, domain.TallyQuery{Facets: true}); err != nil {
			return AppSessionsView{}, err
		}
	}
	out.Head.Since, out.Placements = facets.Since, facets.Placements
	if facets.Partitions != nil {
		out.Facets.Partitions = facets.Partitions
	}
	out.Facets.MorePartitions = facets.MorePartitions

	if q.ID != "" {
		s, err := u.Coord.GetSession(ctx, q.ID)
		if domain.HasCode(err, "not_found") || err == nil && !scope.MatchesSession(s, nil) {
			return AppSessionsView{}, domain.NotFound("session", q.ID)
		}
		if err != nil {
			return AppSessionsView{}, err
		}
		x := &scanned{s: s}
		if err := u.derive(ctx, x, now); err != nil {
			return AppSessionsView{}, err
		}
		row, err := u.row(ctx, x)
		if err != nil {
			return AppSessionsView{}, err
		}
		out.Rows, out.Total = append(out.Rows, row), 1
		return out, nil
	}

	for _, g := range tally.Groups {
		switch g.State {
		case domain.SessionChipRunning:
			out.Counts.Running += g.Count
		case domain.SessionChipIdle:
			out.Counts.Idle += g.Count
		case domain.SessionChipWaiting:
			out.Counts.Waiting += g.Count
		case domain.SessionChipParked:
			out.Counts.Parked += g.Count
		case domain.SessionChipClosed:
			out.Counts.Closed += g.Count
			out.ClosedBy.addN(g.Outcome, g.Count)
		case domain.SessionChipArchived:
			out.Counts.Archived += g.Count
			out.ArchivedBy.addN(g.Outcome, g.Count)
		}
		if g.NeedsMe {
			out.Counts.NeedsMe += g.Count
		}
		if len(q.States) == 0 || containsString(q.States, stateChip(g.State)) {
			out.Total += g.Count
		}
	}

	// the strip: planned above, filled by the same tally
	strip := plan.fill(tally.Buckets, tally.Older)
	out.Opened = &strip

	// the page: the listing under the filter and the states, from the
	// cursor of the row after which it starts (the newest when that
	// session is not this app's)
	pf := f
	pf.States, pf.Limit = q.States, q.Limit+1
	if q.After != "" {
		after, err := u.Coord.GetSession(ctx, q.After)
		switch {
		case err == nil && scope.MatchesSession(after, nil):
			c := domain.CursorOf(after)
			pf.After = &c
		case err != nil && !domain.HasCode(err, "not_found"):
			return AppSessionsView{}, err
		}
	}
	page, err := u.Coord.FindSessions(ctx, pf)
	if err != nil {
		return AppSessionsView{}, err
	}
	if len(page) > q.Limit {
		page = page[:q.Limit]
		out.Next = &AppSessionsNext{After: page[len(page)-1].ID}
	}
	xs := make([]*scanned, len(page))
	for i, s := range page {
		xs[i] = &scanned{s: s}
	}
	// the page's rows are read whole in one call, not one a row
	if err := u.hydrate(ctx, xs); err != nil {
		return AppSessionsView{}, err
	}
	for _, x := range xs {
		if err := u.derive(ctx, x, now); err != nil {
			return AppSessionsView{}, err
		}
		row, err := u.row(ctx, x)
		if err != nil {
			return AppSessionsView{}, err
		}
		out.Rows = append(out.Rows, row)
	}
	return out, nil
}

// stateChip is the chip a derived state counts under (a closing session
// is idle to the list).
func stateChip(st string) string { return domain.SessionChip(st) }

// derive reads what the state and the needs need: a session not ended is
// read whole at one position, its needs judged for the reader (the
// context's identity).
func (u AppViews) derive(ctx context.Context, x *scanned, now time.Time) error {
	switch x.s.Status {
	case domain.SessionClosed, domain.SessionArchived:
		x.state, x.needs = string(x.s.Status), sessionNeeds(x.s, nil, nil, nil)
		return nil
	}
	if err := u.snapshot(ctx, x); err != nil {
		return err
	}
	x.state = sessionStateOf(x.s, x.agents, now)
	// whether the reader may answer a held call is judged against the
	// session as its own view judges it
	x.needs = sessionNeeds(x.s, x.agents, x.parks, domain.SessionCaller(domain.IdentityFrom(ctx), x.s).MayAnswer)
	return nil
}

func (u AppViews) snapshot(ctx context.Context, x *scanned) error {
	return u.hydrate(ctx, []*scanned{x})
}

// hydrate reads the sessions of xs not yet read, whole at one position, in
// one call: their rows, actors and parks. A session the store no longer
// holds is read as having no actors and no parks (an empty read), as every
// reader of this view treats a not_found.
func (u AppViews) hydrate(ctx context.Context, xs []*scanned) error {
	var ids []string
	for _, x := range xs {
		if !x.read {
			ids = append(ids, x.s.ID)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	snaps, err := u.Coord.SessionSnapshot(ctx, domain.SnapshotQuery{SessionIDs: ids, EventKinds: []string{domain.LedgerEventPark}})
	if err != nil && !domain.HasCode(err, "not_found") {
		return err
	}
	byID := make(map[string]domain.SessionSnapshot, len(snaps))
	for _, snap := range snaps {
		byID[snap.Session.ID] = snap
	}
	for _, x := range xs {
		if x.read {
			continue
		}
		snap, ok := byID[x.s.ID]
		if !ok {
			x.read, x.parks = true, map[string]domain.Park{}
			continue
		}
		x.s, x.agents, x.parks, x.read = snap.Session, snap.Agents, domain.LastParks(snap.Events), true
	}
	return nil
}

// outcome is a closed or archived session's outcome, off its row (the
// close wrote it, domain.Session.Outcome): no read per session.
func (u AppViews) outcome(x *scanned) *domain.Outcome {
	if x.s.Status != domain.SessionClosed && x.s.Status != domain.SessionArchived {
		return nil
	}
	return x.s.Outcome
}

// row is a scanned session as the list's row.
func (u AppViews) row(ctx context.Context, x *scanned) (AppSessionsRow, error) {
	if err := u.snapshot(ctx, x); err != nil {
		return AppSessionsRow{}, err
	}
	o := u.outcome(x)
	s := x.s
	// the row's needs are copied, the answers' state set on the copy
	needs := make([]SessionNeed, len(x.needs))
	copy(needs, x.needs)
	if err := u.Env.Answers.State(ctx, x.agents, needs); err != nil {
		return AppSessionsRow{}, err
	}
	row := AppSessionsRow{ID: s.ID, ExternalID: s.ExternalID, State: x.state, Status: s.Status, Kind: s.Kind.OrLive(), Outcome: o,
		NeedsMe: needs, Partition: s.Partition, Ingress: s.Labels[domain.LabelIngress], Revision: s.Revision, Release: s.Release,
		Placement: domain.PlacementOf(s.ID), SpentMicros: s.Meter.Get(domain.CounterCostMicros), BudgetMicros: domain.BudgetOf(s).Pool(),
		Steps: s.Meter.Get(domain.CounterSteps), CreatedAt: s.CreatedAt, ClosedAt: s.ClosedAt, Participants: AppSessionParticipants{Newest: []string{}},
		Labels: labelsOf(s.Labels)}
	if s.Archive != nil {
		at := s.Archive.At
		row.ArchivedAt = &at
	}
	if s.ForkedFrom != nil {
		n, err := forkStep(ctx, u.Coord, s)
		if err != nil {
			return AppSessionsRow{}, err
		}
		row.ForkedFrom = &AppSessionFork{ForkOrigin: *s.ForkedFrom, Step: n}
	}
	var present []domain.Participant
	for _, p := range s.Participants {
		if p.Present() {
			present = append(present, p)
		}
	}
	row.Participants.Count = len(present)
	sort.SliceStable(present, func(i, j int) bool { return present[i].JoinedAt.After(present[j].JoinedAt) })
	for i := 0; i < len(present) && i < 3; i++ {
		row.Participants.Newest = append(row.Participants.Newest, present[i].ID)
	}
	var last time.Time
	for _, a := range x.agents {
		if a.ID == s.EntryAgent {
			row.Root = a.Template()
		}
		if a.LastTurnAt != nil && a.LastTurnAt.After(last) {
			last = *a.LastTurnAt
		}
	}
	if s.ClosedAt != nil && s.ClosedAt.After(last) {
		last = *s.ClosedAt
	}
	if !last.IsZero() {
		row.LastActivity = &last
	}
	return row, nil
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func containsString(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
