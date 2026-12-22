package usecase

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The environment's connection recipes (docs/2026-11-10-design-connections.md §3):
// how a provider authorizes, put by an admin, read by every node. A recipe
// carries no secret: its client secret is a reference (a literal is
// refused at the put), so a read answers the record as stored.

// RecipeView is a recipe as a reader sees it: the record, and whether a
// flow can start from it (an oauth2 recipe with its client id, an mcp
// recipe with its URL). A shipped template an admin has not completed is
// not.
type RecipeView struct {
	catalog.ConnectionRecipe
	Complete bool `json:"complete"`
}

func viewRecipe(r catalog.ConnectionRecipe) RecipeView {
	return RecipeView{ConnectionRecipe: r, Complete: r.Complete()}
}

// ListRecipes reads every recipe, by name.
type ListRecipes struct{ Store catalog.ConnectionRecipes }

// Do runs the query.
func (u ListRecipes) Do(ctx context.Context) ([]RecipeView, error) {
	all, err := u.Store.ListConnectionRecipes(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]RecipeView, len(all))
	for i, r := range all {
		out[i] = viewRecipe(r)
	}
	return out, nil
}

// GetRecipe reads one recipe (not_found.connection_recipe).
type GetRecipe struct{ Store catalog.ConnectionRecipes }

// Do runs the query.
func (u GetRecipe) Do(ctx context.Context, name string) (RecipeView, error) {
	r, err := u.Store.GetConnectionRecipe(ctx, name)
	if err != nil {
		return RecipeView{}, err
	}
	return viewRecipe(r), nil
}

// PutRecipe creates or replaces a recipe by name (the path's; the record's
// own is ignored), validated (domain.ConnectionRecipe.Validate: a client
// secret is a reference or refused), the time and the author stamped, the
// shipped mark cleared. An mcp recipe's registration (Client) is the
// module's: a put keeps the stored one while the server's URL is the same
// and drops it when the URL moves; what the body says of it is ignored.
type PutRecipe struct {
	Store catalog.ConnectionRecipes
	Clock domain.Clock
	// EnvRefs is the node's list of the process variables a "${NAME}" may
	// read: a client secret naming another is refused
	EnvRefs domain.EnvRefPolicy
}

// Do runs the command.
func (u PutRecipe) Do(ctx context.Context, name string, r catalog.ConnectionRecipe) (RecipeView, error) {
	r.Name, r.Shipped, r.Client = name, false, nil
	if err := r.Validate(); err != nil {
		return RecipeView{}, err
	}
	if ds := domain.EnvRefDetails(u.EnvRefs, "client_secret", r.ClientSecret); len(ds) > 0 {
		return RecipeView{}, domain.Invalid("a recipe's client secret names a process variable the node does not list", ds...)
	}
	switch stored, err := u.Store.GetConnectionRecipe(ctx, name); {
	case err == nil:
		if stored.Kind == r.Kind && stored.URL == r.URL && stored.Client != nil {
			c := *stored.Client
			r.Client = &c
		}
	case !domain.HasCode(err, domain.CodeRecipeNotFound):
		return RecipeView{}, err
	}
	r.UpdatedAt = u.Clock.Now()
	r.UpdatedBy = domain.IdentityFrom(ctx).Subject
	if err := u.Store.PutConnectionRecipe(ctx, r); err != nil {
		return RecipeView{}, err
	}
	return viewRecipe(r), nil
}

// RegisterRecipe discovers an mcp recipe's authorization server and
// registers the node with it (the connections module's Register,
// docs/2026-11-10-design-connections.md §3): a public client with PKCE, its redirect
// the node's callback, written into the recipe's client; clientID, when
// given, is a client the admin registered by hand at the provider, the
// endpoints discovered all the same.
type RegisterRecipe struct {
	Registrar interface {
		Register(ctx context.Context, name, clientID string) (domain.ConnectionRecipe, error)
	}
}

// Do runs the command.
func (u RegisterRecipe) Do(ctx context.Context, name, clientID string) (RecipeView, error) {
	if u.Registrar == nil {
		return RecipeView{}, domain.Unavailable("this node has no connections module", nil).WithRetryable(false)
	}
	r, err := u.Registrar.Register(ctx, name, clientID)
	if err != nil {
		return RecipeView{}, err
	}
	return viewRecipe(r), nil
}

// DeleteRecipe removes a recipe (not_found.connection_recipe when there is
// none). The authorizations made through it stay in the secret plane; a
// publish naming it is refused until it is put again. A shipped recipe
// comes back as its template at the node's next boot.
type DeleteRecipe struct{ Store catalog.ConnectionRecipes }

// Do runs the command.
func (u DeleteRecipe) Do(ctx context.Context, name string) error {
	deleted, err := u.Store.DeleteConnectionRecipe(ctx, name)
	if err != nil {
		return err
	}
	if !deleted {
		return domain.RecipeNotFound(name)
	}
	return nil
}
