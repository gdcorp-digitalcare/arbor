package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
	"github.com/loaapp/arbor/usecase"
)

// The Agent2Agent ingress kind (docs/2026-11-07-design-a2a.md): an exposed root of an
// app, through an ingress of kind a2a, is an A2A agent with a card at
// …/roots/{root}/agent-card.json and a JSON-RPC endpoint at …/roots/{root}/a2a.
// The protocol lives here and in httpapi/a2a; what is below the edge is
// the open, the post, a held call's answer, the root's stream and the
// session's reads, as for the http kind.

// a2aEntrance is what a root through an a2a ingress is: the ingress, the
// revision a session opened at the root gets (the effective split's
// heaviest share), its release version and its manifest.
type a2aEntrance struct {
	Ingress  catalog.Ingress
	Revision int
	Version  string
	Manifest domain.Manifest
}

// entrance resolves app's ingress name at root for caller c: the ingress
// must be of kind a2a (conflict.ingress_kind), public unless c is an
// operator or a service (not_found.ingress otherwise, as for an ingress
// the app does not have), and expose root (not_found.root).
func (s *Server) entrance(ctx context.Context, c domain.Caller, app, name, root string) (a2aEntrance, error) {
	if s.deps.ReadIngresses == nil || s.deps.GetRevision == nil || s.deps.GetBundleManifest == nil {
		return a2aEntrance{}, domain.New("unavailable.a2a", "this node does not serve Agent2Agent")
	}
	read, err := s.deps.ReadIngresses.Get(ctx, app, name)
	if err != nil {
		return a2aEntrance{}, err
	}
	if !c.OpensThrough(read.Public) {
		return a2aEntrance{}, catalog.IngressNotFound(app, name)
	}
	if err := catalog.IngressKindRefusal(read.Ingress, catalog.IngressA2A); err != nil {
		return a2aEntrance{}, err
	}
	rev, weight := 0, 0
	for _, sh := range read.Effective[root] {
		if sh.Weight > weight {
			rev, weight = sh.Revision, sh.Weight
		}
	}
	if rev == 0 {
		return a2aEntrance{}, domain.NotFound("root", app+"/"+root).
			WithDetails(domain.Detail{Field: "root", Code: "not_exposed", Message: "no revision the ingress routes to exposes the root", Value: root})
	}
	view, err := s.deps.GetRevision.Do(ctx, app, rev)
	if err != nil {
		return a2aEntrance{}, err
	}
	man, err := s.deps.GetBundleManifest.Do(ctx, usecase.GetBundleManifestQuery{App: app, Version: view.Release.Version})
	if err != nil {
		return a2aEntrance{}, err
	}
	var m domain.Manifest
	if err := json.Unmarshal(man.Manifest, &m); err != nil {
		return a2aEntrance{}, domain.Internal("read the manifest", err)
	}
	if !m.IsExposedRoot(root) {
		return a2aEntrance{}, domain.NotFound("root", app+"/"+root)
	}
	return a2aEntrance{Ingress: read.Ingress, Revision: rev, Version: view.Release.Version, Manifest: m}, nil
}

// baseURL is the node's base URL as the outside reaches it: --public-url,
// else the request's scheme and host.
func (s *Server) baseURL(r *http.Request) string {
	if s.deps.PublicURL != "" {
		return strings.TrimRight(s.deps.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// a2aCard answers GET /v1/apps/{app}/ingress/{ingress}/roots/{root}/agent-card.json:
// the root's AgentCard (a2a.Card), derived from the declaration of the
// revision the ingress routes the root to.
func (s *Server) a2aCard(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	app, name, root := r.PathValue("app"), r.PathValue("ingress"), r.PathValue("root")
	e, err := s.entrance(r.Context(), c, app, name, root)
	if err != nil {
		return err
	}
	if _, ok := a2a.AgentAt(e.Manifest, root); !ok {
		// a task root is no agent of its own: the card is its context's
		return notAnAgent(app, root)
	}
	writeJSON(w, http.StatusOK, a2a.Card(a2a.CardInput{Manifest: e.Manifest, Ingress: name, Root: root, Version: e.Version, BaseURL: s.baseURL(r)}))
	return nil
}

// notAnAgent is not_found.root for a root that is not an A2A agent's
// context root (docs/2026-11-07-design-a2a.md §3).
func notAnAgent(app, root string) error {
	return domain.NotFound("root", app+"/"+root).WithDetails(domain.Detail{Field: "root", Code: "not_a2a_agent",
		Message: "the root is not an A2A agent's context root (the a2a builder's a2a.role: context)", Value: root})
}
