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
)

// goFile is one parsed Go file of the module: its path and directory
// relative to the module root, slash-separated.
type goFile struct {
	rel, dir string
	test     bool
	f        *ast.File
}

// parseModule parses every Go file of Arbor's module (not refs, depcheck,
// the TypeScript trees, testdata, or a nested module such as the mutation
// tool's).
func parseModule(t *testing.T) (*token.FileSet, []goFile) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var out []goFile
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
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		out = append(out, goFile{rel: rel, dir: filepath.ToSlash(filepath.Dir(rel)), test: strings.HasSuffix(path, "_test.go"), f: f})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return fset, out
}

// importName is the name f imports path under ("" when it does not).
func importName(f *ast.File, path string) string {
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p == path {
			if imp.Name != nil {
				return imp.Name.Name
			}
			return path[strings.LastIndex(path, "/")+1:]
		}
	}
	return ""
}

// testHelper says dir is a test helper: a package one of whose path
// segments ends in "test" (arbortest, domain/coordtest and its stress
// harness, the storetest suites, ...), which only tests import.
func testHelper(dir string) bool {
	for _, seg := range strings.Split(dir, "/") {
		if strings.HasSuffix(seg, "test") {
			return true
		}
	}
	return false
}

// clockAndIDsOwners are where the wall clock and random ids may be read
// directly: the composition root (package arbor, which builds
// SystemClock and UUIDGen and hands them to everyone else), the binary's
// command tree (cli, cmd: a terminal's timestamps, an output directory's
// name) and the test helpers.
func clockAndIDsOwner(dir string) bool {
	return dir == "." || under(dir, "cli") || under(dir, "cmd") || testHelper(dir)
}

// wallClock are the time package's reads of the wall clock.
var wallClock = map[string]bool{"Now": true, "Since": true, "Until": true}

// TestNoWallClockOrRandomIDsOutsideTheRoot fails when non-test code outside
// the root package, cli and the test helpers reads the wall clock
// (time.Now, time.Since, time.Until) or mints a random id (uuid.New*)
// (CLAUDE.md: clock and ID generation are injected, domain.Clock and
// domain.IDGen). A package that needs either takes it from its caller.
func TestNoWallClockOrRandomIDsOutsideTheRoot(t *testing.T) {
	fset, files := parseModule(t)
	var bad []string
	for _, gf := range files {
		if gf.test || clockAndIDsOwner(gf.dir) {
			continue
		}
		tm := importName(gf.f, "time")
		um := importName(gf.f, "github.com/google/uuid")
		if tm == "" && um == "" {
			continue
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			x, ok := sel.X.(*ast.Ident)
			if !ok {
				return true
			}
			switch {
			case tm != "" && x.Name == tm && wallClock[sel.Sel.Name]:
				bad = append(bad, fset.Position(sel.Pos()).String()+": time."+sel.Sel.Name+" (take a domain.Clock)")
			case um != "" && x.Name == um && strings.HasPrefix(sel.Sel.Name, "New"):
				bad = append(bad, fset.Position(sel.Pos()).String()+": uuid."+sel.Sel.Name+" (take a domain.IDGen)")
			}
			return true
		})
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("the wall clock or a random id read outside the root, cli and the test helpers (CLAUDE.md: clock and ID generation are injected):\n  %s", strings.Join(bad, "\n  "))
	}
}

// mathRandUsers are the non-test packages that may import math/rand (or
// math/rand/v2), each with its reason. A tool draws from its call's
// handle (call.Random()) and the sandbox's Math.random from the same
// source, so no package that holds a tool is here.
var mathRandUsers = map[string]string{
	"domain":         "the generator behind domain.Random (SeededRandom, CryptoRandom)",
	".":              "the model gateway's retry jitter when the node has no injected Random",
	"store/postgres": "a store retry's backoff jitter, below any tool",
}

// cryptoRandUsers are the non-test packages that may import crypto/rand,
// each with its reason: key material and seeds, never a draw a tool makes.
var cryptoRandUsers = map[string]string{
	"domain":  "the seed of domain.NewRandom",
	".":       "the node's invite codes and generated secrets (auth.go) and its local TLS keys (localtls.go)",
	"secrets": "the envelope cipher's keys and nonces (domain.Random is a fast generator, not key material)",
	"tokens":  "the fleet's ECDSA P-256 key, generated by the first token source that needs one (key material)",
}

// TestCryptoRandWhereListed fails when non-test code imports crypto/rand
// outside cryptoRandUsers and the test helpers.
func TestCryptoRandWhereListed(t *testing.T) {
	fset, files := parseModule(t)
	var bad []string
	seen := map[string]bool{}
	for _, gf := range files {
		if gf.test || testHelper(gf.dir) {
			continue
		}
		for _, imp := range gf.f.Imports {
			if p, _ := strconv.Unquote(imp.Path.Value); p != "crypto/rand" {
				continue
			}
			if _, ok := cryptoRandUsers[gf.dir]; ok {
				seen[gf.dir] = true
				continue
			}
			bad = append(bad, fset.Position(imp.Pos()).String()+": imports crypto/rand")
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("crypto/rand imported outside the listed packages (key material is the envelope cipher's):\n  %s", strings.Join(bad, "\n  "))
	}
	for dir := range cryptoRandUsers {
		if !seen[dir] {
			t.Errorf("cryptoRandUsers lists %s, which no longer imports crypto/rand: drop it from the list", dir)
		}
	}
}

// TestNoMathRandInATool fails when non-test code imports math/rand or
// math/rand/v2 outside the packages listed in mathRandUsers and the test
// helpers (CLAUDE.md: randomness is injected; no math/rand in a tool).
func TestNoMathRandInATool(t *testing.T) {
	fset, files := parseModule(t)
	var bad []string
	seen := map[string]bool{}
	for _, gf := range files {
		if gf.test || testHelper(gf.dir) {
			continue
		}
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p != "math/rand" && p != "math/rand/v2" {
				continue
			}
			if _, ok := mathRandUsers[gf.dir]; ok {
				seen[gf.dir] = true
				continue
			}
			bad = append(bad, fset.Position(imp.Pos()).String()+": imports "+p)
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("math/rand imported where a tool may run (CLAUDE.md: a tool draws from call.Random(), domain.Random): \n  %s", strings.Join(bad, "\n  "))
	}
	for dir := range mathRandUsers {
		if !seen[dir] {
			t.Errorf("mathRandUsers lists %s, which no longer imports math/rand: drop it from the list", dir)
		}
	}
}
