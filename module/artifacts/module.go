package artifacts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/textindex"
)

// Kernel is what the module reads of the node's stores: the session (its
// partition, status and participants, and its pinned definition: the
// reference files of its manifest and the caps its settings pinned;
// domain.Sessions), and outside a session, of the catalog, the app's
// current settings' caps.
type Kernel interface {
	GetSession(ctx context.Context, id string) (domain.Session, error)
	GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error)
}

// Deps is what the module is built with: its own Store, the node's blob
// store for content, the kernel's reads, and the clock.
type Deps struct {
	Store  Store
	Blobs  domain.ArtifactStore
	Kernel Kernel
	Clock  domain.Clock
}

// Module is the artifacts module. Safe for concurrent use.
type Module struct {
	store  Store
	blobs  domain.ArtifactStore
	kernel Kernel
	clock  domain.Clock

	mu        sync.Mutex
	bundles   map[string]bundleDocs                       // "app/release": the reference files' index
	limits    map[string]map[string]domain.ArtifactLimits // "app/revision"
	indexes   map[searchKey]*searchEntry
	docsIndex map[string]*textindex.Index // by bundle hash
}

// bundleDocs is a release's reference files, indexed (nil when none).
type bundleDocs struct {
	index *textindex.Index
}

var _ module.Module = (*Module)(nil)

// New builds the module.
func New(d Deps) *Module {
	return &Module{store: d.Store, blobs: d.Blobs, kernel: d.Kernel, clock: d.Clock,
		bundles: map[string]bundleDocs{}, limits: map[string]map[string]domain.ArtifactLimits{},
		indexes: map[searchKey]*searchEntry{}, docsIndex: map[string]*textindex.Index{}}
}

// Store is the module's index (for tests and the composition root).
func (m *Module) Store() Store { return m.store }

// Name is "artifacts".
func (m *Module) Name() string { return Name }

// Declare checks uses.artifacts (ParseDecl) and pins it as parsed.
func (m *Module) Declare(decl json.RawMessage) (module.Declared, error) {
	d, err := ParseDecl(decl)
	if err != nil {
		return nil, err
	}
	return json.Marshal(d)
}

// Actions: read, write and create, each grantable per kind
// (artifacts.read:<kind>).
func (m *Module) Actions() []module.Action {
	return []module.Action{
		{Name: ActionRead, Description: "read artifacts (artifacts.read:<kind> narrows it to one kind)"},
		{Name: ActionWrite, Description: "write, patch and delete artifacts (artifacts.write:<kind> narrows it to one kind)"},
		{Name: ActionCreate, Description: "create artifacts, and write the ones you own (artifacts.create:<kind> narrows it to one kind)"},
	}
}

// Views: the console's artifact browser (a component the console was
// built with: list, content, version history with who wrote and the patch).
// Settings is nil: the module has no section of the configuration of its own.
func (m *Module) Settings() *module.Settings { return nil }

func (m *Module) Views() []module.View {
	return []module.View{{Name: "browser", Title: "Artifacts", Kind: domain.ModuleViewComponent, Route: "/items"}}
}

// ---- lifecycle ------------------------------------------------------------------------------

// SessionClosed keeps everything: a closed session's artifacts are still
// read.
func (m *Module) SessionClosed(context.Context, module.SessionRef) error { return nil }

// SessionDeleted removes the session's instances (every key of its tree).
// Their content stays where it is: the session's home in the blob store is
// the session's own (Home), which an archived session keeps and its purge
// removes (docs/2026-10-04-design-archive.md §2, "Blobs are not copied"). Partition
// and app instances are shared and stay.
func (m *Module) SessionDeleted(ctx context.Context, s module.SessionRef) error {
	if _, err := m.store.DeleteSession(ctx, s.App, s.ID); err != nil {
		return err
	}
	m.dropIndexes(s.App)
	return nil
}

