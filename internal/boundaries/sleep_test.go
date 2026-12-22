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
	"time"
)

// sleepers are the wall-clock waits allowed to stay in a test, by
// "file: call", each with its reason. It is empty and stays so: a wait that
// passes time on a test's passing path is replaced, never listed.
var sleepers = map[string]string{}

// hangGuard is the shortest wall-clock deadline a test may set: one that
// only guards against a hang (a select that fails the test when what it
// waits for never comes), never one that passes time.
const hangGuard = 10 * time.Second

// timers are the time package's functions that wait on the wall clock,
// each allowed in a test only as a hang guard (a constant of at least
// hangGuard). time.Sleep is never allowed. time.NewTicker is: it paces a
// poll of a condition (the condition decides, never the time), as
// arbortest's WaitLedger does.
var timers = map[string]bool{"After": true, "NewTimer": true, "Tick": true, "AfterFunc": true}

// TestTestsNeverSleep fails on a wall-clock wait in a test (CLAUDE.md,
// Testing: tests never sleep): time.Sleep anywhere in a test file or a
// contract suite (a package named *test: coordtest, ephemeraltest,
// storetest, arbortest, ...), and time.After, time.NewTimer, time.Tick or
// time.AfterFunc there unless its duration is a constant of at least 10s,
// a deadline that only guards against a hang. A wait that decides a test
// by the wall clock (nothing happened within 50ms; a reflection within
// 50ms, forty times; a sleep before an append) passes on a fast machine and
// fails on a loaded one, CI's runners among them. Wait on what the code
// does instead: the node's hooks, the fake timers (FakeTimers.Fire,
// Await), the injected clock, a channel the code under test closes, or a
// later fact that proves the earlier one (a sentinel notice, the next
// frame). The check is syntactic: a duration is evaluated from literals,
// time's units and the package's constants; one it cannot evaluate is not
// a guard.
func TestTestsNeverSleep(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	type file struct {
		rel string
		f   *ast.File
	}
	pkgs := map[string][]file{} // dir -> its files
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
					return filepath.SkipDir // another module (the mutation tool's), not Arbor's
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(filepath.Dir(rel))
		pkgs[dir] = append(pkgs[dir], file{rel, f})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var bad []string
	seen := map[string]bool{}
	for dir, files := range pkgs {
		suite := strings.HasSuffix(filepath.Base(dir), "test")
		consts := map[string][]ast.Expr{}
		for _, f := range files {
			ast.Inspect(f.f, func(n ast.Node) bool {
				g, ok := n.(*ast.GenDecl)
				if !ok || (g.Tok != token.CONST && g.Tok != token.VAR) {
					return true
				}
				for _, s := range g.Specs {
					vs, ok := s.(*ast.ValueSpec)
					if !ok || len(vs.Values) != len(vs.Names) {
						continue
					}
					for i, name := range vs.Names {
						consts[name.Name] = append(consts[name.Name], vs.Values[i])
					}
				}
				return true
			})
		}
		for _, f := range files {
			if !suite && !strings.HasSuffix(f.rel, "_test.go") {
				continue
			}
			tm := timeName(f.f)
			if tm == "" {
				continue
			}
			ast.Inspect(f.f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if x, ok := sel.X.(*ast.Ident); !ok || x.Name != tm {
					return true
				}
				name := sel.Sel.Name
				if name != "Sleep" && !timers[name] {
					return true
				}
				if name != "Sleep" && len(call.Args) > 0 {
					if d, ok := duration(call.Args[0], tm, consts, 0); ok && d >= hangGuard {
						return true
					}
				}
				key := f.rel + ": time." + name
				if _, ok := sleepers[key]; ok {
					seen[key] = true
					return true
				}
				bad = append(bad, fset.Position(call.Pos()).String()+": time."+name)
				return true
			})
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("a test waits on the wall clock (CLAUDE.md: tests never sleep): wait on the node's hooks, the fake timers, the injected clock or a channel the code closes; a deadline that only guards against a hang is a constant of at least %s:\n  %s",
			hangGuard, strings.Join(bad, "\n  "))
	}
	for key := range sleepers {
		if !seen[key] {
			t.Errorf("sleepers lists %q, which no longer waits: drop it from the list", key)
		}
	}
}

// timeName is the name the file imports package time under, or "".
func timeName(f *ast.File) string {
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == "time" {
			if imp.Name != nil {
				return imp.Name.Name
			}
			return "time"
		}
	}
	return ""
}

// duration evaluates e as a constant duration: literals, time's units
// (time.Second, ...), time.Duration(x), + - * / and parentheses, and the
// package's own constants and variables by name (the smallest value when a
// name is declared more than once). ok is false for anything else.
func duration(e ast.Expr, tm string, consts map[string][]ast.Expr, depth int) (time.Duration, bool) {
	if depth > 16 {
		return 0, false
	}
	switch x := e.(type) {
	case *ast.BasicLit:
		if x.Kind != token.INT && x.Kind != token.FLOAT {
			return 0, false
		}
		v, err := strconv.ParseFloat(strings.ReplaceAll(x.Value, "_", ""), 64)
		if err != nil {
			return 0, false
		}
		return time.Duration(v), true
	case *ast.ParenExpr:
		return duration(x.X, tm, consts, depth+1)
	case *ast.SelectorExpr:
		if id, ok := x.X.(*ast.Ident); ok && id.Name == tm {
			if u, ok := units[x.Sel.Name]; ok {
				return u, true
			}
		}
		return 0, false
	case *ast.CallExpr:
		if sel, ok := x.Fun.(*ast.SelectorExpr); ok && len(x.Args) == 1 {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == tm && sel.Sel.Name == "Duration" {
				return duration(x.Args[0], tm, consts, depth+1)
			}
		}
		return 0, false
	case *ast.BinaryExpr:
		a, ok := duration(x.X, tm, consts, depth+1)
		if !ok {
			return 0, false
		}
		b, ok := duration(x.Y, tm, consts, depth+1)
		if !ok {
			return 0, false
		}
		switch x.Op {
		case token.MUL:
			return a * b, true
		case token.ADD:
			return a + b, true
		case token.SUB:
			return a - b, true
		case token.QUO:
			if b == 0 {
				return 0, false
			}
			return a / b, true
		}
		return 0, false
	case *ast.Ident:
		vals := consts[x.Name]
		if len(vals) == 0 {
			return 0, false
		}
		var least time.Duration
		for i, v := range vals {
			d, ok := duration(v, tm, consts, depth+1)
			if !ok {
				return 0, false
			}
			if i == 0 || d < least {
				least = d
			}
		}
		return least, true
	}
	return 0, false
}

var units = map[string]time.Duration{
	"Nanosecond": time.Nanosecond, "Microsecond": time.Microsecond, "Millisecond": time.Millisecond,
	"Second": time.Second, "Minute": time.Minute, "Hour": time.Hour,
}
