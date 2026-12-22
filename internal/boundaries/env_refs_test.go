package boundaries

import (
	"go/ast"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The node's process environment is read for an app's reference in one
// place: secrets.Env, bounded by the operator's list (--env-refs). The doors
// that read it otherwise are the node's own, listed here with why; a new one
// says so here and in its test, never beside it. Change the test and this
// list together, never one alone.
//
//   - secrets: Env, ResolveRef's "${NAME}" through the resolver's EnvReader,
//     and ResolveRootRef (the node's own read of its root key)
//   - the root: planes.go (the root key's read), http_module.go (the
//     requirements probe, which asks the list first), fleet_key.go, app.go
//     (the lookup handed in) and cmd-line plumbing in cli
//
// TestEnvironmentReferencesAreExpandedOnlyBySecretsAndTheProbe: ExpandEnvRefs, which substitutes the environment into a value, is called
// only by the secrets package and the root's probe: a consumer never
// expands a reference itself.
func TestEnvironmentReferencesAreExpandedOnlyBySecretsAndTheProbe(t *testing.T) {
	_, files := parseModule(t)
	got := map[string]bool{}
	for _, gf := range files {
		if gf.test || gf.dir == "domain" {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "ExpandEnvRefs" {
				got[gf.rel] = true
			}
			return true
		})
	}
	want := map[string]bool{"secrets/secrets.go": true, "http_module.go": true}
	var names []string
	for n := range got {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !want[n] {
			t.Errorf("%s expands environment references itself: it goes through secrets.ResolveRef", n)
		}
	}
	for n := range want {
		if !got[n] {
			t.Errorf("%s no longer calls ExpandEnvRefs: drop it from the list", n)
		}
	}
}

// secrets.Env is built (a composite literal) only by the root, which gives
// it the node's list; a zero Env reads nothing, and no other package makes
// one that reads the environment.
func TestSecretsEnvIsBuiltOnlyByTheRoot(t *testing.T) {
	_, files := parseModule(t)
	for _, gf := range files {
		if gf.test || gf.dir == "secrets" {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			cl, ok := n.(*ast.CompositeLit)
			if !ok {
				return true
			}
			sel, ok := cl.Type.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Env" {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "secrets" && gf.dir != "." {
				t.Errorf("%s/%s builds secrets.Env: only the root does, with the node's list", gf.dir, filepath.Base(gf.rel))
			}
			return true
		})
	}
}

// The process environment is read (os.LookupEnv, os.Getenv, os.Environ) in
// non-test files only where listed, each with its reason: the node's own
// settings and plumbing, never a place a settings value is resolved. An app's
// reference reads it through secrets.Env alone. A new reader says so here,
// never beside it. Change the test and this list together, never one alone.
var environmentReaders = map[string]string{
	"app.go":                    "the root's default lookup handed to secrets.Env (os.LookupEnv as a value)",
	"planes.go":                 "the root key's own read (ResolveRootRef, nodeCipher, which the fleet-key tool also calls)",
	"describe.go":               "the describer's default getenv for the node's own description, never a setting",
	"coding_module.go":          "the node's PATH and PLAYWRIGHT_BROWSERS_PATH for workspaces",
	"cli":                       "the CLI's own flags, .env loader and shell reads: no setting reaches them",
	"script/build/build.go":     "the build's own tool paths",
	"telemetry/telemetry.go":    "the OTEL exporter's standard variables",
	"tools/mcp/mcp.go":          "a stdio MCP server's environment, built from scratch: a minimal base (PATH, HOME, TMPDIR, the locale, stdioBaseEnv) and the entry's own env from the operator's tools file, never the node's whole environment",
	"store/s3/artifact.go":      "the S3 client's own credentials chain",
	"module/coding/sandboxtest": "a test helper's tool probe",
	"store/integtest":           "a test helper's service paths",
	"store/plantest/kernel.go":  "a test helper's switches",
	"tooltest/tooltest.go":      "a test helper's required-tools switch",
}

func TestTheEnvironmentIsReadOnlyWhereListed(t *testing.T) {
	_, files := parseModule(t)
	reads := map[string]bool{}
	for _, gf := range files {
		if gf.test {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == "os" && (sel.Sel.Name == "LookupEnv" || sel.Sel.Name == "Getenv" || sel.Sel.Name == "Environ") {
				reads[gf.rel] = true
			}
			return true
		})
	}
	allowed := func(rel string) bool {
		for k := range environmentReaders {
			if rel == k || strings.HasPrefix(rel, k+"/") {
				return true
			}
		}
		return false
	}
	var names []string
	for r := range reads {
		names = append(names, r)
	}
	sort.Strings(names)
	for _, r := range names {
		if !allowed(r) {
			t.Errorf("%s reads the process environment and is not in environmentReaders: an app's reference goes through secrets.Env", r)
		}
	}
}
