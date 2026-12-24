package main

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// A module of seven packages, as go list describes them:
//
//	m                the root; embeds sdk/src (the SDK) and imports m/usecase
//	m/domain         imports nothing; its tests import m/domain/coordtest
//	m/domain/coordtest  imports m/domain
//	m/usecase        imports m/domain; embeds templates/*.tmpl
//	m/cli            imports m (the root)
//	m/loop           imports m/domain; its tests read docs/ and testdata/
//	m/internal/boundaries  imports nothing
func module() []pkg {
	return []pkg{
		{ImportPath: "m", Dir: "/r", Imports: []string{"m/usecase", "fmt"}, EmbedFiles: []string{"sdk/src/index.ts"}},
		{ImportPath: "m/domain", Dir: "/r/domain", Imports: []string{"errors"}, XTestImports: []string{"m/domain", "m/domain/coordtest"}},
		{ImportPath: "m/domain/coordtest", Dir: "/r/domain/coordtest", Imports: []string{"m/domain"}},
		{ImportPath: "m/usecase", Dir: "/r/usecase", Imports: []string{"m/domain"}, EmbedFiles: []string{"templates/a.tmpl"}},
		{ImportPath: "m/cli", Dir: "/r/cli", Imports: []string{"m"}},
		{ImportPath: "m/loop", Dir: "/r/loop", Imports: []string{"m/domain"}},
		{ImportPath: "m/docs", Dir: "/r/docs", EmbedFiles: []string{"model.md"}},
		{ImportPath: "m/internal/boundaries", Dir: "/r/internal/boundaries"},
	}
}

// The always-whole list is pinned: a change to it is a change to what CI
// trusts, and is made here and in this test together.
func TestTheAlwaysWholeListIsPinned(t *testing.T) {
	want := []string{
		"go.mod", "go.sum", "Makefile", "scripts/",
		".github/workflows/ci.yml",
		".github/actions/heavy-lane/", ".github/actions/loa-modules/", ".github/actions/must-sandbox/",
		".github/actions/must-tools/", ".github/actions/pool/",
		"arbortest/", "script/build/buildtest/", "store/integtest/",
		"sdk/", "examples/",
	}
	if !reflect.DeepEqual(wholePrefixes, want) {
		t.Fatalf("the always-whole list changed:\n got %q\nwant %q", wholePrefixes, want)
	}
	wantNot := []string{
		"arbortest/*_test.go", "script/build/buildtest/*_test.go", "store/integtest/*_test.go",
		"scripts/workspace-image.sh",
	}
	if !reflect.DeepEqual(notWhole, wantNot) {
		t.Fatalf("the exemptions changed:\n got %q\nwant %q", notWhole, wantNot)
	}
	for _, f := range []string{
		"go.mod", "go.sum", "Makefile", ".github/workflows/ci.yml", ".github/actions/pool/action.yml",
		".github/actions/loa-modules/action.yml", "scripts/affected/main.go", "scripts/ci-slot.sh",
		"arbortest/helpers.go", "script/build/buildtest/sdk.go", "store/integtest/idcolumns.go",
		"sdk/src/runtime.ts", "examples/seed/01-echo/app.ts",
		// a document beside a seed travels with its bundle
		"examples/seed/23-connections/README.md", "examples/seed/10-prompts/prompts/style.md",
	} {
		if r := choose(module(), []string{f}); r.whole == "" {
			t.Errorf("%s: selected %q, want everything", f, r.picked)
		}
	}
}

