package httpapi

import (
	"net/http"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// getSettingsSchema answers GET /v1/admin/settings/schema: the field tree
// catalog.SettingsSchema describes (the components' sections composed in), so the settings editor can build
// controls instead of asking the operator to free-type JSON. The schema is
// the same for every app and every node build running this version, so
// there is nothing to look up — it is pure reflection of the Go types.
func (s *Server) getSettingsSchema(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	writeJSON(w, http.StatusOK, struct {
		Fields []catalog.SchemaField `json:"fields"`
	}{catalog.SettingsSchema(s.deps.Settings)})
	return nil
}
