package arbor

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/console"
	"github.com/loaapp/arbor/usecase"
)

// The console module (docs/2026-10-07-design-drafter.md §4.1) is one of the node's
// standard modules: an app that declares `uses: { console: {} }` gives its
// agents an app's configuration, prompts, revisions, stats and draft, and
// the fleet's model providers, as tools. Here its interfaces are wired to
// the node's use cases (the sources' in console_sources.go), each
// call deciding access as the HTTP edge's route for the same read or write
// does (httpapi's route table: admin:read for the reads, settings:write for
// stage and discard), from the identity on the call with the scopes the
// node's authorizer gives it, and refusing with domain.Identity.Refusal.
// Nothing here publishes.

// consoleNode is what the console module reaches: the App's use cases,
// bound once they are built (the module is registered before them, since
// the draft's review needs the registry).
type consoleNode struct {
	app    *App
	scopes httpapi.Authorizer
	docs   fs.FS // the shipped documentation (Deps.Docs); nil = none
}

// withConsoleModule adds the console module to mods and returns what to
// bind once the use cases exist (nil when a composer registered a module of
// the name).
func withConsoleModule(mods []module.Module, docs fs.FS) ([]module.Module, *consoleNode) {
	for _, m := range mods {
		if m != nil && m.Name() == console.Name {
			return mods, nil
		}
	}
	n := &consoleNode{docs: docs}
	m := console.New(console.Deps{Sheets: consoleSheets{n}, Drafts: consoleDrafts{n}, Prompts: consolePrompts{n}, Revisions: consoleRevisions{n}, Stats: consoleStats{n},
		Sources: consoleSources{n}, Providers: consoleProviders{n}})
	return append(append([]module.Module{}, mods...), m), n
}

// bind gives the module the node's use cases and its authorizer.
func (c *consoleNode) bind(a *App, scopes httpapi.Authorizer) {
	if c != nil {
		c.app, c.scopes = a, scopes
	}
}

// allow is ctx's identity, with the scopes the node's authorizer gives it
// unioned in as the edge does, when it may attempt what scope guards; the
// edge's refusal otherwise. Both sets count: an agent's turn carries the
// scopes the speaker's participant row keeps (what their token carried,
// docs/model.md §4.1), and the audience's row is added to them.
func (c *consoleNode) allow(ctx context.Context, scope string) (context.Context, *App, error) {
	if c.app == nil {
		return nil, nil, domain.New(console.CodeUnavailable, "the console module is not wired to this node")
	}
	id := domain.IdentityFrom(ctx)
	if !id.IsAnonymous() && c.scopes != nil {
		for _, s := range c.scopes.Scopes(id) {
			if !slices.Contains(id.Scopes, s) {
				id.Scopes = append(slices.Clone(id.Scopes), s)
			}
		}
	}
	if !httpapi.ScopeAllowed(id, scope) {
		return nil, nil, id.Refusal(false, fmt.Sprintf("scope %q required", scope))
	}
	return domain.WithIdentity(ctx, id), c.app, nil
}

func wire(v any) (json.RawMessage, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, domain.Internal("encode the result", err)
	}
	return raw, nil
}

// ---- the sheet and the reference ----------------------------------------------------

// consoleSheets reads the capability sheet and the configuration reference
// as Markdown, which is the form an agent on the module is given.
type consoleSheets struct{ c *consoleNode }

func (s consoleSheets) Sheet(ctx context.Context, app string, release string) (string, error) {
	if _, _, err := s.c.allow(ctx, domain.ScopeAdminRead); err != nil {
		return "", err
	}
	sheet, err := s.c.app.CapabilitySheet.Do(ctx, usecase.SheetQuery{App: app, Release: release, Draft: true})
	if err != nil {
		return "", err
	}
	return usecase.SheetMarkdown(sheet), nil
}

func (s consoleSheets) Reference(ctx context.Context, section string) (string, error) {
	if _, _, err := s.c.allow(ctx, domain.ScopeAdminRead); err != nil {
		return "", err
	}
	doc := usecase.ConfigurationReference{Settings: s.c.app.Settings}.Do()
	var b strings.Builder
	found := section == ""
	for _, g := range doc.Groups {
		for _, sec := range g.Sections {
			if section != "" && sec.Key != section {
				continue
			}
			found = true
			fmt.Fprintf(&b, "## %s (%s)\n\n%s\n\n", sec.Title, g.Title, sec.Sentence)
			for _, f := range sec.Fields {
				fmt.Fprintf(&b, "- `%s` (%s", f.Path, f.Type)
				if f.Required {
					b.WriteString(", required")
				}
				if f.Secret {
					b.WriteString(", a credential: write ${NAME} or secret:<ref>, never a literal")
				}
				b.WriteString("): ")
				b.WriteString(f.Description)
				if len(f.Enum) > 0 {
					fmt.Fprintf(&b, " One of: %s.", strings.Join(f.Enum, ", "))
				}
				if f.Default != "" {
					fmt.Fprintf(&b, " Default: %s.", f.Default)
				}
				if f.Example != "" {
					fmt.Fprintf(&b, " Example: %s", f.Example)
				}
				b.WriteString("\n")
			}
			b.WriteString("\n")
		}
	}
	if !found {
		return "", domain.NotFound("reference section", section)
	}
	return b.String(), nil
}

