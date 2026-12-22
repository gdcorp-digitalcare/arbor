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

// stepCommitters are the non-test files outside the stores that may call a
// store's CommitStep, each with why. Every step a node writes carries its
// activity note (domain.NoteActivity), computed at the one commit site; a
// second site would write steps without it, which every reader refuses.
// The stores themselves (store/**), the contract suites (domain/coordtest,
// whose bare commits are the kernel's contract; its CommitStamped stamps a
// fixture's step) and the modules' stores are not held. Change this test,
// runtime/activity_note.go and CLAUDE.md's rule together.
var stepCommitters = map[string]string{
	"runtime/turn.go": "the runtime's one commit site: it stamps every step's activity note (activity_note.go) before the commit",
	"chaos.go":        "the chaos decorator passes the commit it is handed through to the store it wraps",
}

func TestEveryStepIsCommittedWhereItsActivityIsStamped(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var bad []string
	found := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			// the stores (store/**), the contract suites (domain/coordtest) and
			// the modules' own stores (module/<name>/store/**) commit as
			// they are; domain and a module's own code are held
			if rel == "refs" || rel == "depcheck" || rel == "sdk" || rel == "examples" || rel == "store" || rel == "domain/coordtest" ||
				(strings.HasPrefix(rel, "module/") && d.Name() == "store") ||
				(strings.HasPrefix(d.Name(), ".") && rel != ".") || d.Name() == "node_modules" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "CommitStep" {
				return true
			}
			if _, ok := stepCommitters[rel]; ok {
				found[rel] = true
				return true
			}
			bad = append(bad, fmt.Sprintf("%s:%d: a CommitStep call outside the runtime's commit site", rel, fset.Position(call.Pos()).Line))
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bad {
		t.Error(b)
	}
	for f := range stepCommitters {
		if !found[f] {
			t.Errorf("%s is listed as a step committer and commits none: drop it from stepCommitters", f)
		}
	}
}
