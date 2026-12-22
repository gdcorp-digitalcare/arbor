package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Provider is one of the fleet's model endpoints (docs/2026-10-08-design-providers.md
// §1): a vendor's API or an AI gateway in front of one, put by an operator
// beside the price sheet and the tunables, named by apps' model
// configurations (domain.ModelConfig.Provider). It is fleet configuration:
// every node reads it, and a session pins what it resolved to, so a
// provider changed or deleted later never touches a running session.
//
// The JSON form is both the wire's and the stored body's.
type Provider struct {
	Name string `json:"name"` // domain.ValidProviderName: "cf", "anthropic", "local"
	API  string `json:"api"`  // responses | chat | anthropic, or another API registered on the node
	// BaseURL may be a "${VAR}" reference, as a settings base_url may; ""
	// is the API's home (domain.ModelAPIHome), which chat has none of.
	BaseURL string `json:"base_url,omitempty"`
	// APIKey and the Headers' values are literals or references ("${NAME}",
	// "secret:<ref>"); a reader sees a literal as domain.Redacted
	// (Redacted), and a put of domain.Redacted keeps the stored value
	// (KeepRedacted).
	APIKey  string            `json:"api_key,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Note    string            `json:"note,omitempty"`
	// Models is what the provider serves as last listed, with the
	// operator's curation (RefreshModels); ordered by id.
	Models []ProviderModel `json:"models"`
	// Listing is how the last refresh went: "" when it listed (or none
	// ran), ListingUnavailable when the endpoint cannot list (a 404 on its
	// models route): the ids are then the operator's own.
	Listing   string    `json:"listing,omitempty"`
	ListedAt  time.Time `json:"listed_at,omitzero"` // when Models was last refreshed from the endpoint
	UpdatedAt time.Time `json:"updated_at,omitzero"`
	UpdatedBy string    `json:"updated_by,omitempty"`
}

// ListingUnavailable is a provider whose endpoint cannot list its models.
const ListingUnavailable = "unavailable"

// ProviderModel is one model a provider serves, with the operator's
// curation.
type ProviderModel struct {
	ID string `json:"id"` // the model id the endpoint takes
	// Offered is the operator's curation: shown to apps and the console module's agents.
	// Off by default, since an endpoint may list hundreds.
	Offered bool `json:"offered"`
	// Price is what the operator typed for the model: the fallback behind
	// the price sheet, which prices the id first when it names it.
	Price     *domain.ModelPrice `json:"price,omitempty"`
	Note      string             `json:"note,omitempty"`      // "cheap, fast", "the one for the supervisor"
	Reasoning string             `json:"reasoning,omitempty"` // the default reasoning level an app gets for this model ("" = the provider's own)
	// ContextWindow is the model's context window in tokens, as the
	// operator states it (0: unknown): a configuration naming the model
	// takes it unless it states its own (Resolve).
	ContextWindow int `json:"context_window,omitempty"`
	// Options are the operator's request options for the model, keyed by API
	// as ModelConfig.Options is: a configuration naming the model takes them
	// below its own, key by key (Resolve).
	Options map[string]map[string]json.RawMessage `json:"options,omitempty"`
}

// Providers are the fleet's provider records, by name. PutProvider
// creates or replaces one, stored as given (validating is the caller's:
// Provider.Validate). GetProvider is not_found.provider. ListProviders is
// every provider ordered by name (an empty list when there are none).
// DeleteProvider reports whether there was one.
type Providers interface {
	PutProvider(ctx context.Context, p Provider) error
	GetProvider(ctx context.Context, name string) (Provider, error)
	ListProviders(ctx context.Context) ([]Provider, error)
	DeleteProvider(ctx context.Context, name string) (bool, error)
}

// ProviderNotFound is a provider by name that does not exist.
func ProviderNotFound(name string) error { return domain.NotFound("provider", name) }

// Validate checks a provider before it is put: its name, an API the node
// serves (apis; none given: domain.BuiltinModelAPIs), a base URL when the
// API has no home, and its models (an id each, once; a whole price; a
// reasoning level).
func (p Provider) Validate(apis ...string) error {
	if len(apis) == 0 {
		apis = domain.BuiltinModelAPIs()
	}
	var ds []domain.Detail
	if !domain.ValidProviderName(p.Name) {
		ds = append(ds, domain.FieldDetail("name", "format", "a provider's name: a lower-case letter, then up to 31 of a-z, 0-9, '_' or '-'"))
	}
	switch {
	case p.API == "":
		ds = append(ds, domain.FieldDetail("api", "required", "a provider names the API it speaks: "+strings.Join(slices.Sorted(slices.Values(apis)), ", ")))
	case !slices.Contains(apis, p.API):
		ds = append(ds, domain.FieldDetail("api", "enum", "api must be one of: "+strings.Join(slices.Sorted(slices.Values(apis)), ", ")))
	case strings.TrimSpace(p.BaseURL) == "" && domain.ModelAPIHome(p.API) == "":
		ds = append(ds, domain.FieldDetail("base_url", "required", "the "+p.API+" API has no home: name the endpoint"))
	}
	for _, k := range sortedKeys(p.Headers) {
		if strings.TrimSpace(k) == "" {
			ds = append(ds, domain.FieldDetail("headers", "format", "a header has a name"))
		}
	}
	// a value may name the calling app ({app}) or its partition, nothing else
	ds = append(ds, domain.HeaderPlaceholderDetails("", p.Headers)...)
	// a credential source is an app's (credential.<name> of its environment
	// document): a provider is the fleet's, with no app to ask for one
	for _, k := range sortedKeys(p.Headers) {
		if domain.HasCredentialRef(p.Headers[k]) {
			ds = append(ds, domain.FieldDetail("headers."+k, "credential_place", "a provider's header takes no ${credential:<name>}: a credential source is an app's, written in its model header"))
		}
	}
	for field, v := range map[string]string{"api_key": p.APIKey, "base_url": p.BaseURL} {
		if domain.HasCredentialRef(v) {
			ds = append(ds, domain.CredentialPlaceDetail(field))
		}
	}
	seen := map[string]bool{}
	for i, m := range p.Models {
		at := fmt.Sprintf("models[%d]", i)
		switch {
		case strings.TrimSpace(m.ID) == "":
			ds = append(ds, domain.FieldDetail(at+".id", "required", "a model has the id the endpoint takes"))
		case seen[m.ID]:
			ds = append(ds, domain.FieldDetail(at+".id", "duplicate", fmt.Sprintf("model %q is listed twice", m.ID)))
		}
		seen[m.ID] = true
		if err := (domain.ModelConfig{Reasoning: m.Reasoning, Price: m.Price, ContextWindow: m.ContextWindow, Options: m.Options}).Validate(at, apis...); err != nil {
			ds = append(ds, domain.As(err).Details...)
		}
	}
	if len(ds) > 0 {
		return domain.Invalid("invalid provider", ds...)
	}
	return nil
}

// Model is the provider's model by id.
func (p Provider) Model(id string) (ProviderModel, bool) {
	for _, m := range p.Models {
		if m.ID == id {
			return m, true
		}
	}
	return ProviderModel{}, false
}

// Endpoint is the provider as a model config: its name, API, base URL and
// credentials, the base a configuration that names it starts from.
func (p Provider) Endpoint() domain.ModelConfig {
	return domain.ModelConfig{Provider: p.Name, API: p.API, BaseURL: p.BaseURL, APIKey: p.APIKey, Headers: maps.Clone(p.Headers)}
}

// Pin is p as a session's plan pins what it read (domain.PinnedProvider):
// its endpoint and each listed model's defaults.
func (p Provider) Pin() domain.PinnedProvider {
	pin := domain.PinnedProvider{Endpoint: p.Endpoint()}
	for _, m := range p.Models {
		pin.Models = append(pin.Models, domain.PinnedProviderModel{ID: m.ID, Reasoning: m.Reasoning, ContextWindow: m.ContextWindow, Options: domain.MergeModelOptions(nil, m.Options)})
	}
	return pin
}

// ProviderOfPin is the provider a plan pinned (Pin), as Resolve reads it.
func ProviderOfPin(name string, pin domain.PinnedProvider) Provider {
	e := pin.Endpoint
	p := Provider{Name: name, API: e.API, BaseURL: e.BaseURL, APIKey: e.APIKey, Headers: maps.Clone(e.Headers)}
	for _, m := range pin.Models {
		p.Models = append(p.Models, ProviderModel{ID: m.ID, Reasoning: m.Reasoning, ContextWindow: m.ContextWindow, Options: domain.MergeModelOptions(nil, m.Options)})
	}
	return p
}

// Resolve is a configuration that names p as the whole configuration
// (docs/2026-10-08-design-providers.md §2): p's endpoint first, the model's default
// reasoning when the layer names the model and sets none, then the layer's
// own fields on top (domain.ModelConfig.Merge: an override that moves the
// endpoint to another origin takes none of p's credentials). The name rides
// on in the result.
func (p Provider) Resolve(layer domain.ModelConfig) domain.ModelConfig {
	base := p.Endpoint()
	if m, ok := p.Model(layer.Model); ok && layer.Model != "" {
		if layer.Reasoning == "" {
			base.Reasoning = m.Reasoning
		}
		if layer.ContextWindow == 0 {
			base.ContextWindow = m.ContextWindow
		}
		base.Options = domain.MergeModelOptions(nil, m.Options) // below the layer's: Merge lets its keys win
	}
	layer.Provider = ""
	out := base.Merge(layer)
	out.Provider = p.Name
	return out
}

// Redacted is p as a reader sees it: the settings' rule
// (domain.RedactModelConfig) for its header values, and a literal api_key
// shown as domain.Redacted rather than cleared, so a round trip keeps it
// (KeepRedacted). A reference is shown as written.
func (p Provider) Redacted() Provider {
	shown := domain.RedactModelConfig(p.Endpoint())
	if p.APIKey != "" && shown.APIKey == "" {
		shown.APIKey = domain.Redacted
	}
	p.APIKey, p.Headers = shown.APIKey, shown.Headers
	p.Models = slices.Clone(p.Models)
	return p
}

// KeepRedacted is a put's round trip of Redacted: an api_key or header
// value of exactly domain.Redacted keeps the value stored (old; nil when
// there is none, and then it is req.invalid, by field).
func (p Provider) KeepRedacted(old *Provider) (Provider, error) {
	cfg := p.Endpoint()
	var oldCfg *domain.ModelConfig
	if old != nil {
		o := old.Endpoint()
		oldCfg = &o
	}
	ds := domain.ResolveRedactedModelConfig(&cfg, oldCfg, "")
	for i := range ds {
		ds[i].Field = strings.TrimPrefix(ds[i].Field, ".")
	}
	if len(ds) > 0 {
		return p, domain.Invalid("a provider keeps a redacted value only where one is already stored", ds...)
	}
	p.APIKey, p.Headers = cfg.APIKey, cfg.Headers
	return p, nil
}

// RefreshModels is the provider's models after the endpoint listed
// listed: the operator's curation kept for ids still served, ids gone
// dropped, new ids added un-offered; ordered by id, each once.
func RefreshModels(have []ProviderModel, listed []string) []ProviderModel {
	byID := make(map[string]ProviderModel, len(have))
	for _, m := range have {
		byID[m.ID] = m
	}
	ids := slices.Compact(slices.Sorted(slices.Values(listed)))
	out := make([]ProviderModel, 0, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			continue
		}
		if m, ok := byID[id]; ok {
			out = append(out, m)
			continue
		}
		out = append(out, ProviderModel{ID: id})
	}
	return out
}

// ProviderRef is one place settings name a provider: the model config's
// field ("app.model", "model.fast", "actor.front.model",
// "model.fast.fallbacks[0]"), the provider's name and the model id it
// asks for.
type ProviderRef struct {
	Field    string
	Provider string
	Model    string
}

// ProviderRefs is every place s names a provider, ordered by field.
func ProviderRefs(s domain.AppSettings) []ProviderRef {
	var out []ProviderRef
	walkModelConfigs(cloneModelConfigs(s), func(field string, c *domain.ModelConfig) {
		if c.Provider != "" {
			out = append(out, ProviderRef{Field: field, Provider: c.Provider, Model: c.Model})
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

// CheckProviders is the publish-time check of the providers s names
// against the fleet's (docs/2026-10-08-design-providers.md §2): one that does not
// exist blocks (<field>.provider "not_found"); a model the provider's list
// lacks warns (<field>.model "not_listed"), never blocks, since the list
// may be stale.
func CheckProviders(s domain.AppSettings, providers []Provider) (blocking, warnings []domain.Detail) {
	byName := make(map[string]Provider, len(providers))
	for _, p := range providers {
		byName[p.Name] = p
	}
	for _, r := range ProviderRefs(s) {
		p, ok := byName[r.Provider]
		if !ok {
			blocking = append(blocking, providerMissing(r))
			continue
		}
		if r.Model != "" && len(p.Models) > 0 {
			if _, listed := p.Model(r.Model); !listed {
				warnings = append(warnings, domain.FieldDetail(r.Field+".model", "not_listed",
					fmt.Sprintf("model %q is not in provider %q's list (the list may be stale: refresh it)", r.Model, r.Provider)))
			}
		}
	}
	return blocking, warnings
}

func providerMissing(r ProviderRef) domain.Detail {
	return domain.FieldDetail(r.Field+".provider", "not_found", fmt.Sprintf("provider %q does not exist", r.Provider))
}

// ResolveProviders is s with every model config that names a provider
// resolved against it (Provider.Resolve), fallbacks included; s itself is
// not changed. A provider byName lacks is req.invalid.settings, one
// detail per place (<field>.provider "not_found"), the same refusal a
// publish makes.
func ResolveProviders(s domain.AppSettings, byName map[string]Provider) (domain.AppSettings, error) {
	s = cloneModelConfigs(s)
	var missing []domain.Detail
	resolve := func(field string, c *domain.ModelConfig) {
		if c.Provider == "" {
			return
		}
		p, ok := byName[c.Provider]
		if !ok {
			missing = append(missing, providerMissing(ProviderRef{Field: field, Provider: c.Provider}))
			return
		}
		*c = p.Resolve(*c)
	}
	walkModelConfigs(s, resolve)
	if len(missing) > 0 {
		sort.Slice(missing, func(i, j int) bool { return missing[i].Field < missing[j].Field })
		return s, domain.New(domain.CodeInvalidSettings, "the app settings name a provider the fleet does not have; put the provider, or name another").
			WithDetails(missing...).WithRetryable(false)
	}
	return s, nil
}

// walkModelConfigs calls f on every model config of s, fallbacks before
// the config that holds them, by pointer into s.
func walkModelConfigs(s domain.AppSettings, f func(field string, c *domain.ModelConfig)) {
	one := func(field string, c *domain.ModelConfig) {
		for i := range c.Fallbacks {
			f(fmt.Sprintf("%s.fallbacks[%d]", field, i), &c.Fallbacks[i])
		}
		f(field, c)
	}
	if s.Model != nil {
		one("app.model", s.Model)
	}
	for _, role := range sortedKeys(s.Models) {
		c := s.Models[role]
		one("model."+role, &c)
		s.Models[role] = c
	}
	for _, name := range sortedKeys(s.Actors) {
		if t := s.Actors[name]; t.Model != nil {
			one("actor."+name+".model", t.Model)
		}
	}
}

// cloneModelConfigs is s with its model configs copied, so a walk may
// change them without touching the settings the caller holds.
func cloneModelConfigs(s domain.AppSettings) domain.AppSettings {
	clone := func(c domain.ModelConfig) domain.ModelConfig {
		c.Fallbacks = slices.Clone(c.Fallbacks)
		c.Headers = maps.Clone(c.Headers)
		return c
	}
	if s.Model != nil {
		m := clone(*s.Model)
		s.Model = &m
	}
	if s.Models != nil {
		models := make(map[string]domain.ModelConfig, len(s.Models))
		for k, c := range s.Models {
			models[k] = clone(c)
		}
		s.Models = models
	}
	if s.Actors != nil {
		agents := make(map[string]domain.ActorTuning, len(s.Actors))
		for k, t := range s.Actors {
			if t.Model != nil {
				m := clone(*t.Model)
				t.Model = &m
			}
			agents[k] = t
		}
		s.Actors = agents
	}
	return s
}