// ---- the configuration and the draft ------------------------------------------------

type consoleDrafts struct{ c *consoleNode }

// live is the app's configuration, redacted; an app with none is empty.
func live(ctx context.Context, a *App, app string) (domain.AppSettings, error) {
	s, err := a.GetAppSettings.Do(ctx, app)
	if domain.HasCode(err, "not_found") {
		return domain.AppSettings{App: app}, nil
	}
	return s, err
}

func (d consoleDrafts) Live(ctx context.Context, app string) (json.RawMessage, error) {
	ctx, a, err := d.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	s, err := live(ctx, a, app)
	if err != nil {
		return nil, err
	}
	return wire(s)
}

func (d consoleDrafts) Draft(ctx context.Context, app string) (json.RawMessage, bool, error) {
	ctx, a, err := d.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, false, err
	}
	stored, err := a.GetDraft.Do(ctx, app)
	if err == nil {
		raw, err := wire(httpapi.DraftWire(stored))
		return raw, true, err
	}
	if !domain.HasCode(err, "not_found") {
		return nil, false, err
	}
	// none: the draft a stage starts, on the live configuration and the newest revision
	s, err := live(ctx, a, app)
	if err != nil {
		return nil, false, err
	}
	revs, err := a.ListRevisions.Do(ctx, app)
	if err != nil {
		return nil, false, err
	}
	newest := 0
	if len(revs) > 0 {
		newest = revs[0].Number
	}
	raw, err := wire(httpapi.DraftWire(catalog.Draft{App: app, BaseSettings: s.Version, BaseRevision: newest, Settings: s}))
	return raw, false, err
}