// Under a whole prefix, what notWhole names selects through the graph and the
// readers: a shared helper's test file its own package alone, the host image's
// script module/coding, a workflow no Go job uses the tests that read the
// workflows, and an action no Go job uses only the packages always selected.
func TestTheExemptionsSelectWhatReadsThem(t *testing.T) {
	mod := append(module(),
		pkg{ImportPath: "m/arbortest", Dir: "/r/arbortest", Imports: []string{"m"}},
		pkg{ImportPath: "m/script/build/buildtest", Dir: "/r/script/build/buildtest"},
		pkg{ImportPath: "m/store/integtest", Dir: "/r/store/integtest"},
		pkg{ImportPath: "m/module/coding", Dir: "/r/module/coding", Imports: []string{"m/domain"}},
		pkg{ImportPath: "m/tests/shipped", Dir: "/r/tests/shipped"},
		pkg{ImportPath: "m/scripts/workflows", Dir: "/r/scripts/workflows"},
	)
	for f, want := range map[string][]string{
		"arbortest/check_sweep_test.go":         {"m/arbortest", "m/internal/boundaries", "m/tests/shipped"},
		"script/build/buildtest/sdk_test.go":    {"m/internal/boundaries", "m/script/build/buildtest", "m/tests/shipped"},
		"store/integtest/orphans_test.go":       {"m/internal/boundaries", "m/store/integtest", "m/tests/shipped"},
		"scripts/workspace-image.sh":            {"m/internal/boundaries", "m/module/coding", "m/tests/shipped"},
		".github/actions/spend-gate/action.yml": {"m/internal/boundaries", "m/tests/shipped"},
		".github/workflows/stress.yml":          {"m/internal/boundaries", "m/scripts/workflows", "m/tests/shipped"},
	} {
		r := choose(mod, []string{f})
		if r.whole != "" || !reflect.DeepEqual(r.picked, want) {
			t.Errorf("%s: got whole=%q %q, want %q", f, r.whole, r.picked, want)
		}
	}
	// the helpers' non-test files still run everything
	for _, f := range []string{"arbortest/helpers.go", "store/integtest/integtest.go", "script/build/buildtest/sdk.go"} {
		if r := choose(mod, []string{f}); r.whole == "" {
			t.Errorf("%s: selected %q, want everything", f, r.picked)
		}
	}
}

// The actions whose change runs everything are exactly those ci.yml uses: a
// new one ci.yml calls must join wholePrefixes, one it stops calling leaves.
func TestTheWholeActionsAreTheOnesCIUses(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	// every reference to an action, quoted or not, in a uses: line or any
	// other; and none the match below does not account for
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`uses:\s*["']?\./(\.github/actions/[A-Za-z0-9_.-]+)/?["']?`).FindAllStringSubmatch(string(b), -1) {
		used[m[1]+"/"] = true
	}
	for _, m := range regexp.MustCompile(`\.github/actions/[A-Za-z0-9_.-]+`).FindAllString(string(b), -1) {
		if !used[m+"/"] {
			t.Errorf("ci.yml names %s outside a uses: line this test reads; read it as one, or pin it by hand", m)
		}
	}
	listed := map[string]bool{}
	for _, w := range wholePrefixes {
		if strings.HasPrefix(w, ".github/actions/") {
			listed[w] = true
		}
	}
	if !reflect.DeepEqual(used, listed) {
		t.Fatalf("ci.yml uses %v; wholePrefixes lists %v", keys(used), keys(listed))
	}
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// A Go file reaches its package and every package whose tests build on it,
// through test imports too, and nothing else.
func TestAGoFileReachesItsPackageAndWhatBuildsOnIt(t *testing.T) {
	r := choose(module(), []string{"domain/overlay.go"})
	want := []string{"m", "m/cli", "m/domain", "m/domain/coordtest", "m/internal/boundaries", "m/loop", "m/usecase"}
	if r.whole != "" || !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("got whole=%q %q, want %q", r.whole, r.picked, want)
	}
	// a leaf reaches only itself, its importers and the boundaries
	r = choose(module(), []string{"cli/run.go"})
	if want := []string{"m/cli", "m/internal/boundaries"}; !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("a leaf: got %q, want %q", r.picked, want)
	}
	// a test file reaches its own package's tests and nothing that imports it
	r = choose(module(), []string{"domain/overlay_test.go"})
	if want := []string{"m/domain", "m/internal/boundaries"}; !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("a test file: got %q, want %q", r.picked, want)
	}
	// a test-only helper reaches the package whose tests import it
	r = choose(module(), []string{"domain/coordtest/walk.go"})
	if want := []string{"m/domain", "m/domain/coordtest", "m/internal/boundaries"}; !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("a test helper: got %q, want %q", r.picked, want)
	}
}

