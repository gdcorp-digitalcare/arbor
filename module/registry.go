package module

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Registry is the modules a node offers, by name. It is the catalog's
// domain.ModuleCatalog, and what the root package wires to the loop, the
// script host, the edge and the lifecycle.
type Registry struct {
	byName map[string]Module
	names  []string
}

var _ domain.ModuleCatalog = (*Registry)(nil)

// NewRegistry registers mods. A nil module is skipped; a module whose
// name, actions or routes are malformed, or a second module of one name,
// is refused (req.invalid), so a node never builds with them.
func NewRegistry(mods ...Module) (*Registry, error) {
	r := &Registry{byName: map[string]Module{}}
	for _, m := range mods {
		if m == nil {
			continue
		}
		name := m.Name()
		if !domain.ValidModuleName(name) {
			return nil, domain.Invalid("a module's name is malformed", domain.FieldDetail("module", "format.module", fmt.Sprintf("%q: lower-case letters, digits and _, starting with a letter, at most 32 bytes", name)))
		}
		if domain.IsKernelNamespace(name) {
			return nil, domain.Invalid("a module's name is the kernel's", domain.FieldDetail("module", "reserved", fmt.Sprintf("%q names the kernel's own grants (ledger.read, session.upload)", name)))
		}
		if _, dup := r.byName[name]; dup {
			return nil, domain.Invalid("two modules of one name", domain.FieldDetail("module", "duplicate", fmt.Sprintf("module %q is registered twice", name)))
		}
		if err := checkModule(m); err != nil {
			return nil, err
		}
		r.byName[name] = m
		r.names = append(r.names, name)
	}
	sort.Strings(r.names)
	return r, nil
}

// checkModule refuses actions outside the module's name, and routes with
// no method, a path not under the mount, an unknown need, or an action the
// module does not add.
func checkModule(m Module) error {
	name := m.Name()
	actions := map[string]bool{}
	for _, a := range m.Actions() {
		if !domain.ValidModuleAction(a.Name) || domain.ModuleOfAction(a.Name) != name {
			return domain.Invalid("a module's action is malformed", domain.FieldDetail("module."+name+".actions", "format.action", fmt.Sprintf("%q: an action is %q", a.Name, name+".<verb>")))
		}
		actions[a.Name] = true
	}
	for _, rt := range m.Routes() {
		field := "module." + name + ".routes"
		switch {
		case rt.Method == "" || strings.ToUpper(rt.Method) != rt.Method:
			return domain.Invalid("a module route has no method", domain.FieldDetail(field, "format.method", fmt.Sprintf("%q %q", rt.Method, rt.Path)))
		case !strings.HasPrefix(rt.Path, "/"):
			return domain.Invalid("a module route's path is relative to its mount", domain.FieldDetail(field, "format.path", rt.Path+": starts with /"))
		case !actions[rt.Action]:
			return domain.Invalid("a module route checks an action the module does not add", domain.FieldDetail(field, "unknown_action", fmt.Sprintf("%s %s: %q", rt.Method, rt.Path, rt.Action)))
		case rt.Handler == nil:
			return domain.Invalid("a module route has no handler", domain.FieldDetail(field, "required", rt.Method+" "+rt.Path))
		}
		switch rt.Needs {
		case "", domain.ModuleNeedsApp, domain.ModuleNeedsPartition, domain.ModuleNeedsSession, domain.ModuleNeedsAny, domain.ModuleNeedsOperator:
		default:
			return domain.Invalid("a module route needs an unknown scope", domain.FieldDetail(field, "enum", rt.Needs+" (app | partition | session | any | operator)"))
		}
	}
	return nil
}

// Names is the registered modules' names, sorted.
func (r *Registry) Names() []string {
	if r == nil {
		return nil
	}
	return slices.Clone(r.names)
}

// Get is the module of that name.
func (r *Registry) Get(name string) (Module, bool) {
	if r == nil {
		return nil, false
	}
	m, ok := r.byName[name]
	return m, ok
}

// Settings is every registered module's section of the configuration
// (Module.Settings), by the modules' names: what the root composes into the
// configuration's walk.
func (r *Registry) Settings() []Settings {
	var out []Settings
	for _, name := range r.Names() {
		if s := r.byName[name].Settings(); s != nil {
			out = append(out, *s)
		}
	}
	return out
}

// Infos is every module as GET /v1/capabilities lists it, by name.
func (r *Registry) Infos() []domain.ModuleInfo {
	out := []domain.ModuleInfo{}
	for _, name := range r.Names() {
		out = append(out, InfoOf(r.byName[name]))
	}
	return out
}

// InfoOf is a module's actions and views.
func InfoOf(m Module) domain.ModuleInfo {
	info := domain.ModuleInfo{Name: m.Name(), Actions: []domain.ModuleActionInfo{}, Views: []domain.ModuleView{}}
	info.Actions = append(info.Actions, m.Actions()...)
	for _, v := range m.Views() {
		v.Columns = slices.Clone(v.Columns)
		info.Views = append(info.Views, v)
	}
	return info
}

