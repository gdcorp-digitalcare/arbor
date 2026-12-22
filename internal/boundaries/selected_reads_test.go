package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestEveryPathATestReadsIsSelected fails when a test reads a tree of the
// repository by path that a pull request's selection (scripts/affected)
// does not tie to it: a change in that tree would leave the test unrun until
// main's full run, as PR 469's change under tests/ left arbortest's rule on
// SQLite (2026-11-20). For every path a test opens (fileReaders, written out
// or held in a variable of the file), outside its own package's directory, one
// of these holds:
//   - the tree runs everything (affected's wholePrefixes, less what its
//     notWhole exempts);
//   - affected's readers list the test's package for the tree;
//   - the package is always selected (affected's always);
//   - the package imports the package of the directory it reads (the import
//     graph selects it);
//   - the path is under node_modules (nothing a change lists).
//
// The lists are read from scripts/affected/main.go, so they cannot drift.
func TestEveryPathATestReadsIsSelected(t *testing.T) {
	whole, notWhole, readers, always := affectedLists(t)
	_, files := parseModule(t)
	consts := packageConsts(files)
	imports := map[string]map[string]bool{} // a package's directory -> the module directories it imports
	for _, gf := range files {
		if imports[gf.dir] == nil {
			imports[gf.dir] = map[string]bool{}
		}
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p == module {
				imports[gf.dir]["."] = true
			} else if strings.HasPrefix(p, module+"/") {
				imports[gf.dir][p[len(module)+1:]] = true
			}
		}
	}
	var bad []string
	for _, gf := range files {
		if !gf.test || always[gf.dir] {
			continue
		}
		// the file's own string variables, as its constants are (a path held in one)
		vars := map[string]string{}
		for k, v := range consts[gf.dir] {
			vars[k] = v
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				if len(x.Lhs) == len(x.Rhs) {
					for i, l := range x.Lhs {
						if id, ok := l.(*ast.Ident); ok {
							if p, ok := literalPath(x.Rhs[i], vars); ok {
								vars[id.Name] = p
							}
						}
					}
				}
			case *ast.ValueSpec:
				for i, id := range x.Names {
					if i < len(x.Values) {
						if p, ok := literalPath(x.Values[i], vars); ok {
							vars[id.Name] = p
						}
					}
				}
			}
			return true
		})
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
			p, ok := literalPath(call.Args[0], vars)
			if !ok {
				return true
			}
			rel, ok := inModule(gf.dir, p)
			if !ok || under(rel, gf.dir) && gf.dir != "." || gf.dir == "." && !strings.Contains(rel, "/") {
				return true // its own directory (the root package's own files at the root)
			}
			if strings.Contains("/"+rel+"/", "/node_modules/") {
				return true
			}
			if !exempt(rel, notWhole) {
				for _, w := range whole {
					if strings.HasSuffix(w, "/") && strings.HasPrefix(rel+"/", w) || rel == w {
						return true
					}
				}
			}
			for prefix, rs := range readers {
				if strings.HasPrefix(rel+"/", prefix) {
					for _, r := range rs {
						if r == gf.dir {
							return true
						}
					}
				}
			}
			// the directory it reads (a glob's or a file's directory) is a package it imports
			d := rel
			if strings.ContainsAny(path.Base(d), "*?[") || strings.Contains(path.Base(d), ".") {
				d = path.Dir(d)
			}
			for ; d != "." && d != ""; d = path.Dir(d) {
				if imports[gf.dir][d] {
					return true
				}
			}
			bad = append(bad, gf.rel+": "+fn+"("+strconv.Quote(p)+") reads "+rel)
			return true
		})
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("tests that read a tree by path that no pull request's change to it selects; list the package for the tree in scripts/affected's readers (or always, if it is cheap and reads anything):\n%s", strings.Join(bad, "\n"))
	}
}

// exempt says whether rel matches one of affected's notWhole patterns, as its
// matchesAny does: a "*" stands for any run of characters, slashes included.
func exempt(rel string, patterns []string) bool {
	for _, p := range patterns {
		if pre, suf, ok := strings.Cut(p, "*"); ok {
			if len(rel) >= len(pre)+len(suf) && strings.HasPrefix(rel, pre) && strings.HasSuffix(rel, suf) {
				return true
			}
		} else if rel == p {
			return true
		}
	}
	return false
}

// affectedLists reads wholePrefixes, notWhole, readers and always from
// scripts/affected/main.go.
func affectedLists(t *testing.T) (whole, notWhole []string, readers map[string][]string, always map[string]bool) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "scripts", "affected", "main.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	strs := func(e ast.Expr) []string {
		var out []string
		if cl, ok := e.(*ast.CompositeLit); ok {
			for _, el := range cl.Elts {
				if lit, ok := el.(*ast.BasicLit); ok {
					s, _ := strconv.Unquote(lit.Value)
					out = append(out, s)
				}
			}
		}
		return out
	}
	readers, always = map[string][]string{}, map[string]bool{}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs := spec.(*ast.ValueSpec)
			if len(vs.Values) != 1 {
				continue
			}
			cl, _ := vs.Values[0].(*ast.CompositeLit)
			switch vs.Names[0].Name {
			case "wholePrefixes":
				whole = strs(vs.Values[0])
			case "notWhole":
				notWhole = strs(vs.Values[0])
			case "readers", "always":
				for _, el := range cl.Elts {
					kv := el.(*ast.KeyValueExpr)
					k, _ := strconv.Unquote(kv.Key.(*ast.BasicLit).Value)
					if vs.Names[0].Name == "readers" {
						readers[k] = strs(kv.Value)
					} else {
						always[k] = true
					}
				}
			}
		}
	}
	if len(whole) == 0 || len(readers) == 0 || len(always) == 0 {
		t.Fatalf("scripts/affected/main.go: wholePrefixes, readers or always not found (got %d, %d, %d)", len(whole), len(readers), len(always))
	}
	return whole, notWhole, readers, always
}