// SessionExport is every version of every instance in the session's tree,
// oldest first per instance, by instance: {"versions": [Version]}. The
// content each names stays in the session's home in the blob store.
func (m *Module) SessionExport(ctx context.Context, s module.SessionRef) (json.RawMessage, error) {
	latest, err := m.store.List(ctx, Filter{App: s.App, SessionTree: s.ID})
	if err != nil {
		return nil, err
	}
	sort.Slice(latest, func(i, j int) bool {
		x, y := latest[i].ID, latest[j].ID
		if x.Scope != y.Scope {
			return x.Scope < y.Scope
		}
		if x.Kind != y.Kind {
			return x.Kind < y.Kind
		}
		return x.Name < y.Name
	})
	all := []Version{}
	for _, v := range latest {
		vs, err := m.store.Versions(ctx, v.ID)
		if err != nil {
			return nil, err
		}
		all = append(all, vs...)
	}
	return json.Marshal(struct {
		Versions []Version `json:"versions"`
	}{all})
}

// SessionForked gives the fork the origin's session-wide instances as they
// were at the fork's position (asOf, the time of the origin's ledger entry
// there; zero: as they are now): every version row written at or before
// it is copied to the fork's key, so each name's newest version then is
// the fork's latest (a name created after is absent, one deleted after is
// live), and the content each names is copied into the fork's home, so the
// fork's instances survive the origin's deletion and the two diverge from
// here (a copy, not a reference: docs/2026-10-04-design-resource.md §8, 2c).
// Partition and app instances are shared. A repeat copies nothing new.
// Without the fork's actor ids (SessionForkedAs) the agent-private
// instances (self and subtree kinds) stay behind.
func (m *Module) SessionForked(ctx context.Context, from, to module.SessionRef, at int64, asOf time.Time) error {
	return m.SessionForkedAs(ctx, from, to, at, asOf, nil)
}

var _ module.ActorForker = (*Module)(nil)

// SessionForkedAs is SessionForked with the fork's actor ids: an
// agent-private instance (session:<from>/agent:<a>, …/group:<g>) is
// copied to the fork's key of the renamed actor (or spawn group); one
// whose actor the fork does not copy stays behind. A deleted private
// instance is not copied.
func (m *Module) SessionForkedAs(ctx context.Context, from, to module.SessionRef, _ int64, asOf time.Time, actors map[string]string) error {
	base := SessionScope(from.ID)
	// every instance, a deleted one too: it may have been live at asOf
	vs, err := m.store.List(ctx, Filter{App: from.App, SessionTree: from.ID, Tombstoned: true})
	if err != nil {
		return err
	}
	for _, latest := range vs {
		all, err := m.store.Versions(ctx, latest.ID)
		if err != nil {
			return err
		}
		all = writtenBy(all, asOf)
		if len(all) == 0 {
			continue // created after the fork's position
		}
		if err := m.copyContent(ctx, from, to, all); err != nil {
			return err
		}
		if latest.Scope == base {
			continue // the store copies the session's own key whole, below
		}
		rest := strings.TrimPrefix(latest.Scope, base)
		var key string
		for _, seg := range []string{scopeAgentSegment, scopeSubtreeSegment} {
			if id, ok := strings.CutPrefix(rest, seg); ok {
				if renamed, ok := actors[id]; ok {
					key = SessionScope(to.ID) + seg + renamed
				}
			}
		}
		if key == "" {
			continue
		}
		if err := m.copyVersions(ctx, all, key); err != nil {
			return err
		}
	}
	return m.store.CopySession(ctx, from.App, from.ID, to.ID, asOf)
}

// writtenBy is the versions written at or before asOf (all of them when
// it is zero), oldest first.
func writtenBy(all []Version, asOf time.Time) []Version {
	if asOf.IsZero() {
		return all
	}
	asOf = asOf.Truncate(time.Microsecond) // the stores keep a version's time to the microsecond
	n := 0
	for n < len(all) && !all[n].CreatedAt.After(asOf) {
		n++
	}
	return all[:n]
}

