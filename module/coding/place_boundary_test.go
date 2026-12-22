package coding_test

import (
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The module reaches a workspace's engine through its place alone. The test
// type-checks the package and fails on any use of the engine's type (a call,
// a method value, a field), on engine.New and engine.PeekRunning, on a use
// of the functions that find or build a live engine, and on the git
// engine's placing calls, wherever they are and whatever the variable is
// called, outside the files that are the local place and the exceptions
// below, each with its reason.

// localImplementation are the files that are the local place: they hold the
// live engines and are the only code that may touch one.
var localImplementation = map[string]string{
	"live.go":        "the live engines: their construction, slots and close",
	"place_local.go": "the local place's methods",
	"browser.go":     "the browser is an operation the engine is given to run (Register), so it takes the engine it runs in",
}

// exceptions are the calls outside the local implementation that still
// place or remove a tree themselves, by file:function:callee.
var exceptions = map[string]string{
	"open.go:place:Git.Place":                  "the local half of an open: places the workspace's tree (Open's remote half is the plan's slice 5, where this moves under the place)",
	"open.go:place:Git.Remove":                 "the same: an orphan tree with no row is removed and placed again",
	"open.go:ready:Git.PlaceAt":                "makes a forked row real at its head: places the fork's tree (the same local half)",
	"treesweep.go:removeOrphanTree:Git.Remove": "the node's sweep of the trees under its own coding home, which no place holds",
	// the Workspace module has no function for judging a call's environment but its engine's method, which reads no
	// engine state of its own (the rules are the package's); a zero engine is its rule table, never a workspace's engine
	"remote_env.go:remoteEnvCheck:Engine.CheckCallEnv": "the open's check of coding.env against the daemon's own table of refused names, on a zero engine that holds none",
	"remote_env.go:callEnv:Engine.CheckCallEnv":        "the same table, judging the values a command is about to carry",
}

// gitMirrorLevel are the git engine's exported methods that touch no
// workspace tree (the home, the mirrors, a remote's name, and a branch's refs
// inside a mirror: CreateBranch makes a fork's branch at a commit,
// RemoveWorkspaceRefs erases a purged workspace's refs and prunes): every
// other exported method of it takes or makes a tree, so a call of one outside
// the local implementation is a door.
var gitMirrorLevel = map[string]bool{
	"Home": true, "MirrorPath": true, "Mirror": true, "DefaultBranch": true, "Resolve": true, "RemoteURL": true, "Untried": true,
	"CreateBranch": true, "RemoveWorkspaceRefs": true,
}

type door struct{ file, fn, callee string }

func (d door) key() string { return d.file + ":" + d.fn + ":" + d.callee }

func (d door) String() string { return d.key() }

// findDoors type-checks files (name to source) as one package and lists the
// uses of the engine outside allowed files.
func findDoors(t *testing.T, files map[string]string, allowedFile func(string) bool) []door {
	t.Helper()
	fset := token.NewFileSet()
	var parsed []*ast.File
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		f, err := parser.ParseFile(fset, n, files[n], parser.SkipObjectResolution)
		require.NoError(t, err, n)
		parsed = append(parsed, f)
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Selections: map[*ast.SelectorExpr]*types.Selection{}}
	conf := types.Config{Importer: importer.ForCompiler(fset, "source", nil), Error: func(err error) { t.Errorf("the package does not type-check: %v", err) }}
	pkg, _ := conf.Check("github.com/loaapp/arbor/module/coding", fset, parsed, info)
	require.NotNil(t, pkg)

	named := func(typ types.Type, pathSuffix, name string) bool {
		if p, ok := typ.(*types.Pointer); ok {
			typ = p.Elem()
		}
		n, ok := typ.(*types.Named)
		return ok && n.Obj().Pkg() != nil && strings.HasSuffix(n.Obj().Pkg().Path(), pathSuffix) && n.Obj().Name() == name
	}
	selOf := map[*ast.Ident]*types.Selection{}
	for sel, s := range info.Selections {
		selOf[sel.Sel] = s
	}
	liveDoors := map[string]bool{"engineFor": true, "newEngine": true, "liveEngines": true, "closeEngine": true, "engine": true, "engineConfig": true}

	var out []door
	for i, f := range parsed {
		name := names[i]
		if allowedFile(name) {
			continue
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				if s := selOf[id]; s != nil {
					if named(s.Recv(), "/workspace/engine", "Engine") {
						out = append(out, door{name, fd.Name.Name, "Engine." + id.Name})
					}
					if named(s.Recv(), "/engine/gitws", "Git") && id.IsExported() && !gitMirrorLevel[id.Name] {
						out = append(out, door{name, fd.Name.Name, "Git." + id.Name})
					}
				}
				obj := info.Uses[id]
				if obj == nil || obj.Pkg() == nil {
					return true
				}
				if _, isFunc := obj.(*types.Func); isFunc && obj.Pkg() == pkg && liveDoors[obj.Name()] {
					out = append(out, door{name, fd.Name.Name, obj.Name()})
				}
				if strings.HasSuffix(obj.Pkg().Path(), "/workspace/engine") && (obj.Name() == "New" || obj.Name() == "PeekRunning") {
					out = append(out, door{name, fd.Name.Name, "engine." + obj.Name()})
				}
				return true
			})
		}
	}
	return out
}

