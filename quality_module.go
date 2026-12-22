package arbor

import (
	"bytes"
	"context"
	"log/slog"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/archive"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	qualitymod "github.com/loaapp/arbor/module/quality"
	qualitymem "github.com/loaapp/arbor/module/quality/store/memory"
	qualitypg "github.com/loaapp/arbor/module/quality/store/postgres"
	qualitysqlite "github.com/loaapp/arbor/module/quality/store/sqlite"
	"github.com/loaapp/arbor/store/postgres"
	"github.com/loaapp/arbor/store/sqlite"
	"github.com/loaapp/arbor/usecase"
)

// The quality module (docs/2026-10-04-design-resource.md §7, docs/2026-11-08-design-eval-v2.md) is
// one of the node's standard modules, and the operator's: always on, never
// declared by a bundle, its routes operator routes. Its evals and grades,
// cases, suites, experiments, runs and replays live beside the kernel's
// tables (QualityStore);
// its prefixes in the node's blob store under the module's home. It
// captures a prefix through usecase.ArchiveFile (the operator's download
// of a session's archive file cut at a position), and runs its replays
// through the node's use cases (qualityHost), both handed to it here and
// bound once the use cases are built; its runs execute in its loop, one of
// the node's services.

// withQualityModule adds the quality module to mods and returns it with the
// archiver its captures go through and the host its runs drive the node
// through, each bound once the node's use cases are (nil, nil, nil when a
// composer registered its own module of the name, or the node has no blob
// store to keep prefixes in).
func withQualityModule(ctx context.Context, mods []module.Module, cfg Config, deps Deps, stores Stores, clock domain.Clock, ids domain.IDGen, logger *slog.Logger) ([]module.Module, *qualitymod.Module, *qualityArchiver, *qualityHost, error) {
	for _, m := range mods {
		if m != nil && m.Name() == qualitymod.Name {
			return mods, nil, nil, nil, nil
		}
	}
	if stores.Artifacts == nil {
		return mods, nil, nil, nil, nil
	}
	store := deps.QualityStore
	if store == nil {
		var err error
		if store, err = QualityStore(ctx, stores.Coord); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	arch := &qualityArchiver{sessions: stores.Coord}
	host := &qualityHost{poll: qualityPoll, after: time.After, logger: logger}
	m, err := qualitymod.New(qualitymod.Deps{Store: store, Blobs: stores.Artifacts, Archiver: arch, Host: host, Tick: deps.ModuleAfter, Node: cfg.NodeID, Env: deps.EnvName,
		Clock: clock, IDs: ids, Logger: logger, Sessions: qualitySessions{coord: stores.Coord}})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return append(append([]module.Module{}, mods...), m), m, arch, host, nil
}

// QualityStore is the quality module's store for a coordination store: its
// tables in the same database (SQLite through the kernel store's handle,
// Postgres through its pool), each migrated here; in process for any other
// store (the in-memory profile, a test's wrapper).
func QualityStore(ctx context.Context, coord domain.CoordinationStore) (qualitymod.Store, error) {
	switch c := coord.(type) {
	case *sqlite.Store:
		s, err := qualitysqlite.New(c.DB())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "quality"); err != nil {
			return nil, err
		}
		return s, nil
	case *postgres.CoordinationStore:
		s, err := qualitypg.New(ctx, c.Pool())
		if err != nil {
			return nil, err
		}
		if err := checkSchema(ctx, coord, "quality"); err != nil {
			return nil, err
		}
		return s, nil
	}
	return qualitymem.New(), nil
}

// qualityArchiver is the module's way to a session's archive file
// (quality.Archiver): usecase.ArchiveFile, bound once it is built (bind),
// and the session's app read from the kernel's store.
type qualityArchiver struct {
	sessions domain.Sessions

	mu   sync.RWMutex
	file *usecase.ArchiveFile
}

func (a *qualityArchiver) bind(f usecase.ArchiveFile) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.file = &f
}

// Archive implements quality.Archiver.
func (a *qualityArchiver) Archive(ctx context.Context, session string, at int64) (qualitymod.Captured, error) {
	a.mu.RLock()
	f := a.file
	a.mu.RUnlock()
	if f == nil {
		return qualitymod.Captured{}, domain.Unavailable("quality: the node is not wired yet", nil)
	}
	s, err := a.sessions.GetSession(ctx, session)
	if err != nil {
		return qualitymod.Captured{}, err
	}
	// the case's capture reads the session as whoever asked for it (the
	// operator at the module's route, the quality service in a run)
	c := domain.SessionCaller(domain.IdentityFrom(ctx), s)
	c.AnonymousOK = domain.ParamsOf(s).Anonymous
	rec, data, err := f.Do(ctx, c, session, at)
	if err != nil {
		return qualitymod.Captured{}, err
	}
	o := domain.ImportOriginOf(s)
	return qualitymod.Captured{App: s.App, OriginApp: o.App, OriginPartition: o.Partition, Head: rec.Head, Data: data}, nil
}

