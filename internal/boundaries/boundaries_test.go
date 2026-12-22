// Package boundaries holds the import rules of the module as a test, so the
// layering in CLAUDE.md is enforced rather than remembered.
package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const module = "github.com/loaapp/arbor"

// allowed lists, per package prefix, the Arbor packages its non-test code
// may import. A package not listed (the root package, cli, arbortest, ui)
// may import anything exported (but never internal/, see
// TestExportedPackagesNeverImportInternal). The most specific prefix wins.
var allowed = map[string][]string{
	"domain":    {"domain"},
	"telemetry": {},
	// the telemetry read's contract suites see telemetry alone; the fleet's
	// implementations (traces and metric series shared through the
	// ephemeral store, docs/2026-11-10-design-telemetry-read.md) see it and domain
	"telemetry/telemetrytest": {"telemetry"},
	"telemetry/fleet":         {"domain", "telemetry"},
	// the edge's authentication reads the directory (who may sign in)
	"auth": {"domain", "directory"},
	// the authenticators' contract suite (docs/2026-11-11-design-identity.md §2.4)
	// sees domain.Authenticator alone
	"auth/authtest": {"domain"},
	// the generic OIDC implementation (docs/2026-11-11-design-identity.md §4) sees
	// domain and the node's egress guard (the workspace module's, its key set's fetches), never the
	// rest of auth or the directory; its fake issuer imports nothing of ours
	// (the provider's tests wire the two). TestJOSEStaysApart holds go-jose
	// to the packages joseImporters lists
	"auth/oidc":            {"domain"},
	"auth/oidc/fakeissuer": {},
	// the token source (docs/2026-11-11-design-identity.md §9): domain and the node's
	// egress guard, never the secret plane (the root implements its Keys
	// over it) or telemetry (the root records on the transport it hands
	// the source); its contract suites see domain and tokens
	"tokens":            {"domain"},
	"tokens/tokenstest": {"domain", "tokens"},
	// the credential sources (docs/2026-12-20-design-credential-sources.md): the shared cache and
	// its in-memory implementation see domain alone, and so does the contract suite;
	// the exec kind also the cache it plugs into. TestCredentialsSpawnNoProcessOutsideExec
	// holds os/exec to credentials/exec
	"credentials":                 {"domain"},
	"credentials/credentialstest": {"domain"},
	"credentials/exec":            {"domain", "credentials"},
	// the AWS kind (aws_web_identity): domain and the cache it plugs into, and the
	// AWS SDK; TestSTSClientStaysApart holds the STS client to it
	"credentials/awsfed": {"domain", "credentials"},
	// use cases span the kernel, the catalog (session creation reads it; the
	// operator's catalog routes) and the directory (the identity routes);
	// the views read the nodes' metric samples in telemetry's format; the
	// step's drawer diffs two state documents (jsonmerge, which imports
	// nothing of ours)
	"usecase": {"domain", "catalog", "directory", "telemetry", "jsonmerge"},
	// the catalog and the directory are planes beside the kernel
	// (docs/2026-10-04-design-catalog.md 5b, 5c): each sees domain only, its stores and
	// its contract suite see it and domain
	"catalog":                 {"domain", "jsonmerge"},
	"catalog/store":           {"domain", "catalog", "storeerr"},
	"catalog/catalogtest":     {"domain", "catalog"},
	"directory":               {"domain"},
	"directory/store":         {"domain", "directory", "storeerr"},
	"directory/directorytest": {"domain", "directory"},
	// a module's packages see the module interface; the module package
	// itself (exact, below) sees domain alone
	"module": {"domain", "module"},
	// a module's stores: its own package and the drivers (TestModulesStayApart
	// keeps a module from importing another); like every SQL store, the
	// classifier of its driver's errors (storeerr)
	"module/memory/store": {"domain", "module/memory", "storeerr"},
	// the artifacts module also uses the generic packages moved out of
	// domain (they import nothing of ours); its stores, its own package
	"module/artifacts":       {"domain", "module", "jsonmerge", "jsonschema", "textindex"},
	"module/artifacts/store": {"domain", "module/artifacts", "storeerr"},
	// the console module merges a patch over a draft (RFC 7386); no store
	"module/console": {"domain", "module", "jsonmerge"},
	// the outbound module checks a webhook's address with the node's guard;
	// its stores, its own package
	"module/outbound":       {"domain", "module"},
	"module/outbound/store": {"domain", "module/outbound", "storeerr"},
	// the schedules module fires through a hook the root hands it (a post
	// to a partition); its stores, its own package
	"module/schedules":       {"domain", "module"},
	"module/schedules/store": {"domain", "module/schedules", "storeerr"},
	// an eval's checks (docs/2026-10-21-design-eval.md §7) read domain's canonical
	// reading of a session's steps, and nothing else
	"module/quality/check": {"domain"},
	// an eval's matcher (docs/2026-11-08-design-eval-v2.md §4) reads a ledger's rows
	// and domain's canonical reading of its steps, and nothing else
	"module/quality/match": {"domain"},
	// the quality module captures a prefix and runs its replays through hooks
	// the root hands it (the archive file of a session, the run's host) and
	// judges them with its own checks; its stores, its own package
	"module/quality":       {"domain", "module", "module/quality/check", "module/quality/match"},
	"module/quality/store": {"domain", "module/quality", "storeerr"},
	// the coding module runs git and works on files on the node's side
	// through its own packages; its stores, its own package
	"module/coding": {"domain", "module", "module/coding/control", "module/coding/provision", "module/coding/remote"},
	// The workspace engine, its leaves, its error (fault) and its state are
	// another module's (github.com/loaapp/workspace):
	// TestTheWorkspaceModuleIsImportedWhereListed holds which package here
	// imports which of its packages. The engine keeps no row: the module's
	// own store (coding.Store: the workspaces, the approvals, the held
	// waits) and its suite stay with the module, its stores on the drivers'
	// classifier
	"module/coding/store":     {"domain", "module/coding", "storeerr"},
	"module/coding/storetest": {"domain", "module/coding"},
	// what an embedder of the engine keeps around it (the held waits, the
	// wire names the engine dropped, the shell's approval, the words of the
	// next call): the engine's alone, nothing of Arbor's
	"module/coding/host": {},
	// the translation between the actor's operations and a workspace host's
	// tools: the engine's reply types (the workspace module's, see
	// workspaceImports) and domain's errors; the module will import it, so
	// it never imports the module
	"module/coding/remote": {"domain"},
	// the stand-in Workspace daemon (a test helper): the control routes'
	// stand-in beside it, so that two cannot disagree, and the tool decision
	// of the tests; of the workspace module, workspaceImports says which
	"module/coding/daemontest": {"module/coding/control/controltest", "tooltest"},
	// the connections module runs the OAuth flow over the secret plane and
	// the recipes the root hands it; its stores, its own package; its
	// shipped recipes and its test provider see domain alone
	"module/connections":              {"domain", "module"},
	"module/connections/store":        {"domain", "module/connections", "storeerr"},
	"module/connections/recipes":      {"domain"},
	"module/connections/fakeprovider": {"domain"},
	// the archive file's format (docs/2026-10-04-design-archive.md §2): domain's rows
	// in and out, nothing else
	"archive":   {"domain"},
	"jsonmerge": {},
	// the classifier of a SQL driver's errors every store's helper calls:
	// the classes import nothing of ours, each driver's rules the classes
	// (and their own driver)
	"storeerr":           {},
	"storeerr/sqliteerr": {"storeerr"},
	"storeerr/pgerr":     {"storeerr"},
	"storeerr/rediserr":  {"storeerr"},
	// the Uplink (docs/uplink-protocol.md §13.1): the contract imports
	// nothing of ours; the reference edge and the conformance suite see it
	// alone (TestUplinkStaysApart holds them to exactly that, and the
	// WebSocket library to the packages websocketImporters lists)
	"uplink/edge":       {"uplink"},
	"uplink/uplinktest": {"uplink"},
	"jsonschema":        {},
	"textindex":         {},
	"store/memory":      {"domain"},
	"store/postgres":    {"domain", "storeerr"},
	"store/sqlite":      {"domain", "storeerr"},
	"store/redis":       {"domain", "storeerr", "storeerr/rediserr"},
	"store/localfs":     {"domain"},
	"store/routed":      {"domain"},
	"runtime":           {"domain", "telemetry"},
	"script":            {"domain", "telemetry", "script", "jsonschema", "textindex"},
	"httpapi":           {"domain", "telemetry", "usecase", "catalog", "directory"},
	// arbor:node, the node's own API from actor code (docs/2026-10-11-design-node.md):
	// a host module over the use cases, which the root shapes as the API's
	// views; never the edge itself, never a store
	"nodemod": {"domain", "script", "usecase", "catalog", "telemetry"},
	// the provider registry resolves a config's secret references against
	// the node's environment (secrets), which domain no longer reads
	"model":   {"domain", "model", "telemetry", "secrets", "third_party/gobreaker"},
	"secrets": {"domain"},
	// the secret plane's stores and their suite: the plane's record, and
	// domain
	"secrets/store":     {"domain", "secrets", "storeerr"},
	"secrets/storetest": {"domain", "secrets"},
	"model/exchange":    {"domain"},
	// the provider registry fills a header from a credential source on the
	// request (docs/2026-12-20-design-credential-sources.md): it holds the contract
	// (domain.CredentialSource) and never the cache (credentials), the token
	// source (tokens) or a process (os/exec); the root hands it the sources
	"model/providers": {"domain", "model", "model/anthropic", "model/chat", "model/responses", "secrets"},
	// the loop holds a tool's result to its output schema (jsonschema
	// imports nothing of ours)
	"loop":        {"domain", "model", "telemetry", "jsonschema"},
	"tools":       {"domain", "tools"},
	"third_party": {"third_party"},
}

