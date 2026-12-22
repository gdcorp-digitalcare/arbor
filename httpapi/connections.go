package httpapi

import (
	"context"
	"io"
	"net/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A holder's connections (docs/2026-11-10-design-connections.md §4):
//
//	POST   /v1/apps/{app}/connections/{name}/authorize  {holder?, session?, return_to?} → {url, state, expires_at}
//	GET    /v1/apps/{app}/connections?holder=&session=   → {app, holder, connections: [ConnectionView]}
//	GET    /v1/apps/{app}/connections/declared           → {app, connections: [{name, provider, as, scopes, role?}]}
//	DELETE /v1/apps/{app}/connections/{name}?holder=&session= → {name, holder, at_provider}
//	GET    /v1/connections/callback?code&state           → 302 to return_to, or 200 "connected"
//
// The holder is participant (the caller's own: their subject; an anonymous
// caller names the session), app (an admin's) or partition (the session's,
// for a member of the declared role); none is the declaration's first, or
// participant for the listing. The callback is public: the state is the
// credential (one use, ten minutes); an unknown or expired state is 404, a
// provider's refusal 502 with its words. No answer carries a token, a code
// or a verifier.

// Connections is the connection use cases; nil answers 503.
type Connections struct {
	Authorize interface {
		Do(ctx context.Context, c domain.Caller, cmd usecase.AuthorizeConnectionCmd) (usecase.ConnectionAuthorization, error)
	}
	Complete interface {
		Do(ctx context.Context, cmd usecase.ConnectionCallbackCmd) (usecase.ConnectionConnected, error)
	}
	Revoke interface {
		Do(ctx context.Context, c domain.Caller, cmd usecase.RevokeConnectionCmd) (usecase.RevokeConnectionResult, error)
	}
	Read interface {
		Do(ctx context.Context, c domain.Caller, q usecase.ReadConnectionsQuery) (usecase.ConnectionsView, error)
	}
	Declared interface {
		Do(ctx context.Context, app string) (usecase.DeclaredConnectionsView, error)
	}
}

func (s *Server) connections() (*Connections, error) {
	if s.deps.Connections == nil {
		return nil, domain.New("unavailable.connections", "this node has no connections module")
	}
	return s.deps.Connections, nil
}

func (s *Server) authorizeConnection(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	cs, err := s.connections()
	if err != nil {
		return err
	}
	var body struct {
		Holder   string `json:"holder"`
		Session  string `json:"session"`
		ReturnTo string `json:"return_to"`
	}
	if err := decodeJSON(w, r, &body, true); err != nil {
		return err
	}
	got, err := cs.Authorize.Do(r.Context(), c, usecase.AuthorizeConnectionCmd{App: r.PathValue("app"), Name: r.PathValue("name"),
		Holder: body.Holder, Session: body.Session, ReturnTo: body.ReturnTo})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) listConnections(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	cs, err := s.connections()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	got, err := cs.Read.Do(r.Context(), c, usecase.ReadConnectionsQuery{App: r.PathValue("app"), Holder: q.Get("holder"), Session: q.Get("session")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) declaredConnections(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	cs, err := s.connections()
	if err != nil {
		return err
	}
	if cs.Declared == nil {
		return domain.New("unavailable.connections", "this node does not read declared connections")
	}
	got, err := cs.Declared.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) revokeConnection(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	cs, err := s.connections()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	got, err := cs.Revoke.Do(r.Context(), c, usecase.RevokeConnectionCmd{App: r.PathValue("app"), Name: r.PathValue("name"),
		Holder: q.Get("holder"), Session: q.Get("session")})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

// connectionCallback is where a provider sends the person back: the
// connection finished, then the person sent to where the flow began
// (return_to) or told in plain text.
func (s *Server) connectionCallback(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	cs, err := s.connections()
	if err != nil {
		return err
	}
	q := r.URL.Query()
	got, err := cs.Complete.Do(r.Context(), usecase.ConnectionCallbackCmd{Code: q.Get("code"), State: q.Get("state"),
		Error: q.Get("error"), ErrorDescription: q.Get("error_description")})
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if got.ReturnTo != "" {
		http.Redirect(w, r, got.ReturnTo, http.StatusFound)
		return nil
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "connected "+got.Name+": you can close this window\n")
	return nil
}
