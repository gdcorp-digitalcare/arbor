// Package memory is the catalog's Store in process: maps under one mutex.
// It models the failure modes a real store has (a done context, the store
// down, one call failing, a class of calls failing) so the catalog's
// callers can be tested against them (catalogtest.RunFaults).
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Store is the in-memory catalog. Safe for concurrent use.
type Store struct {
	mu         sync.Mutex
	builds     map[string]catalog.Build                                // app/digest
	releases   map[string]map[string]catalog.Release                   // app → version
	revisions  map[string]map[int]catalog.Revision                     // app → number
	labels     map[string]catalog.Label                                // app/label
	ingresses  map[string]catalog.Ingress                              // app/name (ingress.go)
	ingressLog map[string][]catalog.IngressMove                        // app/name, oldest first
	settings   map[string]map[catalog.SettingsKind]catalog.SettingsDoc // app → kind
	prompts    map[string][]catalog.Prompt                             // app/id → versions, oldest first
	tags       map[string]map[string]int                               // app/id → tag → version
	sheet      *catalog.PriceSheet
	tunables   map[string]domain.TunableValue
	providers  map[string][]byte // name → the JSON body (provider.go)
	recipes    map[string][]byte // name → the JSON body (connection_recipe.go)
	spend      spendBook
	drafts     map[string]catalog.Draft // app; made on first put (draft.go)

	down    bool
	faults  []fault
	when    func(op string) error
	onStage func(op, stage string)
}

type fault struct {
	op  string
	err error
}

var _ catalog.Store = (*Store)(nil)

// New is an empty catalog.
func New() *Store {
	return &Store{
		builds:     map[string]catalog.Build{},
		releases:   map[string]map[string]catalog.Release{},
		revisions:  map[string]map[int]catalog.Revision{},
		labels:     map[string]catalog.Label{},
		ingresses:  map[string]catalog.Ingress{},
		ingressLog: map[string][]catalog.IngressMove{},
		settings:   map[string]map[catalog.SettingsKind]catalog.SettingsDoc{},
		prompts:    map[string][]catalog.Prompt{},
		recipes:    map[string][]byte{},
		tags:       map[string]map[string]int{},
		tunables:   map[string]domain.TunableValue{},
		providers:  map[string][]byte{},
	}
}

// ---- failure modes ----------------------------------------------------------

// Unavailable makes every call fail unavailable while down, changing nothing.
func (s *Store) Unavailable(down bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.down = down
}

// FailNext makes the next call of the named method (its Go name:
// "PutBuild", "GetBuild", …) fail with err, changing nothing. A nil err is
// the store's unavailable error. One shot; several may be armed, and each
// call spends at most one.
func (s *Store) FailNext(op string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = errDown(op)
	}
	s.faults = append(s.faults, fault{op: op, err: err})
}

// FailWhen fails every call for which fail returns non-nil, with that error,
// changing nothing; a nil fail clears it. fail is called with the method's
// name under the store's lock, so it must not call the store.
func (s *Store) FailWhen(fail func(op string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.when = fail
}

func errDown(op string) error {
	return domain.Unavailable("catalog store unavailable ("+op+")", nil)
}

// enter takes the lock and checks the failure modes for op; on nil the
// caller holds the lock and must unlock it.
func (s *Store) enter(ctx context.Context, op string) error {
	if err := ctx.Err(); err != nil {
		return domain.Unavailable("catalog store unavailable: the caller's context is done", err)
	}
	s.mu.Lock()
	if s.down {
		s.mu.Unlock()
		return errDown(op)
	}
	for i, f := range s.faults {
		if f.op == op {
			s.faults = append(s.faults[:i:i], s.faults[i+1:]...)
			s.mu.Unlock()
			return f.err
		}
	}
	if s.when != nil {
		if err := s.when(op); err != nil {
			s.mu.Unlock()
			return err
		}
	}
	return nil
}

// ---- builds -----------------------------------------------------------------

func buildKey(app, digest string) string { return app + "/" + digest }

func copyBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte(nil), b...)
}

