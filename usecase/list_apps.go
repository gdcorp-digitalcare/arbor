package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ListApps is the registry as an operator reads it: every app that has a
// bundle, with its versions and the labels on each, the latest version's
// forest and declarations (agents, inputs, labels, vars), the settings layer
// when there is one (its version, role map), the roots it exposes, and the number of
// sessions running. Latest is the "latest" label's version, or the highest
// version when the app has no such label. It is an operator's view: the
// edge admits it by coarse scope.
type ListApps struct {
	Coord   domain.Sessions // the running-session count
	Catalog catalog.Store
	// Modules is what the node says of its resource modules (their views
	// and actions), for the modules an app uses; nil: listed with none.
	Modules ModuleInfos
	// A2ARoots is the roots of a manifest's A2A compositions (each agent's
	// context and task root, docs/2026-11-07-design-a2a.md §2.3): the edge's reading,
	// which the root hands in; nil reads none. Those roots are of kind
	// a2a.
	A2ARoots func(domain.Manifest) []string
}

// AppSummary is one app in the listing.
type AppSummary struct {
	App             string
	LatestVersion   string // the release latest runs (else the highest)
	LatestRevision  int    // the revision latest names; 0 = no latest label
	Versions        []AppVersion
	SettingsVersion int // 0 = the app has no settings record
	// Roles is the role map the app runs (catalog.DefaultSettings' when it
	// has no settings record): who holds which participant role.
	Roles map[string][]domain.Admit
	Roots []string
	// Summary is the latest release's declared one-line summary
	// (domain.Manifest.Summary); "" when it declares none.
	Summary string
	Agents  []AppAgent // sorted by name
	Inputs  map[string]domain.LabelSpec
	Labels  map[string]domain.LabelSpec
	Vars    []string // sorted
	// Exposed is the roots the latest release's session declaration
	// exposes, in order, each with its signals.
	Exposed         []domain.ExposedRoot
	SessionsRunning int
	// Partition names the input that is a session's partition (model.md
	// §2), "" for none; that input is listed as required.
	Partition string
	// PartitionMode is the partition's mode (many, one, once; model.md
	// §2.1), "" for none.
	PartitionMode domain.PartitionMode
	// Modules is the resource modules the latest release uses
	// (docs/2026-10-04-design-resource.md §2), by name, each with its declaration and
	// what the node shows of it: the console's tab per module.
	Modules []AppModule
}

// AppVersion is one published version and the labels on it.
type AppVersion struct {
	Version   string
	Hash      string
	CreatedAt time.Time
	Labels    []string // sorted
}

// AppAgent is one agent definition of the latest version: its instructions
// as the manifest spells them ("var:NAME" stays a reference), its module
// names, and the templates its subagents module may spawn.
type AppAgent struct {
	Name         string
	Kind         string // agent | actor | relay | a2a
	Instance     string // a root's route mode (domain.AgentDef.Instance); "" a singleton
	Instructions string
	Modules      []string // sorted
	Templates    []string
}

