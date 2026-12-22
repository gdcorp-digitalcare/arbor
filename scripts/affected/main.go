// Command affected names the Go packages whose tests a change can reach, so a
// pull request's suites test only those (CI's `changes` job; main's scheduled
// run tests everything). A change reaches a package's tests in two ways:
//
//   - through its build: a changed Go file, or a file a package embeds,
//     changes that package and every package whose test build imports it,
//     transitively (Imports, TestImports and XTestImports, closed over the
//     module's own packages);
//   - through its own tests alone: a changed _test.go file, which only its own
//     package's tests compile, or a file a test opens by path at run time (a
//     fixture under testdata/, a document, the console's sources). Nothing
//     that imports such a package is reached.
//
// The files every suite depends on (the toolchain, CI, the shared test
// helpers, the SDK and the example apps), anything the root package embeds,
// and anything it cannot place (a Go file in no package: a new or removed
// one) run everything.
//
//	git diff --name-only <base>...HEAD | go run ./scripts/affected [-tags integration]
//
// It prints one line: "all", or the selected import paths space-separated (an
// empty line when the change reaches no Go test). Why each was chosen goes to
// stderr. The graph is `go list -e -json ./...` under the tags given.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// wholePrefixes: a change to any of these runs everything, except what
// notWhole names.
var wholePrefixes = []string{
	"go.mod", "go.sum", "Makefile", "scripts/",
	// of .github/, only what a job that runs Go tests uses: ci.yml and the
	// actions it calls (TestTheWholeActionsAreTheOnesCIUses pins the list to
	// ci.yml's own uses); any other workflow or action selects nothing but the
	// packages always selected, for no Go test of a pull request runs under it
	".github/workflows/ci.yml",
	".github/actions/heavy-lane/", ".github/actions/loa-modules/", ".github/actions/must-sandbox/",
	".github/actions/must-tools/", ".github/actions/pool/",
	"arbortest/", "script/build/buildtest/", "store/integtest/", // the test helpers nearly every suite imports
	"sdk/", // embedded by the root package, copied by buildtest, read by tests
	// the fixture apps arbortest and the suites build; a README.md and the
	// prompts/*.md beside an app travel with its bundle (usecase's
	// collect_bundle_sources), which the root package and tests/scenarios
	// publish, so a document there is not exempt either
	"examples/",
}

// notWhole: paths under a whole prefix that select through the import graph
// and the readers instead (devops, conductor's word, 2026-12-18: 37 of 2026-12-17's
// 64 whole runs were these). A "*" stands for any run of characters, slashes
// included. Each says what reads it.
var notWhole = []string{
	// a test file of a shared helper is compiled into that helper's own test
	// alone, never into an importer's build (a non-test file there still runs
	// everything)
	"arbortest/*_test.go", "script/build/buildtest/*_test.go", "store/integtest/*_test.go",
	// builds the Workspace host image; no Go test reads or runs it, and
	// module/coding's Docker test runs the image it makes (readers below)
	"scripts/workspace-image.sh",
}

// readers: tests that read these trees by path (directories relative to the
// root, "." the root package), which the import graph cannot see. Found by a
// search of every test that climbs out of its own directory (2026-11-17), and
// kept whole since by internal/boundaries' TestEveryPathATestReadsIsSelected,
// which reads this table, wholePrefixes and always from this file: a test that
// reads a tree by path is listed here for it, or the tree runs everything, or
// its package imports what it reads, or the package is always selected.
var readers = map[string][]string{
	"tests/":    {"arbortest"}, // TestNoTestUnderTestsOpensSQLiteBare walks every test under tests/ (2026-11-20: PR 469)
	"docs/":     {"docs", "tests/shipped", "loop", "ui", "tests/load"},
	"web/":      {"ui", "tests/shipped", "script/tsgen"},
	"client/":   {"."}, // client_e2e_test.go builds and runs the package
	"testdata/": {"."}, // the root package's served bodies (web_fixtures_test.go)
	// the host image's build script (notWhole): the Docker test runs what it makes
	"scripts/workspace-image.sh": {"module/coding"},
	// a workflow or action no Go job uses (the rest of .github/ is whole):
	// scripts/workflows' tests read the workflows (stress.yml's plan, the
	// release and branch-stress workflows, every file's permissions), and
	// internal/boundaries, always selected, reads every file
	".github/workflows/": {"scripts/workflows"},
	".github/":           {"internal/boundaries"},
}

