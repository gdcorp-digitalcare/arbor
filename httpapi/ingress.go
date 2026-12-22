package httpapi

import (
	"context"
	"net/http"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The ingress on the wire (docs/2026-10-23-design-ingress.md §3.3, §6): a participant
// opens a session, or posts to a partition's root, through an ingress named
// in the path; an operator reads the app's ingresses, each with its
// effective split per exposed root, and an ingress's log. The writes go
// through the draft only (draft.go: the body's ingresses).

// ReadIngresses reads an app's ingresses (usecase.ReadIngresses).
type ReadIngresses interface {
	List(ctx context.Context, app string) ([]usecase.IngressRead, error)
	Get(ctx context.Context, app, name string) (usecase.IngressRead, error)
	Log(ctx context.Context, app, name string) ([]catalog.IngressMove, error)
}

// ingressJSON is an ingress on the wire: the catalog's record (its own
// JSON: app, name, target, kind, outbound, public, note, updated_by,
// updated_at) and effective, the split a session opened at each exposed
// root is drawn from ({root: [{revision, weight}]}, weights summing to
// 100), computed from the target's revisions' exposed roots so the console
// does not recompute it.
type ingressJSON struct {
	catalog.Ingress
	Effective map[string][]usecase.EffectiveShare `json:"effective"`
}

func toIngressJSON(in usecase.IngressRead) ingressJSON {
	out := ingressJSON{Ingress: in.Ingress.Normalized(), Effective: in.Effective}
	if out.Effective == nil {
		out.Effective = map[string][]usecase.EffectiveShare{}
	}
	return out
}

// IngressView is an ingress as GET …/ingress/{name} answers it.
func IngressView(in usecase.IngressRead) any { return toIngressJSON(in) }

// IngressesView is GET …/ingress's body: latest first, then by name.
func IngressesView(app string, all []usecase.IngressRead) any {
	out := make([]ingressJSON, 0, len(all))
	for _, in := range all {
		out = append(out, toIngressJSON(in))
	}
	return struct {
		App       string        `json:"app"`
		Ingresses []ingressJSON `json:"ingresses"`
	}{app, out}
}

// IngressMoveView is one row of an ingress's log: what it was before a
// publish and after it (null: absent), who moved it and when.
func IngressMoveView(m catalog.IngressMove) any { return m }

// IngressLogView is GET …/ingress/{name}/log's body, oldest first.
func IngressLogView(app, name string, moves []catalog.IngressMove) any {
	if moves == nil {
		moves = []catalog.IngressMove{}
	}
	return struct {
		App   string                `json:"app"`
		Name  string                `json:"name"`
		Moves []catalog.IngressMove `json:"moves"`
	}{app, name, moves}
}

// listIngresses answers GET /v1/admin/apps/{app}/ingress.
func (s *Server) listIngresses(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadIngresses == nil {
		return domain.New("unavailable.ingress", "this node does not read ingresses")
	}
	all, err := s.deps.ReadIngresses.List(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, IngressesView(r.PathValue("app"), all))
	return nil
}

// getIngress answers GET /v1/admin/apps/{app}/ingress/{name}
// (not_found.ingress).
func (s *Server) getIngress(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadIngresses == nil {
		return domain.New("unavailable.ingress", "this node does not read ingresses")
	}
	in, err := s.deps.ReadIngresses.Get(r.Context(), r.PathValue("app"), r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, IngressView(in))
	return nil
}

// ingressLog answers GET /v1/admin/apps/{app}/ingress/{name}/log.
func (s *Server) ingressLog(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadIngresses == nil {
		return domain.New("unavailable.ingress", "this node does not read ingresses")
	}
	moves, err := s.deps.ReadIngresses.Log(r.Context(), r.PathValue("app"), r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, IngressLogView(r.PathValue("app"), r.PathValue("name"), moves))
	return nil
}

// addressFields are the body fields the ingress paths refuse: the address
// is the path's (docs/2026-10-23-design-ingress.md §3.3).
var addressFields = []string{"ingress", "revision"}

// openThroughIngress answers POST /v1/apps/{app}/ingress/{ingress}/sessions:
// a participant's open through the ingress the path names
// (docs/2026-10-23-design-ingress.md §3.3), at the root the body names ({root}, "" the
// first exposed; docs/2026-11-06-design-exposure.md D3). The body is the open's as
// POST /v1/apps/{app}/sessions has it, without the address: a body naming
// ingress or revision is req.invalid.params.
func (s *Server) openThroughIngress(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if _, err := s.ingressOfKind(r.Context(), r.PathValue("app"), r.PathValue("ingress"), catalog.IngressHTTP); err != nil {
		return err
	}
	body, err := decodeOpenBody(w, r, addressFields...)
	if err != nil {
		return err
	}
	return s.open(w, r, body.cmd(r.PathValue("app"), r), r.PathValue("ingress"), 0)
}

// ingressOfKind is the ingress name of app when it speaks kind:
// conflict.ingress_kind when it speaks another (catalog.IngressKindRefusal):
// one entrance speaks one protocol. An ingress the app does not have (or a
// node that reads none) passes with the zero ingress, for the route's use
// case to answer as it does.
func (s *Server) ingressOfKind(ctx context.Context, app, name, kind string) (catalog.Ingress, error) {
	if s.deps.ReadIngresses == nil {
		return catalog.Ingress{}, nil
	}
	in, err := s.deps.ReadIngresses.Get(ctx, app, name)
	if domain.HasCode(err, "not_found") {
		return catalog.Ingress{}, nil
	}
	if err != nil {
		return catalog.Ingress{}, err
	}
	return in.Ingress, catalog.IngressKindRefusal(in.Ingress, kind)
}

// instanceOpened is POST …/roots/{root}/instances's answer: the instance
// of a key-keyed root the key names (model.md §4 "Route modes").
type instanceOpened struct {
	SessionID string `json:"session_id"`
	Root      string `json:"root"`
	Key       string `json:"key"`
	AgentID   string `json:"agent_id"`
	Created   bool   `json:"created"`
}

// openInstance answers POST
// /v1/apps/{app}/ingress/{ingress}/roots/{root}/instances: {session, key?}
// opens the instance of the key-keyed root in the session (the caller's:
// it must be a party to it, or an operator or a service), the key given or
// minted (usecase.Roots.OpenInstance). The session must be the app's and,
// when it came through an ingress, this one: req.invalid.params, field
// session, otherwise. 201 when it made the row, 200 when the key's open
// instance was there.
func (s *Server) openInstance(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Roots == nil {
		return domain.New("unavailable.roots", "this node does not address roots by name")
	}
	app, ingress := r.PathValue("app"), r.PathValue("ingress")
	if _, err := s.ingressOfKind(r.Context(), app, ingress, catalog.IngressHTTP); err != nil {
		return err
	}
	var body struct {
		Session string `json:"session"`
		Key     string `json:"key"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	if body.Session == "" {
		return domain.Invalid("session is required", domain.FieldDetail("session", "required", "the session the instance opens in"))
	}
	// the session the body names, against the path's app: another app's
	// is not_found.session, as one that does not exist
	c, err := s.deps.Callers.SessionIn(r.Context(), app, body.Session)
	if err != nil {
		return err
	}
	t, err := s.deps.Roots.OpenInstanceThrough(r.Context(), c, app, ingress, r.PathValue("root"), body.Key)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if t.Created {
		status = http.StatusCreated
	}
	writeJSON(w, status, instanceOpened{SessionID: body.Session, Root: t.Name, Key: t.Key, AgentID: t.Agent.ID, Created: t.Created})
	return nil
}
