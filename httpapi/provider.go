package httpapi

import (
	"context"
	"net/http"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The fleet's model providers (docs/2026-10-08-design-providers.md §5, the wire):
//
//	GET    /v1/admin/providers                       → {providers: [Provider]}
//	GET    /v1/admin/providers/{name}                → Provider
//	PUT    /v1/admin/providers/{name}                → Provider (the stored one)
//	DELETE /v1/admin/providers/{name}                → 204
//	POST   /v1/admin/providers/{name}/refresh        → Provider, with its models
//	GET    /v1/admin/providers/{name}/models?offered=1 → {models: [ProviderModel]}
//
// A provider is read redacted (api_key and header values as "[redacted]",
// references as written); a put of "[redacted]" keeps the stored value. A
// model carries price (what the operator typed) and, read only,
// sheet_price (the price sheet's, when it names the id).

// Providers is the providers' use cases; nil answers 503.
type Providers struct {
	List interface {
		Do(ctx context.Context) ([]usecase.ProviderView, error)
		Names(ctx context.Context) ([]string, error)
	}
	Get interface {
		Do(ctx context.Context, name string) (usecase.ProviderView, error)
	}
	Models interface {
		Do(ctx context.Context, name string, offered bool) ([]usecase.ProviderModelView, error)
	}
	Put interface {
		Do(ctx context.Context, name string, p catalog.Provider) (usecase.ProviderView, error)
	}
	Delete interface {
		Do(ctx context.Context, name string) error
	}
	Refresh interface {
		Do(ctx context.Context, name string) (usecase.ProviderView, error)
	}
}

func (s *Server) providers() (*Providers, error) {
	if s.deps.Providers == nil {
		return nil, domain.New("unavailable.providers", "this node has no provider store")
	}
	return s.deps.Providers, nil
}

func (s *Server) listProviders(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	p, err := s.providers()
	if err != nil {
		return err
	}
	all, err := p.List.Do(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Providers []usecase.ProviderView `json:"providers"`
	}{all})
	return nil
}

func (s *Server) getProvider(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	p, err := s.providers()
	if err != nil {
		return err
	}
	got, err := p.Get.Do(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) listProviderModels(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	p, err := s.providers()
	if err != nil {
		return err
	}
	offered := false
	switch v := r.URL.Query().Get("offered"); v {
	case "", "0", "false":
	case "1", "true":
		offered = true
	default:
		return domain.Invalid("offered is 1 or 0", domain.FieldDetail("offered", "enum", "offered is 1 (only the offered models) or 0"))
	}
	models, err := p.Models.Do(r.Context(), r.PathValue("name"), offered)
	if err != nil {
		return err
	}
	if models == nil {
		models = []usecase.ProviderModelView{}
	}
	writeJSON(w, http.StatusOK, struct {
		Models []usecase.ProviderModelView `json:"models"`
	}{models})
	return nil
}

func (s *Server) putProvider(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	p, err := s.providers()
	if err != nil {
		return err
	}
	var body catalog.Provider
	if err := decodeJSONRoundTrip(w, r, &body, false); err != nil {
		return err
	}
	got, err := p.Put.Do(r.Context(), r.PathValue("name"), body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	p, err := s.providers()
	if err != nil {
		return err
	}
	if err := p.Delete.Do(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Server) refreshProvider(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	p, err := s.providers()
	if err != nil {
		return err
	}
	got, err := p.Refresh.Do(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

// providerNames is the fleet's provider names for the settings' JSON
// Schema (its provider enum); none when the node has no provider store or
// it cannot be read, so the schema still answers.
func (s *Server) providerNames(ctx context.Context) []string {
	if s.deps.Providers == nil || s.deps.Providers.List == nil {
		return nil
	}
	names, err := s.deps.Providers.List.Names(ctx)
	if err != nil {
		return nil
	}
	return names
}
