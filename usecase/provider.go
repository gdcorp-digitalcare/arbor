package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The fleet's model providers (docs/2026-10-08-design-providers.md): records an
// operator puts beside the price sheet and the tunables, which apps' model
// configurations name. Operators read them; settings:write puts, deletes
// and refreshes them (the route table). A reader always sees a provider
// redacted (catalog.Provider.Redacted), and its models with the price
// sheet's price beside the operator's.

// SheetPricer is the fleet's price sheets asked for one model's price,
// dollars per million tokens, by the API that serves it and its id; ok is
// false when no sheet names it. Nil: no sheet names anything.
type SheetPricer func(ctx context.Context, api, model string) (domain.ModelPrice, bool)

// ModelLister lists the model ids a provider's endpoint serves
// (model/providers.Registry.ListModels): an endpoint that cannot list is
// domain.CodeCannotListModels.
type ModelLister func(ctx context.Context, endpoint domain.ModelConfig) ([]string, error)

// ProviderModelView is one of a provider's models as read: the operator's
// curation and, read only, the price sheet's price when the sheet names
// the id (the price that wins; the typed one is the fallback).
type ProviderModelView struct {
	catalog.ProviderModel
	SheetPrice *domain.ModelPrice `json:"sheet_price,omitempty"`
}

// ProviderView is a provider as read: redacted, its models with their
// sheet prices.
type ProviderView struct {
	catalog.Provider
	Models []ProviderModelView `json:"models"`
}

func viewProvider(ctx context.Context, p catalog.Provider, sheet SheetPricer) ProviderView {
	p = p.Redacted()
	return ProviderView{Provider: p, Models: viewModels(ctx, p, p.Models, sheet)}
}

func viewModels(ctx context.Context, p catalog.Provider, models []catalog.ProviderModel, sheet SheetPricer) []ProviderModelView {
	out := make([]ProviderModelView, len(models))
	for i, m := range models {
		out[i] = ProviderModelView{ProviderModel: m}
		if sheet != nil {
			if pr, ok := sheet(ctx, p.API, m.ID); ok {
				out[i].SheetPrice = &pr
			}
		}
	}
	return out
}

// checkRevision is catalog.CheckRevision with the providers the settings
// name checked against the fleet's (catalog.CheckProviders): one that
// does not exist blocks the publish, a model its list lacks warns; and the
// connections the manifest declares against the environment's recipes
// (catalog.CheckConnections): a recipe absent or incomplete blocks, a
// scope it does not list warns. Each store is read only when there is
// something to check. caps is the node's capabilities
// (catalog.RequirementsOf).
func checkRevision(ctx context.Context, store revisionReads, w *domain.SettingsWalk, m domain.Manifest, s domain.AppSettings, prompts []catalog.PromptSummary, caps []string, efforts catalog.EffortsFunc) (catalog.RevisionCheck, error) {
	check := catalog.CheckRevision(w, m, s, prompts, caps)
	check.Warnings = append(check.Warnings, catalog.ReasoningWarnings(m, s, efforts)...)
	blocking, warnings, err := checkProviders(ctx, store, s)
	if err != nil {
		return catalog.RevisionCheck{}, err
	}
	check.Blocking = append(check.Blocking, blocking...)
	check.Warnings = append(check.Warnings, warnings...)
	blocking, warnings, err = checkConnections(ctx, store, m)
	if err != nil {
		return catalog.RevisionCheck{}, err
	}
	check.Blocking = append(check.Blocking, blocking...)
	check.Warnings = append(check.Warnings, warnings...)
	return check, nil
}

// revisionReads is what the revision check reads beside the manifest and
// the settings: the fleet's providers, the environment's recipes.
type revisionReads interface {
	catalog.Providers
	catalog.ConnectionRecipes
}

