package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The environment's connection recipes (docs/2026-11-10-design-connections.md §3):
//
//	GET    /v1/admin/recipes          → {recipes: [RecipeView], callback_url?}
//	GET    /v1/admin/recipes/{name}   → RecipeView
//	PUT    /v1/admin/recipes/{name}   → RecipeView (the stored one)
//	DELETE /v1/admin/recipes/{name}   → 204
//	POST   /v1/admin/recipes/{name}/register {client_id?} → RecipeView (an mcp
//	       recipe discovered and registered: its client)
//
// A recipe holds no secret: its client secret is a reference, and a put
// of a literal is refused (req.invalid, the literal never repeated). A
// view carries complete (a flow can start from it).

// Recipes is the recipes' use cases; nil answers 503.
type Recipes struct {
	List interface {
		Do(ctx context.Context) ([]usecase.RecipeView, error)
	}
	Get interface {
		Do(ctx context.Context, name string) (usecase.RecipeView, error)
	}
	Put interface {
		Do(ctx context.Context, name string, r catalog.ConnectionRecipe) (usecase.RecipeView, error)
	}
	Delete interface {
		Do(ctx context.Context, name string) error
	}
	// Register discovers an mcp recipe's authorization server and
	// registers the node (nil answers 503).
	Register interface {
		Do(ctx context.Context, name, clientID string) (usecase.RecipeView, error)
	}
}

// connectionsCallbackPath is the connections' callback route (the route
// table's GET /v1/connections/callback), under the node's public URL.
const connectionsCallbackPath = "/v1/connections/callback"

func (s *Server) recipes() (*Recipes, error) {
	if s.deps.Recipes == nil {
		return nil, domain.New("unavailable.recipes", "this node has no recipe store")
	}
	return s.deps.Recipes, nil
}

func (s *Server) listRecipes(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	rs, err := s.recipes()
	if err != nil {
		return err
	}
	all, err := rs.List.Do(r.Context())
	if err != nil {
		return err
	}
	// the callback a provider registers: the node's public origin and the
	// callback route; absent when the node has no public URL
	var callback string
	if base := strings.TrimRight(s.deps.PublicURL, "/"); base != "" {
		callback = base + connectionsCallbackPath
	}
	writeJSON(w, http.StatusOK, struct {
		Recipes     []usecase.RecipeView `json:"recipes"`
		CallbackURL string               `json:"callback_url,omitempty"`
	}{all, callback})
	return nil
}

func (s *Server) getRecipe(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	rs, err := s.recipes()
	if err != nil {
		return err
	}
	got, err := rs.Get.Do(r.Context(), r.PathValue("name"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) putRecipe(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	rs, err := s.recipes()
	if err != nil {
		return err
	}
	var body catalog.ConnectionRecipe
	// the route's own read view sent back: complete is dropped
	if err := decodeJSONRoundTrip(w, r, &body, false); err != nil {
		return err
	}
	got, err := rs.Put.Do(r.Context(), r.PathValue("name"), body)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) registerRecipe(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	rs, err := s.recipes()
	if err != nil {
		return err
	}
	if rs.Register == nil {
		return domain.New("unavailable.connections", "this node has no connections module").WithRetryable(false)
	}
	var body struct {
		ClientID string `json:"client_id"`
	}
	if err := DecodeJSON(w, r, &body, true); err != nil {
		return err
	}
	got, err := rs.Register.Do(r.Context(), r.PathValue("name"), body.ClientID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, got)
	return nil
}

func (s *Server) deleteRecipe(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	rs, err := s.recipes()
	if err != nil {
		return err
	}
	if err := rs.Delete.Do(r.Context(), r.PathValue("name")); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}
