package usecase

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The environment's Apps page (docs/2026-11-08-design-console-views.md §3, §6.1
// "Environment Apps"): views/apps, every app by name with what is live,
// its ingresses and roots, the day's figures and the tally of what waits
// on a human (the sessions' and the attention items'), the items
// themselves for one app (the row's drawer). Operators only (the
// route's).

// ---- views/apps --------------------------------------------------------------

// EnvAppsQuery: App narrows the list to one app and adds its items.
type EnvAppsQuery struct {
	DayQuery
	App string
}

// EnvListHead is the head of the environment's list pages.
type EnvListHead struct {
	Name    string `json:"name,omitempty"` // the environment's name
	Version string `json:"version"`
	Health  string `json:"health"`
}

// EnvAppsRow is one app of views/apps.
type EnvAppsRow struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// Summary is the app's short summary (AppSummaryOf): the bundle's
	// declared one, else its About's first sentence.
	Summary     string           `json:"summary,omitempty"`
	Live        *AppLive         `json:"live,omitempty"`
	LastDeploy  *EnvAppsDeploy   `json:"last_deploy,omitempty"`
	Ingresses   []EnvAppsIngress `json:"ingresses"`
	Roots       []EnvAppsRoot    `json:"roots"`
	Sessions    EnvSessions      `json:"sessions"`
	StepsPerSec float64          `json:"steps_per_second"`
	SpentMicros int64            `json:"spent_today_micros"`
	Turns       DayTurns         `json:"turns_today"`
	NeedsMe     EnvAppsTally     `json:"needs_me"`
	Items       *EnvAppsItems    `json:"items,omitempty"`
}

// EnvAppsDeploy is an app's newest ingress move.
type EnvAppsDeploy struct {
	Ingress  string    `json:"ingress"`
	Revision int       `json:"revision,omitempty"`
	At       time.Time `json:"at"`
	By       string    `json:"by,omitempty"`
}

// EnvAppsIngress is one ingress and the revision it resolves to now (a
// split's heaviest share's; 0: it resolves to none).
type EnvAppsIngress struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Public   bool   `json:"public"`
	Revision int    `json:"revision,omitempty"`
}

// EnvAppsRoot is an exposed root of the live release.
type EnvAppsRoot struct {
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Instanced bool   `json:"instanced"`
}

// EnvAppsTally is what waits on a human, by kind: in the sessions (held,
// failed, parked: items, a session with two held calls counts two) and
// outside them (webhook, schedule); Sessions is the sessions with at
// least one need, as view/sessions' counts.needs_me counts them
// (sessionNeeds).
type EnvAppsTally struct {
	Held     int `json:"held"`
	Failed   int `json:"failed"`
	Parked   int `json:"parked"`
	Webhook  int `json:"webhook"`
	Schedule int `json:"schedule"`
	Sessions int `json:"sessions"`
}

// EnvAppsItems is one app's items: its sessions' needs and its attention
// items.
type EnvAppsItems struct {
	Sessions []SessionNeedIn `json:"sessions"`
	// SessionsTotal is every need of the app's sessions; Sessions is the
	// NeedsListed newest of them.
	SessionsTotal int             `json:"sessions_total"`
	Outside       []AttentionItem `json:"outside"`
}

// EnvApps is views/apps.
type EnvApps struct {
	AsOf time.Time    `json:"as_of"`
	Head EnvListHead  `json:"head"`
	Apps []EnvAppsRow `json:"apps"`
}

// AppsList runs views/apps.
func (u EnvViews) AppsList(ctx context.Context, q EnvAppsQuery) (EnvApps, error) {
	now := u.Clock.Now()
	day := q.start(now)
	out := EnvApps{AsOf: now, Apps: []EnvAppsRow{}}
	apps, err := u.Apps(ctx)
	if err != nil {
		return EnvApps{}, err
	}
	if q.App != "" {
		var one []AppSummary
		for _, a := range apps {
			if a.App == q.App {
				one = append(one, a)
			}
		}
		if len(one) == 0 {
			return EnvApps{}, domain.NotFound("app", q.App)
		}
		apps = one
	}
	if u.Nodes != nil {
		nodes, err := u.Nodes(ctx)
		if err != nil {
			return EnvApps{}, err
		}
		h := envHead(nodes)
		out.Head = EnvListHead{Name: u.Name, Version: h.Version, Health: h.Health}
	}
	ss, _, err := gatherActivity(ctx, u.Coord, q.App, day.Add(-24*time.Hour), u.ActivitySteps)
	if err != nil {
		return EnvApps{}, err
	}
	byApp := map[string][]activitySession{}
	for _, s := range ss {
		byApp[s.session.App] = append(byApp[s.session.App], s)
	}
	att, err := u.Attention(ctx)
	if err != nil {
		return EnvApps{}, err
	}
	for _, a := range apps {
		row, err := u.appsRow(ctx, a, byApp[a.App], att.Items, day, now)
		if err != nil {
			return EnvApps{}, err
		}
		if q.App != "" {
			listed, total, err := u.needsIn(ctx, byApp[a.App])
			if err != nil {
				return EnvApps{}, err
			}
			row.Items = &EnvAppsItems{Sessions: listed, SessionsTotal: total, Outside: []AttentionItem{}}
			for _, it := range att.Items {
				if it.App == a.App {
					row.Items.Outside = append(row.Items.Outside, it)
				}
			}
		}
		out.Apps = append(out.Apps, row)
	}
	sort.SliceStable(out.Apps, func(i, j int) bool { return out.Apps[i].Name < out.Apps[j].Name })
	return out, nil
}

