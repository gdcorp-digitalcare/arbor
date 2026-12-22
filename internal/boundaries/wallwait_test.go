package boundaries

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// wallWaitDefaults lists every non-test file that hands `time.After` on as a
// value, which is how a package takes the wall's wait as the default of its
// own timer field (`d.After = time.After`). A node built by arbortest.New runs
// on an injected clock, and a loop that waits on the wall beside it can land
// a pass between a test's moves and its reads (docs/flakes.md, "a real timer
// beside an injected clock"), so a package that defaults to the wall names
// here the seam through which arbortest replaces it. A new file that does the
// same fails until it is listed with its seam; change this list and the
// arbortest default together, never one alone.
var wallWaitDefaults = map[string]wallWait{
	"module/coding/module.go":      {why: "the Run loop's tick; the engine's deadlines keep After", consumer: "coding_module.go", reads: "deps.CodingAfter"},
	"module/schedules/module.go":   {why: "the Run loop's tick", consumer: "schedules_module.go", reads: "deps.ModuleAfter"},
	"module/quality/module.go":     {why: "the monitors' and the resume loop's tick; the cell deadline and the probe wait keep After", consumer: "quality_module.go", reads: "deps.ModuleAfter"},
	"module/connections/module.go": {why: "the sweep's tick", consumer: "connections_module.go", reads: "deps.ModuleAfter"},
	"module/outbound/module.go":    {why: "the delivery loop's wait (a retry is due by the clock; a test makes the pass)", consumer: "outbound_module.go", reads: "deps.ModuleAfter"},
	"quality_module.go":            {why: "the quality host's replay waits run on the machine's own time, so they keep the wall's"},
	"usecase/follow_ledger.go":     {why: "the follower's poll between reads: a caller's own wait (httpapi hands wallTimers, tests hand their own)"},
	"cli/soak/load.go":             {why: "the load test's own wait, a tool and not a node"},
}

// wallWait says why a file may default a timer to the wall's, and where the root reads the seam that replaces it under arbortest: the
// consumer file's text must hold reads, so that a seam declared and never wired (a Deps field nobody reads) fails here.
type wallWait struct {
	why, consumer, reads string
}

func TestAWallWaitIsDefaultedOnlyWhereListed(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var found []string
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
					return filepath.SkipDir
				}
			}
			return nil
		}
		// a test file, a test helper's package (a path segment ending in test) and a command are not a node
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for _, seg := range strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/") {
			if strings.HasSuffix(seg, "test") {
				return nil
			}
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		called := map[*ast.SelectorExpr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if s, ok := c.Fun.(*ast.SelectorExpr); ok {
					called[s] = true
				}
			}
			return true
		})
		ast.Inspect(f, func(n ast.Node) bool {
			s, ok := n.(*ast.SelectorExpr)
			if !ok || called[s] || s.Sel.Name != "After" {
				return true
			}
			if x, ok := s.X.(*ast.Ident); ok && x.Name == "time" {
				found = append(found, rel)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(found)
	found = slices.Compact(found)
	for _, rel := range found {
		if _, ok := wallWaitDefaults[rel]; !ok {
			t.Errorf("%s hands time.After on as a value (a timer field's default): under arbortest that is a real timer beside the injected clock; "+
				"give the field a seam arbortest replaces and list the file in wallWaitDefaults with it", rel)
		}
	}
	for rel, w := range wallWaitDefaults {
		if w.consumer != "" {
			src, err := os.ReadFile(filepath.Join(root, w.consumer))
			if err != nil {
				t.Errorf("%s: %v", rel, err)
			} else if !strings.Contains(string(src), w.reads) {
				t.Errorf("%s defaults a timer to the wall's, and %s does not read %q: the seam arbortest replaces it by is not wired", rel, w.consumer, w.reads)
			}
		}
		if !slices.Contains(found, rel) {
			t.Errorf("wallWaitDefaults lists %s, which no longer hands time.After on as a value: remove it", rel)
		}
	}
}