func (d consoleDrafts) Stage(ctx context.Context, app string, draft json.RawMessage) (json.RawMessage, error) {
	ctx, a, err := d.c.allow(ctx, domain.ScopeSettingsWrite)
	if err != nil {
		return nil, err
	}
	cmd, err := httpapi.StageDraftCmdOf(app, draft)
	if err != nil {
		return nil, err
	}
	stored, err := a.StageDraft.Do(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return wire(httpapi.DraftWire(stored))
}

func (d consoleDrafts) Review(ctx context.Context, app string) (json.RawMessage, error) {
	ctx, a, err := d.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	r, err := a.ReviewDraft.Do(ctx, app)
	if domain.HasCode(err, "not_found.draft") {
		// nothing staged: nothing changes and nothing blocks
		return wire(httpapi.DraftReviewWire(usecase.DraftReview{App: app}))
	}
	if err != nil {
		return nil, err
	}
	return wire(httpapi.DraftReviewWire(r))
}

func (d consoleDrafts) Discard(ctx context.Context, app string) error {
	ctx, a, err := d.c.allow(ctx, domain.ScopeSettingsWrite)
	if err != nil {
		return err
	}
	_, err = a.DiscardDraft.Do(ctx, app)
	return err
}

// ---- prompts ------------------------------------------------------------------------

type consolePrompts struct{ c *consoleNode }

func versionName(v int) string { return "v" + strconv.Itoa(v) }

func tagNames(tags map[string]int) map[string]string {
	out := make(map[string]string, len(tags))
	for t, v := range tags {
		out[t] = versionName(v)
	}
	return out
}

func (p consolePrompts) List(ctx context.Context, app string) (json.RawMessage, error) {
	ctx, a, err := p.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	list, err := a.ListPrompts.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	type row struct {
		ID        string            `json:"id"`
		Latest    string            `json:"latest"`
		Tags      map[string]string `json:"tags"`
		UpdatedAt time.Time         `json:"updated_at"`
	}
	out := struct {
		Prompts []row `json:"prompts"`
	}{Prompts: []row{}}
	for _, s := range list {
		out.Prompts = append(out.Prompts, row{ID: s.ID, Latest: versionName(s.Latest), Tags: tagNames(s.Tags), UpdatedAt: s.UpdatedAt.UTC()})
	}
	return wire(out)
}

func (p consolePrompts) Read(ctx context.Context, app, id, ref string) (json.RawMessage, error) {
	ctx, a, err := p.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	if !domain.ValidPromptRef(ref) {
		return nil, domain.Invalid("ref is \"latest\", \"v<N>\" or a tag", domain.FieldDetail("ref", "format", ref))
	}
	d, err := a.GetPrompt.Do(ctx, app, id)
	if err != nil {
		return nil, err
	}
	want := d.Latest
	if n, ok := domain.PromptRefVersion(ref); ok {
		want = n
	} else if ref != "" && ref != "latest" {
		n, ok := d.Tags[ref]
		if !ok {
			return nil, domain.New(catalog.CodePromptTagNotFound, fmt.Sprintf("prompt %s has no tag %q", id, ref)).WithRetryable(false)
		}
		want = n
	}
	for _, v := range d.Versions {
		if v.Version == want {
			return wire(struct {
				ID      string            `json:"id"`
				Version string            `json:"version"`
				Text    string            `json:"text"`
				Tags    map[string]string `json:"tags"`
			}{id, versionName(v.Version), v.Text, tagNames(d.Tags)})
		}
	}
	return nil, catalog.PromptNotFound(app, id, ref)
}

// ---- revisions ----------------------------------------------------------------------

type consoleRevisions struct{ c *consoleNode }

func (r consoleRevisions) List(ctx context.Context, app string) (json.RawMessage, error) {
	ctx, a, err := r.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	rows, err := a.ListRevisions.Do(ctx, app)
	if err != nil {
		return nil, err
	}
	type row struct {
		Number          int       `json:"number"`
		Release         string    `json:"release"`
		SettingsVersion int       `json:"settings_version"`
		Labels          []string  `json:"labels"`
		Note            string    `json:"note"`
		PublishedAt     time.Time `json:"published_at"`
	}
	out := struct {
		Revisions []row `json:"revisions"`
	}{Revisions: []row{}}
	for _, rev := range rows {
		labels := make([]string, 0, len(rev.Labels))
		for _, l := range rev.Labels {
			labels = append(labels, l.Label)
		}
		out.Revisions = append(out.Revisions, row{Number: rev.Number, Release: rev.ReleaseVersion, SettingsVersion: rev.SettingsVersion,
			Labels: labels, Note: rev.Note, PublishedAt: rev.CreatedAt.UTC()})
	}
	return wire(out)
}

func (r consoleRevisions) Read(ctx context.Context, app string, number int) (json.RawMessage, error) {
	ctx, a, err := r.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	v, err := a.GetRevision.Do(ctx, app, number)
	if err != nil {
		return nil, err
	}
	return wire(httpapi.RevisionViewWire(v))
}

// ---- stats --------------------------------------------------------------------------

type consoleStats struct{ c *consoleNode }

func (s consoleStats) Stats(ctx context.Context, app, by, window string) (json.RawMessage, error) {
	ctx, a, err := s.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	res, err := a.AppStats.Do(ctx, usecase.StatsQuery{App: app, By: by, Window: window})
	if err != nil {
		return nil, err
	}
	return wire(httpapi.StatsWire(res))
}

// ---- the fleet's model providers ----------------------------------------------------

// consoleProviders reads the fleet's providers (docs/2026-10-08-design-providers.md
// §4) as the providers' read routes do (admin:read): names, APIs, notes and
// counts, never an endpoint or a credential; a provider's models with one
// price each, the price sheet's when it names the id, else the typed one.
type consoleProviders struct{ c *consoleNode }

func (p consoleProviders) Providers(ctx context.Context) (json.RawMessage, error) {
	ctx, a, err := p.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	all, err := a.ListProviders.Do(ctx)
	if err != nil {
		return nil, err
	}
	type row struct {
		Name          string `json:"name"`
		API           string `json:"api"`
		Note          string `json:"note"`
		Listing       string `json:"listing"`
		ModelsOffered int    `json:"models_offered"`
		ModelsListed  int    `json:"models_listed"`
	}
	out := struct {
		Providers []row `json:"providers"`
	}{Providers: []row{}}
	for _, v := range all {
		offered := 0
		for _, m := range v.Models {
			if m.Offered {
				offered++
			}
		}
		out.Providers = append(out.Providers, row{Name: v.Name, API: v.API, Note: v.Note, Listing: v.Listing, ModelsOffered: offered, ModelsListed: len(v.Models)})
	}
	return wire(out)
}

func (p consoleProviders) Models(ctx context.Context, provider string, all bool) (json.RawMessage, error) {
	ctx, a, err := p.c.allow(ctx, domain.ScopeAdminRead)
	if err != nil {
		return nil, err
	}
	models, err := a.ListProviderModels.Do(ctx, provider, !all)
	if err != nil {
		return nil, err
	}
	type price struct {
		Input  *float64 `json:"input"`
		Output *float64 `json:"output"`
	}
	type row struct {
		ID        string `json:"id"`
		Offered   bool   `json:"offered"`
		Price     *price `json:"price"`
		Note      string `json:"note"`
		Reasoning string `json:"reasoning"`
	}
	out := struct {
		Models []row `json:"models"`
	}{Models: []row{}}
	for _, m := range models {
		r := row{ID: m.ID, Offered: m.Offered, Note: m.Note, Reasoning: m.Reasoning}
		if pr := m.SheetPrice; pr != nil {
			r.Price = &price{Input: pr.Input, Output: pr.Output}
		} else if pr := m.Price; pr != nil {
			r.Price = &price{Input: pr.Input, Output: pr.Output}
		}
		out.Models = append(out.Models, r)
	}
	return wire(out)
}
