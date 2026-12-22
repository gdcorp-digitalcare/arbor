package httpapi

import (
	"context"
	"net/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// AppStats answers the stats (usecase.AppStats).
type AppStats interface {
	Do(ctx context.Context, q usecase.StatsQuery) (usecase.StatsResult, error)
}

// ---- wire shapes of the stats (snake_case; docs/2026-10-05-design-rollout.md §6) -------

// Source is store (revision, ingress, app) or metrics (actor, model); a
// metric-backed answer says the window its metrics cover and the sessions
// opened in it, and its rows carry calls and tokens (usecase.StatsResult).
type statsJSON struct {
	Window       string         `json:"window"`
	By           string         `json:"by"`
	Source       string         `json:"source"`
	MetricWindow string         `json:"metric_window,omitempty"`
	Sessions     int            `json:"sessions,omitempty"`
	TotalMicros  int64          `json:"total_micros"`
	Rows         []statsRowJSON `json:"rows"`
}

type statsCallsJSON struct {
	Model int64 `json:"model"`
	Tool  int64 `json:"tool"`
}

type statsTokensJSON struct {
	In  int64 `json:"in"`
	Out int64 `json:"out"`
}

type statsRowJSON struct {
	Key      string `json:"key"`
	Sessions struct {
		Opened   int `json:"opened"`
		Running  int `json:"running"`
		Closed   int `json:"closed"`
		Archived int `json:"archived"`
	} `json:"sessions"`
	Turns  int64 `json:"turns"`
	Steps  int64 `json:"steps"`
	Errors struct {
		Parks            int64 `json:"parks"`
		Crashes          int64 `json:"crashes"`
		ModelFailures    int64 `json:"model_failures"`
		GuardrailDenials int64 `json:"guardrail_denials"`
	} `json:"errors"`
	Spend struct {
		ModelMicros      int64 `json:"model_micros"`
		ToolMicros       int64 `json:"tool_micros"`
		TotalMicros      int64 `json:"total_micros"`
		PerSessionMicros int64 `json:"per_session_micros"`
	} `json:"spend"`
	Calls  *statsCallsJSON  `json:"calls,omitempty"`  // metric-backed rows only
	Tokens *statsTokensJSON `json:"tokens,omitempty"` // metric-backed rows only
	Share  float64          `json:"share"`
}

// appStats answers GET /v1/admin/apps/{app}/stats?by=revision|ingress|actor|model&window=:
// the app's revisions, ingresses, actors or models side by side over a window.
func (s *Server) appStats(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	q := r.URL.Query()
	by := q.Get("by")
	if by == "" {
		by = usecase.StatsByRevision
	}
	return s.writeStats(w, r, usecase.StatsQuery{App: r.PathValue("app"), By: by, Window: q.Get("window")})
}

// fleetStats answers GET /v1/admin/stats?by=app|model&window=: the cost
// rollup by app or by model, the same group-by one level up.
func (s *Server) fleetStats(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	q := r.URL.Query()
	by := q.Get("by")
	if by == "" {
		by = usecase.StatsByApp
	}
	return s.writeStats(w, r, usecase.StatsQuery{By: by, Window: q.Get("window")})
}

func (s *Server) writeStats(w http.ResponseWriter, r *http.Request, q usecase.StatsQuery) error {
	if s.deps.AppStats == nil {
		return domain.New("unavailable.stats", "this node serves no stats")
	}
	res, err := s.deps.AppStats.Do(r.Context(), q)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, toStatsJSON(res))
	return nil
}

func toStatsJSON(res usecase.StatsResult) statsJSON {
	out := statsJSON{Window: res.Window, By: res.By, Source: res.Source, MetricWindow: res.MetricWindow, Sessions: res.Sessions,
		TotalMicros: res.TotalMicros, Rows: make([]statsRowJSON, 0, len(res.Rows))}
	for _, row := range res.Rows {
		var j statsRowJSON
		j.Key = row.Key
		j.Sessions.Opened, j.Sessions.Running, j.Sessions.Closed, j.Sessions.Archived = row.Sessions.Opened, row.Sessions.Running, row.Sessions.Closed, row.Sessions.Archived
		j.Turns, j.Steps = row.Turns, row.Steps
		j.Errors.Parks, j.Errors.Crashes, j.Errors.ModelFailures, j.Errors.GuardrailDenials = row.Errors.Parks, row.Errors.Crashes, row.Errors.ModelFailures, row.Errors.GuardrailDenials
		j.Spend.ModelMicros, j.Spend.ToolMicros, j.Spend.TotalMicros, j.Spend.PerSessionMicros = row.Spend.ModelMicros, row.Spend.ToolMicros, row.Spend.TotalMicros, row.Spend.PerSessionMicros
		j.Share = row.Share
		if res.Source == usecase.StatsSourceMetrics {
			j.Calls = &statsCallsJSON{Model: row.Calls.Model, Tool: row.Calls.Tool}
			j.Tokens = &statsTokensJSON{In: row.Tokens.In, Out: row.Tokens.Out}
		}
		out.Rows = append(out.Rows, j)
	}
	return out
}
