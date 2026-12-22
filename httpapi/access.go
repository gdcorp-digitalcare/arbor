package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// Callers resolves a request's caller (usecase.Callers): against the
// session in the path, at the app, or at a module route's scope. Who the
// caller is was settled by the authenticator chain (a delegated identity
// is the person's).
type Callers interface {
	Session(ctx context.Context, sessionID string) (domain.Caller, error)
	// SessionIn is the caller against a session the path names under its
	// app: another app's session is not_found.session, as an absent one.
	SessionIn(ctx context.Context, app, sessionID string) (domain.Caller, error)
	App(ctx context.Context, app string) (domain.Caller, error)
	Ingress(ctx context.Context, app, ingress string) (domain.Caller, error)
	Partition(ctx context.Context, app, partition string) (domain.Caller, error)
	Resolve(ctx context.Context, q usecase.ModuleRequest) (domain.ModuleAccess, error)
}

// admit applies the route's declaration and runs its handler with the
// caller it resolved: the coarse scope first, then the caller resolved
// once against the session or app the path names, then what the class
// asks of the caller. Nothing about access is decided after this, in a
// handler: the use cases ask the caller the fine questions.
func (s *Server) admit(w http.ResponseWriter, r *http.Request, rt Route, h func(*Server, http.ResponseWriter, *http.Request, domain.Caller) error) error {
	a, err := s.declared(r, rt.Access)
	if err != nil {
		return err
	}
	if err := refuseAs(r); err != nil {
		return err
	}
	id := domain.IdentityFrom(r.Context())
	if err := outsideOperator(a, id); err != nil {
		return err
	}
	// A scope the identity lacks is told by domain.Identity.Refusal: for an
	// anonymous caller that is the anonymous audience's scopes not holding
	// it, so the route does not support anonymous callers (401); anyone
	// else is forbidden (403).
	if a.Class != Public && !scopeAllowed(id, a.Scope) {
		return id.Refusal(false, fmt.Sprintf("scope %q required", a.Scope))
	}
	if err := claimOutside(r, a, id); err != nil {
		return err
	}
	if a.Class == Module {
		return s.serveModule(w, r)
	}
	c, err := s.callerOf(r, rt.Pattern)
	if err != nil {
		return err
	}
	if a.Class != Public {
		if err := requireSupported(c); err != nil {
			return err
		}
	}
	if a.Class == Participants && !mayAny(c, a.Actions) {
		name := strings.TrimPrefix(string(a.Actions[0]), "session.")
		if a.Actions[0] == domain.ActionUpload {
			name = string(domain.ActionUpload) // a role's may names it in full
		}
		return c.Refuse(fmt.Sprintf("no %s grant on this session", name))
	}
	return h(s, w, r, c)
}

// outsideOperator refuses an identity from an outside issuer
// (domain.Identity.Issuer) on an operator route, whatever its scopes
// (docs/2026-11-11-design-identity.md §6): a second lock beside the scope table's cap
// (auth.ScopeTable), which never gives such an identity an operator's
// scope. It is asked of the declaration that applies, so the operator's
// listing with ?mine=true (anyone's) stays an outside caller's own. On a
// route under an app the audience claim was asked first (authn).
func outsideOperator(a Access, id domain.Identity) error {
	if a.Class != Operators || id.Issuer == "" {
		return nil
	}
	return domain.Forbidden("an identity from an outside issuer opens no operator route").
		WithDetails(domain.Detail{Field: "issuer", Code: domain.CodeOutsideIdentity, Message: "the caller's identity is from an outside issuer", Value: id.Issuer})
}