// qualitySessions is how the quality module reads the live sessions its
// monitors follow and finding matches prefilters (quality.Sessions): the
// kernel's ledger by position, a session's actors and the session listing,
// read from the kernel's store.
type qualitySessions struct {
	coord interface {
		domain.Ledger
		domain.Sessions
		domain.Actors
	}
}

func (s qualitySessions) Since(ctx context.Context, session string, after int64, limit int) ([]domain.LedgerEntry, error) {
	if _, err := s.coord.GetSession(ctx, session); err != nil {
		return nil, err
	}
	return s.coord.LedgerSince(ctx, session, after, limit)
}

func (s qualitySessions) Actors(ctx context.Context, session string) ([]domain.Agent, error) {
	return s.coord.ListAgents(ctx, session)
}

// qualityScan bounds the sessions one listing reads.
const qualityScan = 2000

// List is app's live sessions the query holds, newest first: the kernel's
// listing by app, ingress, partition and labels (open ones, closed ones,
// archived ones, as asked), the revision and the window read off each, at
// most q.Limit (qualityScan for none).
func (s qualitySessions) List(ctx context.Context, app string, q qualitymod.SessionQuery) ([]domain.Session, error) {
	labels := map[string]string{}
	for k, v := range q.Labels {
		labels[k] = v
	}
	if q.Ingress != "" {
		labels[domain.LabelIngress] = q.Ingress
	}
	limit := q.Limit
	if limit <= 0 || limit > qualityScan {
		limit = qualityScan
	}
	var statuses []domain.SessionStatus
	switch {
	case q.Open == nil:
		statuses = []domain.SessionStatus{"", domain.SessionArchived}
	case *q.Open:
		statuses = []domain.SessionStatus{domain.SessionRunning}
	default:
		statuses = []domain.SessionStatus{domain.SessionClosed, domain.SessionArchived}
	}
	var out []domain.Session
	for _, st := range statuses {
		f := domain.SessionFilter{App: app, Status: st, Labels: labels, Partition: q.Partition, Limit: 200}
		for len(out) < limit {
			page, err := s.coord.FindSessions(ctx, f)
			if err != nil {
				return nil, err
			}
			for _, x := range page {
				switch {
				case q.Revision > 0 && x.Revision != q.Revision,
					!q.Since.IsZero() && x.CreatedAt.Before(q.Since),
					!q.Until.IsZero() && !x.CreatedAt.Before(q.Until),
					q.Open != nil && !*q.Open && x.Status == domain.SessionRunning:
					continue
				}
				out = append(out, x)
			}
			if len(page) < f.Limit || !q.Since.IsZero() && page[len(page)-1].CreatedAt.Before(q.Since) {
				break
			}
			c := domain.CursorOf(page[len(page)-1])
			f.After = &c
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// qualityPoll is how often a run's wait reads a replay again.
const qualityPoll = 100 * time.Millisecond

// QualityIdentity is who a run acts as on the node: the quality service, the
// platform's machinery (a service reaches every actor of a replay, posts
// and terminates it, and a run resumed after a restart has no one's token
// to act with; the operator who started the run is its StartedBy).
func QualityIdentity() domain.Identity { return domain.ServiceIdentity("quality") }

// qualityHost is the module's way to the node (quality.Host): the App's use
// cases, read when a call runs (bind, once they are all built), each call
// acting as QualityIdentity.
type qualityHost struct {
	poll   time.Duration
	after  func(time.Duration) <-chan time.Time
	logger *slog.Logger

	mu sync.RWMutex
	a  *App
}

var _ qualitymod.Host = (*qualityHost)(nil)

func (h *qualityHost) bind(a *App) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.a = a
}

// app is the bound App and ctx acting as the quality service.
func (h *qualityHost) app(ctx context.Context) (*App, context.Context, error) {
	h.mu.RLock()
	a := h.a
	h.mu.RUnlock()
	if a == nil {
		return nil, ctx, domain.Unavailable("quality: the node is not wired yet", nil)
	}
	return a, domain.WithIdentity(ctx, QualityIdentity()), nil
}

// caller is the quality service resolved against a replay.
func (h *qualityHost) caller(ctx context.Context, session string) (*App, context.Context, domain.Caller, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return nil, ctx, domain.Caller{}, err
	}
	c, err := a.Callers.Session(ctx, session)
	return a, ctx, c, err
}

func (h *qualityHost) Apps(ctx context.Context) ([]string, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return nil, err
	}
	apps, err := a.ListApps.Do(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(apps))
	for _, s := range apps {
		out = append(out, s.App)
	}
	return out, nil
}

