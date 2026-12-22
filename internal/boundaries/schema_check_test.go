package boundaries

import (
	"go/ast"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"testing"
)

// storeDir is a SQL store's package: <plane or module>/store/sqlite or
// store/postgres.
var storeDir = regexp.MustCompile(`(^|/)store/(sqlite|postgres)$`)

// TestEveryStoreSchemaIsChecked fails when a SQL store the node creates
// tables for is not compared with the live database at open (the root's
// schema_check.go: a node refuses a database an older Arbor made). A store is
// a package under store/sqlite or store/postgres that holds a schema.sql, or
// the kernel's two (store/sqlite, store/postgres). Each must have its
// Schema() listed in the root's schemaStores, and every store named there
// must be checked by a call of checkSchema, so a new store cannot be left
// out of either.
func TestEveryStoreSchemaIsChecked(t *testing.T) {
	_, files := parseModule(t)
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	// the packages the root lists: each X in an X.Schema selector of schema_check.go
	listed := map[string]bool{}
	var names, called []string
	for _, gf := range files {
		if gf.dir != "." || gf.test {
			continue
		}
		imports := map[string]string{} // local name -> package dir
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if len(p) <= len(module)+1 || p[:len(module)+1] != module+"/" {
				continue
			}
			name := p[lastSlash(p)+1:]
			if imp.Name != nil {
				name = imp.Name.Name
			}
			imports[name] = p[len(module)+1:]
		}
		ast.Inspect(gf.f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if id, ok := n.X.(*ast.Ident); ok && gf.rel == "schema_check.go" && n.Sel.Name == "Schema" {
					if dir, ok := imports[id.Name]; ok {
						listed[dir] = true
					}
				}
			case *ast.CallExpr:
				if fn, ok := n.Fun.(*ast.Ident); ok && fn.Name == "checkSchema" && len(n.Args) == 3 {
					if lit, ok := n.Args[2].(*ast.BasicLit); ok {
						s, _ := strconv.Unquote(lit.Value)
						called = append(called, s)
					}
				}
			case *ast.CompositeLit:
				// schemaStores' elements: {"name", sqlite.Schema, postgres.Schema}
				if gf.rel == "schema_check.go" && n.Type == nil && len(n.Elts) == 3 {
					if lit, ok := n.Elts[0].(*ast.BasicLit); ok {
						s, _ := strconv.Unquote(lit.Value)
						names = append(names, s)
					}
				}
			}
			return true
		})
	}

	stores := map[string]bool{"store/sqlite": true, "store/postgres": true}
	for _, gf := range files {
		if !storeDir.MatchString(gf.dir) {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(gf.dir), "schema.sql")); err == nil {
			stores[gf.dir] = true
		}
	}
	if len(stores) < 22 {
		t.Fatalf("found only %d SQL stores, the walk is wrong: %v", len(stores), sorted(stores))
	}
	for dir := range stores {
		if !listed[dir] {
			t.Errorf("%s creates tables but the root's schemaStores (schema_check.go) does not list its Schema()", dir)
		}
	}
	for dir := range listed {
		if !stores[dir] {
			t.Errorf("schema_check.go lists %s, which is no SQL store the test knows", dir)
		}
	}

	sort.Strings(names)
	have := map[string]bool{}
	for _, c := range called {
		have[c] = true
	}
	if len(names) < 11 {
		t.Fatalf("read only %d names from schemaStores: %v", len(names), names)
	}
	for _, n := range names {
		if !have[n] {
			t.Errorf("schemaStores lists %q but no checkSchema(ctx, coord, %q) call checks it", n, n)
		}
	}
	for c := range have {
		found := false
		for _, n := range names {
			found = found || n == c
		}
		if !found {
			t.Errorf("checkSchema(…, %q) names a store schemaStores does not list", c)
		}
	}
}

func lastSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' {
			return i
		}
	}
	return -1
}
