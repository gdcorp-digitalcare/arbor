package script

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// Host modules are what a bundle imports from `arbor:*`: capabilities the
// node provides at run time, compiled by the build as externals so the
// bundle carries a require("arbor:<name>") in place of each import. The
// registry resolves those while the bundle evaluates; afterwards `require`
// is gone again, so the sandbox stays as empty as before and a module is
// reachable only through the import a bundle declared. The shape follows
// TLDR's internal/infra/runtime/sobek/modules (the Registry and its
// install), with linking scoped to the load instead of a permanent global.

// ModulePrefix is the specifier prefix of every host module. The build must
// mark "arbor:*" external for the imports to reach the host.
const ModulePrefix = "arbor:"

// HostModule builds the exports of one module for one VM. A module is built
// at most once per VM, on its first require. Exports that are functions
// should have the shape func(sobek.FunctionCall) sobek.Value; the host wraps
// those so a panic inside becomes an exception the script can catch.
type HostModule func(h *ModuleHost) (map[string]any, error)

// ModuleHost is what a module gets to build its exports with.
type ModuleHost struct {
	VM    *sobek.Runtime
	Log   *slog.Logger // the activation's, carrying the agent facets
	Clock domain.Clock
	IDs   domain.IDGen
	// Handles is the VM's registry of opaque Go values (see Handles).
	Handles *Handles
	// Async runs fn off the VM's goroutine and returns the promise its
	// result settles, through the activation's event loop: the same path a
	// host operation takes. fn's ctx is the step's; a panic in fn rejects.
	// Outside a hook (while the bundle loads) the promise is rejected, as
	// nothing would drive it.
	Async func(fn func(ctx context.Context) (any, error)) *sobek.Promise
	// Cost records what a module operation cost, in micro-dollars: its own
	// ext record on the step (domain.CostCall{Kind: "ext", Name: name}, §1
	// "Extension cost"), named by the module (its own name, or a more
	// specific one of the module's choosing). Safe from any goroutine; a
	// negative value is dropped. Outside an activation (while the bundle
	// loads) it is a no-op, as nothing would commit it.
	Cost func(ctx context.Context, name string, micros int64)
	// Session is the activation's session (its pinned params among it);
	// nil while the build evaluates the bundle, which runs no session.
	Session *domain.Session
	// Manifest is the bundle's parsed manifest; nil while the build
	// evaluates the bundle.
	Manifest *domain.Manifest
	// Calls is the recorded-host-call seam (hostcall.go): a module that
	// reaches outside makes each call a recorded call through it. Nil
	// while the build evaluates the bundle.
	Calls *HostCalls
}

// Modules is the registry of host modules a Loader links into every VM.
// NewModules holds the built-ins; the root adds the rest (arbor:node,
// arbor:http) with Register before handing it to Options.Modules.
//
// The import is the grant (docs/model.md §5.3): a session resolves only
// the modules it pinned at creation (SessionParams.Imports, every module its
// bundle imports), and an environment that refuses one refuses the session
// instead, so a refused module never reaches the sandbox.
type Modules struct {
	mu sync.RWMutex
	m  map[string]registered
}

// registered is one module.
type registered struct {
	build HostModule
}

// NewModules returns a registry with the built-in modules: arbor:crypto and
// arbor:prompt.
func NewModules() *Modules {
	m := &Modules{m: map[string]registered{}}
	m.m[cryptoModule] = registered{build: cryptoExports}
	m.m[promptModule] = registered{build: promptExports}
	return m
}

// Register adds a module. The name must be "arbor:<name>" and not taken.
func (m *Modules) Register(name string, mod HostModule) error {
	rest, ok := strings.CutPrefix(name, ModulePrefix)
	if !ok || rest == "" || strings.ContainsAny(rest, " \t\r\n") {
		return domain.Invalid("host module name must be arbor:<name>", domain.FieldDetail("module", "name", name))
	}
	if mod == nil {
		return domain.Invalid("host module has no constructor", domain.FieldDetail("module", "nil", name))
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.m[name]; dup {
		return domain.Conflict("conflict.module", fmt.Sprintf("host module %s is already registered", name))
	}
	m.m[name] = registered{build: mod}
	return nil
}

// Names lists the registered modules, sorted.
func (m *Modules) Names() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]string, 0, len(m.m))
	for k := range m.m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// link gives vm a require() for the duration of load, resolving against
// this registry, and removes it afterwards. Each module is built once per
// VM; require returns the same exports object every time, as CommonJS does.
// pinned decides the modules a session may resolve (the ones it pinned);
// nil resolves all (the build extracting a manifest, which runs no session).
func (m *Modules) link(vm *sobek.Runtime, host *ModuleHost, pinned func(name string) bool, load func() error) error {
	m.mu.RLock()
	mods := make(map[string]registered, len(m.m))
	for k, v := range m.m {
		mods[k] = v
	}
	m.mu.RUnlock()
	built := map[string]*sobek.Object{}
	require := hostFn(vm, func(call sobek.FunctionCall) sobek.Value {
		name := call.Argument(0).String()
		if obj, ok := built[name]; ok {
			return obj
		}
		mod, ok := mods[name]
		if !ok {
			panic(vm.NewGoError(fmt.Errorf("no such module %q (host modules: %s)", name, strings.Join(m.Names(), ", "))))
		}
		if pinned != nil && !pinned(name) {
			panic(vm.NewGoError(fmt.Errorf("%s was not pinned by this session: the bundle's manifest does not import it", name)))
		}
		exports, err := mod.build(host)
		if err != nil {
			panic(vm.NewGoError(fmt.Errorf("module %s: %w", name, err)))
		}
		obj := vm.NewObject()
		for k, v := range exports {
			if fn, ok := v.(func(sobek.FunctionCall) sobek.Value); ok {
				v = hostFn(vm, fn)
			}
			if err := obj.Set(k, v); err != nil {
				panic(vm.NewGoError(fmt.Errorf("module %s: export %q: %w", name, k, err)))
			}
		}
		built[name] = obj
		return obj
	})
	if err := vm.Set("require", require); err != nil {
		return fmt.Errorf("install require: %w", err)
	}
	err := load()
	if derr := vm.GlobalObject().Delete("require"); derr != nil && err == nil {
		err = fmt.Errorf("remove require: %w", derr)
	}
	return err
}
