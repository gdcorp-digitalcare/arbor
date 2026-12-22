package quality_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/loaapp/arbor/module/quality"
)

// The package holds no mutable state (CLAUDE.md "No package-level mutable
// state"): no package variable is a map or a slice, which any code in the
// package could write; a table is a function.
func TestThePackageHoldsNoMapOrSliceVariable(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		n := e.Name()
		if !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, n, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			g, ok := d.(*ast.GenDecl)
			if !ok || g.Tok != token.VAR {
				continue
			}
			for _, s := range g.Specs {
				v := s.(*ast.ValueSpec)
				mutable := isMapOrSlice(v.Type)
				for _, val := range v.Values {
					if c, ok := val.(*ast.CompositeLit); ok && isMapOrSlice(c.Type) {
						mutable = true
					}
				}
				if mutable {
					for _, name := range v.Names {
						t.Errorf("%s: %s is a package-level map or slice; make it a function", fset.Position(name.Pos()), name.Name)
					}
				}
			}
		}
	}
}

func isMapOrSlice(e ast.Expr) bool {
	switch e.(type) {
	case *ast.MapType, *ast.ArrayType:
		return true
	}
	return false
}

// The run's lifecycle (§6): the moves it has, and no other.
func TestCheckMoveHoldsTheLifecycle(t *testing.T) {
	type move struct{ from, to quality.RunStatus }
	allowed := map[move]bool{
		{quality.RunPlanned, quality.RunRunning}:   true,
		{quality.RunPlanned, quality.RunFailed}:    true,
		{quality.RunPlanned, quality.RunCancelled}: true,
		{quality.RunRunning, quality.RunDone}:      true,
		{quality.RunRunning, quality.RunFailed}:    true,
		{quality.RunRunning, quality.RunCancelled}: true,
	}
	all := []quality.RunStatus{quality.RunPlanned, quality.RunRunning, quality.RunDone, quality.RunFailed, quality.RunCancelled}
	for _, from := range all {
		for _, to := range all {
			err := quality.CheckMove(from, to)
			if from == to || allowed[move{from, to}] {
				if err != nil {
					t.Errorf("%s → %s refused: %v", from, to, err)
				}
			} else if err == nil {
				t.Errorf("%s → %s allowed", from, to)
			}
		}
	}
}