func TestOnlyThePlaceReachesTheEngine(t *testing.T) {
	bp, err := build.ImportDir(".", 0)
	require.NoError(t, err)
	files := map[string]string{}
	for _, n := range bp.GoFiles {
		raw, err := os.ReadFile(n)
		require.NoError(t, err)
		files[n] = string(raw)
	}
	doors := findDoors(t, files, func(n string) bool { _, ok := localImplementation[n]; return ok })
	used := map[string]bool{}
	for _, d := range doors {
		key := d.key()
		if _, ok := exceptions[key]; ok {
			used[key] = true
			continue
		}
		t.Errorf("%s: an engine is reached through the place alone (or list the function in exceptions with its reason)", d)
	}
	for key := range exceptions {
		if !used[key] {
			t.Errorf("exception %s is not needed any more: remove it", key)
		}
	}
}

// The checker is not name-based: each evasion below, in a file that is not
// the local implementation, is found.
func TestTheEngineBoundaryCatchesEvasions(t *testing.T) {
	const head = `package coding

import (
	"context"
	"encoding/json"

	"github.com/loaapp/workspace/engine"
)

type slot2 struct{ e *engine.Engine }

var _ json.RawMessage

type Module struct{}

func (m *Module) engineFor(context.Context) (*engine.Engine, error) { return nil, nil }

`
	cases := map[string]string{
		"a method value":              `func a(e *engine.Engine) { f := e.Do; _ = f }`,
		"a differently named var":     `func a(zzz *engine.Engine, c context.Context) { _, _ = zzz.Do(c, engine.Call{}, "read", json.RawMessage("{}")) }`,
		"a field access":              `func a(s slot2, c context.Context) { _, _ = s.e.Standing(c) }`,
		"a method value of engineFor": `func a(m *Module) { f := m.engineFor; _ = f }`,
		"a call of engineFor":         `func a(m *Module, c context.Context) { _, _ = m.engineFor(c) }`,
		"engine.New":                  `func a(c context.Context) { _, _ = engine.New(c, engine.Config{}) }`,
		"a method value passed on":    "func a(e *engine.Engine) { b(e.Policy) }\nfunc b(func() engine.Policy) {}",
	}
	for name, body := range cases {
		doors := findDoors(t, map[string]string{"evasion.go": head + body + "\n"}, func(string) bool { return false })
		assert.NotEmpty(t, doors, "%s must be found", name)
	}
	// and the local implementation's own files are let through
	none := findDoors(t, map[string]string{"live.go": head + cases["a call of engineFor"] + "\n"}, func(n string) bool { return n == "live.go" })
	assert.Empty(t, none)
}