// Roots is the root agents of the bundle the app's latest label runs.
func (h *qualityHost) Roots(ctx context.Context, app string) ([]string, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return nil, err
	}
	l, err := a.Stores.Catalog.GetLabel(ctx, app, catalog.LabelLatest)
	if err != nil {
		return nil, err
	}
	m, err := h.revisionManifest(ctx, a, app, l.Revision)
	if err != nil {
		return nil, err
	}
	return m.Roots, nil
}

// revisionManifest is the manifest of the bundle revision n of app runs.
func (h *qualityHost) revisionManifest(ctx context.Context, a *App, app string, n int) (domain.Manifest, error) {
	c := a.Stores.Catalog
	rev, err := c.GetRevision(ctx, app, n)
	if err != nil {
		return domain.Manifest{}, err
	}
	rel, err := c.GetRelease(ctx, app, rev.ReleaseVersion)
	if err != nil {
		return domain.Manifest{}, err
	}
	b, err := c.GetBuild(ctx, app, rel.Digest)
	if err != nil {
		return domain.Manifest{}, err
	}
	return domain.ParseManifest(b.Manifest)
}

func (h *qualityHost) Fork(ctx context.Context, spec qualitymod.SessionSpec) (qualitymod.Started, error) {
	a, ctx, c, err := h.caller(ctx, spec.Session)
	if err != nil {
		return qualitymod.Started{}, err
	}
	if c.Session.App != spec.App {
		return qualitymod.Started{}, domain.NotFound("session", spec.Session)
	}
	res, err := a.ForkSession.Do(ctx, c, usecase.ForkSessionCmd{At: spec.At, Replay: true, Revision: spec.Base.Revision, Label: spec.Base.Label,
		Intercepts: spec.Intercepts, Seed: spec.Seed, Scenario: spec.Scenario, Overlay: spec.Overlay, Resolutions: spec.Resolutions, Until: spec.Until})
	if err != nil {
		return qualitymod.Started{}, err
	}
	return qualitymod.Started{Session: res.Session.ID, Point: spec.At}, nil
}

// Import imports the prefix as a replay; its point is the last row the
// import wrote: an import writes its imported event, then one row per row
// of the archive up to its head (domain.PlanImport), before anything else
// of the replay's.
func (h *qualityHost) Import(ctx context.Context, spec qualitymod.SessionSpec, file []byte) (qualitymod.Started, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return qualitymod.Started{}, err
	}
	arc, err := archive.Read(bytes.NewReader(file))
	if err != nil {
		return qualitymod.Started{}, usecase.InvalidArchive(err)
	}
	copied := 0
	for _, e := range arc.Entries {
		if e.Pos <= arc.Head {
			copied++
		}
	}
	res, err := a.ImportSession.Do(ctx, usecase.ImportSessionCmd{App: spec.App, File: bytes.NewReader(file), Kind: domain.SessionReplay,
		Revision: spec.Base.Revision, Label: spec.Base.Label, Overlay: spec.Overlay, Resolutions: spec.Resolutions, Until: spec.Until, Intercepts: spec.Intercepts,
		Seed: spec.Seed, Scenario: spec.Scenario, Labels: spec.Labels})
	if err != nil {
		return qualitymod.Started{}, err
	}
	rows, err := a.Stores.Coord.LedgerSince(ctx, res.Session.ID, 0, copied+1)
	if err != nil {
		return qualitymod.Started{}, err
	}
	t := qualitymod.Started{Session: res.Session.ID}
	if len(rows) > 0 {
		t.Point = rows[len(rows)-1].Pos
	}
	return t, nil
}