// exact lists the packages whose rule is theirs alone: it applies to the
// package itself, never to the packages under it, and the package may not
// import its own subpackages. The module interface sees domain and nothing
// else; every module lives under it, so the prefix rule (and the freedom
// to import a subpackage) would let it import any of them.
var exact = map[string][]string{
	"module": {"domain"},
	"uplink": {},
}

type pkgImports struct {
	code, tests map[string]bool // Arbor import paths, module prefix stripped
}

// scan parses every Go file under the module root and records, per package
// directory, the Arbor packages its code and its tests import.
func scan(t *testing.T) map[string]*pkgImports {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not found at %s: %v", root, err)
	}
	out := map[string]*pkgImports{}
	fset := token.NewFileSet()
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			switch {
			case rel == "refs", rel == "depcheck", rel == "sdk", rel == "examples",
				strings.HasPrefix(d.Name(), ".") && rel != ".", d.Name() == "node_modules", d.Name() == "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		p := out[dir]
		if p == nil {
			p = &pkgImports{code: map[string]bool{}, tests: map[string]bool{}}
			out[dir] = p
		}
		for _, im := range f.Imports {
			v, _ := strconv.Unquote(im.Path.Value)
			if v != module && !strings.HasPrefix(v, module+"/") {
				continue
			}
			v = strings.TrimPrefix(strings.TrimPrefix(v, module), "/")
			if strings.HasSuffix(path, "_test.go") {
				p.tests[v] = true
			} else {
				p.code[v] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func under(pkg, prefix string) bool { return pkg == prefix || strings.HasPrefix(pkg, prefix+"/") }

func sorted(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// An exported package is part of the framework's public surface: it can
// never depend on internal/, in code or in tests, so it and its test suites
// build and run from outside this module.
func TestExportedPackagesNeverImportInternal(t *testing.T) {
	for dir, p := range scan(t) {
		if under(dir, "internal") || under(dir, "cmd") {
			continue
		}
		for _, set := range []map[string]bool{p.code, p.tests} {
			for _, im := range sorted(set) {
				if under(im, "internal") {
					t.Errorf("%s imports %s: exported packages must not import internal/", dir, im)
				}
			}
		}
	}
}

// The layering: domain and telemetry import nothing of ours; the kernel's
// stores see only domain; the catalog and the directory see domain, their
// stores them and domain; auth sees domain and the directory; use cases see
// domain, the catalog, the directory and telemetry; the runtime sees domain and
// telemetry and never a store, the catalog, the script host, or the edge
// (nor do the loop and the script host see the catalog: the engine reads
// the session's pinned definition, and code by digest through
// domain.CodeSource).
func TestLayering(t *testing.T) {
	pkgs := scan(t)
	for dir, p := range pkgs {
		if only, ok := exact[dir]; ok {
			for _, im := range sorted(p.code) {
				ok := false
				for _, a := range only {
					ok = ok || under(im, a)
				}
				if !ok {
					t.Errorf("%s imports %s: %s may import only %v", dir, im, dir, only)
				}
			}
			continue
		}
		best := ""
		for prefix := range allowed {
			if under(dir, prefix) && len(prefix) > len(best) {
				best = prefix
			}
		}
		if best == "" {
			continue
		}
		for _, im := range sorted(p.code) {
			ok := under(im, dir) // a package may import its own subpackages
			for _, a := range allowed[best] {
				ok = ok || under(im, a)
			}
			if !ok {
				t.Errorf("%s imports %s: %s may import only %v", dir, im, best, allowed[best])
			}
		}
	}
	for _, must := range []string{".", "domain", "runtime", "store/memory", "store/postgres", "store/routed", "store/localfs", "store/redis", "httpapi", "script", "usecase", "telemetry", "telemetry/telemetrytest", "telemetry/fleet", "auth", "auth/authtest", "auth/oidc", "auth/oidc/fakeissuer", "tokens", "tokens/tokenstest", "credentials", "credentials/credentialstest", "credentials/exec", "model", "model/chat", "model/responses", "model/anthropic", "model/price", "model/breaker", "model/gateway", "model/providers", "model/exchange", "loop", "store/sqlite", "tools", "tools/mcp", "ui", "behavior/echo", "cli", "cli/soak", "arbortest", "apps",
		"module/memory", "module/memory/storetest", "module/memory/store/memory", "module/memory/store/sqlite", "module/memory/store/postgres",
		"module/artifacts", "module/artifacts/storetest", "module/artifacts/store/memory", "module/artifacts/store/sqlite", "module/artifacts/store/postgres",
		"module/outbound", "module/outbound/storetest", "module/outbound/store/memory", "module/outbound/store/sqlite", "module/outbound/store/postgres",
		"module/schedules", "module/schedules/storetest", "module/schedules/store/memory", "module/schedules/store/sqlite", "module/schedules/store/postgres",
		"module/quality", "module/quality/storetest", "module/quality/store/memory", "module/quality/store/sqlite", "module/quality/store/postgres",
		"module/coding", "module/coding/storetest", "module/coding/store/memory", "module/coding/store/sqlite", "module/coding/store/postgres", "module/coding/host",
		"module/coding/provision", "module/coding/provision/provisiontest", "module/coding/provision/docker", "module/coding/control", "module/coding/control/controltest", "module/coding/daemontest", "module/coding/remote",
		"module/connections", "module/connections/recipes", "module/connections/storetest", "module/connections/store/memory", "module/connections/store/sqlite", "module/connections/store/postgres",
		"module/console", "module/quality/check", "module/quality/match", "nodemod",
		"jsonmerge", "jsonschema", "textindex", "secrets", "secrets/storetest", "secrets/store/memory", "secrets/store/sqlite", "secrets/store/postgres", "archive",
		"storeerr", "storeerr/sqliteerr", "storeerr/pgerr", "storeerr/rediserr",
		"uplink", "uplink/edge", "uplink/uplinktest",
		"catalog", "catalog/catalogtest", "catalog/store/memory", "catalog/store/sqlite", "catalog/store/postgres",
		"directory", "directory/directorytest", "directory/store/memory", "directory/store/sqlite", "directory/store/postgres"} {
		if pkgs[must] == nil {
			t.Errorf("package %s not found: the boundary rules no longer match the layout", must)
		}
	}
}

// A resource module (module/<name> and everything under it) reaches the
// node through the module interface and domain only: it never imports
// another module, in code or in tests (docs/2026-10-04-design-resource.md §1). The
// module interface (package module) and its test kit (module/moduletest)
// belong to no module and import none.
func TestModulesStayApart(t *testing.T) {
	nameOf := func(pkg string) string {
		rest, ok := strings.CutPrefix(pkg, "module/")
		if !ok {
			return ""
		}
		name, _, _ := strings.Cut(rest, "/")
		if name == "moduletest" {
			return ""
		}
		return name
	}
	for dir, p := range scan(t) {
		own := nameOf(dir)
		if own == "" && dir != "module" && !under(dir, "module/moduletest") {
			continue
		}
		for _, set := range []map[string]bool{p.code, p.tests} {
			for _, im := range sorted(set) {
				if other := nameOf(im); other != "" && other != own {
					t.Errorf("%s imports %s: a module never imports another module", dir, im)
				}
			}
		}
	}
}

// coordinationStoreAllowed is where the union of the store interfaces may
// be named as a struct field or a function parameter: the composition root
// (the root package), the stores' own packages, the contract suite's entry
// point and the test harness. Everyone else declares the one or two of the
// kernel's eight interfaces it uses (docs/2026-10-04-design-catalog.md §2).
var coordinationStoreAllowed = []string{".", "store", "domain/coordtest", "arbortest"}

// The kernel's store is eight interfaces, and a consumer takes the ones it
// uses: no package but the root, the stores, the contract suite and
// arbortest holds domain.CoordinationStore in a struct field or takes it as
// a parameter (tests may).
func TestCoordinationStoreOnlyAtTheRoot(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	names := func(e ast.Expr, inDomain bool) bool {
		found := false
		ast.Inspect(e, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := x.X.(*ast.Ident); ok && id.Name == "domain" && x.Sel.Name == "CoordinationStore" {
					found = true
				}
			case *ast.Ident:
				if inDomain && x.Name == "CoordinationStore" {
					found = true
				}
			}
			return !found
		})
		return found
	}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "refs" || rel == "depcheck" || rel == "sdk" || rel == "examples" ||
				(strings.HasPrefix(d.Name(), ".") && rel != ".") || d.Name() == "node_modules" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		for _, a := range coordinationStoreAllowed {
			if dir == a || (a != "." && under(dir, a)) {
				return nil
			}
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		inDomain := f.Name.Name == "domain"
		check := func(fl *ast.FieldList, what string) {
			if fl == nil {
				return
			}
			for _, fld := range fl.List {
				if names(fld.Type, inDomain) {
					t.Errorf("%s: %s names domain.CoordinationStore in a %s: take the interfaces it uses", fset.Position(fld.Pos()), dir, what)
				}
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.StructType:
				check(x.Fields, "struct field")
			case *ast.FuncType:
				check(x.Params, "parameter")
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// websocketLibrary is the WebSocket the Uplink rides, an established
// library: a standard protocol is never hand-written where real traffic
// flows.
const websocketLibrary = "github.com/coder/websocket"

// websocketImporters are the packages that may import websocketLibrary, in
// code or in tests: the reference edge and the conformance suite (and
// uplink/client, the node's side, when it is built). Every one listed
// imports it.
var websocketImporters = map[string]bool{"uplink/edge": true, "uplink/uplinktest": true}

// The Uplink's packages stay apart (docs/uplink-protocol.md §13.1): the
// reference edge and the conformance suite import exactly the contract of
// ours (never each other, the suite being handed an edge by its tests),
// and only they import the WebSocket library.
func TestUplinkStaysApart(t *testing.T) {
	for dir, p := range scan(t) {
		if dir == "uplink/edge" || dir == "uplink/uplinktest" {
			for _, im := range sorted(p.code) {
				if im != "uplink" {
					t.Errorf("%s imports %s: it may import only uplink of ours", dir, im)
				}
			}
		}
	}
	fset, files := parseModule(t)
	seen := map[string]bool{}
	for _, gf := range files {
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p != websocketLibrary && !strings.HasPrefix(p, websocketLibrary+"/") {
				continue
			}
			if websocketImporters[gf.dir] {
				seen[gf.dir] = true
				continue
			}
			t.Errorf("%s: imports %s: the WebSocket library is the Uplink's edge and suite's alone (websocketImporters)", fset.Position(imp.Pos()), p)
		}
	}
	for dir := range websocketImporters {
		if !seen[dir] {
			t.Errorf("websocketImporters lists %s, which no longer imports %s: drop it from the list", dir, websocketLibrary)
		}
	}
}

// joseLibrary is the JOSE an outside issuer's tokens and key sets go
// through (docs/2026-11-11-design-identity.md §4.2): an established library, never a
// JWT, a JWK or a signature parsed by hand. The node's own tokens stay on
// golang-jwt (auth/issuer.go).
const joseLibrary = "github.com/go-jose/go-jose/v4"

// joseImporters are the packages that may import joseLibrary (or one of
// its subpackages), in code or in tests: the generic OIDC implementation
// and its fake issuer, and the token source (its client assertion). Every
// one listed imports it.
var joseImporters = map[string]bool{"auth/oidc": true, "auth/oidc/fakeissuer": true, "tokens": true}

// Only the listed packages import go-jose.
func TestJOSEStaysApart(t *testing.T) {
	fset, files := parseModule(t)
	seen := map[string]bool{}
	for _, gf := range files {
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p != joseLibrary && !strings.HasPrefix(p, joseLibrary+"/") {
				continue
			}
			if joseImporters[gf.dir] {
				seen[gf.dir] = true
				continue
			}
			t.Errorf("%s: imports %s: go-jose is the outside issuer's packages' alone (joseImporters)", fset.Position(imp.Pos()), p)
		}
	}
	for dir := range joseImporters {
		if !seen[dir] {
			t.Errorf("joseImporters lists %s, which no longer imports %s: drop it from the list", dir, joseLibrary)
		}
	}
}

// credentialExecImporters are the packages under credentials/ that may import
// os/exec, in code or in tests: the exec kind, which runs a configured command
// inside the directory the node allows (docs/2026-12-20-design-credential-sources.md).
// The cache, its in-memory implementation and the contract suite start no process.
var credentialExecImporters = map[string]bool{"credentials/exec": true}

// Under credentials/, only credentials/exec imports os/exec.
func TestCredentialsSpawnNoProcessOutsideExec(t *testing.T) {
	fset, files := parseModule(t)
	seen := map[string]bool{}
	for _, gf := range files {
		if gf.dir != "credentials" && !strings.HasPrefix(gf.dir, "credentials/") {
			continue
		}
		for _, imp := range gf.f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p != "os/exec" {
				continue
			}
			if credentialExecImporters[gf.dir] {
				seen[gf.dir] = true
				continue
			}
			t.Errorf("%s: imports os/exec: only credentials/exec may start a process (credentialExecImporters)", fset.Position(imp.Pos()))
		}
	}
	for dir := range credentialExecImporters {
		if !seen[dir] {
			t.Errorf("credentialExecImporters lists %s, which no longer imports os/exec: drop it from the list", dir)
		}
	}
}

// dockerLibraries are the engine's own Go packages, the Docker API client
// and what it is made of (docs/2026-12-15-design-remote-workspaces.md §4): the
// client is Docker's, never a hand-written one for the engine's API, and
// never the docker executable.
var dockerLibraries = []string{"github.com/moby/moby/", "github.com/docker/docker/", "github.com/containerd/errdefs"}

// dockerImporters are the packages that may import dockerLibraries, in code
// or in tests: the Docker backend of the coding module's provisioner. Every
// one listed imports one.
var dockerImporters = map[string]bool{"module/coding/provision/docker": true}

// Only the Docker backend imports the Docker client: the coding module, the
// provisioner's interface, its in-memory implementation and the control
// client are reached by a node that has no Docker.
func TestDockerClientStaysApart(t *testing.T) {
	fset, files := parseModule(t)
	seen := map[string]bool{}
	for _, gf := range files {
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			lib := false
			for _, l := range dockerLibraries {
				lib = lib || strings.HasPrefix(p, l)
			}
			if !lib {
				continue
			}
			if dockerImporters[gf.dir] {
				seen[gf.dir] = true
				continue
			}
			t.Errorf("%s: imports %s: the Docker client is the Docker backend's alone (dockerImporters)", fset.Position(imp.Pos()), p)
		}
	}
	for dir := range dockerImporters {
		if !seen[dir] {
			t.Errorf("dockerImporters lists %s, which no longer imports the Docker client: drop it from the list", dir)
		}
	}
}

// awsAgentCoreLibraries are the AWS SDK's packages of Amazon Bedrock AgentCore
// Runtime: its service client, and the SigV4 signer that signs the requests to a
// session. The SDK's other packages the node links for
// its own reasons (the S3 artifact store, the credential chain) are not listed.
var awsAgentCoreLibraries = []string{"github.com/aws/aws-sdk-go-v2/service/bedrockagentcore", "github.com/aws/aws-sdk-go-v2/aws/signer/v4"}

// awsAgentCoreImporters are the packages that may import awsAgentCoreLibraries,
// in code or in tests: the AgentCore backend of the coding module's provisioner and
// its test double of the front door that checks a signature. Every one listed imports one.
var awsAgentCoreImporters = map[string]bool{"module/coding/provision/agentcore": true, "module/coding/provision/agentcore/agentcoretest": true}

// Only the AgentCore backend imports the AgentCore client and signer: the coding
// module, the provisioner's interface, its in-memory implementation, the control
// client and the root are reached by a node with no AWS account.
func TestAWSClientStaysApart(t *testing.T) {
	fset, files := parseModule(t)
	seen := map[string]bool{}
	for _, gf := range files {
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			lib := false
			for _, l := range awsAgentCoreLibraries {
				lib = lib || p == l || strings.HasPrefix(p, l+"/")
			}
			if !lib {
				continue
			}
			if awsAgentCoreImporters[gf.dir] {
				seen[gf.dir] = true
				continue
			}
			t.Errorf("%s: imports %s: the AgentCore client and signer are the AgentCore backend's alone (awsAgentCoreImporters)", fset.Position(imp.Pos()), p)
		}
	}
	for dir := range awsAgentCoreImporters {
		if !seen[dir] {
			t.Errorf("awsAgentCoreImporters lists %s, which no longer imports the AgentCore client: drop it from the list", dir)
		}
	}
}

// awsSTSLibrary is the AWS SDK's STS service client, whose GetWebIdentityToken
// the aws_web_identity credential kind calls, and awsSTSImporters the packages
// that may import it, in code or in tests: the kind alone. The node's other
// reasons for the SDK (the credential chain, S3, AgentCore) do not need it.
const awsSTSLibrary = "github.com/aws/aws-sdk-go-v2/service/sts"

var awsSTSImporters = map[string]bool{"credentials/awsfed": true}

// Only credentials/awsfed imports the STS client: the node's other credential
// sources, the model registry and the root are reached by a node with no AWS account.
func TestSTSClientStaysApart(t *testing.T) {
	fset, files := parseModule(t)
	seen := map[string]bool{}
	for _, gf := range files {
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p != awsSTSLibrary && !strings.HasPrefix(p, awsSTSLibrary+"/") {
				continue
			}
			if awsSTSImporters[gf.dir] {
				seen[gf.dir] = true
				continue
			}
			t.Errorf("%s: imports %s: the STS client is the aws_web_identity credential kind's alone (awsSTSImporters)", fset.Position(imp.Pos()), p)
		}
	}
	for dir := range awsSTSImporters {
		if !seen[dir] {
			t.Errorf("awsSTSImporters lists %s, which no longer imports the STS client: drop it from the list", dir)
		}
	}
}

