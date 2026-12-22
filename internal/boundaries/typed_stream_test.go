package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// streamTargetMakers are the places in non-test code that set a binding's
// stream target (BindingTarget.Stream), by "file: enclosing function", each
// with its reason. A binding with a stream target may carry types, and a
// typed stream binding's read walks the actor's earlier rows until the first
// one the binding carries (docs/read-write.md §4.6;
// docs/2026-11-15-report-typed-stream-read.md: 0.116 ms a row walked on
// Postgres, 1.4 s a read at 12,000 delivered rows of the actor when none is
// carried, linear). Nothing shipped makes one: the one maker is StreamBinding
// (no types). A new entry is a creator of a typed stream binding, and what it
// owes FIRST is the backward search run as one statement per chunk, with its
// kept and generic plans checked (store/postgres/plans/streams), before it
// ships. The check is syntactic (no type information): a composite literal
// of BindingTarget that names Stream, an assignment to X.Target.Stream, and
// the address of X.Target.Stream (a row scanned into a binding).
var streamTargetMakers = map[string]string{
	"domain/binding.go: StreamBinding":            "the one maker: an exposed root's binding to its own stream, no types (every type; the stream filters by For)",
	"domain/fork.go: PlanFork":                    "a fork copies a session's binding and remaps the stream's actor to its copy; the binding it makes is the origin's, types included",
	"store/sqlite/binding.go: scanBinding":        "rebuilds a binding from its row (a row the store was handed)",
	"store/postgres/coordination.go: scanBinding": "rebuilds a binding from its row (a row the store was handed)",
}

// TestNothingMakesATypedStreamBindingUnannounced fails when non-test code
// outside the places streamTargetMakers lists builds or fills in a binding's
// stream target. Test files and packages whose path has a segment ending in
// "test" (the contract suites, which build typed stream bindings on purpose)
// are not checked.
func TestNothingMakesATypedStreamBindingUnannounced(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var bad []string
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "refs" || rel == "depcheck" || rel == "sdk" || rel == "examples" || rel == "web" || rel == "client" ||
				(strings.HasPrefix(d.Name(), ".") && rel != ".") || d.Name() == "node_modules" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			if rel != "." {
				if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
					return filepath.SkipDir // another module, not Arbor's
				}
				if strings.HasSuffix(d.Name(), "test") {
					return filepath.SkipDir // a suite or harness
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		report := func(fn string, pos token.Pos, what string) {
			key := rel + ": " + fn
			if _, ok := streamTargetMakers[key]; ok {
				seen[key] = true
				return
			}
			bad = append(bad, fset.Position(pos).String()+": "+what+" (in "+fn+")")
		}
		for _, decl := range f.Decls {
			fn := "(package level)"
			if fd, ok := decl.(*ast.FuncDecl); ok {
				fn = fd.Name.Name
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CompositeLit:
					if !isBindingTargetType(x.Type) {
						return true
					}
					for _, el := range x.Elts {
						if kv, ok := el.(*ast.KeyValueExpr); ok {
							if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Stream" {
								report(fn, kv.Pos(), "a BindingTarget literal sets Stream")
							}
						}
					}
				case *ast.AssignStmt:
					for _, l := range x.Lhs {
						if isTargetStream(l) {
							report(fn, l.Pos(), "an assignment to Target.Stream")
						}
					}
				case *ast.UnaryExpr:
					if x.Op == token.AND && isTargetStream(x.X) {
						report(fn, x.Pos(), "the address of Target.Stream (a scan into it)")
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("a binding with a stream target is made outside domain.StreamBinding and the stores:\n  %s\n"+
			"A binding with a stream target may carry types, and a typed stream binding's read walks the actor's history "+
			"(docs/2026-11-15-report-typed-stream-read.md: 1.4 s a read at 12,000 delivered rows, linear). "+
			"Before this ships, run the backward search as one statement per chunk and check its kept and generic plans "+
			"(store/postgres/plans/streams); then add the place to streamTargetMakers in this file, with its reason.",
			strings.Join(bad, "\n  "))
	}
	for key := range streamTargetMakers {
		if !seen[key] {
			t.Errorf("streamTargetMakers lists %q, which no longer sets a stream target: drop it from the list", key)
		}
	}
}

// isBindingTargetType matches BindingTarget and pkg.BindingTarget.
func isBindingTargetType(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "BindingTarget"
	case *ast.SelectorExpr:
		return x.Sel.Name == "BindingTarget"
	}
	return false
}

// isTargetStream matches X.Target.Stream.
func isTargetStream(e ast.Expr) bool {
	s, ok := e.(*ast.SelectorExpr)
	if !ok || s.Sel.Name != "Stream" {
		return false
	}
	in, ok := s.X.(*ast.SelectorExpr)
	return ok && in.Sel.Name == "Target"
}
