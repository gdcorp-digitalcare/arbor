package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The secret plane's records (docs/configuration-model.md §7), admin:write:
//
//	GET    /v1/admin/secrets?scope=&under=1          → {secrets: [SecretRecord]}
//	GET    /v1/admin/secrets/{scope}/{name}          → SecretRecord
//	PUT    /v1/admin/secrets/{scope}/{name}          {value} → SecretRecord
//	POST   /v1/admin/secrets/{scope}/{name}/rotate   {value} → SecretRecord
//	DELETE /v1/admin/secrets/{scope}/{name}          → 204
//
// {scope} is the scope's path (env, app/<app>, app/<app>/partition/<key>,
// app/<app>/participant/<subject>) and {name} the last segment. No answer
// carries a value, ever: a record is its scope, name and versions.

// Secrets is the records' use cases; nil answers 503.
type Secrets struct {
	List interface {
		Do(ctx context.Context, scope string, under bool) ([]domain.SecretRecord, error)
	}
	Get interface {
		Do(ctx context.Context, cmd usecase.SecretCmd) (domain.SecretRecord, error)
	}
	Put interface {
		Do(ctx context.Context, cmd usecase.SecretCmd) (domain.SecretRecord, error)
	}
	Rotate interface {
		Do(ctx context.Context, cmd usecase.SecretCmd) (domain.SecretRecord, error)
	}
	Delete interface {
		Do(ctx context.Context, cmd usecase.SecretCmd) error
	}
}

func (s *Server) secrets() (*Secrets, error) {
	if s.deps.Secrets == nil {
		return nil, domain.New("unavailable.secrets", "this node has no secret plane")
	}
	return s.deps.Secrets, nil
}

// secretPath splits {path...} into the scope and the name: the name is
// the last segment.
func secretPath(r *http.Request) (usecase.SecretCmd, error) {
	p := r.PathValue("path")
	i := strings.LastIndex(p, "/")
	if i <= 0 || i == len(p)-1 {
		return usecase.SecretCmd{}, domain.Invalid("a secret's path is its scope, then its name",
			domain.FieldDetail("path", "format", "{scope}/{name}: env/<name>, app/<app>/<name>, app/<app>/partition/<key>/<name>, app/<app>/participant/<subject>/<name>"))
	}
	return usecase.SecretCmd{Scope: p[:i], Name: p[i+1:]}, nil
}

// secretValue is a write's body: the value, and nothing else.
type secretValue struct {
	Value string `json:"value"`
}

func (s *Server) listSecrets(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sec, err := s.secrets()
	if err != nil {
		return err
	}
	under := false
	switch v := r.URL.Query().Get("under"); v {
	case "", "0", "false":
	case "1", "true":
		under = true
	default:
		return domain.Invalid("under is 1 or 0", domain.FieldDetail("under", "enum", "1 lists the scope and every scope below it"))
	}
	all, err := sec.List.Do(r.Context(), r.URL.Query().Get("scope"), under)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, struct {
		Secrets []domain.SecretRecord `json:"secrets"`
	}{all})
	return nil
}

func (s *Server) getSecret(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sec, err := s.secrets()
	if err != nil {
		return err
	}
	cmd, err := secretPath(r)
	if err != nil {
		return err
	}
	got, err := sec.Get.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) putSecret(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sec, err := s.secrets()
	if err != nil {
		return err
	}
	cmd, err := secretPath(r)
	if err != nil {
		return err
	}
	var body secretValue
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	cmd.Value = body.Value
	got, err := sec.Put.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

// rotateSecret is POST …/{scope}/{name}/rotate; a POST to any other path
// under /v1/admin/secrets/ is no route.
func (s *Server) rotateSecret(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sec, err := s.secrets()
	if err != nil {
		return err
	}
	p, ok := strings.CutSuffix(r.PathValue("path"), "/rotate")
	if !ok {
		return domain.New("not_found.route", "no route POST "+r.URL.Path+": a secret's POST is …/{scope}/{name}/rotate")
	}
	r.SetPathValue("path", p)
	cmd, err := secretPath(r)
	if err != nil {
		return err
	}
	var body secretValue
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	cmd.Value = body.Value
	got, err := sec.Rotate.Do(r.Context(), cmd)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) deleteSecret(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	sec, err := s.secrets()
	if err != nil {
		return err
	}
	cmd, err := secretPath(r)
	if err != nil {
		return err
	}
	if err := sec.Delete.Do(r.Context(), cmd); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