// claimOutside refuses a caller bound to a partition (domain.Identity's
// claim, docs/2026-10-04-design-access.md §6) on an operator route that names no
// session and no partition and does not narrow to the claim itself
// (Access.Narrows): traces, metrics, stats, views, the fleet and the
// catalog are no partition's, and no partition is outside every claim
// (domain.Identity.StandsIn("")). A route naming a session or a partition
// is judged where its caller is resolved (callerOf: usecase.Callers).
func claimOutside(r *http.Request, a Access, id domain.Identity) error {
	if a.Class != Operators || a.Narrows || id.Partition == "" {
		return nil
	}
	if r.PathValue("id") != "" || r.PathValue("key") != "" {
		return nil
	}
	return id.StandsIn("")
}

// declared is the declaration that applies to r: the route's, or its
// variant's when r asks for it.
func (s *Server) declared(r *http.Request, a Access) (Access, error) {
	if a.When == nil {
		return a, nil
	}
	on := false
	if a.When.Query != "" {
		if raw := r.URL.Query().Get(a.When.Query); raw != "" {
			b, err := strconv.ParseBool(raw)
			if err != nil {
				return Access{}, domain.Invalid(a.When.Query+" is not a boolean", domain.FieldDetail(a.When.Query, "format", raw))
			}
			on = b
		}
	}
	if len(a.When.Body) > 0 && r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBuildBody+1))
		if err != nil {
			return Access{}, domain.New(codeBody, "could not read request body").WithCause(err)
		}
		r.Body = io.NopCloser(bytes.NewReader(raw)) // the handler reads it again
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) == nil {
			for _, f := range a.When.Body {
				on = on || string(fields[f]) == "true"
			}
		}
	}
	if on {
		return a.When.Then, nil
	}
	return a, nil
}

// callerOf resolves the request's caller against what its path names: the
// session under its app (a route under SessionRoutes: the one place a
// session route is resolved, so a session of another app answers as one
// that does not exist, on every such route), else the operator's session
// routes (/v1/admin/sessions/{id}), else the app's ingress ({app} and {ingress}: a session
// opened there runs the ingress's target, whose settings decide the
// anonymous admission), else the app's partition ({app} and {key} under
// /partitions/: the caller's standing there), else the app ({app}), else
// the caller itself.
func (s *Server) callerOf(r *http.Request, pattern string) (domain.Caller, error) {
	ctx := r.Context()
	switch {
	case strings.HasPrefix(pattern, SessionRoutes):
		return s.deps.Callers.SessionIn(ctx, r.PathValue("app"), r.PathValue("id"))
	case r.PathValue("id") != "" && strings.HasPrefix(r.URL.Path, APIPrefix+"/admin/sessions/"):
		// the delete route: the caller is the session's, so its app is.
		// A session already gone is no error there (the delete is
		// idempotent and sweeps what a failed run left), so it falls back
		// to the caller itself.
		c, err := s.deps.Callers.Session(ctx, r.PathValue("id"))
		if domain.HasCode(err, "not_found.session") {
			return s.deps.Callers.App(ctx, "")
		}
		return c, err
	case r.PathValue("app") != "" && r.PathValue("ingress") != "":
		return s.deps.Callers.Ingress(ctx, r.PathValue("app"), r.PathValue("ingress"))
	case r.PathValue("app") != "" && r.PathValue("key") != "" && strings.HasPrefix(r.URL.Path, APIPrefix+"/apps/"+r.PathValue("app")+"/partitions/"):
		// a partition's read: the caller's standing there
		return s.deps.Callers.Partition(ctx, r.PathValue("app"), r.PathValue("key"))
	case r.PathValue("app") != "":
		return s.deps.Callers.App(ctx, r.PathValue("app"))
	}
	return s.deps.Callers.App(ctx, "")
}

// requireSupported refuses an anonymous caller at an app whose settings do
// not admit the anonymous audience: the route does not support anonymous
// callers there, so the answer is 401 before any grant is asked (the
// definition, docs/model.md §4 "Anonymous callers"). Everyone else, and an
// anonymous caller where it is supported, passes: what follows is 403.
func requireSupported(c domain.Caller) error {
	if c.Identity.IsAnonymous() && !c.AnonymousOK {
		return c.Identity.Refusal(false, "this app does not admit anonymous callers")
	}
	return nil
}