// copyContent copies the content the versions name into the fork's home.
func (m *Module) copyContent(ctx context.Context, from, to module.SessionRef, all []Version) error {
	for _, v := range all {
		if v.Deleted || v.Ref == "" {
			continue
		}
		if _, err := m.blobs.Stat(ctx, Home(to.App, SessionScope(to.ID)), v.Ref); err == nil {
			continue
		}
		art, data, err := m.blobs.Get(ctx, Home(from.App, v.Scope), v.Ref)
		if err != nil {
			return fmt.Errorf("copy %s to the fork: %w", v.Path(), err)
		}
		if _, err := m.blobs.Put(ctx, Home(to.App, SessionScope(to.ID)), art.Mime, data, art.CreatedBy, art.CreatedAt); err != nil {
			return fmt.Errorf("copy %s to the fork: %w", v.Path(), err)
		}
	}
	return nil
}

// copyVersions writes an instance's versions under key, the ones the fork
// does not have yet, in order (so each keeps its number).
func (m *Module) copyVersions(ctx context.Context, all []Version, key string) error {
	id := all[0].ID
	id.Scope = key
	have, err := m.store.Versions(ctx, id)
	if err != nil && !domain.HasCode(err, "not_found") {
		return err
	}
	for _, v := range all[len(have):] {
		v.ID = id
		if v.Deleted {
			if _, _, err := m.store.Delete(ctx, v, nil); err != nil {
				return err
			}
			continue
		}
		if _, _, err := m.store.Put(ctx, v, nil); err != nil {
			return err
		}
	}
	return nil
}

var _ module.SessionImporter = (*Module)(nil)

// SessionImported gives a session imported from an archive the instances
// its export holds ({"versions": [Version]}, SessionExport's): every
// version of every instance in the archived session's tree, under the
// imported session's key (an agent-private instance under its renamed
// actor's, one whose actor the import did not rename left behind), each
// keeping its number, and the content each names copied into the imported
// session's home from the archived session's, where that home is on this
// node (an archive keeps no content: "Blobs are not copied"); content the
// node does not hold is not copied, and a read of that version answers
// not_found, as it does for the archived session itself once purged. A
// repeat writes nothing new (the versions the session has are skipped).
// An export that is not the module's is refused; an empty one restores
// nothing.
func (m *Module) SessionImported(ctx context.Context, s, from module.SessionRef, export json.RawMessage, actors map[string]string) error {
	if len(export) == 0 || string(export) == "null" {
		return nil
	}
	var in struct {
		Versions []Version `json:"versions"`
	}
	if err := json.Unmarshal(export, &in); err != nil {
		return domain.Invalid("the artifacts export is not a list of versions", domain.FieldDetail("export", "format.json", err.Error()))
	}
	base, to := SessionScope(from.ID), SessionScope(s.ID)
	var order []string
	byKey := map[string][]Version{}
	for _, v := range in.Versions {
		key := ""
		switch rest, ok := strings.CutPrefix(v.Scope, base); {
		case !ok:
		case rest == "":
			key = to
		default:
			for _, seg := range []string{scopeAgentSegment, scopeSubtreeSegment} {
				if id, ok := strings.CutPrefix(rest, seg); ok {
					if renamed, ok := actors[id]; ok {
						key = to + seg + renamed
					}
				}
			}
		}
		if key == "" {
			continue // not the session's, or an actor the import left behind
		}
		if !v.Deleted && v.Ref != "" {
			if err := m.importContent(ctx, from, s, v); err != nil {
				return err
			}
		}
		v.App = s.App
		if v.SessionID == from.ID {
			v.SessionID = s.ID
		}
		if o, ok := actors[v.Owner]; ok {
			v.Owner = o
		}
		k := key + "\x00" + v.Kind + "\x00" + v.Name
		if _, seen := byKey[k]; !seen {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], v)
	}
	for _, k := range order {
		key, _, _ := strings.Cut(k, "\x00")
		if err := m.copyVersions(ctx, byKey[k], key); err != nil {
			return err
		}
	}
	m.dropIndexes(s.App)
	return nil
}

// importContent copies the content version v names from the archived
// session's home into the imported session's, when this node holds it.
func (m *Module) importContent(ctx context.Context, from, to module.SessionRef, v Version) error {
	if _, err := m.blobs.Stat(ctx, Home(to.App, SessionScope(to.ID)), v.Ref); err == nil {
		return nil
	}
	art, data, err := m.blobs.Get(ctx, Home(from.App, v.Scope), v.Ref)
	if domain.HasCode(err, "not_found") {
		return nil // the archive's node held it; this one does not
	}
	if err != nil {
		return fmt.Errorf("copy %s into the import: %w", v.Path(), err)
	}
	if _, err := m.blobs.Put(ctx, Home(to.App, SessionScope(to.ID)), art.Mime, data, art.CreatedBy, art.CreatedAt); err != nil {
		return fmt.Errorf("copy %s into the import: %w", v.Path(), err)
	}
	return nil
}