func (u EnvViews) appsRow(ctx context.Context, a AppSummary, mine []activitySession, items []AttentionItem, day, now time.Time) (EnvAppsRow, error) {
	row := EnvAppsRow{Name: a.App, State: appState(a), Ingresses: []EnvAppsIngress{}, Roots: []EnvAppsRoot{}}
	figs := dayFigures(mine, day, now)
	row.SpentMicros, row.Turns, row.StepsPerSec = figs.Spend.SpentMicros, figs.Turns, figs.Steps.PerSecond
	for _, s := range mine {
		if !s.session.CreatedAt.Before(day) {
			row.Sessions.OpenedToday++
		}
		if s.session.Status == domain.SessionRunning {
			row.Sessions.Live++
		}
		needs := sessionNeeds(s.session, s.agents, s.parks, nil)
		if len(needs) > 0 {
			row.NeedsMe.Sessions++
		}
		for _, n := range needs {
			switch n.Kind {
			case "held":
				row.NeedsMe.Held++
			case "failed":
				row.NeedsMe.Failed++
			case "park":
				row.NeedsMe.Parked++
			}
		}
	}
	for _, it := range items {
		if it.App != a.App {
			continue
		}
		switch it.Kind {
		case "webhook":
			row.NeedsMe.Webhook++
		case "schedule":
			row.NeedsMe.Schedule++
		}
	}
	kinds := map[string]AppAgent{}
	for _, ag := range a.Agents {
		kinds[ag.Name] = ag
	}
	for _, x := range a.Exposed {
		ag := kinds[x.Root]
		kind := ag.Kind
		if kind == "" {
			kind = domain.DefinitionAgent
		}
		row.Roots = append(row.Roots, EnvAppsRoot{Name: x.Root, Kind: kind, Instanced: ag.Instance != ""})
	}
	row.Summary = AppSummaryOf(a.Summary, Sheet{})
	if u.Sheet != nil && a.LatestRevision > 0 && row.Summary == "" {
		sheet, err := u.Sheet(ctx, a.App)
		if err != nil && !domain.HasCode(err, "not_found") {
			return EnvAppsRow{}, err
		}
		row.Summary = AppSummaryOf("", sheet)
	}
	if u.Catalog == nil {
		return row, nil
	}
	revs, err := u.Catalog.ListRevisions(ctx, a.App)
	if err != nil {
		return EnvAppsRow{}, err
	}
	for _, r := range revs {
		if r.Number == a.LatestRevision {
			row.Live = &AppLive{Ingress: catalog.LabelLatest, Revision: r.Number, Release: r.ReleaseVersion, PublishedAt: r.CreatedAt, PublishedBy: r.CreatedBy}
		}
	}
	labels, err := u.Catalog.ListLabels(ctx, a.App)
	if err != nil {
		return EnvAppsRow{}, err
	}
	byLabel := map[string]int{}
	for _, l := range labels {
		byLabel[l.Label] = l.Revision
	}
	ins, err := u.Catalog.ListIngresses(ctx, a.App)
	if err != nil {
		return EnvAppsRow{}, err
	}
	for _, in := range ins {
		kind := in.Kind
		if kind == "" {
			kind = catalog.IngressHTTP
		}
		row.Ingresses = append(row.Ingresses, EnvAppsIngress{Name: in.Name, Kind: kind, Public: in.Public, Revision: resolvesTo(in.Normalized().Target, byLabel)})
	}
	moves, err := u.moves(ctx, a.App)
	if err != nil {
		return EnvAppsRow{}, err
	}
	for _, m := range moves {
		if row.LastDeploy == nil || m.At.After(row.LastDeploy.At) {
			row.LastDeploy = &EnvAppsDeploy{Ingress: m.Ingress, Revision: m.Revision, At: m.At, By: m.By}
		}
	}
	return row, nil
}

// resolvesTo is the revision a target gives now: a label's, a
// revision's, a split's heaviest share's (0: none).
func resolvesTo(t catalog.IngressTarget, labels map[string]int) int {
	ref := func(rev int, label string) int {
		if label != "" {
			return labels[label]
		}
		return rev
	}
	switch t.Kind {
	case catalog.IngressLabel:
		return labels[t.Label]
	case catalog.IngressRevision:
		return t.Revision
	case catalog.IngressSplit:
		best, w := 0, -1
		for _, s := range t.Split {
			if s.Weight > w {
				best, w = ref(s.Revision, s.Label), s.Weight
			}
		}
		return best
	}
	return 0
}

// SheetLine is the capability sheet's first line: the About section's
// first line that is not a heading.
func SheetLine(s Sheet) string {
	for _, sec := range s.Sections {
		if sec.Key != SheetAbout {
			continue
		}
		for _, line := range strings.Split(sec.Text, "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "#") {
				return line
			}
		}
	}
	return ""
}
