package httpapi

import (
	"net/http"

	"github.com/loaapp/arbor/domain"
)

// Resource module routes (docs/2026-10-04-design-resource.md §1 "Routes"): every
// module's routes are mounted under /v1/apps/{app}/m/{module}/…. The edge
// finds the module's route, resolves the scope the route needs (?session=,
// ?partition=) and the caller (an operator or the service audience, or a
// participant by their standing), asks the caller the route's action (the route
// table's module declaration, serveModule), and hands both to the module.
// A module never reads a credential. Default closed: an action no role of
// the caller's is granted is refused.

// ModuleRoutes is the node's resource modules as the edge sees them.
type ModuleRoutes interface {
	// ModuleRoute finds the route of module that method and path (below
	// the module's mount, "/items") name; ok=false: none, and allowed is
	// the methods other routes answer at the path (a 405 when any).
	ModuleRoute(module, method, path string) (route ModuleRoute, allowed []string, ok bool)
}

// ModuleRoute is one module route as the edge runs it: the scope it needs
// (domain.ModuleNeeds*), the action the caller must be granted, the coarse
// scopes the caller must hold beside it (module.Route.Scopes), the
// module's own rule for a caller the action refuses (module.Route.Admit:
// nil admits none), and the module's own serve.
type ModuleRoute struct {
	Needs  string
	Action string
	Scopes []string
	Admit  func(access domain.ModuleAccess) bool
	Serve  func(w http.ResponseWriter, r *http.Request, access domain.ModuleAccess) error
}
