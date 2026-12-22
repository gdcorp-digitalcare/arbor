package usecase

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The walks' name is a contract (docs/2026-11-13-design-activity-assembler.md "How
// the harness runs"): a test that walks the activity assembler's harness
// (every prefix, every cut, every position, the harness's whole input set)
// is named TestWalk…, and no other test is. CI splits the package by this
// prefix: the pattern is USECASE_WALKS in .github/workflows/ci.yml's env,
// and scripts/goshard.go runsplit runs the walks as the second step of the
// go (root-2-walks) leg and the rest of the package as a step of the rest leg;
// the required go job verifies the two sides together ran the package's
// list exactly, each test once. A walk that lost its prefix would still
// run, on the fast side; this check is what keeps each test on its side.
// Change this check and the workflow together.
//
// walkHelpers are the harness's walkers, declared once here: a test is a
// walk when its body reaches one of them, directly or through any chain of
// the package's test-file functions (the reach is the whole call graph of
// the test files, so a wrapper of a wrapper, equalsReference or
// followMoves, counts as the walker it wraps).
func TestTheWalksAreNamedTestWalk(t *testing.T) {
	walkHelpers := []string{
		"prefixCases",       // every prefix of an input under every state of the grid
		"harnessInputs",     // the harness's whole input set (foldInputs, walkInputs take it)
		"everyCut",          // the walk fold at every cut of an input under a state
		"checkBook",         // a book against the reference at one cut, the walk folds' comparison
		"cutDiff",           // the rows' fold against the reference at one cut
		"stateMoves",        // the forward read's (state, prefix) moves
		"followRowByRow",    // activity's forward read, row by row
		"ledgerForwardFrom", // the ledger's forward read's reference at one position
	}
	files, err := filepath.Glob("*_test.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	// every function and method of the package's test files (any build
	// tag), by name: a method and a function of one name are one node,
	// which can only make a test reach more, never less
	bodies := map[string][]*ast.BlockStmt{}
	var tests []string
	var wrong []string
	for _, f := range files {
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		require.NoError(t, err)
		for _, d := range af.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			name := fd.Name.Name
			if af.Name.Name != "usecase" {
				// the external test package (usecase_test) reaches no
				// unexported helper, so no test of it is a walk
				if fd.Recv == nil && strings.HasPrefix(name, "TestWalk") {
					wrong = append(wrong, name+" is named TestWalk… in package "+af.Name.Name+", which reaches none of the walk helpers")
				}
				continue
			}
			bodies[name] = append(bodies[name], fd.Body)
			if fd.Recv == nil && strings.HasPrefix(name, "Test") && name != "TestMain" {
				tests = append(tests, name)
			}
		}
	}
	for _, h := range walkHelpers {
		require.Contains(t, bodies, h, "the walk helper %s is not a function of the package's test files", h)
	}
	isHelper := map[string]bool{}
	for _, h := range walkHelpers {
		isHelper[h] = true
	}
	calls := func(name string) map[string]bool {
		out := map[string]bool{}
		for _, b := range bodies[name] {
			ast.Inspect(b, func(n ast.Node) bool {
				var id string
				switch x := n.(type) {
				case *ast.Ident:
					id = x.Name
				case *ast.SelectorExpr:
					id = x.Sel.Name
				}
				if _, ok := bodies[id]; ok && id != name {
					out[id] = true
				}
				return true
			})
		}
		return out
	}
	// reach is the walk helpers a function reaches, by a walk of the call
	// graph from it
	reach := func(name string) []string {
		seen, todo := map[string]bool{name: true}, []string{name}
		var out []string
		for len(todo) > 0 {
			n := todo[0]
			todo = todo[1:]
			if isHelper[n] {
				out = append(out, n)
			}
			for c := range calls(n) {
				if !seen[c] {
					seen[c] = true
					todo = append(todo, c)
				}
			}
		}
		sort.Strings(out)
		return out
	}
	sort.Strings(tests)
	for _, name := range tests {
		if name == "TestTheWalksAreNamedTestWalk" {
			continue
		}
		walks := reach(name)
		named := strings.HasPrefix(name, "TestWalk")
		switch {
		case len(walks) > 0 && !named:
			wrong = append(wrong, name+" walks the harness ("+strings.Join(walks, ", ")+") but is not named TestWalk…")
		case len(walks) == 0 && named:
			wrong = append(wrong, name+" is named TestWalk… but reaches none of the walk helpers")
		}
	}
	require.Empty(t, wrong, "the CI shards select the walks by the prefix TestWalk (docs/2026-11-13-design-activity-assembler.md \"How the harness runs\")")
}
