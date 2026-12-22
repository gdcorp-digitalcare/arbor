package catalog

import (
	"context"

	"github.com/loaapp/arbor/domain"
)

// ConnectionRecipe is a provider recipe (docs/2026-11-10-design-connections.md §3),
// an environment record beside the providers. The type is domain's
// (domain.ConnectionRecipe): the connections module reads it and imports
// domain only.
type ConnectionRecipe = domain.ConnectionRecipe

// ConnectionRecipes are the environment's recipes, by name.
// PutConnectionRecipe creates or replaces one, stored as given (validating
// is the caller's: ConnectionRecipe.Validate); AddConnectionRecipe stores
// one only when the name has none, and says whether it did (the node's
// shipped recipes, loaded at boot, never over an admin's).
// GetConnectionRecipe is not_found.connection_recipe. ListConnectionRecipes
// is every recipe ordered by name (an empty list when there are none).
// DeleteConnectionRecipe reports whether there was one.
type ConnectionRecipes interface {
	PutConnectionRecipe(ctx context.Context, r ConnectionRecipe) error
	AddConnectionRecipe(ctx context.Context, r ConnectionRecipe) (bool, error)
	GetConnectionRecipe(ctx context.Context, name string) (ConnectionRecipe, error)
	ListConnectionRecipes(ctx context.Context) ([]ConnectionRecipe, error)
	DeleteConnectionRecipe(ctx context.Context, name string) (bool, error)
}
