package httpapi_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi"
	"github.com/loaapp/arbor/usecase"
)

// A module's views at the app level (docs/2026-11-08-design-console-views.md §4): GET
// /v1/admin/apps/{app}/view/{module}/{rest...} serves the module's own
// route view/{rest}, the route's action asked of the caller as under the
// module's mount; an operator reads it, anyone else is refused before the
// module sees it, and a module with no such route answers not_found.route.
func TestAModulesViewIsServedAtTheAppLevel(t *testing.T) {
	e := newEnv(t)
	seedRoots(t, e)
	var asked []string
	e.deps.Modules = moduleRoutesFn(func(module, method, path string) (httpapi.ModuleRoute, []string, bool) {
		asked = append(asked, method+" "+module+path)
		if !strings.HasPrefix(path, "/view") || path == "/view/nope" {
			return httpapi.ModuleRoute{}, nil, false
		}
		return httpapi.ModuleRoute{Needs: domain.ModuleNeedsOperator, Action: "quality.read", Serve: func(w http.ResponseWriter, r *http.Request, _ domain.ModuleAccess) error {
			httpapi.WriteJSON(w, http.StatusOK, map[string]any{"path": path})
			return nil
		}}, nil, true
	})
	e.deps.Callers = appCallers{e.deps.Callers}
	h := e.handler()
	ops := e.token(t, "ops", domain.AudienceEmployee, domain.ScopeAdminRead, domain.ScopeSessionsReadAll)
	cust := e.token(t, "cust", domain.AudienceCustomer, domain.ScopeSessionsRead)

	rec := do(t, h, http.MethodGet, "/v1/admin/apps/care/view/quality/experiments/x1", nil, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"path":"/view/experiments/x1"}`, rec.Body.String())
	assert.Equal(t, []string{"GET quality/view/experiments/x1"}, asked, "the module's own view route")

	// the module's own page, view/{module} alone: its route view
	asked = nil
	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/view/quality", nil, bearer(ops))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	assert.JSONEq(t, `{"path":"/view"}`, rec.Body.String())
	assert.Equal(t, []string{"GET quality/view"}, asked)

	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/view/quality/nope", nil, bearer(ops))
	assert.Equal(t, http.StatusNotFound, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "not_found.route")

	asked = nil
	rec = do(t, h, http.MethodGet, "/v1/admin/apps/care/view/quality/experiments", nil, bearer(cust))
	assert.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
	assert.Empty(t, asked, "refused before the module is asked")
}

// appCallers resolves a module route at the app alone (the env's catalog
// holds no release to resolve a declaration from).
type appCallers struct{ httpapi.Callers }

func (c appCallers) Resolve(ctx context.Context, q usecase.ModuleRequest) (domain.ModuleAccess, error) {
	got, err := c.App(ctx, q.App)
	return domain.ModuleAccess{Module: q.Module, Scope: domain.Scope{App: q.App}, Caller: got}, err
}