var _ module.PartitionDeleter = (*Module)(nil)

// DeletePartition removes a partition's instances and their content (the
// partition's home); partition "" is the app's own. A partition's erase
// calls it (usecase.ErasePartition, module.PartitionDeleter), never with
// "": the app's own instances go only with the app.
func (m *Module) DeletePartition(ctx context.Context, app, partition string) error {
	scope := ScopeApp
	if partition != "" {
		scope = PartitionScope(partition)
	}
	if _, err := m.store.DeleteScope(ctx, app, scope); err != nil {
		return err
	}
	if _, err := m.blobs.DeleteSession(ctx, Home(app, scope)); err != nil {
		return fmt.Errorf("delete the content of %s: %w", scope, err)
	}
	m.dropIndexes(app)
	return nil
}

// ---- what the module reads of the kernel ------------------------------------------------------

const cacheMax = 1024

// whereOf reads the call's scope: the session row when it names one (its
// partition wins over the scope's).
func (m *Module) whereOf(ctx context.Context, s domain.ModuleScope) (where, error) {
	w := where{app: s.App, partition: s.Partition}
	if s.Session == "" {
		return w, nil
	}
	ses, err := m.kernel.GetSession(ctx, s.Session)
	if err != nil {
		return where{}, err
	}
	if ses.App != s.App {
		return where{}, domain.NotFound("session", s.Session)
	}
	w.partition, w.session = ses.Partition, &ses
	return w, nil
}

// limitsOf is the caps settings set: the session's revision's, else the
// app's current settings'.
func (m *Module) limitsOf(ctx context.Context, w where) (map[string]domain.ArtifactLimits, error) {
	if w.session == nil {
		cur, err := m.kernel.GetAppSettings(ctx, w.app)
		if domain.HasCode(err, "not_found") {
			return nil, nil
		}
		return cur.Artifacts, err
	}
	return domain.ParamsOf(*w.session).Artifacts, nil
}

// docsOf is the reference files' index of the session's release (nil when
// it ships none).
func (m *Module) docsOf(ctx context.Context, ses domain.Session) (*textindex.Index, error) {
	key := ses.App + "/" + ses.Build
	m.mu.Lock()
	b, ok := m.bundles[key]
	m.mu.Unlock()
	if ok {
		return b.index, nil
	}
	// the files only, of the session's pinned manifest: it was checked when
	// it was published
	var man struct {
		DocFiles map[string]string `json:"doc_files"`
	}
	if len(ses.Manifest) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(ses.Manifest, &man); err != nil {
		return nil, domain.Internal("read the bundle's reference files", err)
	}
	var ix *textindex.Index
	if len(man.DocFiles) > 0 {
		m.mu.Lock()
		ix = m.docsIndex[ses.Build]
		m.mu.Unlock()
		if ix == nil {
			ix = textindex.New(man.DocFiles)
		}
	}
	m.mu.Lock()
	if len(m.bundles) >= cacheMax {
		m.bundles = map[string]bundleDocs{}
		m.docsIndex = map[string]*textindex.Index{}
	}
	m.bundles[key] = bundleDocs{index: ix}
	if ix != nil {
		m.docsIndex[ses.Build] = ix
	}
	m.mu.Unlock()
	return ix, nil
}

// content reads a version's bytes from its home.
func (m *Module) content(ctx context.Context, v Version) ([]byte, error) {
	if v.Deleted {
		return nil, nil
	}
	_, data, err := m.blobs.Get(ctx, Home(v.App, v.Scope), v.Ref)
	return data, err
}

// toolError is an error a model can act on: the reason, without the code.
func toolError(err error) error {
	if de := domain.As(err); de != nil {
		return errors.New(de.Reason)
	}
	return err
}
