package usecase

import (
	"context"
	"net/url"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An app's deployments (docs/2026-11-08-design-console-views.md §4 view/deployments, §6.1
// "App Deployments"): per ingress its target as routes (each with the
// revision it gives now and that revision's release), what it exposes,
// its outbound target with the dead letters to it, its traffic today, its
// log (created, the newest move, every move), the draft's pending write of
// it, and the schedules that post through it; the app's role map. One
// read of the catalog, the day's sessions, the outbound module's dead
// letters and the schedules. Operators only (the route's).

// DeploymentsQuery names the window the dead letters are read over
// (24h, 72h, 7d, 14d, 1m; default 24h) and the operator's day.
type DeploymentsQuery struct {
	DayQuery
	Window string
}

// DeploymentsHead is the page's head.
type DeploymentsHead struct {
	Env       string           `json:"env,omitempty"`
	Name      string           `json:"name"`
	State     string           `json:"state"`
	Live      *AppSessionsLive `json:"live,omitempty"`
	Revisions int              `json:"revisions"`
}

// DeployRoute is one route of an ingress's target: the label it follows
// (Via) or the revision named, the revision it gives now and its release,
// a split's weight.
type DeployRoute struct {
	Via      string `json:"via,omitempty"`
	Revision int    `json:"revision,omitempty"`
	Release  string `json:"release,omitempty"`
	Weight   int    `json:"weight,omitempty"`
}

// DeployTarget is an ingress's target as routes.
type DeployTarget struct {
	Kind   string        `json:"kind"`
	Routes []DeployRoute `json:"routes"`
}

// DeployEntrances is what an ingress exposes: every root the live release
// exposes (an ingress does not narrow them), each with its kind and
// whether it is instanced.
type DeployEntrances struct {
	All   bool         `json:"all"`
	Roots []DeployRoot `json:"roots"`
}

// DeployRoot is an exposed root on an ingress: its kind, whether it is
// instanced, and who may speak to it there: the roles its gate takes
// (its participants) in the revision the ingress resolves to now, each
// with whom that revision's role map admits to it (empty when that
// revision's manifest has no such root).
type DeployRoot struct {
	EnvAppsRoot
	Roles []DeployRole `json:"roles"`
}

// DeployOutbound is an ingress's outbound target: its kind, the host it
// pushes to, the dead letters to it over the window and the first's time.
type DeployOutbound struct {
	Kind        string     `json:"kind"`
	Host        string     `json:"host,omitempty"`
	DeadLetters int64      `json:"dead_letters"`
	Since       *time.Time `json:"since,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// DeployTraffic is the sessions an ingress opened: running now, opened
// today, and the steps they committed in the last minute, a second.
type DeployTraffic struct {
	Open           int     `json:"open"`
	OpenedToday    int     `json:"opened_today"`
	StepsPerSecond float64 `json:"steps_per_second"`
}

// DeployMove is a move of an ingress: when, who, its target before and
// after.
type DeployMove struct {
	At   time.Time              `json:"at"`
	By   string                 `json:"by,omitempty"`
	From *catalog.IngressTarget `json:"from,omitempty"`
	To   *catalog.IngressTarget `json:"to,omitempty"`
}

// DeployPending is the draft's write of an ingress: the target it stages
// (nil: the ingress removed), who staged the draft and when.
type DeployPending struct {
	To       *catalog.IngressTarget `json:"to,omitempty"`
	Removed  bool                   `json:"removed,omitempty"`
	StagedBy string                 `json:"staged_by,omitempty"`
	StagedAt time.Time              `json:"staged_at"`
}

// DeploySchedule is a schedule posting through an ingress, with its run.
type DeploySchedule struct {
	Name    string          `json:"name"`
	Spec    string          `json:"spec,omitempty"`
	Root    string          `json:"root,omitempty"`
	Overlap string          `json:"overlap"`
	Paused  bool            `json:"paused"`
	Armed   bool            `json:"armed"`
	NextAt  *time.Time      `json:"next_at,omitempty"`
	Last    *ScheduleFiring `json:"last,omitempty"`
	Failing int             `json:"failing"` // the newest firings that failed in a row
}

// DeployIngress is one ingress of view/deployments.
type DeployIngress struct {
	Name      string                `json:"name"`
	Note      string                `json:"note,omitempty"`
	Kind      string                `json:"kind"`
	Public    bool                  `json:"public"`
	System    bool                  `json:"system"`
	Target    DeployTarget          `json:"target"`
	Entrances DeployEntrances       `json:"entrances"`
	Outbound  *DeployOutbound       `json:"outbound,omitempty"`
	Traffic   DeployTraffic         `json:"traffic"`
	Created   *DeployMove           `json:"created,omitempty"`
	Moved     *DeployMove           `json:"moved,omitempty"`
	Log       []catalog.IngressMove `json:"log"`
	Pending   *DeployPending        `json:"pending,omitempty"`
	Schedules []DeploySchedule      `json:"schedules"`
}

// DeployRole is one role of the role map and who it admits.
type DeployRole struct {
	Role   string         `json:"role"`
	Admits []domain.Admit `json:"admits"`
}

// AppDeployments is view/deployments.
type AppDeployments struct {
	AsOf   time.Time       `json:"as_of"`
	Head   DeploymentsHead `json:"head"`
	Window string          `json:"window"`
	// Origin is the node's public origin (--public-url), what an
	// ingress's address begins with; absent when the node has none.
	Origin    string          `json:"origin,omitempty"`
	Ingresses []DeployIngress `json:"ingresses"`
	Roles     []DeployRole    `json:"roles"`
	// Labels are the app's labels by name: the revision each names, when
	// it last moved and who moved it.
	Labels []DeployLabel `json:"labels"`
}

// DeployLabel is one label of the app: the revision it names, when it
// last moved and who moved it ("" when no one is named).
type DeployLabel struct {
	Label    string    `json:"label"`
	Revision int       `json:"revision"`
	MovedAt  time.Time `json:"moved_at"`
	MovedBy  string    `json:"moved_by,omitempty"`
}

// Deployments runs view/deployments for app.
func (u AppViews) Deployments(ctx context.Context, app string, q DeploymentsQuery) (AppDeployments, error) {
	if err := requireApp(app); err != nil {
		return AppDeployments{}, err
	}
	e := u.Env
	if e.Apps == nil || e.Catalog == nil {
		return AppDeployments{}, domain.New("unavailable.views", "this node serves no app views")
	}
	now := e.Clock.Now()
	f, err := frameOf(SpendQuery{DayQuery: q.DayQuery, Window: q.Window}, now)
	if err != nil {
		return AppDeployments{}, err
	}
	apps, err := e.Apps(ctx)
	if err != nil {
		return AppDeployments{}, err
	}
	var sum *AppSummary
	for i := range apps {
		if apps[i].App == app {
			sum = &apps[i]
		}
	}
	if sum == nil {
		return AppDeployments{}, domain.NotFound("app", app)
	}
	out := AppDeployments{AsOf: now, Window: f.name, Origin: e.origin(), Ingresses: []DeployIngress{}, Roles: []DeployRole{}}
	out.Head = DeploymentsHead{Env: e.Name, Name: app, State: appState(*sum)}
	revs, err := e.Catalog.ListRevisions(ctx, app)
	if err != nil {
		return AppDeployments{}, err
	}
	release := map[int]string{}
	for _, r := range revs {
		release[r.Number] = r.ReleaseVersion
	}
	out.Head.Revisions = len(revs)
	if sum.LatestRevision > 0 {
		out.Head.Live = &AppSessionsLive{Ingress: catalog.LabelLatest, Revision: sum.LatestRevision, Release: release[sum.LatestRevision]}
	}
	labels, err := e.Catalog.ListLabels(ctx, app)
	if err != nil {
		return AppDeployments{}, err
	}
	byLabel := map[string]int{}
	out.Labels = []DeployLabel{}
	for _, l := range labels {
		byLabel[l.Label] = l.Revision
		out.Labels = append(out.Labels, DeployLabel{Label: l.Label, Revision: l.Revision, MovedAt: l.UpdatedAt, MovedBy: l.By})
	}
	for _, role := range sortedKeys(sum.Roles) {
		admits := sum.Roles[role]
		if admits == nil {
			admits = []domain.Admit{}
		}
		out.Roles = append(out.Roles, DeployRole{Role: role, Admits: admits})
	}
	kinds := map[string]AppAgent{}
	for _, ag := range sum.Agents {
		kinds[ag.Name] = ag
	}
	var roots []EnvAppsRoot
	for _, x := range sum.Exposed {
		ag := kinds[x.Root]
		kind := ag.Kind
		if kind == "" {
			kind = domain.DefinitionAgent
		}
		roots = append(roots, EnvAppsRoot{Name: x.Root, Kind: kind, Instanced: ag.Instance != ""})
	}
	rolesAt := revisionRoles(ctx, e.Catalog, app)

	// the day's sessions by ingress
	day := q.start(now)
	traffic := map[string]*DeployTraffic{}
	if e.Coord != nil {
		ss, _, err := gatherActivity(ctx, e.Coord, app, day, e.ActivitySteps)
		if err != nil {
			return AppDeployments{}, err
		}
		minute := now.Add(-time.Minute)
		for _, s := range ss {
			in := s.session.Labels[domain.LabelIngress]
			if in == "" {
				continue
			}
			t := traffic[in]
			if t == nil {
				t = &DeployTraffic{}
				traffic[in] = t
			}
			if s.session.Status == domain.SessionRunning {
				t.Open++
			}
			if !s.session.CreatedAt.Before(day) {
				t.OpenedToday++
			}
			for _, st := range s.steps {
				if st.CommittedAt.After(minute) {
					t.StepsPerSecond += 1.0 / 60
				}
			}
		}
	}
	dead := map[string]DeadLetterGroup{}
	if e.Webhooks != nil {
		gs, err := e.Webhooks(ctx, f.from)
		if err != nil {
			return AppDeployments{}, err
		}
		for _, g := range gs {
			if g.App == app {
				dead[g.Ingress] = g
			}
		}
	}
	scheds := map[string][]DeploySchedule{}
	if u.Schedules != nil {
		res, err := u.Schedules(ctx, app)
		if err != nil && !domain.HasCode(err, "not_found") {
			return AppDeployments{}, err
		}
		for _, sv := range res.Schedules {
			in := sv.Ingress
			if in == "" {
				in = catalog.IngressLatest
			}
			ds := DeploySchedule{Name: sv.Name, Spec: sv.Spec, Root: sv.Root, Overlap: sv.Overlap, Paused: sv.Paused, Armed: sv.Armed, NextAt: sv.NextRun, Last: sv.LastRun}
			for i := len(sv.Firings) - 1; i >= 0 && sv.Firings[i].Outcome == "failed"; i-- {
				ds.Failing++
			}
			scheds[in] = append(scheds[in], ds)
		}
	}
	var draft *catalog.Draft
	if d, err := e.Catalog.GetDraft(ctx, app); err == nil {
		draft = &d
	} else if !domain.HasCode(err, "not_found") {
		return AppDeployments{}, err
	}
	ins, err := e.Catalog.ListIngresses(ctx, app)
	if err != nil {
		return AppDeployments{}, err
	}
	for _, in := range ins {
		in = in.Normalized()
		kind := in.Kind
		if kind == "" {
			kind = catalog.IngressHTTP
		}
		target := deployTarget(in.Target, byLabel, release)
		entrances := DeployEntrances{All: true, Roots: []DeployRoot{}}
		byRoot, err := rolesAt(resolvedRevision(target))
		if err != nil {
			return AppDeployments{}, err
		}
		for _, r := range roots {
			rs := byRoot[r.Name]
			if rs == nil {
				rs = []DeployRole{}
			}
			entrances.Roots = append(entrances.Roots, DeployRoot{EnvAppsRoot: r, Roles: rs})
		}
		di := DeployIngress{Name: in.Name, Note: in.Note, Kind: kind, Public: in.Public, System: in.IsSystem(), Entrances: entrances,
			Target: target, Log: []catalog.IngressMove{}, Schedules: []DeploySchedule{}}
		if t := traffic[in.Name]; t != nil {
			di.Traffic = *t
		}
		if in.Outbound != nil {
			o := &DeployOutbound{Kind: in.Outbound.Kind}
			if u, err := url.Parse(in.Outbound.URL); err == nil {
				o.Host = u.Host
			}
			if g, ok := dead[in.Name]; ok {
				first := g.FirstAt
				o.DeadLetters, o.Since, o.LastError = g.Count, &first, g.LastError
			}
			di.Outbound = o
		}
		log, err := e.Catalog.IngressLog(ctx, app, in.Name)
		if err != nil {
			return AppDeployments{}, err
		}
		di.Log = append(di.Log, log...)
		sort.SliceStable(log, func(i, j int) bool { return log[i].At.Before(log[j].At) })
		if len(log) > 0 {
			di.Created, di.Moved = moveOf(log[0]), moveOf(log[len(log)-1])
		}
		if draft != nil {
			if w, ok := draft.Ingresses[in.Name]; ok {
				p := &DeployPending{StagedBy: draft.UpdatedBy, StagedAt: draft.UpdatedAt}
				if w == nil {
					p.Removed = true
				} else {
					t := w.Target
					p.To = &t
				}
				di.Pending = p
			}
		}
		if s := scheds[in.Name]; s != nil {
			di.Schedules = s
		}
		out.Ingresses = append(out.Ingresses, di)
	}
	return out, nil
}

// resolvedRevision is the revision a target gives now: its one route's,
// a split's heaviest (the first of equal weights); 0 for none.
func resolvedRevision(t DeployTarget) int {
	best, weight := 0, -1
	for _, r := range t.Routes {
		if r.Revision > 0 && r.Weight > weight {
			best, weight = r.Revision, r.Weight
		}
	}
	return best
}

// revisionRoles reads, per revision (once each), who may speak to each
// root: the roles the root's gate takes in the revision's manifest
// (Manifest.AdmittedRoles), each with whom its role map admits (the
// revision's settings, else the defaults it runs on).
func revisionRoles(ctx context.Context, cat catalog.Store, app string) func(rev int) (map[string][]DeployRole, error) {
	seen := map[int]map[string][]DeployRole{}
	return func(n int) (map[string][]DeployRole, error) {
		if n <= 0 {
			return nil, nil
		}
		if out, ok := seen[n]; ok {
			return out, nil
		}
		rev, err := cat.GetRevision(ctx, app, n)
		if domain.HasCode(err, "not_found") {
			seen[n] = nil
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		_, build, err := releaseBuild(ctx, cat, app, rev.ReleaseVersion)
		if err != nil {
			return nil, err
		}
		m, err := domain.ParseManifest(build.Manifest)
		if err != nil {
			return nil, err
		}
		cfg := rev.Settings
		if !rev.HasSettings() {
			cfg = catalog.DefaultSettings(app, m)
		}
		admits := cfg.RoleAdmits(m)
		out := map[string][]DeployRole{}
		for _, x := range m.Session.Exposed {
			rs := []DeployRole{}
			for _, role := range m.AdmittedRoles(x.Root) {
				a := admits[role]
				if a == nil {
					a = []domain.Admit{}
				}
				rs = append(rs, DeployRole{Role: role, Admits: a})
			}
			out[x.Root] = rs
		}
		seen[n] = out
		return out, nil
	}
}

func moveOf(m catalog.IngressMove) *DeployMove {
	out := &DeployMove{At: m.At, By: m.By}
	if m.Before != nil {
		t := m.Before.Target
		out.From = &t
	}
	if m.After != nil {
		t := m.After.Target
		out.To = &t
	}
	return out
}

// deployTarget is a target as routes, each with the revision it gives now
// and its release.
func deployTarget(t catalog.IngressTarget, labels map[string]int, release map[int]string) DeployTarget {
	out := DeployTarget{Kind: t.Kind, Routes: []DeployRoute{}}
	route := func(rev int, label string, weight int) DeployRoute {
		r := DeployRoute{Via: label, Revision: rev, Weight: weight}
		if label != "" {
			r.Revision = labels[label]
		}
		r.Release = release[r.Revision]
		return r
	}
	switch t.Kind {
	case catalog.IngressLabel:
		label := t.Label
		if label == "" {
			label = catalog.LabelLatest
		}
		out.Routes = append(out.Routes, route(0, label, 0))
	case catalog.IngressRevision:
		out.Routes = append(out.Routes, route(t.Revision, "", 0))
	case catalog.IngressSplit:
		for _, s := range t.Split {
			out.Routes = append(out.Routes, route(s.Revision, s.Label, s.Weight))
		}
	}
	return out
}
