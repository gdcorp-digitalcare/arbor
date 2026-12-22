package boundaries

import (
	"sort"
	"strconv"
	"strings"
	"testing"
)

// workspaceModule is Loa's workspace project, another module: the workspace
// engine (one workspace's), its leaves (files, gitws, sandbox, proxy), its
// error (fault), its state (state, state/files) and the address guard
// (egress). They were packages of this repository until 2026-11-12; nothing
// of them is kept here, and that module imports nothing of Arbor.
const workspaceModule = "github.com/loaapp/workspace"

// workspaceImports are the packages whose code imports workspaceModule, each
// with exactly the packages of it that it imports (paths under the module).
// Tests are not held. The layering this keeps: the address guard is the
// node's outbound HTTP's (arbor:http, the outbound module, the OIDC client)
// and the root's and the binary's, who build it; the engine is the coding
// module's (which places the trees, keeps the rows and opens each engine's
// state) and its host's (module/coding/host); the module's stores see none
// of it.
var workspaceImports = map[string][]string{
	".":                  {"egress", "engine/gitws", "engine/proxy", "engine/sandbox"},
	"cli":                {"engine/sandbox"},
	"auth/oidc":          {"egress"},
	"module/outbound":    {"egress"},
	"script/httpmod":     {"egress"},
	"module/coding":      {"engine", "engine/fault", "engine/files", "engine/gitws", "engine/proxy", "engine/sandbox", "engine/state/files"},
	"module/coding/host": {"engine", "engine/fault"},
	// the reply types the engine and the host share (engine.Reply, Call,
	// ProcessView) and nothing of the daemon's own packages: workspace/1's
	// shapes are read as plain JSON
	"module/coding/remote": {"engine"},
	// the stand-in daemon, a test helper (a path ending in test): the
	// workspace module's own tool set over its engine's test fixture, behind
	// its MCP binding, so that a tool answers in the daemon's shapes
	"module/coding/daemontest": {"engine", "engine/enginetest", "engine/fault", "engine/gitws", "engine/sandbox", "mcp", "tool", "toolset"},
}

// The workspace module is imported where workspaceImports lists it and
// nowhere else, and every listed import is made: a package that starts to
// reach the engine, or stops, changes the list with it.
func TestTheWorkspaceModuleIsImportedWhereListed(t *testing.T) {
	_, files := parseModule(t)
	got := map[string]map[string]bool{}
	for _, gf := range files {
		if gf.test {
			continue
		}
		for _, imp := range gf.f.Imports {
			p, _ := strconv.Unquote(imp.Path.Value)
			if p != workspaceModule && !strings.HasPrefix(p, workspaceModule+"/") {
				continue
			}
			if got[gf.dir] == nil {
				got[gf.dir] = map[string]bool{}
			}
			got[gf.dir][strings.TrimPrefix(strings.TrimPrefix(p, workspaceModule), "/")] = true
		}
	}
	for dir, set := range got {
		want := workspaceImports[dir]
		if want == nil {
			t.Errorf("%s imports %v of %s: it is not in workspaceImports", dir, sorted(set), workspaceModule)
			continue
		}
		for _, im := range sorted(set) {
			if i := sort.SearchStrings(want, im); i == len(want) || want[i] != im {
				t.Errorf("%s imports %s/%s: workspaceImports lists only %v for it", dir, workspaceModule, im, want)
			}
		}
	}
	for dir, want := range workspaceImports {
		if !sort.StringsAreSorted(want) {
			t.Errorf("workspaceImports[%s] is not sorted", dir)
		}
		for _, im := range want {
			if !got[dir][im] {
				t.Errorf("workspaceImports lists %s for %s, which no longer imports it: drop it from the list", im, dir)
			}
		}
	}
}