// An embedded file changes its package's build, so it reaches the package and
// its importers; a file the root package embeds runs everything.
func TestAnEmbeddedFileReachesItsPackageAndItsImporters(t *testing.T) {
	r := choose(module(), []string{"usecase/templates/a.tmpl"})
	if want := []string{"m", "m/cli", "m/internal/boundaries", "m/usecase"}; r.whole != "" || !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("got whole=%q %q, want %q", r.whole, r.picked, want)
	}
	if r := choose(module(), []string{"sdk/src/index.ts"}); r.whole == "" {
		t.Fatalf("a file the root embeds: selected %q, want everything", r.picked)
	}
}

// A file a test reads by path reaches that reader alone, never the packages
// that import it: a fixture under testdata/, and a document a listed reader opens.
func TestAReadFileReachesItsReaderAlone(t *testing.T) {
	r := choose(module(), []string{"loop/testdata/pipeline.json"})
	if want := []string{"m/internal/boundaries", "m/loop"}; r.whole != "" || !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("testdata: got whole=%q %q, want %q", r.whole, r.picked, want)
	}
	// docs/model.md: the docs package embeds it (and has no importer here); loop reads docs/
	r = choose(module(), []string{"docs/model.md"})
	if want := []string{"m/docs", "m/internal/boundaries", "m/loop"}; r.whole != "" || !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("a document: got whole=%q %q, want %q", r.whole, r.picked, want)
	}
}

// A Go file in a directory that holds no package (a new package, or a removed
// one) cannot be placed in the graph, and runs everything; so does any file
// in no package.
func TestANewPackageRunsEverything(t *testing.T) {
	r := choose(module(), []string{"domain/fresh/fresh.go"})
	if !strings.Contains(r.whole, "in no package") {
		t.Fatalf("a new package: got whole=%q %q, want everything", r.whole, r.picked)
	}
	if r := choose(module(), []string{"tools/notes.txt"}); r.whole == "" {
		t.Fatalf("a file in no package: selected %q, want everything", r.picked)
	}
}

// No change reaches nothing.
func TestNoChangeSelectsNothing(t *testing.T) {
	if r := choose(module(), nil); r.whole != "" || len(r.picked) != 0 {
		t.Fatalf("got whole=%q %q, want nothing", r.whole, r.picked)
	}
}

// A test that walks a tree by path is selected by a change in that tree
// (arbortest walks tests/ for its rule on SQLite), and the packages always
// selected are picked for any change, a leaf's included.
func TestATreeATestWalksSelectsItAndTheAlwaysOnesRun(t *testing.T) {
	mod := append(module(),
		pkg{ImportPath: "m/arbortest", Dir: "/r/arbortest"},
		pkg{ImportPath: "m/tests/shipped", Dir: "/r/tests/shipped"},
		pkg{ImportPath: "m/tests/load", Dir: "/r/tests/load"},
	)
	r := choose(mod, []string{"tests/load/measure_test.go"})
	if want := []string{"m/arbortest", "m/internal/boundaries", "m/tests/load", "m/tests/shipped"}; r.whole != "" || !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("a test under tests/: got whole=%q %q, want %q", r.whole, r.picked, want)
	}
	r = choose(mod, []string{"cli/run.go"})
	if want := []string{"m/cli", "m/internal/boundaries", "m/tests/shipped"}; !reflect.DeepEqual(r.picked, want) {
		t.Fatalf("a leaf: got %q, want %q", r.picked, want)
	}
}