// checkConnections is catalog.CheckConnections over the environment's
// recipes, read only when m declares a connection.
func checkConnections(ctx context.Context, store catalog.ConnectionRecipes, m domain.Manifest) (blocking, warnings []domain.Detail, err error) {
	if decls, err := m.Connections(); err != nil || len(decls) == 0 {
		return nil, nil, nil
	}
	all, err := store.ListConnectionRecipes(ctx)
	if err != nil {
		return nil, nil, err
	}
	blocking, warnings = catalog.CheckConnections(m, all)
	return blocking, warnings, nil
}

// capabilitiesOf is the node's capabilities as a use case's Capabilities
// dependency gives them; nil when it has none (unknown: none absent).
func capabilitiesOf(f func() []string) []string {
	if f == nil {
		return nil
	}
	return f()
}

// checkProviders is catalog.CheckProviders over the fleet's providers,
// read only when s names one.
func checkProviders(ctx context.Context, store catalog.Providers, s domain.AppSettings) (blocking, warnings []domain.Detail, err error) {
	if len(catalog.ProviderRefs(s)) == 0 {
		return nil, nil, nil
	}
	all, err := store.ListProviders(ctx)
	if err != nil {
		return nil, nil, err
	}
	blocking, warnings = catalog.CheckProviders(s, all)
	return blocking, warnings, nil
}

// ListProviders reads every provider, by name.
type ListProviders struct {
	Store      catalog.Providers
	SheetPrice SheetPricer
}

// Do runs the query.
func (u ListProviders) Do(ctx context.Context) ([]ProviderView, error) {
	all, err := u.Store.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ProviderView, len(all))
	for i, p := range all {
		out[i] = viewProvider(ctx, p, u.SheetPrice)
	}
	return out, nil
}

// Names is the providers' names, by name: what a model config's
// provider may be (the settings' JSON Schema enum).
func (u ListProviders) Names(ctx context.Context) ([]string, error) {
	all, err := u.Store.ListProviders(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(all))
	for i, p := range all {
		out[i] = p.Name
	}
	return out, nil
}

// GetProvider reads one provider (not_found.provider).
type GetProvider struct {
	Store      catalog.Providers
	SheetPrice SheetPricer
}

// Do runs the query.
func (u GetProvider) Do(ctx context.Context, name string) (ProviderView, error) {
	p, err := u.Store.GetProvider(ctx, name)
	if err != nil {
		return ProviderView{}, err
	}
	return viewProvider(ctx, p, u.SheetPrice), nil
}

// ListProviderModels reads a provider's models, only the offered ones when
// offered is set.
type ListProviderModels struct {
	Store      catalog.Providers
	SheetPrice SheetPricer
}

// Do runs the query.
func (u ListProviderModels) Do(ctx context.Context, name string, offered bool) ([]ProviderModelView, error) {
	p, err := u.Store.GetProvider(ctx, name)
	if err != nil {
		return nil, err
	}
	models := p.Models
	if offered {
		models = nil
		for _, m := range p.Models {
			if m.Offered {
				models = append(models, m)
			}
		}
	}
	return viewModels(ctx, p, models, u.SheetPrice), nil
}

// PutProvider creates or replaces a provider by name (the path's; the
// record's own is ignored): its endpoint, note and models (the operator's
// curation per id) as given, an api_key or header value of exactly
// domain.Redacted keeping the stored one; how the last refresh went
// (Listing, ListedAt) is kept, and the time and the author are stamped. It
// is validated against the node's APIs.
type PutProvider struct {
	Store      catalog.Providers
	Clock      domain.Clock
	APIs       func() []string // nil: domain.BuiltinModelAPIs
	SheetPrice SheetPricer
	// EnvRefs is the node's list of the process variables a "${NAME}" may
	// read: a base URL, key or header naming another is refused.
	EnvRefs domain.EnvRefPolicy
	// OnPut runs after a put lands (the node's provider prices reload).
	OnPut func(ctx context.Context)
}