// Do runs the query.
func (u ListApps) Do(ctx context.Context) ([]AppSummary, error) {
	releases, err := u.Catalog.ListReleases(ctx, "")
	if err != nil {
		return nil, err
	}
	labeled, err := u.Catalog.ListLabels(ctx, "")
	if err != nil {
		return nil, err
	}
	// Labels name revisions (model.md §6); until the app page shows
	// revisions (stage iii), a label is listed on the release its revision
	// runs.
	revisions, err := u.Catalog.ListRevisions(ctx, "")
	if err != nil {
		return nil, err
	}
	releaseOf := map[string]string{} // "app/rN" -> release
	for _, r := range revisions {
		releaseOf[fmt.Sprintf("%s/%d", r.App, r.Number)] = r.ReleaseVersion
	}
	labels := map[string]map[string][]string{} // app -> release -> labels
	latest := map[string]string{}
	latestRev := map[string]int{}
	for _, p := range labeled {
		release, ok := releaseOf[fmt.Sprintf("%s/%d", p.App, p.Revision)]
		if !ok {
			continue // a label on a revision that does not exist names nothing
		}
		if labels[p.App] == nil {
			labels[p.App] = map[string][]string{}
		}
		labels[p.App][release] = append(labels[p.App][release], p.Label)
		if p.Label == catalog.LabelLatest {
			latest[p.App] = release
			latestRev[p.App] = p.Revision
		}
	}

	out := []AppSummary{}
	var cur *AppSummary
	var digests map[string]string
	flush := func() error {
		if cur == nil {
			return nil
		}
		var manifest json.RawMessage
		if d, ok := digests[cur.LatestVersion]; ok {
			b, err := u.Catalog.GetBuild(ctx, cur.App, d)
			if err != nil {
				return err
			}
			manifest = b.Manifest
		}
		if err := u.describe(ctx, cur, manifest); err != nil {
			return err
		}
		out = append(out, *cur)
		return nil
	}
	for _, b := range releases { // ordered by app, then version
		if cur == nil || cur.App != b.App {
			if err := flush(); err != nil {
				return nil, err
			}
			cur = &AppSummary{App: b.App, LatestVersion: latest[b.App], LatestRevision: latestRev[b.App]}
			digests = map[string]string{}
		}
		if _, pointed := latest[b.App]; !pointed && domain.CompareVersions(b.Version, cur.LatestVersion) > 0 {
			cur.LatestVersion = b.Version
		}
		digests[b.Version] = b.Digest
		vl := append([]string(nil), labels[b.App][b.Version]...)
		sort.Strings(vl)
		if vl == nil {
			vl = []string{}
		}
		cur.Versions = append(cur.Versions, AppVersion{Version: b.Version, Hash: b.Digest, CreatedAt: b.CreatedAt, Labels: vl})
	}
	if err := flush(); err != nil {
		return nil, err
	}
	// An app saved in the editor and not yet released has builds and no
	// release: it is listed too, described from its newest build, with no
	// versions, so its page opens on the Code tab where Release… is.
	builds, err := u.Catalog.ListBuilds(ctx, "")
	if err != nil {
		return nil, err
	}
	released := map[string]bool{}
	for _, s := range out {
		released[s.App] = true
	}
	newest := map[string]catalog.Build{} // app -> its newest build (the list is ordered by app, then time)
	for _, b := range builds {
		if !released[b.App] {
			newest[b.App] = b
		}
	}
	for _, app := range sortedKeys(newest) {
		b, err := u.Catalog.GetBuild(ctx, app, newest[app].Digest)
		if err != nil {
			return nil, err
		}
		cur := &AppSummary{App: app, Versions: []AppVersion{}}
		if err := u.describe(ctx, cur, b.Manifest); err != nil {
			return nil, err
		}
		out = append(out, *cur)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].App < out[j].App })
	return out, nil
}

// describe fills the summary from the latest manifest, the settings, and the
// running-session count.
func (u ListApps) describe(ctx context.Context, s *AppSummary, manifest json.RawMessage) error {
	var m domain.Manifest
	if len(manifest) > 0 {
		// Stored manifests were validated at publish; decode without
		// re-validating so a rule that tightened later still lists the app.
		if err := json.Unmarshal(manifest, &m); err != nil {
			return domain.Internal("decode manifest of "+s.App, err)
		}
	}
	s.Roots = append([]string{}, m.Roots...)
	s.Summary = m.Summary
	s.Inputs = specsOrEmpty(m.Inputs)
	s.Partition, s.PartitionMode = m.PartitionInput(), m.PartitionModeOf()
	if spec, ok := s.Inputs[m.PartitionInput()]; ok {
		spec.Required = true // declaring it the partition makes it required
		s.Inputs[m.PartitionInput()] = spec
	}
	s.Labels = specsOrEmpty(m.Labels)
	s.Modules = appModules(u.Modules, m)
	s.Vars = sortedKeys(m.Vars)
	s.Agents = make([]AppAgent, 0, len(m.Agents))
	a2a := map[string]bool{}
	if u.A2ARoots != nil {
		for _, r := range u.A2ARoots(m) {
			a2a[r] = true
		}
	}
	for _, name := range sortedKeys(m.Agents) {
		def := m.Agents[name]
		a := AppAgent{Name: name, Kind: def.DefinitionKind(), Instance: def.Instance, Instructions: def.Instructions, Modules: sortedKeys(def.Modules), Templates: []string{}}
		switch {
		case a2a[name]:
			a.Kind = "a2a"
		case def.Relay:
			a.Kind = "relay"
		}
		if raw, ok := def.Modules[domain.ModuleSubagents]; ok {
			var cfg domain.SubagentsConfig
			if json.Unmarshal(raw, &cfg) == nil {
				for _, t := range cfg.Templates {
					a.Templates = append(a.Templates, t.Template)
				}
			}
		}
		s.Agents = append(s.Agents, a)
	}
	settings, err := u.Catalog.GetAppSettings(ctx, s.App)
	switch {
	case err == nil:
		s.SettingsVersion = settings.Version
	case domain.HasCode(err, "not_found"):
		settings = catalog.DefaultSettings(s.App, m)
	default:
		return err
	}
	s.Roles = settings.RoleAdmits(m)
	s.Exposed = orExposed(m.Session.Exposed)

	running, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: s.App, Status: domain.SessionRunning, Limit: 1000})
	if err != nil {
		return err
	}
	s.SessionsRunning = len(running)
	return nil
}

func specsOrEmpty(m map[string]domain.LabelSpec) map[string]domain.LabelSpec {
	if m == nil {
		return map[string]domain.LabelSpec{}
	}
	return m
}
