package httpapi

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Prompts (model.md §6 "Prompts"): the store source's versions and tags,
// per app. Reads need admin:read; writes settings:write (or admin:write).

// ListPrompts lists an app's prompts.
type ListPrompts interface {
	Do(ctx context.Context, app string) ([]catalog.PromptSummary, error)
}

// GetPrompt reads one prompt with every version.
type GetPrompt interface {
	Do(ctx context.Context, app, id string) (usecase.PromptDetail, error)
}

// PutPrompt writes a new version (or reuses the latest).
type PutPrompt interface {
	Do(ctx context.Context, cmd usecase.PutPromptCmd) (usecase.PutPromptResult, error)
}

// TagPrompt moves or removes a tag.
type TagPrompt interface {
	Do(ctx context.Context, cmd usecase.TagPromptCmd) (catalog.PromptSummary, error)
}

// PromptUsage counts running sessions by pinned version.
type PromptUsage interface {
	Do(ctx context.Context, app, id string) (map[int]int, error)
}

// promptSummaryJSON is one prompt of a listing, and the answer to a tag
// edit.
type promptSummaryJSON struct {
	ID        string         `json:"id"`
	Latest    int            `json:"latest"`
	Tags      map[string]int `json:"tags"`
	UpdatedAt time.Time      `json:"updated_at"`
}

type promptVersionJSON struct {
	Version   int       `json:"version"`
	Text      string    `json:"text"`
	By        string    `json:"by"`
	CreatedAt time.Time `json:"created_at"`
}

type promptDetailJSON struct {
	promptSummaryJSON
	Versions []promptVersionJSON `json:"versions"`
}

func toPromptSummaryJSON(s catalog.PromptSummary) promptSummaryJSON {
	tags := s.Tags
	if tags == nil {
		tags = map[string]int{}
	}
	return promptSummaryJSON{ID: s.ID, Latest: s.Latest, Tags: tags, UpdatedAt: s.UpdatedAt.UTC()}
}

func promptsUnavailable() error {
	return domain.New("unavailable.prompts", "this node cannot serve prompts")
}

// listPrompts answers GET /v1/admin/apps/{app}/prompts.
func (s *Server) listPrompts(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ListPrompts == nil {
		return promptsUnavailable()
	}
	list, err := s.deps.ListPrompts.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, PromptsView(list))
	return nil
}

// getPrompt answers GET /v1/admin/apps/{app}/prompts/{id}: the summary and
// every version, newest first.
func (s *Server) getPrompt(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.GetPrompt == nil {
		return promptsUnavailable()
	}
	d, err := s.deps.GetPrompt.Do(r.Context(), r.PathValue("app"), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, PromptView(d))
	return nil
}

// putPrompt answers PUT /v1/admin/apps/{app}/prompts/{id} with body
// {"text"}: {"version","reused"}.
func (s *Server) putPrompt(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PutPrompt == nil {
		return promptsUnavailable()
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	res, err := s.deps.PutPrompt.Do(r.Context(), usecase.PutPromptCmd{App: r.PathValue("app"), ID: r.PathValue("id"), Text: body.Text})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, PromptPutView(res))
	return nil
}

// tagPrompt answers PUT /v1/admin/apps/{app}/prompts/{id}/tags/{tag} with
// body {"version"}: the prompt's summary as it now stands.
func (s *Server) tagPrompt(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.TagPrompt == nil {
		return promptsUnavailable()
	}
	var body struct {
		Version *int `json:"version"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if body.Version == nil {
		return domain.Invalid("version is required", domain.FieldDetail("version", "required", "version names the prompt version the tag points at"))
	}
	return s.editPromptTag(w, r, usecase.TagPromptCmd{App: r.PathValue("app"), ID: r.PathValue("id"), Tag: r.PathValue("tag"), Version: *body.Version})
}

// untagPrompt answers DELETE /v1/admin/apps/{app}/prompts/{id}/tags/{tag}.
func (s *Server) untagPrompt(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.TagPrompt == nil {
		return promptsUnavailable()
	}
	return s.editPromptTag(w, r, usecase.TagPromptCmd{App: r.PathValue("app"), ID: r.PathValue("id"), Tag: r.PathValue("tag"), Delete: true})
}

func (s *Server) editPromptTag(w http.ResponseWriter, r *http.Request, cmd usecase.TagPromptCmd) error {
	sum, err := s.deps.TagPrompt.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, PromptSummaryView(sum))
	return nil
}

// promptUsage answers GET /v1/admin/apps/{app}/prompts/{id}/usage:
// {"sessions":{"<version>":count}} over the app's running sessions.
func (s *Server) promptUsage(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.PromptUsage == nil {
		return promptsUnavailable()
	}
	usage, err := s.deps.PromptUsage.Do(r.Context(), r.PathValue("app"), r.PathValue("id"))
	if err != nil {
		return err
	}
	out := struct {
		Sessions map[string]int `json:"sessions"`
	}{Sessions: make(map[string]int, len(usage))}
	for v, n := range usage {
		out.Sessions[strconv.Itoa(v)] = n
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
