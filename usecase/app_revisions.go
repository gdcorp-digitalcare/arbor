package usecase

import (
	"context"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An app's Revisions list, Compare and Settings pages (docs/2026-11-08-design-console-views.md
// §4, §6.1 "App Revisions (the list), Compare, the app's Settings"): the
// catalog's revisions, releases, labels, ingresses, draft and settings
// documents, the draft's review, the sessions pinning each revision, the
// capabilities reading and the schedules, each composed into one read.
// Operators only (the routes').

// ---- view/revisions -------------------------------------------------------------

// RevisionsDraft is the draft's summary: its base and whether latest has
// moved past it, the release it would publish, the number it would take,
// who staged it and when, its note, its key changes against the live
// configuration, the review's warnings and blocks, its ingress moves.
type RevisionsDraft struct {
	BaseRevision int                    `json:"base_revision"`
	BaseMoved    bool                   `json:"base_moved"`
	Release      string                 `json:"release,omitempty"`
	Next         int                    `json:"next"`
	StagedBy     string                 `json:"staged_by,omitempty"`
	StagedAt     time.Time              `json:"staged_at"`
	Note         string                 `json:"note,omitempty"`
	Changes      []catalog.ConfigChange `json:"changes"`
	Warnings     []domain.Detail        `json:"warnings"`
	Blocks       []domain.Detail        `json:"blocks"`
	IngressMoves []RevisionsIngressMove `json:"ingress_moves"`
}

// RevisionsIngressMove is an ingress the draft writes: its target now and
// staged (nil to: removed).
type RevisionsIngressMove struct {
	Ingress string                 `json:"ingress"`
	From    *catalog.IngressTarget `json:"from,omitempty"`
	To      *catalog.IngressTarget `json:"to,omitempty"`
}

// RevisionsRelease is a release no revision pins.
type RevisionsRelease struct {
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
}

// RevisionChanges is a revision's change against its parent: the keys
// added, changed and removed, its release's move, and whether it is the
// first.
type RevisionChanges struct {
	Added   int                  `json:"added"`
	Changed int                  `json:"changed"`
	Removed int                  `json:"removed"`
	Release *RevisionReleaseMove `json:"release,omitempty"`
	First   bool                 `json:"first,omitempty"`
}

// RevisionReleaseMove is a release's move between two revisions.
type RevisionReleaseMove struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// RevisionSessions is the sessions pinning a revision and how many still
// run (the store's tally by revision and status: every session of the app,
// replays and the archived included, exact at any size).
type RevisionSessions struct {
	Pinned  int `json:"pinned"`
	Running int `json:"running"`
}

// RevisionsRow is one revision of the list.
type RevisionsRow struct {
	Number      int              `json:"number"`
	Release     string           `json:"release"`
	PublishedAt time.Time        `json:"published_at"`
	PublishedBy string           `json:"published_by,omitempty"`
	Note        string           `json:"note,omitempty"`
	Labels      []string         `json:"labels"`
	Ingresses   []string         `json:"ingresses"`
	Sessions    RevisionSessions `json:"sessions"`
	Changes     RevisionChanges  `json:"changes"`
	Warnings    int              `json:"warnings"`
}

// RevisionKeys is the keys the search suggests: the draft's when one is
// staged, else latest's.
type RevisionKeys struct {
	In   string   `json:"in"` // draft | latest
	Keys []string `json:"keys"`
}

// RevisionsView is view/revisions.
type RevisionsView struct {
	Env         string             `json:"env,omitempty"`
	AsOf        time.Time          `json:"as_of"`
	App         string             `json:"app"`
	Draft       *RevisionsDraft    `json:"draft,omitempty"`
	Unpublished []RevisionsRelease `json:"unpublished"`
	Revisions   []RevisionsRow     `json:"revisions"` // newest first
	Keys        RevisionKeys       `json:"keys"`
}

// Revisions runs view/revisions for app.
func (u AppViews) Revisions(ctx context.Context, app string) (RevisionsView, error) {
	if err := requireApp(app); err != nil {
		return RevisionsView{}, err
	}
	c := u.Env.Catalog
	if c == nil {
		return RevisionsView{}, domain.New("unavailable.views", "this node serves no app views")
	}
	revs, err := c.ListRevisions(ctx, app)
	if err != nil {
		return RevisionsView{}, err
	}
	rels, err := c.ListReleases(ctx, app)
	if err != nil {
		return RevisionsView{}, err
	}
	if len(revs) == 0 && len(rels) == 0 {
		return RevisionsView{}, domain.NotFound("app", app)
	}
	out := RevisionsView{Env: u.Env.Name, AsOf: u.Env.Clock.Now(), App: app, Unpublished: []RevisionsRelease{}, Revisions: []RevisionsRow{}, Keys: RevisionKeys{In: "latest", Keys: []string{}}}
	labels, err := c.ListLabels(ctx, app)
	if err != nil {
		return RevisionsView{}, err
	}
	byRev := map[int][]string{}
	byLabel := map[string]int{}
	for _, l := range labels {
		byRev[l.Revision] = append(byRev[l.Revision], l.Label)
		byLabel[l.Label] = l.Revision
	}
	ins, err := c.ListIngresses(ctx, app)
	if err != nil {
		return RevisionsView{}, err
	}
	serving := map[int][]string{}
	current := map[string]catalog.Ingress{}
	for _, in := range ins {
		in = in.Normalized()
		current[in.Name] = in
		seen := map[int]bool{}
		for _, r := range deployTarget(in.Target, byLabel, nil).Routes {
			if r.Revision > 0 && !seen[r.Revision] {
				seen[r.Revision] = true
				serving[r.Revision] = append(serving[r.Revision], in.Name)
			}
		}
	}
	pinned := map[int]*RevisionSessions{}
	if u.Coord != nil {
		t, err := u.Coord.TallySessions(ctx, domain.SessionFilter{App: app, Status: domain.SessionStatusAll, Kind: domain.SessionKindAny, Now: u.Env.Clock.Now()}, domain.TallyQuery{ByRevision: true})
		if err != nil {
			return RevisionsView{}, err
		}
		for _, r := range t.Revisions {
			p := pinned[r.Revision]
			if p == nil {
				p = &RevisionSessions{}
				pinned[r.Revision] = p
			}
			p.Pinned += r.Count
			if r.Status == domain.SessionRunning {
				p.Running += r.Count
			}
		}
	}
	sort.Slice(revs, func(i, j int) bool { return revs[i].Number < revs[j].Number })
	used := map[string]bool{}
	var latest *catalog.Revision
	for i, r := range revs {
		used[r.ReleaseVersion] = true
		row := RevisionsRow{Number: r.Number, Release: r.ReleaseVersion, PublishedAt: r.CreatedAt, PublishedBy: r.CreatedBy, Note: r.Note,
			Labels: orStrings(byRev[r.Number]), Ingresses: orStrings(serving[r.Number]), Warnings: len(r.Requirements)}
		sort.Strings(row.Labels)
		sort.Strings(row.Ingresses)
		if p := pinned[r.Number]; p != nil {
			row.Sessions = *p
		}
		before := domain.AppSettings{App: app}
		if i == 0 {
			row.Changes.First = true
		} else {
			prev := revs[i-1]
			before = prev.Settings
			if prev.ReleaseVersion != r.ReleaseVersion {
				row.Changes.Release = &RevisionReleaseMove{From: prev.ReleaseVersion, To: r.ReleaseVersion}
			}
		}
		for _, ch := range catalog.ConfigurationChanges(before, r.Settings) {
			switch ch.Change {
			case catalog.ChangeAdded:
				row.Changes.Added++
			case catalog.ChangeRemoved:
				row.Changes.Removed++
			default:
				row.Changes.Changed++
			}
		}
		out.Revisions = append(out.Revisions, row)
		if r.Number == byLabel[catalog.LabelLatest] {
			latest = &revs[i]
		}
	}
	for i, j := 0, len(out.Revisions)-1; i < j; i, j = i+1, j-1 {
		out.Revisions[i], out.Revisions[j] = out.Revisions[j], out.Revisions[i]
	}
	for _, rel := range rels {
		if !used[rel.Version] {
			out.Unpublished = append(out.Unpublished, RevisionsRelease{Version: rel.Version, CreatedAt: rel.CreatedAt, CreatedBy: rel.CreatedBy})
		}
	}
	if latest != nil {
		out.Keys.Keys = keysOf(latest.Settings)
	}
	d, err := c.GetDraft(ctx, app)
	switch {
	case domain.HasCode(err, "not_found"):
		return out, nil
	case err != nil:
		return RevisionsView{}, err
	}
	live, err := ReadLiveSettings{Catalog: c}.Do(ctx, app)
	if err != nil {
		return RevisionsView{}, err
	}
	next := 1
	if len(revs) > 0 {
		next = revs[len(revs)-1].Number + 1
	}
	dr := &RevisionsDraft{BaseRevision: d.BaseRevision, BaseMoved: d.BaseRevision != byLabel[catalog.LabelLatest], Release: d.Release, Next: next,
		StagedBy: d.UpdatedBy, StagedAt: d.UpdatedAt, Note: d.Note, Changes: catalog.ConfigurationChanges(live, d.Settings),
		Warnings: []domain.Detail{}, Blocks: []domain.Detail{}, IngressMoves: []RevisionsIngressMove{}}
	if u.Review != nil {
		rev, err := u.Review(ctx, app)
		if err != nil && !domain.HasCode(err, "not_found") {
			return RevisionsView{}, err
		}
		dr.Warnings = append(dr.Warnings, rev.Warnings...)
		dr.Blocks = append(dr.Blocks, rev.Blocks...)
	}
	for _, name := range sortedKeys(d.Ingresses) {
		m := RevisionsIngressMove{Ingress: name}
		if cur, ok := current[name]; ok {
			t := cur.Target
			m.From = &t
		}
		if w := d.Ingresses[name]; w != nil {
			t := w.Normalized().Target
			m.To = &t
		}
		dr.IngressMoves = append(dr.IngressMoves, m)
	}
	out.Draft = dr
	out.Keys = RevisionKeys{In: "draft", Keys: keysOf(d.Settings)}
	return out, nil
}

// keysOf is a configuration's flat keys, sorted.
func keysOf(s domain.AppSettings) []string {
	out := []string{}
	for _, ch := range catalog.ConfigurationChanges(domain.AppSettings{App: s.App}, s) {
		out = append(out, ch.Key)
	}
	sort.Strings(out)
	return out
}