func copySource(src *catalog.Source) *catalog.Source {
	if src == nil {
		return nil
	}
	out := &catalog.Source{Entry: src.Entry}
	if src.Files != nil {
		out.Files = make(map[string]string, len(src.Files))
		for k, v := range src.Files {
			out.Files[k] = v
		}
	}
	return out
}

// copyBuild is the store's own copy, so neither a writer's slices nor a
// reader's can change what is stored.
func copyBuild(b catalog.Build) catalog.Build {
	if b.Manifest != nil {
		b.Manifest = append(json.RawMessage(nil), b.Manifest...)
	}
	b.Artifact = copyBytes(b.Artifact)
	b.Source = copySource(b.Source)
	b.SourceMap = copyBytes(b.SourceMap)
	return b
}

func (s *Store) PutBuild(ctx context.Context, b catalog.Build) (catalog.Build, bool, error) {
	b = catalog.MicroBuild(b)
	if err := s.enter(ctx, "PutBuild"); err != nil {
		return catalog.Build{}, false, err
	}
	defer s.mu.Unlock()
	k := buildKey(b.App, b.Digest)
	cur, ok := s.builds[k]
	if !ok {
		s.builds[k] = copyBuild(b)
		return copyBuild(b), true, nil
	}
	return copyBuild(cur), false, nil
}

func (s *Store) GetBuild(ctx context.Context, app, digest string) (catalog.Build, error) {
	if err := s.enter(ctx, "GetBuild"); err != nil {
		return catalog.Build{}, err
	}
	defer s.mu.Unlock()
	b, ok := s.builds[buildKey(app, digest)]
	if !ok {
		return catalog.Build{}, domain.NotFound("build", buildKey(app, digest))
	}
	return copyBuild(b), nil
}

func (s *Store) ListBuilds(ctx context.Context, app string) ([]catalog.Build, error) {
	if err := s.enter(ctx, "ListBuilds"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.Build{}
	for _, b := range s.builds {
		if app != "" && b.App != app {
			continue
		}
		b = copyBuild(b)
		b.Artifact, b.Source, b.SourceMap = nil, nil, nil
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].Digest < out[j].Digest
	})
	return out, nil
}

// ---- releases ---------------------------------------------------------------

func (s *Store) CreateRelease(ctx context.Context, r catalog.Release) (catalog.Release, error) {
	r = catalog.MicroRelease(r)
	if err := catalog.CheckVersion(r.Version); err != nil {
		return catalog.Release{}, err
	}
	if err := s.enter(ctx, "CreateRelease"); err != nil {
		return catalog.Release{}, err
	}
	defer s.mu.Unlock()
	if _, ok := s.builds[buildKey(r.App, r.Digest)]; !ok {
		return catalog.Release{}, domain.NotFound("build", buildKey(r.App, r.Digest))
	}
	if cur, ok := s.releases[r.App][r.Version]; ok {
		return catalog.Release{}, catalog.VersionTaken(r.App, r.Version, cur.Digest, r.Digest)
	}
	if s.releases[r.App] == nil {
		s.releases[r.App] = map[string]catalog.Release{}
	}
	s.releases[r.App][r.Version] = r
	return r, nil
}

func (s *Store) GetRelease(ctx context.Context, app string, version string) (catalog.Release, error) {
	if err := s.enter(ctx, "GetRelease"); err != nil {
		return catalog.Release{}, err
	}
	defer s.mu.Unlock()
	r, ok := s.releases[app][version]
	if !ok {
		return catalog.Release{}, domain.NotFound("release", app+"/"+version)
	}
	return r, nil
}

