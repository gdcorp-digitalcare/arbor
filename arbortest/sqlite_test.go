package arbortest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/store/sqlite"
)

// A node booted WithSQLite runs on a SQLite store that measures its calls:
// its reflection carries store_wait, with the calls the node made counted.
// Only the presence and the form of what was measured is asserted: the
// store's clock is the wall clock, so no duration has a known value.
func TestANodeWithSQLiteReflectsItsStoresQueue(t *testing.T) {
	n := New(t, WithSQLite(), WithResponder(func(model.Request) scripted.Reply { return scripted.Text("hello") }))
	_, ok := n.App.Stores.Coord.(*sqlite.Store)
	require.True(t, ok, "the node's coordination store is SQLite")
	app := n.PublishDir("../examples/seed/03-labels")
	n.PutSettingsFile("../examples/seed/03-labels/settings.yaml")
	cust := n.Identity("cust-1", domain.AudienceCustomer)
	ses := n.OpenAs(cust, app, nil)
	n.Say(ses.Session.ID, "front", "hi", cust)
	n.WaitQuiet(ses.Session.ID)

	w := n.App.Node.Reflection().StoreWait
	require.NotNil(t, w, "the store was opened with a clock")
	calls := map[string]int64{}
	for _, m := range w.Methods {
		calls[m.Method] = m.Calls
		assert.GreaterOrEqual(t, m.MutexWaitMS, 0.0, m.Method)
		assert.GreaterOrEqual(t, m.ConnWaitMS, 0.0, m.Method)
		assert.GreaterOrEqual(t, m.WorkMS, 0.0, m.Method)
		assert.GreaterOrEqual(t, m.MutexWaitMS, m.MaxMutexWaitMS, m.Method)
	}
	assert.NotEmpty(t, calls, "the node's calls are counted")
	assert.GreaterOrEqual(t, w.Waiters, 0)
	assert.GreaterOrEqual(t, w.PoolWaitMS, 0.0)
}

// OpenSQLite opens a fresh file when given no path, and the same file
// again when given one.
func TestOpenSQLiteOpensAFreshFileOrTheOneNamed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "arbor.db")
	first := OpenSQLite(t, path)
	assert.Equal(t, path, first.Path())
	assert.True(t, first.Contention().Timed, "measured by a clock")
	require.NoError(t, first.Close())
	again := OpenSQLite(t, path)
	assert.Equal(t, path, again.Path())
	require.NoError(t, again.Close())
	fresh := OpenSQLite(t, "")
	assert.NotEqual(t, path, fresh.Path())
	assert.FileExists(t, fresh.Path())
	require.NoError(t, fresh.Close())
}

// bareOpenAllowed are the test files under tests/ that open the kernel's
// SQLite store directly, each for a reason other than a node.
var bareOpenAllowed = map[string]string{
	"tests/chaos/chaos_contract_test.go": "the store is the subject of the chaos decorator's contract suites, not a node's",
}

// No test under tests/ hands a node a SQLite store opened bare: one with
// no clock measures nothing, and a timed-out wait's dump would print no
// store_wait section exactly when it is needed. arbortest.OpenSQLite (or
// WithSQLite) opens it with one.
func TestNoTestUnderTestsOpensSQLiteBare(t *testing.T) {
	root := filepath.Join("..", "tests")
	fset := token.NewFileSet()
	var bad []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, "_test.go") {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, ".."+string(os.PathSeparator)))
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		names := map[string]bool{} // what the file calls the kernel's sqlite package
		for _, imp := range f.Imports {
			if imp.Path.Value != `"github.com/loaapp/arbor/store/sqlite"` {
				continue
			}
			name := "sqlite"
			if imp.Name != nil {
				name = imp.Name.Name
			}
			names[name] = true
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Open" && sel.Sel.Name != "OpenBeside") {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && names[pkg.Name] {
				if _, allowed := bareOpenAllowed[rel]; !allowed {
					bad = append(bad, fset.Position(call.Pos()).String())
				}
			}
			return true
		})
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, bad, "a test under tests/ opens the kernel's SQLite store directly: use arbortest.OpenSQLite (or arbortest.WithSQLite for a node), "+
		"which gives it a clock, or list the file in bareOpenAllowed with why its store is not a node's")
}