// Open opens a fresh replay on the arm's base (a label resolved to its
// revision; neither: latest's) at spec.Root (the first root the revision
// exposes, for ""; an internal one too: the quality host is Arbor's own,
// docs/2026-11-06-design-exposure.md D3): the explicit open, as the quality service,
// stamped with no ingress (docs/2026-10-23-design-ingress.md §3.8).
func (h *qualityHost) Open(ctx context.Context, spec qualitymod.SessionSpec) (qualitymod.Started, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return qualitymod.Started{}, err
	}
	rev := spec.Base.Revision
	if label := spec.Base.Label; label != "" || rev == 0 {
		if label == "" {
			label = catalog.LabelLatest
		}
		l, err := a.Stores.Catalog.GetLabel(ctx, spec.App, label)
		if domain.HasCode(err, "not_found") && label == catalog.LabelLatest {
			return qualitymod.Started{}, domain.NotFound("app", spec.App)
		}
		if err != nil {
			return qualitymod.Started{}, err
		}
		rev = l.Revision
	}
	res, err := a.CreateSession.Do(ctx, usecase.CreateSessionCmd{App: spec.App, Labels: spec.Labels, Revision: rev, Root: spec.Root, Partition: spec.Partition,
		Kind: domain.SessionReplay, Overlay: spec.Overlay, Resolutions: spec.Resolutions, Until: spec.Until, Intercepts: spec.Intercepts, Seed: spec.Seed, Scenario: spec.Scenario})
	if err != nil {
		return qualitymod.Started{}, err
	}
	return qualitymod.Started{Session: res.Session.ID}, nil
}

// Resolve resolves the prompt pointers of base's document with overlay
// over it (usecase.CreateSession.ResolvePrompts), as the quality service.
func (h *qualityHost) Resolve(ctx context.Context, app string, base qualitymod.Base, overlay domain.Overlay) (map[string]domain.PinnedPrompt, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return nil, err
	}
	return a.CreateSession.ResolvePrompts(ctx, app, base.Revision, base.Label, overlay)
}

// Revision is the revision base names now: its own, its label's, latest's
// for none.
func (h *qualityHost) Revision(ctx context.Context, app string, base qualitymod.Base) (int, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return 0, err
	}
	if base.Label == "" && base.Revision > 0 {
		return base.Revision, nil
	}
	label := base.Label
	if label == "" {
		label = catalog.LabelLatest
	}
	l, err := a.Stores.Catalog.GetLabel(ctx, app, label)
	if domain.HasCode(err, "not_found") && label == catalog.LabelLatest {
		return 0, domain.NotFound("app", app)
	}
	if err != nil {
		return 0, err
	}
	return l.Revision, nil
}

// Live is app's revisions its ingresses target now, each with the
// ingresses targeting it, newest first (a label resolved; a split's every
// side; a label that names nothing left out).
func (h *qualityHost) Live(ctx context.Context, app string) ([]qualitymod.LiveRevision, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return nil, err
	}
	ings, err := a.Stores.Catalog.ListIngresses(ctx, app)
	if err != nil {
		return nil, err
	}
	by := map[int][]string{}
	for _, in := range ings {
		for _, ref := range in.Targets() {
			rev := ref.Revision
			if rev == 0 {
				label := ref.Label
				if label == "" {
					label = catalog.LabelLatest
				}
				l, err := a.Stores.Catalog.GetLabel(ctx, app, label)
				if domain.HasCode(err, "not_found") {
					continue
				}
				if err != nil {
					return nil, err
				}
				rev = l.Revision
			}
			if !slices.Contains(by[rev], in.Name) {
				by[rev] = append(by[rev], in.Name)
			}
		}
	}
	out := []qualitymod.LiveRevision{}
	for rev, names := range by {
		sort.Strings(names)
		out = append(out, qualitymod.LiveRevision{Revision: rev, Ingresses: names})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Revision > out[j].Revision })
	return out, nil
}

// Newest is app's newest revision's number.
func (h *qualityHost) Newest(ctx context.Context, app string) (int, error) {
	a, ctx, err := h.app(ctx)
	if err != nil {
		return 0, err
	}
	revs, err := a.Stores.Catalog.ListRevisions(ctx, app)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range revs {
		n = max(n, r.Number)
	}
	if n == 0 {
		return 0, domain.NotFound("app", app)
	}
	return n, nil
}

// Feed feeds a fork its origin's next input; a replay that is no fork (an
// import, a fresh open) has no record past its point.
func (h *qualityHost) Feed(ctx context.Context, session string) (qualitymod.Fed, error) {
	a, ctx, c, err := h.caller(ctx, session)
	if err != nil {
		return qualitymod.Fed{}, err
	}
	if mark, ok := domain.ForkOf(c.Session.Params); !ok || mark.From == "" {
		return qualitymod.Fed{Done: true}, nil
	}
	res, err := a.FeedReplay.Do(ctx, c)
	if err != nil {
		return qualitymod.Fed{}, err
	}
	return qualitymod.Fed{Posted: res.Fed != nil, Done: res.Done, Stopped: res.Stopped, Advanced: res.Advanced, Timers: res.Timers}, nil
}

