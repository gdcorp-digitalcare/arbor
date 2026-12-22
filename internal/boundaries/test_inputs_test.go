package boundaries

import (
	"go/ast"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The test inputs rule (CLAUDE.md "Test inputs"). Go's test cache keys a
// package's result on its compiled inputs (go:embed files among them) and
// on every file and directory its tests opened (a directory by its
// entries' names, sizes and modification times). The root package and its
// importers (cli, tests/*) are the slowest packages, so nothing they
// compile or open may move with a change to the documents (docs/), the
// console (web/) or the repository root's listing:
//
//   - only the docs package embeds docs/, and no package embeds web/ (the
//     console ships as ui/dist);
//   - only cmd/arbor imports the docs package, and among tests only
//     tests/shipped (and the docs package's own);
//   - no test outside tests/shipped, ui and internal/boundaries opens a
//     path under docs/ or web/;
//   - no test builds against the checkout's sdk/ or builds an app in place
//     inside the module: esbuild lists every ancestor of every file it
//     reads, the repository root among them (script/build/buildtest copies
//     what a build needs outside the module).

// docsReaders are the packages whose tests may read docs/ or web/ from
// disk: the package of what ships beside the code (tests/shipped), the
// console's handler (ui reads web/'s sources), the docs package, this
// package, which parses the tree, and loop, whose pipeline table is pinned
// to its copy in docs/2026-10-04-design-agent.md through the unexported stage list
// (loop is no heavy package: a document's change re-runs its tests alone).
var docsReaders = map[string]bool{"tests/shipped": true, "ui": true, "internal/boundaries": true, "docs": true, "loop": true}

// fileReaders are the calls whose first argument a test opens.
var fileReaders = map[string]bool{
	"os.ReadFile": true, "os.Open": true, "os.OpenFile": true, "os.ReadDir": true, "os.Stat": true, "os.Lstat": true,
	"os.DirFS": true, "filepath.Walk": true, "filepath.WalkDir": true, "filepath.Glob": true, "PublishDir": true,
}

// literalPath is e as a path when it is written out: a string literal, a
// package-level string constant of the file's package, or a
// filepath.Join / path.Join of those (filepath.Abs of one is the same
// path); ok false otherwise.
func literalPath(e ast.Expr, consts map[string]string) (string, bool) {
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(x.Value)
		return s, err == nil
	case *ast.Ident:
		s, ok := consts[x.Name]
		return s, ok
	case *ast.CallExpr:
		switch exprString(x.Fun) {
		case "filepath.Join", "path.Join":
			parts := make([]string, 0, len(x.Args))
			for _, a := range x.Args {
				p, ok := literalPath(a, consts)
				if !ok {
					return "", false
				}
				parts = append(parts, p)
			}
			return path.Join(parts...), true
		case "filepath.Abs", "filepath.FromSlash", "filepath.Clean":
			if len(x.Args) == 1 {
				return literalPath(x.Args[0], consts)
			}
		}
	}
	return "", false
}

// inModule is p, written in a file of dir, relative to the module root
// ("" and false when it leaves the module or is absolute).
func inModule(dir, p string) (string, bool) {
	if p == "" || path.IsAbs(p) {
		return "", false
	}
	j := path.Join(dir, p)
	if j == ".." || strings.HasPrefix(j, "../") {
		return "", false
	}
	return j, true
}

// packageConsts is every package-level string constant by directory.
func packageConsts(files []goFile) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, gf := range files {
		for _, decl := range gf.f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				for i, name := range vs.Names {
					if i >= len(vs.Values) {
						continue
					}
					if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
						if s, err := strconv.Unquote(lit.Value); err == nil {
							if out[gf.dir] == nil {
								out[gf.dir] = map[string]string{}
							}
							out[gf.dir][name.Name] = s
						}
					}
				}
			}
		}
	}
	return out
}

// Only the docs package embeds docs/, and no package embeds web/.
func TestOnlyTheDocsPackageEmbedsTheDocuments(t *testing.T) {
	_, files := parseModule(t)
	var bad []string
	for _, gf := range files {
		// parseModule drops comments: the directives are read off the lines
		raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(gf.rel)))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			pats, ok := strings.CutPrefix(strings.TrimSpace(line), "//go:embed ")
			if !ok {
				continue
			}
			for _, pat := range strings.Fields(pats) {
				pat = strings.TrimPrefix(pat, "all:")
				rel, ok := inModule(gf.dir, pat)
				if !ok {
					continue
				}
				if under(rel, "web") || (under(rel, "docs") && gf.dir != "docs") {
					bad = append(bad, gf.rel+": //go:embed "+pat)
				}
			}
		}
	}
	if len(bad) > 0 {
		t.Errorf("embeds of the documents or the console outside the docs package (CLAUDE.md \"Test inputs\"):\n%s", strings.Join(bad, "\n"))
	}
}

