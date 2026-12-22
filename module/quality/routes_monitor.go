package quality

import (
	"net/http"

	"github.com/loaapp/arbor/module"
)

// ---- monitors ----

func (m *Module) listMonitors(w http.ResponseWriter, r *http.Request, req module.Request) error {
	ms, err := m.ListMonitors(r.Context(), app(req))
	if err != nil {
		return err
	}
	return writePage(w, r, ms, func(x Monitor) string { return x.ID })
}

func (m *Module) getMonitor(w http.ResponseWriter, r *http.Request, req module.Request) error {
	mo, err := m.GetMonitor(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, mo)
}

func (m *Module) putMonitor(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b MonitorBody
	if err := decode(r, &b, "a monitor: {name?, note?, on?, filter?: {ingress?, revision?, partition?, labels?}, sample?: {rate?, ceiling?}, evals, trigger: {kind, duration?}}"); err != nil {
		return err
	}
	mo, err := m.PutMonitor(r.Context(), app(req), by(req), r.PathValue("id"), b)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, mo)
}

func (m *Module) deleteMonitor(w http.ResponseWriter, r *http.Request, req module.Request) error {
	if err := m.DeleteMonitor(r.Context(), app(req), r.PathValue("id")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (m *Module) monitorOn(on bool) func(http.ResponseWriter, *http.Request, module.Request) error {
	return func(w http.ResponseWriter, r *http.Request, req module.Request) error {
		mo, err := m.SetMonitorOn(r.Context(), app(req), r.PathValue("id"), on)
		if err != nil {
			return err
		}
		return writeJSON(w, http.StatusOK, mo)
	}
}

func (m *Module) monitorDue(w http.ResponseWriter, r *http.Request, req module.Request) error {
	xs, err := m.ListDue(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return writePage(w, r, xs, Match.Key)
}

func (m *Module) monitorGraded(w http.ResponseWriter, r *http.Request, req module.Request) error {
	xs, err := m.ListMonitorMatches(r.Context(), app(req), r.PathValue("id"), MatchGraded)
	if err != nil {
		return err
	}
	return writePage(w, r, xs, Match.Key)
}
