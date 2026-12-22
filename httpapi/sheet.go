package httpapi

import (
	"context"
	"io"
	"net/http"
	"strconv"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// CapabilitySheet answers the capability sheet (usecase.CapabilitySheet).
type CapabilitySheet interface {
	Do(ctx context.Context, q usecase.SheetQuery) (usecase.Sheet, error)
}

// ---- wire shapes of the sheet (snake_case; docs/2026-10-07-design-drafter.md §2) -------

type sheetJSON struct {
	App      string             `json:"app"`
	Release  string             `json:"release"`  // "": the newest build of an app with no release yet
	Revision *int               `json:"revision"` // null: the sheet reads the draft, or the app has no revision
	Sections []sheetSectionJSON `json:"sections"`
	Markdown string             `json:"markdown"`
}

type sheetSectionJSON struct {
	Key   string         `json:"key"`
	Title string         `json:"title"`
	Text  string         `json:"text"`
	Rows  []sheetRowJSON `json:"rows"`
}

type sheetRowJSON struct {
	Label string            `json:"label"`
	Text  string            `json:"text"`
	OK    *bool             `json:"ok"`
	Cells map[string]string `json:"cells"`
}

func toSheetJSON(s usecase.Sheet) sheetJSON {
	out := sheetJSON{App: s.App, Release: s.Release, Sections: make([]sheetSectionJSON, 0, len(s.Sections)), Markdown: s.Markdown}
	if s.Revision > 0 {
		r := s.Revision
		out.Revision = &r
	}
	for _, sec := range s.Sections {
		j := sheetSectionJSON{Key: sec.Key, Title: sec.Title, Text: sec.Text, Rows: make([]sheetRowJSON, 0, len(sec.Rows))}
		for _, r := range sec.Rows {
			row := sheetRowJSON{Label: r.Label, Text: r.Text, OK: r.OK}
			if len(r.Cells) > 0 {
				row.Cells = r.Cells
			}
			j.Rows = append(j.Rows, row)
		}
		out.Sections = append(out.Sections, j)
	}
	return out
}

// sheetQuery reads ?release=<version> and ?draft=1|true|0|false.
func sheetQuery(r *http.Request) (usecase.SheetQuery, error) {
	q := usecase.SheetQuery{App: r.PathValue("app")}
	if raw := r.URL.Query().Get("release"); raw != "" {
		if !domain.IsValidVersion(raw) {
			return q, domain.Invalid("a release is a semver version (1.2.0)", domain.FieldDetail("release", "format.semver", raw))
		}
		q.Release = raw
	}
	if raw := r.URL.Query().Get("draft"); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return q, domain.Invalid("draft is 1 or 0", domain.FieldDetail("draft", "format", raw))
		}
		q.Draft = b
	}
	return q, nil
}

func (s *Server) readSheet(r *http.Request) (usecase.Sheet, error) {
	if s.deps.CapabilitySheet == nil {
		return usecase.Sheet{}, domain.New("unavailable.sheet", "this node serves no capability sheet")
	}
	q, err := sheetQuery(r)
	if err != nil {
		return usecase.Sheet{}, err
	}
	sheet, err := s.deps.CapabilitySheet.Do(r.Context(), q)
	if err != nil {
		return usecase.Sheet{}, err
	}
	trace.SpanFromContext(r.Context()).SetAttributes(telemetry.Facets{BundleApp: sheet.App, BundleRelease: sheet.Release, BundleRevision: sheet.Revision}.Attributes()...)
	return sheet, nil
}

// getSheet answers GET /v1/admin/apps/{app}/sheet?release=<version>&draft=1: the
// capability sheet as a document.
func (s *Server) getSheet(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sheet, err := s.readSheet(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toSheetJSON(sheet))
	return nil
}

// getSheetMarkdown answers GET /v1/admin/apps/{app}/sheet.md: the same
// sheet as Markdown.
func (s *Server) getSheetMarkdown(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sheet, err := s.readSheet(r)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Length", strconv.Itoa(len(sheet.Markdown)))
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, sheet.Markdown)
	return nil
}