// Only cmd/arbor imports the docs package; among tests, only tests/shipped
// and the docs package's own.
func TestOnlyTheBinaryImportsTheDocuments(t *testing.T) {
	var bad []string
	for dir, p := range scan(t) {
		if p.code["docs"] && dir != "cmd/arbor" {
			bad = append(bad, dir+" (code)")
		}
		if p.tests["docs"] && dir != "tests/shipped" && dir != "docs" {
			bad = append(bad, dir+" (tests)")
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("the docs package imported outside cmd/arbor and tests/shipped (CLAUDE.md \"Test inputs\"): %v", bad)
	}
}

// No test outside tests/shipped, ui and this package opens a path under
// docs/ or web/.
func TestTestsReadNoDocumentsOrConsole(t *testing.T) {
	_, files := parseModule(t)
	consts := packageConsts(files)
	var bad []string
	for _, gf := range files {
		if !gf.test || docsReaders[gf.dir] {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			fn := exprString(call.Fun)
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "PublishDir" {
				fn = "PublishDir"
			}
			if !fileReaders[fn] {
				return true
			}
			p, ok := literalPath(call.Args[0], consts[gf.dir])
			if !ok {
				return true
			}
			if rel, ok := inModule(gf.dir, p); ok && (under(rel, "docs") || under(rel, "web")) {
				bad = append(bad, gf.rel+": "+fn+"("+strconv.Quote(p)+")")
			}
			return true
		})
	}
	if len(bad) > 0 {
		t.Errorf("tests that read the documents or the console from disk; move them to tests/shipped (CLAUDE.md \"Test inputs\"):\n%s", strings.Join(bad, "\n"))
	}
}

// No test builds against the checkout's sdk/ (it names the directory or
// its entry, sdk/src/index.ts), builds an app in place inside the module
// (build.Options{Dir: <a path in the module>}) or boots a node with apps
// and no SDK (an arbor.Config literal with Apps or AppSources and no SDK:
// arbor.DefaultSDK finds the checkout's): esbuild would list sdk/ and the
// repository root. A node a test boots without boot apps and later builds
// on is not seen here; the test log is (go test -c, then
// -test.testlogfile). script/build/buildtest is where a test's SDK
// comes from.
func TestNoTestsBuildReadsTheRepositoryRoot(t *testing.T) {
	fset, files := parseModule(t)
	consts := packageConsts(files)
	var bad []string
	for _, gf := range files {
		if !(gf.test || testHelper(gf.dir)) || gf.dir == "script/build/buildtest" || gf.dir == "internal/boundaries" {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				fn := exprString(x.Fun)
				if fn == "arbor.New" || fn == "arbor.BuildWith" || fn == "New" && gf.dir == "." {
					// a node handed an app source builds it at boot
					boots, sdk := false, false
					for _, a := range x.Args {
						switch y := a.(type) {
						case *ast.CallExpr:
							if f := exprString(y.Fun); f == "arbor.WithAppSource" || f == "WithAppSource" {
								boots = true
							}
						case *ast.CompositeLit:
							for _, el := range y.Elts {
								if kv, ok := el.(*ast.KeyValueExpr); ok {
									if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "SDK" {
										sdk = true
									}
								}
							}
						}
					}
					if boots && !sdk {
						bad = append(bad, fset.Position(x.Pos()).String()+": a node handed an app source with no SDK (arbor.DefaultSDK finds the checkout's)")
					}
					return true
				}
				if fn != "filepath.Join" && fn != "path.Join" && fn != "filepath.Abs" {
					return true
				}
				p, ok := literalPath(x, consts[gf.dir])
				if !ok {
					return true
				}
				if rel, ok := inModule(gf.dir, p); ok && (rel == "sdk" || rel == "sdk/src/index.ts") {
					bad = append(bad, gf.rel+": "+fn+" names the checkout's SDK, "+rel)
				}
				return fn != "filepath.Abs"
			case *ast.CompositeLit:
				if typ := exprString(x.Type); typ == "arbor.Config" || (typ == "Config" && gf.dir == ".") {
					// a node that builds apps at boot takes its SDK from the
					// test, never arbor.DefaultSDK's checkout
					boots, sdk := false, false
					for _, el := range x.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							if k, ok := kv.Key.(*ast.Ident); ok {
								boots = boots || k.Name == "Apps" || k.Name == "AppSources"
								sdk = sdk || k.Name == "SDK"
							}
						}
					}
					if boots && !sdk {
						bad = append(bad, fset.Position(x.Pos()).String()+": an arbor.Config that boots apps with no SDK (arbor.DefaultSDK finds the checkout's)")
					}
					return true
				}
				if exprString(x.Type) != "build.Options" && exprString(x.Type) != "Options" {
					return true
				}
				for _, el := range x.Elts {
					kv, ok := el.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					k, ok := kv.Key.(*ast.Ident)
					if !ok || k.Name != "Dir" {
						continue
					}
					if p, ok := literalPath(kv.Value, consts[gf.dir]); ok {
						if rel, ok := inModule(gf.dir, p); ok {
							bad = append(bad, gf.rel+": builds "+rel+" in place")
						}
					}
				}
			}
			return true
		})
	}
	if len(bad) > 0 {
		t.Errorf("tests whose build reads the repository's directories; build against buildtest.SDK / buildtest.App (CLAUDE.md \"Test inputs\"):\n%s", strings.Join(bad, "\n"))
	}
}
