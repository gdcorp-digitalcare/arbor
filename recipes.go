package arbor

import (
	"context"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/module/connections/recipes"
)

// loadShippedRecipes adds the connection recipes Arbor ships
// (module/connections/recipes) to the environment's catalog, each only
// where the name has no recipe: an admin's put, or a template an earlier
// boot loaded, stays as it is. Every node does it at boot; the add is
// idempotent, so two nodes booting at once load each once.
func loadShippedRecipes(ctx context.Context, cat catalog.ConnectionRecipes) error {
	for _, r := range recipes.Shipped() {
		if _, err := cat.AddConnectionRecipe(ctx, r); err != nil {
			return err
		}
	}
	return nil
}