// always: the packages selected for any change, each reading files of any
// tree by path, and cheap.
var always = map[string]string{
	"internal/boundaries": "every file of the repository",
	"tests/shipped":       "every test file's names, and any path its documents name",
}

// rootDocs: files at the repository's root that tests read as documents.
var rootDocs = []string{"docs", "tests/shipped"}

type pkg struct {
	ImportPath     string
	Dir            string
	Imports        []string
	TestImports    []string
	XTestImports   []string
	EmbedFiles     []string
	TestEmbedFiles []string
}

// result is a selection: whole names why everything runs, else picked is the
// packages' import paths, sorted, and why says for each what reached it.
type result struct {
	whole  string
	picked []string
	why    map[string]string
}

func main() {
	tags := flag.String("tags", "", "build tags, as go test's -tags")
	from := flag.String("from", "", "read go list -e -json's output from this file instead of running it")
	flag.Parse()

	var changed []string
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		if f := strings.TrimSpace(sc.Text()); f != "" {
			changed = append(changed, f)
		}
	}
	check(sc.Err())

	r := choose(list(*tags, *from), changed)
	if r.whole != "" {
		fmt.Fprintln(os.Stderr, "affected: all:", r.whole)
		fmt.Println("all")
		return
	}
	for _, p := range r.picked {
		fmt.Fprintf(os.Stderr, "affected: %s (%s)\n", p, r.why[p])
	}
	fmt.Println(strings.Join(r.picked, " "))
}

// choose selects what a change reaches, from the module's packages as go list
// describes them.
func choose(pkgs []pkg, changed []string) result {
	// the module's own package is the shortest import path, its directory the root
	module, root := pkgs[0].ImportPath, pkgs[0].Dir
	for _, p := range pkgs {
		if len(p.ImportPath) < len(module) {
			module, root = p.ImportPath, p.Dir
		}
	}
	s := selection{byDir: map[string]*pkg{}, embeds: map[string][]*pkg{}, module: module, built: map[string]string{}, read: map[string]string{}}
	byPath := map[string]*pkg{}
	for i := range pkgs {
		p := &pkgs[i]
		byPath[p.ImportPath] = p
		rel, err := filepath.Rel(root, p.Dir)
		check(err)
		rel = filepath.ToSlash(rel)
		s.byDir[rel] = p
		for _, f := range append(append([]string{}, p.EmbedFiles...), p.TestEmbedFiles...) {
			s.embeds[path.Join(rel, f)] = append(s.embeds[path.Join(rel, f)], p)
		}
	}

	for _, f := range changed {
		if why := s.place(f); why != "" {
			return result{whole: why}
		}
	}
	if len(changed) > 0 {
		for dir, what := range always {
			s.reader(dir, what)
		}
	}

	// a package's build: itself and its imports, closed over the module's packages
	deps := map[string]map[string]bool{}
	var closure func(ip string) map[string]bool
	closure = func(ip string) map[string]bool {
		if d, ok := deps[ip]; ok {
			return d
		}
		d := map[string]bool{ip: true}
		deps[ip] = d
		for _, im := range byPath[ip].Imports {
			if _, ok := byPath[im]; ok {
				for k := range closure(im) {
					d[k] = true
				}
			}
		}
		return d
	}
	r := result{why: map[string]string{}}
	for _, p := range pkgs {
		if f, ok := s.read[p.ImportPath]; ok {
			r.picked = append(r.picked, p.ImportPath)
			r.why[p.ImportPath] = "reads " + f
			continue
		}
		test := map[string]bool{}
		for _, im := range append(append([]string{p.ImportPath}, p.TestImports...), p.XTestImports...) {
			if _, ok := byPath[im]; ok {
				for k := range closure(im) {
					test[k] = true
				}
			}
		}
		var reached []string
		for b := range s.built {
			if test[b] {
				reached = append(reached, b)
			}
		}
		if len(reached) > 0 {
			sort.Strings(reached)
			r.picked = append(r.picked, p.ImportPath)
			r.why[p.ImportPath] = "builds on " + reached[0] + ": " + s.built[reached[0]]
		}
	}
	sort.Strings(r.picked)
	return r
}

