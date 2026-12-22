package httpapi

import (
	"net/http"
	"strconv"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// getSettingsJSONSchema answers GET /v1/admin/apps/{app}/settings/schema.json:
// the JSON Schema (draft 2020-12) of an app's configuration, for the editor's
// validation, completion and hover text (docs/2026-10-07-design-drafter.md §3). It is the
// same for every app on a node build, so the app segment only scopes the
// editor's URL; the schema is generated from catalog.SettingsSchema.
func (s *Server) getSettingsJSONSchema(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	body := catalog.SettingsJSONSchema(s.deps.Settings, s.providerNames(r.Context())...)
	w.Header().Set("Content-Type", "application/schema+json")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
	return nil
}

// getConfigurationReference answers GET /v1/admin/reference/configuration:
// every field of the configuration, grouped as the Configuration page grouped
// it. It needs no app.
func (s *Server) getConfigurationReference(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	writeJSON(w, http.StatusOK, usecase.ConfigurationReference{Settings: s.deps.Settings}.Do())
	return nil
}
