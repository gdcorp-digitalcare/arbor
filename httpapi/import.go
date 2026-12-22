package httpapi

import (
	"encoding/json"
	"mime"
	"net/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// maxArchiveBytes bounds an archive file an import reads.
const maxArchiveBytes = 512 << 20

// importOptions is what an import carries besides the file: a fork's body
// without its position (the archive's head is the import's), plus the
// labels it puts over the archive's.
type importOptions struct {
	Replay     bool               `json:"replay"`
	Revision   int                `json:"revision"`
	Label      string             `json:"label"`
	Overlay    domain.Overlay     `json:"overlay"`
	Until      domain.Until       `json:"until"`
	Intercepts []domain.Intercept `json:"intercepts"`
	Seed       *int64             `json:"seed"`
	Scenario   string             `json:"scenario"`
	Labels     map[string]string  `json:"labels"`
}

// importSession is POST /v1/apps/{app}/sessions/import?options=<json>
// (docs/model.md §2.13 "Import"): the body is the archive file
// (Content-Type application/gzip, or the archive's own
// application/vnd.arbor.archive+gzip), the options a JSON object in the
// query, {replay?, revision? | label?, overlay?, until?: {steps},
// intercepts?, seed?, scenario?, labels?}, every field a fork's but the
// labels. 201: the session view with agents (archived id: new id). A live
// import on a node not in development mode answers 403; a file that is no
// archive this node reads 400 req.invalid.archive; the archived pin's build
// absent 404 not_found.build; a revision that no longer runs an imported
// actor 409 conflict.fork_incompatible.
func (s *Server) importSession(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ImportSession == nil {
		return domain.New("unavailable.import", "this node does not import sessions")
	}
	if ct := r.Header.Get("Content-Type"); ct != "" {
		mt, _, err := mime.ParseMediaType(ct)
		if err != nil || mt != "application/gzip" && mt != "application/x-gzip" && mt != domain.ArchiveMime && mt != "application/octet-stream" {
			return domain.Invalid("the body is the archive file", domain.FieldDetail("content_type", "format", "application/gzip (an archive file), not "+ct))
		}
	}
	var o importOptions
	if raw := r.URL.Query().Get("options"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &o); err != nil {
			return domain.Invalid("options is a JSON object", domain.FieldDetail("options", "format.json", err.Error()))
		}
	}
	kind := domain.SessionLive
	if o.Replay {
		kind = domain.SessionReplay
	}
	res, err := s.deps.ImportSession.Do(r.Context(), usecase.ImportSessionCmd{App: r.PathValue("app"), File: http.MaxBytesReader(w, r.Body, maxArchiveBytes),
		Kind: kind, Revision: o.Revision, Label: o.Label, Overlay: o.Overlay, Until: o.Until, Intercepts: o.Intercepts, Seed: o.Seed,
		Scenario: o.Scenario, Labels: o.Labels})
	if err != nil {
		return err
	}
	agents := res.Agents
	if agents == nil {
		agents = map[string]string{}
	}
	writeJSON(w, http.StatusCreated, struct {
		sessionJSON
		Agents map[string]string `json:"agents"`
	}{toSessionJSON(res.Session, true), agents})
	return nil
}
