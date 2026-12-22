package httpapi

import (
	"net/http"

	"github.com/loaapp/arbor/domain"
)

// hostBootstrap is GET /v1/admin/hosts/bootstrap?runtime=<name>: the hash of an AgentCore runtime's bootstrap secret
// at its epoch (admin:read). The secret is derived on the node from its host key and is never sent: the operator
// puts the hash in the runtime's environment.
func (s *Server) hostBootstrap(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.HostBootstrap == nil {
		return domain.New("unavailable.host_bootstrap", "this node has no workspace host backend with a bootstrap secret")
	}
	name := r.URL.Query().Get("runtime")
	if name == "" {
		return domain.Invalid("name the runtime", domain.FieldDetail("runtime", "required", "the short name the node was given with --coding-agentcore-runtime"))
	}
	v, err := s.deps.HostBootstrap.Hash(r.Context(), name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, v)
	return nil
}