func (s *Store) ListReleases(ctx context.Context, app string) ([]catalog.Release, error) {
	if err := s.enter(ctx, "ListReleases"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.Release{}
	for a, byVersion := range s.releases {
		if app != "" && a != app {
			continue
		}
		for _, r := range byVersion {
			out = append(out, r)
		}
	}
	catalog.SortReleases(out)
	return out, nil
}

// ---- revisions --------------------------------------------------------------

// copyRevision deep-copies the settings snapshot and the requirements, so a
// revision is immutable.
func copyRevision(r catalog.Revision) catalog.Revision {
	r.Settings = cloneSettings(r.Settings)
	if r.Requirements != nil {
		r.Requirements = append([]domain.Detail(nil), r.Requirements...)
	}
	return r
}

func (s *Store) CreateRevision(ctx context.Context, r catalog.Revision) (catalog.Revision, error) {
	r = catalog.MicroRevision(r)
	if err := s.enter(ctx, "CreateRevision"); err != nil {
		return catalog.Revision{}, err
	}
	defer s.mu.Unlock()
	if _, ok := s.releases[r.App][r.ReleaseVersion]; !ok {
		return catalog.Revision{}, domain.NotFound("release", r.App+"/"+r.ReleaseVersion)
	}
	r.Number = 1
	for n := range s.revisions[r.App] {
		r.Number = max(r.Number, n+1)
	}
	if s.revisions[r.App] == nil {
		s.revisions[r.App] = map[int]catalog.Revision{}
	}
	s.revisions[r.App][r.Number] = copyRevision(r)
	s.bringLatest(r.App, r.CreatedBy, r.CreatedAt)
	return copyRevision(r), nil
}

func (s *Store) GetRevision(ctx context.Context, app string, number int) (catalog.Revision, error) {
	if err := s.enter(ctx, "GetRevision"); err != nil {
		return catalog.Revision{}, err
	}
	defer s.mu.Unlock()
	r, ok := s.revisions[app][number]
	if !ok {
		return catalog.Revision{}, domain.NotFound("revision", fmt.Sprintf("%s/%s", app, catalog.RevisionName(number)))
	}
	return copyRevision(r), nil
}

func (s *Store) ListRevisions(ctx context.Context, app string) ([]catalog.Revision, error) {
	if err := s.enter(ctx, "ListRevisions"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.Revision{}
	for a, byNumber := range s.revisions {
		if app != "" && a != app {
			continue
		}
		for _, r := range byNumber {
			out = append(out, copyRevision(r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].Number < out[j].Number
	})
	return out, nil
}

// ---- app settings -----------------------------------------------------------

func (s *Store) PutAppSettingsDoc(ctx context.Context, in catalog.SettingsDoc) (catalog.SettingsDoc, error) {
	in = catalog.MicroDoc(in)
	if err := s.enter(ctx, "PutAppSettingsDoc"); err != nil {
		return catalog.SettingsDoc{}, err
	}
	defer s.mu.Unlock()
	doc, err := catalog.NormalizeSettingsDoc(in.Doc)
	if err != nil {
		return catalog.SettingsDoc{}, err
	}
	current := s.settings[in.App][in.Kind].Version
	if in.Version != 0 && in.Version != current {
		return catalog.SettingsDoc{}, domain.Conflict(domain.CodeStaleVersion,
			fmt.Sprintf("the %s settings of %q are at version %d, not %d", in.Kind, in.App, current, in.Version)).WithRetryable(false)
	}
	stored := in
	stored.Doc, stored.Version = doc, current+1
	s.putDoc(stored)
	return cloneDoc(stored), nil
}

// putDoc stores d; the caller holds the lock.
func (s *Store) putDoc(d catalog.SettingsDoc) {
	if s.settings[d.App] == nil {
		s.settings[d.App] = map[catalog.SettingsKind]catalog.SettingsDoc{}
	}
	s.settings[d.App][d.Kind] = cloneDoc(d)
}

func (s *Store) GetAppSettingsDoc(ctx context.Context, app string, kind catalog.SettingsKind) (catalog.SettingsDoc, error) {
	if err := s.enter(ctx, "GetAppSettingsDoc"); err != nil {
		return catalog.SettingsDoc{}, err
	}
	defer s.mu.Unlock()
	d, ok := s.settings[app][kind]
	if !ok {
		return catalog.SettingsDoc{}, domain.NotFound("app_settings", app+"/"+string(kind))
	}
	return cloneDoc(d), nil
}

func (s *Store) GetAppSettings(ctx context.Context, app string) (domain.AppSettings, error) {
	if err := s.enter(ctx, "GetAppSettings"); err != nil {
		return domain.AppSettings{}, err
	}
	defer s.mu.Unlock()
	return s.effective(app)
}

// effective is the app's effective settings; the caller holds the lock.
func (s *Store) effective(app string) (domain.AppSettings, error) {
	docs := make([]catalog.SettingsDoc, 0, len(s.settings[app]))
	for _, d := range s.settings[app] {
		docs = append(docs, d)
	}
	return catalog.EffectiveSettings(app, docs)
}

func cloneDoc(d catalog.SettingsDoc) catalog.SettingsDoc {
	d.Doc = append(json.RawMessage(nil), d.Doc...)
	return d
}

// cloneSettings deep-copies settings through JSON, which is also how the
// SQL stores keep them, so every store round-trips them identically.
func cloneSettings(in domain.AppSettings) domain.AppSettings {
	raw, err := json.Marshal(in)
	if err != nil {
		panic(fmt.Sprintf("catalog memory: encode app settings: %v", err)) // plain data
	}
	var out domain.AppSettings
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(fmt.Sprintf("catalog memory: decode app settings: %v", err))
	}
	return out
}

// ---- prompts ----------------------------------------------------------------

func promptKey(app, id string) string { return app + "/" + id }

func (s *Store) PutPrompt(ctx context.Context, p catalog.Prompt) (catalog.Prompt, bool, error) {
	p = catalog.MicroPrompt(p)
	if err := s.enter(ctx, "PutPrompt"); err != nil {
		return catalog.Prompt{}, false, err
	}
	defer s.mu.Unlock()
	k := promptKey(p.App, p.ID)
	versions := s.prompts[k]
	if n := len(versions); n > 0 && versions[n-1].Text == p.Text {
		return versions[n-1], true, nil
	}
	p.Version = len(versions) + 1
	p.CreatedAt = p.CreatedAt.UTC()
	s.prompts[k] = append(versions, p)
	return p, false, nil
}

func (s *Store) GetPrompt(ctx context.Context, app, id string, version int) (catalog.Prompt, error) {
	if err := s.enter(ctx, "GetPrompt"); err != nil {
		return catalog.Prompt{}, err
	}
	defer s.mu.Unlock()
	versions := s.prompts[promptKey(app, id)]
	if version < 1 || version > len(versions) {
		return catalog.Prompt{}, catalog.PromptNotFound(app, id, fmt.Sprintf("v%d", version))
	}
	return versions[version-1], nil
}

func (s *Store) ListPrompts(ctx context.Context, app string) ([]catalog.PromptSummary, error) {
	if err := s.enter(ctx, "ListPrompts"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := []catalog.PromptSummary{}
	prefix := app + "/"
	for k, versions := range s.prompts {
		id, ok := strings.CutPrefix(k, prefix)
		if !ok || strings.Contains(id, "/") || len(versions) == 0 {
			continue
		}
		latest := versions[len(versions)-1]
		tags := map[string]int{domain.PromptTagLatest: latest.Version}
		for tag, v := range s.tags[k] {
			tags[tag] = v
		}
		out = append(out, catalog.PromptSummary{ID: id, Latest: latest.Version, Tags: tags, UpdatedAt: latest.CreatedAt})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *Store) ListPromptVersions(ctx context.Context, app, id string) ([]catalog.Prompt, error) {
	if err := s.enter(ctx, "ListPromptVersions"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	versions := s.prompts[promptKey(app, id)]
	if len(versions) == 0 {
		return nil, catalog.PromptNotFound(app, id, "")
	}
	out := make([]catalog.Prompt, len(versions))
	for i, p := range versions {
		out[len(versions)-1-i] = p
	}
	return out, nil
}

func (s *Store) TagPrompt(ctx context.Context, t catalog.PromptTag) error {
	if err := s.enter(ctx, "TagPrompt"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	if t.Tag == domain.PromptTagLatest {
		return catalog.ErrPromptTagReserved(t.Tag)
	}
	k := promptKey(t.App, t.ID)
	if t.Version < 1 || t.Version > len(s.prompts[k]) {
		return catalog.PromptNotFound(t.App, t.ID, fmt.Sprintf("v%d", t.Version))
	}
	if s.tags[k] == nil {
		s.tags[k] = map[string]int{}
	}
	s.tags[k][t.Tag] = t.Version
	return nil
}

func (s *Store) UntagPrompt(ctx context.Context, app, id, tag string) (bool, error) {
	if err := s.enter(ctx, "UntagPrompt"); err != nil {
		return false, err
	}
	defer s.mu.Unlock()
	if tag == domain.PromptTagLatest {
		return false, catalog.ErrPromptTagReserved(tag)
	}
	k := promptKey(app, id)
	if _, ok := s.tags[k][tag]; !ok {
		return false, nil
	}
	delete(s.tags[k], tag)
	return true, nil
}

func (s *Store) ResolvePrompt(ctx context.Context, app, id, ref string) (catalog.Prompt, error) {
	if err := s.enter(ctx, "ResolvePrompt"); err != nil {
		return catalog.Prompt{}, err
	}
	defer s.mu.Unlock()
	k := promptKey(app, id)
	versions := s.prompts[k]
	if len(versions) == 0 {
		return catalog.Prompt{}, catalog.PromptNotFound(app, id, ref)
	}
	version := len(versions)
	if n, ok := domain.PromptRefVersion(ref); ok {
		version = n
	} else if ref != "" && ref != domain.PromptTagLatest {
		v, ok := s.tags[k][ref]
		if !ok {
			return catalog.Prompt{}, catalog.PromptTagNotFound(app, id, ref)
		}
		version = v
	}
	if version < 1 || version > len(versions) {
		return catalog.Prompt{}, catalog.PromptNotFound(app, id, ref)
	}
	return versions[version-1], nil
}

// ---- config -----------------------------------------------------------------

func (s *Store) PutPriceSheet(ctx context.Context, p catalog.PriceSheet) error {
	p = catalog.MicroPriceSheet(p)
	if err := s.enter(ctx, "PutPriceSheet"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	p.Sheet = copyBytes(p.Sheet)
	s.sheet = &p
	return nil
}

func (s *Store) GetPriceSheet(ctx context.Context) (catalog.PriceSheet, error) {
	if err := s.enter(ctx, "GetPriceSheet"); err != nil {
		return catalog.PriceSheet{}, err
	}
	defer s.mu.Unlock()
	if s.sheet == nil {
		return catalog.PriceSheet{}, domain.NotFound("price_sheet", "live")
	}
	out := *s.sheet
	out.Sheet = copyBytes(out.Sheet)
	return out, nil
}

func (s *Store) ListTunables(ctx context.Context) (map[string]domain.TunableValue, error) {
	if err := s.enter(ctx, "ListTunables"); err != nil {
		return nil, err
	}
	defer s.mu.Unlock()
	out := make(map[string]domain.TunableValue, len(s.tunables))
	for k, v := range s.tunables {
		out[k] = v
	}
	return out, nil
}

func (s *Store) PutTunable(ctx context.Context, key string, v domain.TunableValue) error {
	v = catalog.MicroTunable(v)
	if err := s.enter(ctx, "PutTunable"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	s.tunables[key] = v
	return nil
}

func (s *Store) DeleteTunable(ctx context.Context, key string) error {
	if err := s.enter(ctx, "DeleteTunable"); err != nil {
		return err
	}
	defer s.mu.Unlock()
	delete(s.tunables, key)
	return nil
}
