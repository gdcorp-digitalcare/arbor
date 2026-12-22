package httpapi

import (
	"net/http"

	"github.com/loaapp/arbor/domain"
)

// meJSON is the GET /v1/me response: the caller's own identity, so the UI
// can show or hide affordances by scope (the editor's Publish, the settings
// editor, fleet config) without parsing its own token.
type meJSON struct {
	Subject  string   `json:"subject"`
	Audience string   `json:"audience"`
	Scopes   []string `json:"scopes"`
	// Name is the caller's display name (domain.Identity.Name: a
	// development token's, a managed identity's row's); absent for none.
	Name string `json:"name,omitempty"`
	// Partition is the token's partition claim (docs/2026-10-04-design-access.md
	// §6): the one partition the caller stands in; absent for none.
	Partition string `json:"partition,omitempty"`
	// Attributes are the caller's own attributes, each with its values: the
	// values an app's roles admit on (docs/2026-11-11-design-identity.md §5). Always
	// present, {} for none; a managed identity's are its row's strings split.
	Attributes map[string][]string `json:"attributes"`
	// Issuer is an outside identity's issuer URL (docs/2026-11-11-design-identity.md
	// §8); absent for the node's own callers.
	Issuer string `json:"issuer,omitempty"`
	// Apps are the apps an outside identity's token names; absent for the
	// node's own callers.
	Apps []string `json:"apps,omitempty"`
	// Identity is a managed identity's own row (tier 2), its attributes the
	// stored strings; absent for a caller with no row.
	Identity *meIdentity `json:"identity,omitempty"`
	// Dev is true on a development node (--dev): the console offers "join
	// as" and "speak as" there (POST /v1/dev/tokens). Absent otherwise.
	Dev bool `json:"dev,omitempty"`
	// Users is true where the identities plane runs (--auth users): the
	// invite routes answer. Absent otherwise.
	Users bool `json:"users,omitempty"`
}

type meIdentity struct {
	Name       string            `json:"name"`
	Attributes map[string]string `json:"attributes"`
}

// getMe answers GET /v1/me.
func (s *Server) getMe(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	id := domain.IdentityFrom(r.Context())
	scopes := make([]string, len(id.Scopes))
	copy(scopes, id.Scopes)
	out := meJSON{Subject: id.Subject, Audience: string(id.Audience), Scopes: scopes, Name: id.Name, Partition: id.Partition,
		Attributes: meAttributes(id.Attributes), Issuer: id.Issuer, Apps: append([]string(nil), id.Apps...), Dev: s.deps.Dev, Users: s.deps.InviteIdentity != nil}
	if s.deps.WhoAmI != nil {
		m, err := s.deps.WhoAmI.Do(r.Context())
		if err != nil {
			return err
		}
		if m != nil {
			out.Identity = &meIdentity{Name: m.Name, Attributes: attrsOrEmpty(m.Attributes)}
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// meAttributes copies the caller's attributes for the wire: never null, and
// no attribute's list null.
func meAttributes(a map[string][]string) map[string][]string {
	out := make(map[string][]string, len(a))
	for k, v := range a {
		out[k] = append([]string{}, v...)
	}
	return out
}
