package usecase

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// RevisionView is the revision view's one read (docs/2026-10-05-design-rollout.md §5):
// the revision with its settings snapshot, the release it runs with a
// manifest summary, the prompts as the revision pins them, the labels on it,
// the sessions that pinned it and the revision before it.
type RevisionView struct {
	Revision catalog.Revision
	Release  catalog.Release
	Manifest ManifestSummary
	Prompts  []RevisionPrompt
	Labels   []string // sorted
	Sessions SessionCounts
	Previous int // the next lower revision number; 0 = none
}

// ManifestSummary is the part of a release's manifest the revision view shows.
type ManifestSummary struct {
	// Exposed is the roots the session declaration exposes, in order,
	// each with its signals; Roles every participant role it declares
	// (domain.Manifest.ParticipantRoles), sorted.
	Exposed []domain.ExposedRoot
	Roles   []string
	Roots   []string
	Agents  []AgentSummary // by name
	Uses    map[string]json.RawMessage
	Imports []string
	Prompts []domain.PromptDecl
	Models  map[string]domain.ModelRole
}

// AgentSummary is one agent of a manifest: its instructions are the
// reference or literal the bundle gave, never resolved.
type AgentSummary struct {
	Name, Kind, Model, Instructions string
}

// RevisionPrompt is one prompt id the release declares as the revision pins
// it: the declaration, the settings override if any, and the store version
// it resolves to today.
type RevisionPrompt struct {
	ID, Source, Ref string
	Override        string // "" = none
	Version         int    // the store version resolved today; 0 = the source cannot resolve it (a file or service prompt, or one the store lacks)
}

// SessionCounts is how many sessions pinned the revision, by status. Closing
// counts as running.
type SessionCounts struct {
	Total, Running, Closed, Archived int
}

// revisionSessionsLimit bounds the sessions read per status (the session
// filter has no revision term; the rows are counted here).
const revisionSessionsLimit = 100000

// GetRevision is the revision view's read. Operators only (the route's).
type GetRevision struct {
	Coord   domain.Sessions // the sessions that pinned the revision
	Catalog catalog.Store
}

// Do runs the query.
func (u GetRevision) Do(ctx context.Context, app string, number int) (RevisionView, error) {
	if err := requireApp(app); err != nil {
		return RevisionView{}, err
	}
	if number <= 0 {
		return RevisionView{}, domain.Invalid("invalid revision", domain.FieldDetail("revision", "range", "a revision is a positive integer"))
	}
	rev, err := u.Catalog.GetRevision(ctx, app, number)
	if err != nil {
		return RevisionView{}, err
	}
	rel, build, err := releaseBuild(ctx, u.Catalog, app, rev.ReleaseVersion)
	if err != nil {
		return RevisionView{}, err
	}
	m, err := domain.ParseManifest(build.Manifest)
	if err != nil {
		return RevisionView{}, err
	}
	idx, err := loadAppIndex(ctx, u.Catalog, app)
	if err != nil {
		return RevisionView{}, err
	}
	out := RevisionView{Revision: rev, Release: rel, Manifest: summarizeManifest(m), Labels: []string{}}
	for _, l := range idx.labelsOf(number) {
		out.Labels = append(out.Labels, l.Label)
	}
	sort.Strings(out.Labels)
	for _, r := range idx.revisions {
		if r.Number < number && r.Number > out.Previous {
			out.Previous = r.Number
		}
	}
	if out.Prompts, err = u.pinnedPrompts(ctx, app, m, rev.Settings.Prompts); err != nil {
		return RevisionView{}, err
	}
	if out.Sessions, err = u.countSessions(ctx, app, number); err != nil {
		return RevisionView{}, err
	}
	return out, nil
}

// orExposed is es, or an empty list for none.
func orExposed(es []domain.ExposedRoot) []domain.ExposedRoot {
	if es == nil {
		return []domain.ExposedRoot{}
	}
	return es
}

func summarizeManifest(m domain.Manifest) ManifestSummary {
	s := ManifestSummary{Exposed: orExposed(m.Session.Exposed), Roles: sortedKeys(m.ParticipantRoles()), Roots: orStrings(m.Roots), Agents: []AgentSummary{}, Uses: m.Uses,
		Imports: orStrings(m.Imports), Prompts: m.Prompts, Models: m.Models}
	if s.Prompts == nil {
		s.Prompts = []domain.PromptDecl{}
	}
	names := make([]string, 0, len(m.Agents))
	for n := range m.Agents {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		a := m.Agents[n]
		kind := a.Kind
		if kind == "" {
			kind = domain.DefinitionAgent
		}
		s.Agents = append(s.Agents, AgentSummary{Name: n, Kind: kind, Model: a.Model, Instructions: a.Instructions})
	}
	return s
}

func orStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// pinnedPrompts is every prompt the release declares, resolved the way a
// session of the revision would pin it (the configuration's value
// applied, domain.ChoosePrompt) but reading the store as it is today. What
// cannot be resolved is version 0; Override is the configuration's value
// as a pin records it (the pointer, or "text").
func (u GetRevision) pinnedPrompts(ctx context.Context, app string, m domain.Manifest, values map[string]domain.PromptValue) ([]RevisionPrompt, error) {
	decls := m.PromptDecls()
	out := make([]RevisionPrompt, 0, len(decls))
	for _, d := range decls {
		choice := domain.ChoosePrompt(d, values)
		target := choice.Target
		row := RevisionPrompt{ID: d.ID, Source: d.Source, Ref: d.Ref}
		if choice.Configured {
			row.Override = choice.From
		}
		if choice.Inline {
			out = append(out, row)
			continue
		}
		if target.Source == domain.PromptFromStore {
			ref := target.Ref
			if ref == "" {
				ref = domain.PromptTagLatest
			}
			p, err := u.Catalog.ResolvePrompt(ctx, app, target.ID, ref)
			switch {
			case err == nil:
				row.Version = p.Version
			case domain.HasCode(err, "not_found"):
			default:
				return nil, err
			}
		}
		out = append(out, row)
	}
	return out, nil
}

func (u GetRevision) countSessions(ctx context.Context, app string, number int) (SessionCounts, error) {
	var c SessionCounts
	for _, st := range []domain.SessionStatus{domain.SessionRunning, domain.SessionClosing, domain.SessionClosed, domain.SessionArchived} {
		rows, err := u.Coord.FindSessions(ctx, domain.SessionFilter{App: app, Status: st, Limit: revisionSessionsLimit})
		if err != nil {
			return SessionCounts{}, err
		}
		for _, s := range rows {
			if s.Revision != number {
				continue
			}
			c.Total++
			switch st {
			case domain.SessionClosed:
				c.Closed++
			case domain.SessionArchived:
				c.Archived++
			default:
				c.Running++
			}
		}
	}
	return c, nil
}