// refuseAs refuses the removed as parameter, on every route (admit): a
// client that still sends it would otherwise post as itself without a word
// (live RPG third run), and no route reads it any more. A service
// delegates with the X-Arbor-On-Behalf-Of header (auth.Delegation).
func refuseAs(r *http.Request) error {
	if !r.URL.Query().Has("as") {
		return nil
	}
	return domain.Invalid("the as parameter was removed: a service acts on behalf of someone with the X-Arbor-On-Behalf-Of header",
		domain.FieldDetail("as", "removed", "send X-Arbor-On-Behalf-Of: <subject> from a service identity instead"))
}

func mayAny(c domain.Caller, actions []domain.Action) bool {
	for _, a := range actions {
		if c.May(a) {
			return true
		}
	}
	return false
}

// serveModule serves /v1/apps/{app}/m/{module}/{rest...}
// (docs/2026-10-04-design-resource.md §1 "Routes"): the module's route is found, its
// caller and scope resolved (?session=, ?partition=), and its action
// asked of the caller (default closed: told by Caller.Refuse; a caller
// refused it reaches the module only when the module's own rule admits it,
// ModuleRoute.Admit) before the module serves it. A module never reads
// a credential.
func (s *Server) serveModule(w http.ResponseWriter, r *http.Request) error {
	return s.serveModuleAt(w, r, r.PathValue("app"), r.PathValue("module"), "/"+strings.TrimPrefix(r.PathValue("rest"), "/"))
}

// serveModuleView serves GET /v1/admin/apps/{app}/view/{module}/{rest...},
// and GET /v1/admin/apps/{app}/view/{module} as the module's route view
// (docs/2026-11-08-design-console-views.md §4): the module's own route view/{rest}, the
// console's projection of it read at the app level, as serveModule serves
// it (the route's action asked of the caller); a module with no such route
// answers not_found.route. The route table admits operators only.
func (s *Server) serveModuleView(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	path := "/view/" + strings.TrimPrefix(r.PathValue("rest"), "/")
	if path == "/view/" {
		path = "/view" // the module's own page: view/{module} with nothing after it
	}
	return s.serveModuleAt(w, r, r.PathValue("app"), r.PathValue("module"), path)
}

// serveModuleAt serves module mod's route at path (below its mount) for
// app.
func (s *Server) serveModuleAt(w http.ResponseWriter, r *http.Request, app, mod, path string) error {
	if s.deps.Modules == nil {
		return domain.NotFound("module", mod)
	}
	rt, allowed, ok := s.deps.Modules.ModuleRoute(mod, r.Method, path)
	if !ok {
		if len(allowed) > 0 {
			w.Header().Set("Allow", strings.Join(allowed, ", "))
			return domain.New(codeMethodNotAllowed, r.Method+" is not allowed on "+r.URL.Path)
		}
		return domain.NotFound("route", r.Method+" "+r.URL.Path)
	}
	q := r.URL.Query()
	access, err := s.deps.Callers.Resolve(r.Context(), usecase.ModuleRequest{
		App: app, Module: mod, Needs: rt.Needs, Session: q.Get("session"), Partition: q.Get("partition"),
	})
	if err != nil {
		return err
	}
	if err := requireSupported(access.Caller); err != nil {
		return err
	}
	if !access.Caller.May(domain.Action(rt.Action)) && (rt.Admit == nil || !rt.Admit(access)) {
		return access.Caller.Refuse(fmt.Sprintf("no role of yours is granted %q", rt.Action))
	}
	id := domain.IdentityFrom(r.Context())
	for _, scope := range rt.Scopes {
		if !scopeAllowed(id, scope) {
			return id.Refusal(false, fmt.Sprintf("scope %q required", scope))
		}
	}
	return rt.Serve(w, r, access)
}
