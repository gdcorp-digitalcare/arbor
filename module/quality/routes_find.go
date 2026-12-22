package quality

import (
	"net/http"

	"github.com/loaapp/arbor/module"
)

// ---- finding matches ----

func (m *Module) findMatches(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var b MatchesBody
	if err := decodeOptional(r, &b, "the bounds: {window?: {since?, until?}, revision?, ingress?, partition?, labels?, open?, limit?, after?}"); err != nil {
		return err
	}
	p, err := m.FindMatches(r.Context(), app(req), r.PathValue("eval"), b.Bounds(), nil)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, p)
}

func (m *Module) runGather(w http.ResponseWriter, r *http.Request, req module.Request) error {
	g, err := m.RunGather(r.Context(), app(req), r.PathValue("id"))
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, g)
}

func (m *Module) skipHit(w http.ResponseWriter, r *http.Request, req module.Request) error {
	var ref MatchRef
	if err := decode(r, &ref, "a hit: {session, from}"); err != nil {
		return err
	}
	e, err := m.SkipHit(r.Context(), app(req), r.PathValue("id"), ref)
	if err != nil {
		return err
	}
	return writeJSON(w, http.StatusOK, e)
}
