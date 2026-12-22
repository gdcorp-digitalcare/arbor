package boundaries

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// An error is read as a domain error through domain.As (and what is built
// on it: HasCode, CodeOf, Category, IsRetryable), never by asking the
// standard library for the *domain.Error type. domain.As reads the
// outermost error in a chain that carries the envelope, whichever package
// made it, so a library the node embeds with an error type of its own (the
// workspace module's, engine/fault) is read with its code, reason,
// retryable hint and details. errors.As with a *domain.Error target, or a
// type assertion to it, sees only Arbor's own type: the library's refusal
// would be read as no domain error at all, and answered as internal.
//
// So no non-test file outside domain makes *domain.Error the target of
// errors.As or of a type assertion or type switch. The list below names
// the exceptions with their reasons; it is empty. Change this test and
// CLAUDE.md's rule together.
var errorSeamExempt = map[string]string{}

func TestDomainErrorsAreReadThroughDomainAs(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var bad []string
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel == "refs" || rel == "depcheck" || rel == "sdk" || rel == "examples" || rel == "domain" ||
				(strings.HasPrefix(d.Name(), ".") && rel != ".") || d.Name() == "node_modules" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		if _, ok := errorSeamExempt[rel]; ok {
			return nil
		}
		// with object resolution: an errors.As target is found by where its
		// variable was declared
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		report := func(pos token.Pos, what string) {
			bad = append(bad, fmt.Sprintf("%s:%d: %s", rel, fset.Position(pos).Line, what))
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.TypeAssertExpr:
				if n.Type != nil && isDomainErrorPtr(n.Type) {
					report(n.Pos(), "a type assertion to *domain.Error")
				}
			case *ast.CaseClause:
				for _, e := range n.List {
					if isDomainErrorPtr(e) {
						report(e.Pos(), "a type switch case of *domain.Error")
					}
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "As" || len(n.Args) != 2 {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "errors" {
					return true
				}
				if targetsDomainError(n.Args[1]) {
					report(n.Pos(), "errors.As with a *domain.Error target")
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bad {
		t.Errorf("%s: read the error with domain.As (or HasCode, CodeOf, IsRetryable), which also reads an embedded library's error", b)
	}
}

// isDomainErrorPtr says e is the type *domain.Error.
func isDomainErrorPtr(e ast.Expr) bool {
	star, ok := e.(*ast.StarExpr)
	if !ok {
		return false
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Error" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "domain"
}

// targetsDomainError says an errors.As target is a *domain.Error: &v where
// v was declared `var v *domain.Error`, or new(*domain.Error).
func targetsDomainError(arg ast.Expr) bool {
	switch a := arg.(type) {
	case *ast.UnaryExpr:
		id, ok := a.X.(*ast.Ident)
		if !ok || a.Op != token.AND || id.Obj == nil {
			return false
		}
		spec, ok := id.Obj.Decl.(*ast.ValueSpec)
		return ok && spec.Type != nil && isDomainErrorPtr(spec.Type)
	case *ast.CallExpr:
		fn, ok := a.Fun.(*ast.Ident)
		return ok && fn.Name == "new" && len(a.Args) == 1 && isDomainErrorPtr(a.Args[0])
	}
	return false
}
