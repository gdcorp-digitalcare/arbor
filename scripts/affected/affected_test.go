package main

import (
	"reflect"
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
		"go.mod", "go.sum", "Makefile", ".github/", "scripts/",
		"arbortest/", "script/build/buildtest/", "store/integtest/",
		"sdk/", "examples/",
	}
	if !reflect.DeepEqual(wholePrefixes, want) {
		t.Fatalf("the always-whole list changed:\n got %q\nwant %q", wholePrefixes, want)
	}
	for _, f := range []string{
		"go.mod", "go.sum", "Makefile", ".github/workflows/ci.yml", "scripts/affected/main.go",
		"arbortest/helpers.go", "script/build/buildtest/sdk.go", "store/integtest/idcolumns.go",
		"sdk/src/runtime.ts", "examples/seed/01-echo/app.ts",
	} {
		if r := choose(module(), []string{f}); r.whole == "" {
			t.Errorf("%s: selected %q, want everything", f, r.picked)
		}
	}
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
