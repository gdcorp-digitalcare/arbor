package httpapi

import (
	"context"
	"net/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// MintDevToken mints a participant's token on a development node
// (usecase.MintDevToken).
type MintDevToken interface {
	Do(ctx context.Context, req domain.DevTokenRequest) (usecase.DevToken, error)
}

// mintDevToken is POST /v1/dev/tokens {subject?, audience, name?} (field
// report 2026-10-28 finding 10): 201 {token, subject, audience}, a token for
// a participant (sessions:create, sessions:read, sessions:write) through the
// node's issuer, for the console's "join as" and arbor dev token. An
// operator's with admin:write; a node not in development mode answers 403
// (the use case's refusal, as a plain fork's); a bad subject or a reserved
// audience is req.invalid.
func (s *Server) mintDevToken(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.MintDevToken == nil {
		return domain.New("unavailable.dev_tokens", "this node does not mint development tokens")
	}
	var body struct {
		Subject  string `json:"subject"`
		Audience string `json:"audience"`
		Name     string `json:"name"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	tok, err := s.deps.MintDevToken.Do(r.Context(), domain.DevTokenRequest{Subject: body.Subject, Audience: domain.Audience(body.Audience), Name: body.Name})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, struct {
		Token    string `json:"token"`
		Subject  string `json:"subject"`
		Audience string `json:"audience"`
	}{tok.Token, tok.Subject, string(tok.Audience)})
	return nil
}