// Do runs the command.
func (u PutProvider) Do(ctx context.Context, name string, p catalog.Provider) (ProviderView, error) {
	if !domain.ValidProviderName(name) {
		return ProviderView{}, domain.Invalid("invalid provider name", domain.FieldDetail("name", "format", "a provider's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
	}
	p.Name = name
	var old *catalog.Provider
	switch stored, err := u.Store.GetProvider(ctx, name); {
	case err == nil:
		old = &stored
		p.Listing, p.ListedAt = stored.Listing, stored.ListedAt
	case domain.HasCode(err, "not_found.provider"):
		p.Listing, p.ListedAt = "", time.Time{} // never refreshed
	default:
		return ProviderView{}, err
	}
	p, err := p.KeepRedacted(old)
	if err != nil {
		return ProviderView{}, err
	}
	if p.Models == nil {
		p.Models = []catalog.ProviderModel{}
	}
	if err := p.Validate(modelAPIs(u.APIs)...); err != nil {
		return ProviderView{}, err
	}
	ds := domain.EnvRefDetails(u.EnvRefs, "base_url", p.BaseURL)
	ds = append(ds, domain.EnvRefDetails(u.EnvRefs, "api_key", p.APIKey)...)
	for _, k := range sortedKeys(p.Headers) {
		ds = append(ds, domain.EnvRefDetails(u.EnvRefs, "headers."+k, p.Headers[k])...)
	}
	if len(ds) > 0 {
		return ProviderView{}, domain.Invalid("a provider names a process variable the node does not list", ds...)
	}
	p.UpdatedAt = u.Clock.Now()
	p.UpdatedBy = domain.IdentityFrom(ctx).Subject
	if err := u.Store.PutProvider(ctx, p); err != nil {
		return ProviderView{}, err
	}
	if u.OnPut != nil {
		u.OnPut(ctx)
	}
	return viewProvider(ctx, p, u.SheetPrice), nil
}

// DeleteProvider removes a provider (not_found.provider when there is
// none). A revision whose settings name it is not touched, and a session
// already pinned what it resolved to; a session created after names a
// provider that does not exist and is refused, as a publish would be.
type DeleteProvider struct {
	Store catalog.Providers
}

// Do runs the command.
func (u DeleteProvider) Do(ctx context.Context, name string) error {
	deleted, err := u.Store.DeleteProvider(ctx, name)
	if err != nil {
		return err
	}
	if !deleted {
		return catalog.ProviderNotFound(name)
	}
	return nil
}

// RefreshProvider lists a provider's models from its endpoint
// (docs/2026-10-08-design-providers.md §1): the operator's curation is kept for ids
// still served, ids gone are dropped, new ones are added un-offered, and
// ListedAt is now. An endpoint that cannot list (a 404 on its models
// route) keeps the ids the operator typed and says so (Listing
// "unavailable"); any other failure changes nothing and is returned.
type RefreshProvider struct {
	Store      catalog.Providers
	Clock      domain.Clock
	List       ModelLister
	SheetPrice SheetPricer
	// OnPut runs after the refreshed provider lands.
	OnPut func(ctx context.Context)
}

// Do runs the command.
func (u RefreshProvider) Do(ctx context.Context, name string) (ProviderView, error) {
	p, err := u.Store.GetProvider(ctx, name)
	if err != nil {
		return ProviderView{}, err
	}
	if u.List == nil {
		return ProviderView{}, domain.New("unavailable.model_list", "this node cannot list a provider's models")
	}
	ids, err := u.List(ctx, p.Endpoint())
	switch {
	case domain.HasCode(err, domain.CodeCannotListModels):
		p.Listing = catalog.ListingUnavailable
	case err != nil:
		return ProviderView{}, err
	default:
		p.Models = catalog.RefreshModels(p.Models, ids)
		p.Listing = ""
		p.ListedAt = u.Clock.Now()
	}
	if err := u.Store.PutProvider(ctx, p); err != nil {
		return ProviderView{}, err
	}
	if u.OnPut != nil {
		u.OnPut(ctx)
	}
	return viewProvider(ctx, p, u.SheetPrice), nil
}