// The classifier of a driver's errors (storeerr) keeps each driver to its
// own package, in code and in tests, so a SQLite store never links pgx, a
// Postgres store never links SQLite and neither links the Redis client:
// storeerr itself imports none of them, storeerr/sqliteerr no pgx and no
// Redis client, storeerr/pgerr no SQLite and no Redis client,
// storeerr/rediserr (go-redis) neither SQL driver.
func TestStoreErrDriversStayApart(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	refused := map[string][]string{
		"storeerr":           {"github.com/jackc/", "modernc.org/", "github.com/redis/"},
		"storeerr/sqliteerr": {"github.com/jackc/", "github.com/redis/"},
		"storeerr/pgerr":     {"modernc.org/", "github.com/redis/"},
		"storeerr/rediserr":  {"github.com/jackc/", "modernc.org/"},
	}
	fset := token.NewFileSet()
	for dir, prefixes := range refused {
		files, err := filepath.Glob(filepath.Join(root, dir, "*.go"))
		if err != nil {
			t.Fatal(err)
		}
		if len(files) == 0 {
			t.Errorf("package %s not found: the rule no longer matches the layout", dir)
		}
		for _, path := range files {
			f, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, im := range f.Imports {
				v, _ := strconv.Unquote(im.Path.Value)
				for _, p := range prefixes {
					if strings.HasPrefix(v, p) {
						t.Errorf("%s imports %s: %s keeps to its own driver", filepath.Base(path), v, dir)
					}
				}
			}
		}
	}
}