// Accept checks each declaration against the module it names
// (domain.ModuleCatalog): a module the node lacks is a field detail
// uses.<name> unknown_module; a declaration the module refuses is its
// error's details under uses.<name> (or one detail with its message).
func (r *Registry) Accept(uses map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	if len(uses) == 0 {
		return nil, nil
	}
	names := make([]string, 0, len(uses))
	for k := range uses {
		names = append(names, k)
	}
	sort.Strings(names)
	out := map[string]json.RawMessage{}
	var details []domain.Detail
	for _, name := range names {
		field := "uses." + name
		m, ok := r.Get(name)
		if !ok {
			details = append(details, domain.FieldDetail(field, "unknown_module", fmt.Sprintf("this node has no module %q (it offers: %s)", name, offered(r.Names()))))
			continue
		}
		decl := uses[name]
		if len(decl) == 0 {
			decl = json.RawMessage(`null`)
		}
		d, err := m.Declare(decl)
		if err != nil {
			details = append(details, declareDetails(field, err)...)
			continue
		}
		if len(d) == 0 {
			d = json.RawMessage(`null`)
		}
		out[name] = append(json.RawMessage(nil), d...)
	}
	if len(details) > 0 {
		return nil, domain.Invalid("the bundle declares modules this node does not accept", details...)
	}
	return out, nil
}

func offered(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return strings.Join(names, ", ")
}

// declareDetails places a module's refusal under field: its own details
// re-rooted there, or one detail carrying its message.
func declareDetails(field string, err error) []domain.Detail {
	de := domain.As(err)
	if de != nil && len(de.Details) > 0 {
		out := make([]domain.Detail, 0, len(de.Details))
		for _, d := range de.Details {
			if d.Field == "" {
				d.Field = field
			} else {
				d.Field = field + "." + d.Field
			}
			out = append(out, d)
		}
		return out
	}
	msg := err.Error()
	if de != nil {
		msg = de.Reason
	}
	return []domain.Detail{domain.FieldDetail(field, "declaration", msg)}
}

// Match finds the module route a request names: method and the path below
// the module's mount ("/items/7"); the values of its {name} segments.
func Match(m Module, method, path string) (Route, map[string]string, bool) {
	if method == http.MethodHead {
		method = http.MethodGet
	}
	for _, rt := range m.Routes() {
		if rt.Method != method {
			continue
		}
		if vals, ok := matchPath(rt.Path, path); ok {
			return rt, vals, true
		}
	}
	return Route{}, nil, false
}

// MethodsAt is the methods some route of m answers at path, for an Allow
// header; none means no route has the path.
func MethodsAt(m Module, path string) []string {
	var out []string
	for _, rt := range m.Routes() {
		if _, ok := matchPath(rt.Path, path); ok && !slices.Contains(out, rt.Method) {
			out = append(out, rt.Method)
		}
	}
	sort.Strings(out)
	return out
}

// matchPath matches a route pattern against a path: literal segments,
// {name} (one non-empty segment) and a final {name...} (the rest, possibly
// empty).
func matchPath(pattern, path string) (map[string]string, bool) {
	ps := strings.Split(strings.TrimPrefix(pattern, "/"), "/")
	xs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	vals := map[string]string{}
	for i, p := range ps {
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "...}") && i == len(ps)-1 {
			if i < len(xs) {
				vals[p[1:len(p)-4]] = strings.Join(xs[i:], "/")
			} else {
				vals[p[1:len(p)-4]] = ""
			}
			return vals, true
		}
		if i >= len(xs) {
			return nil, false
		}
		if strings.HasPrefix(p, "{") && strings.HasSuffix(p, "}") {
			if xs[i] == "" {
				return nil, false
			}
			vals[p[1:len(p)-1]] = xs[i]
			continue
		}
		if p != xs[i] {
			return nil, false
		}
	}
	return vals, len(ps) == len(xs)
}

// Serve runs a module route for a resolved request: the action check first
// (default closed: a caller the route's action is not granted to, and the
// route's Admit does not admit, is refused before the handler runs:
// auth.unauthenticated for an anonymous caller, auth.forbidden otherwise),
// then the handler, with the route's
// {name} values readable through r.PathValue. The edge writes a returned
// error as the envelope. The partition claim holds whoever the caller is
// (domain.Identity.StandsIn): the place the route lands in is the
// resolved scope's partition (a session's or a partition's), or at the
// app scope the partition the request names (?partition=); an app-scoped
// request naming a session (?session=) is the resolver's to judge
// (usecase.Callers.Resolve read the session).
func Serve(w http.ResponseWriter, r *http.Request, rt Route, vals map[string]string, req Request) error {
	if !rt.Admits(req) {
		return req.Caller.Refuse(fmt.Sprintf("no role of yours is granted %q", rt.Action))
	}
	for _, scope := range rt.Scopes {
		if !req.Caller.Identity.Holds(scope) {
			return req.Caller.Identity.Refusal(false, fmt.Sprintf("scope %q required", scope))
		}
	}
	if err := standsIn(r, req); err != nil {
		return err
	}
	for k, v := range vals {
		r.SetPathValue(k, v)
	}
	return rt.Handler(w, r, req)
}

// standsIn is Serve's partition claim check (domain.Identity.StandsIn).
func standsIn(r *http.Request, req Request) error {
	id := req.Caller.Identity
	if id.Partition == "" {
		return nil
	}
	if req.Scope.Partition != "" || req.Scope.Session != "" {
		return id.StandsIn(req.Scope.Partition)
	}
	q := r.URL.Query()
	if q.Get("session") != "" && q.Get("partition") == "" {
		return nil
	}
	return id.StandsIn(q.Get("partition"))
}
