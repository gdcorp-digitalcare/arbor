package quality

import (
	"net/http"
	"strconv"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
)

// ---- the views ----

func (m *Module) hubView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	h, err := m.HubView(r.Context(), app(req), r.URL.Query().Get("window"))
	if err != nil {
		return err
	}
	return m.writeView(w, h)
}

func (m *Module) evalsView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := m.EvalsView(r.Context(), app(req), r.URL.Query().Get("window"))
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) evalView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	v, err := m.EvalView(r.Context(), app(req), r.PathValue("eval"), r.URL.Query().Get("window"), p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) monitorsView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	v, err := m.MonitorsList(r.Context(), app(req), p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) monitorView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	days := 0
	if raw := r.URL.Query().Get("days"); raw != "" {
		if days, err = strconv.Atoi(raw); err != nil {
			return domain.Invalid("days is 7 or 30", domain.FieldDetail("days", "enum", "7 | 30"))
		}
	}
	v, err := m.MonitorView(r.Context(), app(req), r.PathValue("id"), days, p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) sessionView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := m.SessionView(r.Context(), app(req), r.PathValue("id"), nil) // the session's marks are the session's view/quality's
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) ingressView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	v, err := m.IngressView(r.Context(), app(req), r.PathValue("name"), r.URL.Query().Get("window"))
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}

func (m *Module) cellGradesView(w http.ResponseWriter, r *http.Request, req module.Request) error {
	p, err := pagingOf(r)
	if err != nil {
		return err
	}
	rev := 0
	if raw := r.URL.Query().Get("revision"); raw != "" {
		if rev, err = strconv.Atoi(raw); err != nil {
			return domain.Invalid("revision is a number", domain.FieldDetail("revision", "format", raw))
		}
	}
	v, err := m.CellGradesView(r.Context(), app(req), r.PathValue("eval"), rev, r.URL.Query().Get("window"), p)
	if err != nil {
		return err
	}
	return m.writeView(w, v)
}