// Post posts a given item to its root (the entry root's when it names
// none), as the participant it names (delegated by the quality service), else
// as the service.
func (h *qualityHost) Post(ctx context.Context, session string, item qualitymod.Given) error {
	a, ctx, c, err := h.caller(ctx, session)
	if err != nil {
		return err
	}
	if item.Participant != "" {
		var who *domain.Participant
		for _, p := range domain.ParticipantsOf(*c.Session) {
			if p.Subject == item.Participant || p.ID == item.Participant {
				who = &p
				break
			}
		}
		if who == nil {
			return domain.Invalid("the given item names no participant of the replay", domain.FieldDetail("participant", "unknown", item.Participant))
		}
		ctx = domain.WithIdentity(ctx, domain.Delegated(domain.Identity{Subject: who.Subject, Audience: who.Audience}, QualityIdentity()))
		if c, err = a.Callers.Session(ctx, session); err != nil {
			return err
		}
	}
	root := item.Root
	if root == "" {
		entry, err := a.Stores.Coord.GetAgent(ctx, c.Session.EntryAgent)
		if err != nil {
			return err
		}
		root = entry.Template()
	}
	t, err := a.Roots.OpenRoot(ctx, c, root, domain.ActionPost)
	if err != nil {
		return err
	}
	if t.Agent == nil {
		return domain.NotFound("agent", root)
	}
	_, err = a.PostMessage.Do(ctx, c, usecase.PostMessageCmd{AgentID: t.Agent.ID, Kind: domain.MessageKind(item.Kind), Payload: item.Payload})
	return err
}

func (h *qualityHost) Terminate(ctx context.Context, session string) error {
	a, ctx, c, err := h.caller(ctx, session)
	if err != nil {
		return err
	}
	_, err = a.TerminateSession.Do(ctx, c)
	return err
}

func (h *qualityHost) Snapshot(ctx context.Context, session string) (qualitymod.Reading, error) {
	a, ctx, c, err := h.caller(ctx, session)
	if err != nil {
		return qualitymod.Reading{}, err
	}
	snap, err := a.ReadSnapshot.Do(ctx, c, domain.SnapshotQuery{Ledger: true, Steps: true, Outside: true})
	if err != nil {
		return qualitymod.Reading{}, err
	}
	return qualitymod.Reading{Snapshot: snap, AtRest: usecase.AtRest(snap.Agents, snap.Entries, snap.Steps, a.Clock.Now())}, nil
}

// Wait reads the replay every poll (on the timer, never a sleep) until done
// holds of a reading.
func (h *qualityHost) Wait(ctx context.Context, session string, done func(qualitymod.Reading) bool) (qualitymod.Reading, error) {
	for {
		rd, err := h.Snapshot(ctx, session)
		if err != nil {
			return qualitymod.Reading{}, err
		}
		if done(rd) {
			return rd, nil
		}
		select {
		case <-ctx.Done():
			return qualitymod.Reading{}, ctx.Err()
		case <-h.after(h.poll):
		}
	}
}

// Compare compares the replay with the baseline's, each from its point.
func (h *qualityHost) Compare(ctx context.Context, baseline, replay qualitymod.Started) (qualitymod.Comparison, error) {
	a, ctx, c, err := h.caller(ctx, baseline.Session)
	if err != nil {
		return qualitymod.Comparison{}, err
	}
	from, fromB := baseline.Point, replay.Point
	res, err := a.CompareSessions.Do(ctx, c, usecase.CompareQuery{A: baseline.Session, B: replay.Session, From: &from, FromB: &fromB})
	if err != nil {
		return qualitymod.Comparison{}, err
	}
	out := qualitymod.Comparison{Rows: len(res.Rows), FirstDifference: res.FirstDifference, Slots: map[string]int{}}
	for _, r := range res.Rows {
		if len(r.Differs) > 0 {
			out.Differ++
		}
		for _, s := range r.Differs {
			out.Slots[s]++
		}
	}
	if len(out.Slots) == 0 {
		out.Slots = nil
	}
	return out, nil
}

func (h *qualityHost) Archive(ctx context.Context, session string) error {
	a, ctx, c, err := h.caller(ctx, session)
	if err != nil {
		return err
	}
	_, err = a.ArchiveSession.Do(ctx, c, session)
	return err
}

// Purge purges a replay; one already gone has no caller to resolve against
// it, and the purge, the quality service's own, sweeps its blobs.
func (h *qualityHost) Purge(ctx context.Context, session string) error {
	a, ctx, c, err := h.caller(ctx, session)
	if domain.HasCode(err, "not_found.session") {
		c, err = domain.AppCaller(QualityIdentity(), ""), nil
	}
	if err != nil {
		return err
	}
	_, err = a.PurgeSession.Do(ctx, c, session)
	return err
}