type selection struct {
	byDir  map[string]*pkg   // a directory relative to the root → its package
	embeds map[string][]*pkg // a repository path → the packages that embed it
	module string
	built  map[string]string // reached through its build: it and its importers
	read   map[string]string // reached through a read: it alone
}

// place records what one changed file reaches, or says why it runs everything.
func (s *selection) place(f string) string {
	if !matchesAny(f, notWhole) {
		for _, w := range wholePrefixes {
			if f == w || strings.HasPrefix(f, w) {
				return f
			}
		}
	}
	if !strings.Contains(f, "/") && strings.HasSuffix(f, ".md") { // README.md, CLAUDE.md, LICENSE.md
		for _, r := range rootDocs {
			s.reader(r, f)
		}
		return ""
	}
	listed := false
	for prefix, rs := range readers {
		if strings.HasPrefix(f, prefix) {
			listed = true
			for _, r := range rs {
				s.reader(r, f)
			}
		}
	}
	// embedded: the package's build changes, and so its importers'
	embedded := false
	for _, p := range s.embeds[f] {
		if p.ImportPath == s.module {
			return f + " (embedded by the root package)"
		}
		s.built[p.ImportPath] = "embeds " + f
		embedded = true
	}
	goFile := strings.HasSuffix(f, ".go") && !strings.Contains("/"+f, "/testdata/")
	// the nearest directory above it that holds a package (out of any testdata/)
	dir := path.Dir(f)
	fixture := true
	if i := strings.Index(dir+"/", "/testdata/"); i >= 0 {
		dir = dir[:i]
	} else if dir == "testdata" || strings.HasPrefix(dir, "testdata/") {
		dir = "."
	} else {
		fixture = false
	}
	for {
		if p, ok := s.byDir[dir]; ok {
			// the walk reached the root from a directory of its own: not the
			// root package's file, nor any package's
			if dir == "." && path.Dir(f) != "." && !fixture {
				if listed || embedded {
					return ""
				}
				return f + " (in no package)"
			}
			switch {
			case goFile && path.Dir(f) != dir:
				return f + " (a Go file in no package: a new or removed one)"
			case goFile && strings.HasSuffix(f, "_test.go"):
				// a test file is compiled into its own package's test alone,
				// never into an importer's build
				s.read[p.ImportPath] = "its test file " + f
			case goFile:
				s.built[p.ImportPath] = "holds " + f
			case !embedded:
				s.read[p.ImportPath] = f // a fixture, or a file its tests open
			}
			return ""
		}
		if dir == "." {
			if listed || embedded {
				return ""
			}
			return f + " (in no package)"
		}
		dir = path.Dir(dir)
	}
}

// matchesAny says whether f matches one of the patterns: a "*" in a pattern
// stands for any run of characters, slashes included.
func matchesAny(f string, patterns []string) bool {
	for _, p := range patterns {
		if pre, suf, ok := strings.Cut(p, "*"); ok {
			if len(f) >= len(pre)+len(suf) && strings.HasPrefix(f, pre) && strings.HasSuffix(f, suf) {
				return true
			}
		} else if f == p {
			return true
		}
	}
	return false
}

func (s *selection) reader(dir, f string) {
	if p, ok := s.byDir[dir]; ok {
		s.read[p.ImportPath] = f
	}
}

func list(tags, from string) []pkg {
	var out []byte
	if from != "" {
		b, err := os.ReadFile(from)
		check(err)
		out = b
	} else {
		args := []string{"list", "-e", "-json"}
		if tags != "" {
			args = append(args, "-tags", tags)
		}
		cmd := exec.Command("go", append(args, "./...")...)
		cmd.Stderr = os.Stderr
		b, err := cmd.Output()
		check(err)
		out = b
	}
	var pkgs []pkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for dec.More() {
		var p pkg
		check(dec.Decode(&p))
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		check(fmt.Errorf("go list named no package"))
	}
	return pkgs
}

func check(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "affected:", err)
		os.Exit(1)
	}
}
