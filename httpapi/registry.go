package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The package registry (docs/2026-10-10-design-application.md §8) under RegistryPrefix:
// read-only, the subset npm needs. npm sends the .npmrc's _authToken as a
// bearer token, which must hold packages:read; it encodes the slash of a
// scoped name (GET /npm/@arbor%2Fcare), which the mux matches as one
// segment and unescapes, and a caller that does not is served the same
// (GET /npm/@arbor/care).

// Registry reads packuments and tarballs (usecase.Registry).
type Registry interface {
	Packument(ctx context.Context, name string) (usecase.Packument, error)
	Tarball(ctx context.Context, name, file string) ([]byte, string, error)
}

// CodeRegistryUnavailable is the registry's answer on a node that wired none.
const CodeRegistryUnavailable = "unavailable.registry"

func registryUnavailable() error {
	return domain.New(CodeRegistryUnavailable, "this node serves no package registry")
}

// registryPing answers npm ping.
func (s *Server) registryPing(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

// registryPackument answers GET /npm/{pkg} (the escaped form) and
// GET /npm/{scope}/{name}.
func (s *Server) registryPackument(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Registry == nil {
		return registryUnavailable()
	}
	name := r.PathValue("pkg")
	if name == "" {
		name = r.PathValue("scope") + "/" + r.PathValue("name")
	}
	p, err := s.deps.Registry.Packument(r.Context(), name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, packumentJSON(p, baseURL(r)))
	return nil
}

// registryTarball answers GET /npm/{scope}/{name}/-/{file}: the bytes,
// their integrity as the ETag.
func (s *Server) registryTarball(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.Registry == nil {
		return registryUnavailable()
	}
	name := r.PathValue("scope") + "/" + r.PathValue("name")
	data, integrity, err := s.deps.Registry.Tarball(r.Context(), name, r.PathValue("file"))
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if integrity != "" {
		w.Header().Set("ETag", `"`+integrity+`"`)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
	return nil
}

// packumentJSON is the packument as npm reads it: each version is its
// tarball's package.json with dist (the tarball's URL on this node, its
// integrity and sha1) beside it.
func packumentJSON(p usecase.Packument, base string) map[string]any {
	versions := map[string]map[string]json.RawMessage{}
	times := map[string]string{}
	_, short, _ := strings.Cut(p.Name, "/")
	for _, v := range p.Versions {
		doc := map[string]json.RawMessage{}
		_ = json.Unmarshal(v.Manifest, &doc)
		if doc == nil {
			doc = map[string]json.RawMessage{}
		}
		doc["name"] = mustRaw(p.Name)
		doc["version"] = mustRaw(v.Version)
		dist := map[string]string{
			"tarball":   base + strings.TrimSuffix(RegistryPrefix, "/") + "/" + p.Name + "/-/" + short + "-" + v.Version + ".tgz",
			"integrity": v.Integrity,
		}
		if v.Shasum != "" {
			dist["shasum"] = v.Shasum
		}
		doc["dist"] = mustRaw(dist)
		versions[v.Version] = doc
		if !v.CreatedAt.IsZero() {
			times[v.Version] = v.CreatedAt.UTC().Format(time.RFC3339)
		}
	}
	tags := p.DistTags
	if tags == nil {
		tags = map[string]string{}
	}
	return map[string]any{"name": p.Name, "dist-tags": tags, "versions": versions, "time": times}
}

func mustRaw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}
