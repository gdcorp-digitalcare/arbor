package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// ReadView answers the admin views (usecase.ReadView).
type ReadView interface {
	Do(ctx context.Context, q usecase.ViewQuery) (usecase.ViewResult, error)
}

// ---- wire shapes of the admin views (snake_case) ---------------------------

type viewSpecJSON struct {
	View      string   `json:"view"`
	Dims      []string `json:"dims"`
	DefaultBy string   `json:"default_by"`
	Scopes    []string `json:"scopes"`
	Values    []string `json:"values"`
	Series    []string `json:"series"`
}

type viewJSON struct {
	View   string           `json:"view"`
	Window string           `json:"window"`
	By     string           `json:"by"`
	Scope  string           `json:"scope"`
	AsOf   time.Time        `json:"as_of"`
	Rows   []viewRowJSON    `json:"rows"`
	Series []viewSeriesJSON `json:"series,omitempty"`
}

type viewRowJSON struct {
	Key    map[string]string  `json:"key"`
	Values map[string]float64 `json:"values"`
}

// viewSeriesJSON is a sparkline: [unix_ms, value] pairs, oldest first.
type viewSeriesJSON struct {
	Name   string       `json:"name"`
	Points [][2]float64 `json:"points"`
}

// listViews answers GET /v1/admin/views: the views with the dimensions
// they group by (the first is the default), their scopes, their values and
// series, and the windows every view reads.
func (s *Server) listViews(w http.ResponseWriter, _ *http.Request, _ domain.Caller) error {
	views := usecase.Views()
	out := make([]viewSpecJSON, 0, len(views))
	for _, v := range views {
		out = append(out, viewSpecJSON{View: v.View, Dims: v.Dims, DefaultBy: v.Dims[0], Scopes: v.Scopes, Values: v.Values, Series: orEmpty(v.Series)})
	}
	windows := make([]string, 0, len(telemetry.MetricWindows()))
	for _, mw := range telemetry.MetricWindows() {
		windows = append(windows, mw.Name)
	}
	writeJSON(w, http.StatusOK, struct {
		Views   []viewSpecJSON `json:"views"`
		Windows []string       `json:"windows"`
	}{out, windows})
	return nil
}

// readView answers GET /v1/admin/views/{view}?window=&by=&app=&scope=:
// one page projection, rows for its table and (node scope) series for its
// sparklines. The query is validated by the use case.
func (s *Server) readView(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadView == nil {
		return domain.New("unavailable.views", "this node serves no admin views")
	}
	q := r.URL.Query()
	res, err := s.deps.ReadView.Do(r.Context(), usecase.ViewQuery{
		View: r.PathValue("view"), Window: q.Get("window"), By: q.Get("by"), App: q.Get("app"), Scope: q.Get("scope"),
	})
	if err != nil {
		return err
	}
	out := viewJSON{View: res.View, Window: res.Window, By: res.By, Scope: res.Scope, AsOf: res.AsOf, Rows: make([]viewRowJSON, 0, len(res.Rows))}
	for _, row := range res.Rows {
		out.Rows = append(out.Rows, viewRowJSON{Key: row.Key, Values: row.Values})
	}
	for _, sr := range res.Series {
		pts := make([][2]float64, 0, len(sr.Points))
		for _, p := range sr.Points {
			pts = append(pts, [2]float64{float64(p.At.UnixMilli()), p.Value})
		}
		out.Series = append(out.Series, viewSeriesJSON{Name: sr.Name, Points: pts})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}
