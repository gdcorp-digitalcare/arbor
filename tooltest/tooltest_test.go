package tooltest_test

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/loaapp/arbor/tooltest"
)

var (
	present = tooltest.Probe{Present: true, Path: "/usr/bin/git", Answer: "git version 2.43.0"}
	absent  = tooltest.Probe{Answer: "git is not on the PATH: exec: \"git\": executable file not found in $PATH"}
	broken  = tooltest.Probe{Broken: true, Path: "/tmp/x/git", Answer: "running /tmp/x/git --version failed: exit status 1: "}
)

// The decision is a table: unset skips what is absent; a required tool
// present runs and absent fails, saying what the probe answered; a tool not
// in the list still skips; a list is read with its spaces trimmed and its
// empty items dropped; a name the helper does not know fails everywhere,
// in the variable or asked for by a test.
func TestTheDecision(t *testing.T) {
	for _, c := range []struct {
		name, required, tool string
		probe                tooltest.Probe
		want                 tooltest.Verdict
		says                 []string
	}{
		{"unset, absent: skip", "", "git", absent, tooltest.Skip, []string{"git is not available here", "not on the PATH"}},
		{"unset, present: run", "", "git", present, tooltest.Run, nil},
		{"required and present: run", "git", "git", present, tooltest.Run, nil},
		{"required and absent: fail", "git", "git", absent, tooltest.Fail, []string{"ARBOR_REQUIRE_TOOLS=git", "git must be present here", "its probe answered", "not on the PATH"}},
		{"required in a list and absent: fail", "tsc, git ,node", "git", absent, tooltest.Fail, []string{"git must be present here"}},
		{"another tool required, absent: skip", "tsc,node", "git", absent, tooltest.Skip, []string{"git is not available here"}},
		{"empty items ignored", ",,git,", "git", absent, tooltest.Fail, []string{"git must be present here"}},
		{"only commas: as unset", " , ", "git", absent, tooltest.Skip, nil},
		{"a capability required and absent: fail", "sdk-types", "sdk-types", tooltest.Probe{Answer: "not built (make sdk-types)"}, tooltest.Fail, []string{"sdk-types must be present here", "make sdk-types"}},
		{"unset, broken: fail", "", "git", broken, tooltest.Fail, []string{"git is present at /tmp/x/git and broken", "exit status 1"}},
		{"required and broken: fail", "git", "git", broken, tooltest.Fail, []string{"git is present at /tmp/x/git and broken"}},
		{"another tool required, broken: fail", "tsc", "git", broken, tooltest.Fail, []string{"broken"}},
		{"unknown name, present: fail", "gti", "git", present, tooltest.Fail, []string{`ARBOR_REQUIRE_TOOLS="gti"`, `names "gti"`, "bash, docker, git, git-http-backend, node, python3, sdk-types, tsc"}},
		{"unknown name, absent: fail", "gti", "git", absent, tooltest.Fail, []string{`names "gti"`}},
		{"unknown name in a list: fail", "git,pyhton3", "git", present, tooltest.Fail, []string{`names "pyhton3"`}},
		{"a test asking for an unknown tool: fail", "", "podman", present, tooltest.Fail, []string{`needs "podman"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, msg := tooltest.Decide(c.required, c.tool, c.probe)
			if got != c.want {
				t.Fatalf("verdict %s, want %s: %s", got, c.want, msg)
			}
			for _, s := range c.says {
				if !strings.Contains(msg, s) {
					t.Errorf("message %q lacks %q", msg, s)
				}
			}
		})
	}
}

func TestTheListIsRead(t *testing.T) {
	got := strings.Join(tooltest.List(" git, ,tsc ,,sdk-types "), "|")
	if got != "git|tsc|sdk-types" {
		t.Fatalf("List read %q", got)
	}
	if tooltest.List("") != nil {
		t.Fatal("an empty value is no names")
	}
}

// The known names are pinned: the workflow exports only names from this
// list, so a change to it is a change to the workflow too.
func TestTheNamesArePinned(t *testing.T) {
	names := tooltest.Names()
	if !sort.StringsAreSorted(names) {
		t.Fatalf("Names() is not sorted: %v", names)
	}
	if got := strings.Join(names, ","); got != "bash,docker,git,git-http-backend,node,python3,sdk-types,tsc" {
		t.Fatalf("Names() = %s", got)
	}
}

// names.txt, read by the workflow's shell step (grep -x), holds exactly
// Names(), one per line, sorted, nothing else.
func TestTheNamesFileIsTheList(t *testing.T) {
	b, err := os.ReadFile("names.txt")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Join(tooltest.Names(), "\n") + "\n"
	if string(b) != want {
		t.Fatalf("names.txt is\n%s\nand Names() is\n%s", b, want)
	}
}

// An executable is probed by running it: one that runs is present with its
// first line of output; one that is found but does not run is absent with
// why; one not found is absent.
func TestAnExecutableIsProbedByRunningIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake executables are shell scripts")
	}
	dir := t.TempDir()
	good := filepath.Join(dir, "good")
	bad := filepath.Join(dir, "bad")
	if err := os.WriteFile(good, []byte("#!/bin/sh\necho \"fake 1.2.3 $1\"\necho second line\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("#!/bin/sh\necho broken >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if p := tooltest.Exec("git", good); !p.Present || p.Path != good || p.Answer != "fake 1.2.3 --version" {
		t.Errorf("a running executable: %+v", p)
	}
	if p := tooltest.Exec("git", bad); p.Present || !p.Broken || p.Path != bad || !strings.Contains(p.Answer, "failed") || !strings.Contains(p.Answer, "broken") {
		t.Errorf("an executable that fails its version: %+v", p)
	}
	if p := tooltest.Exec("tsc", ""); p.Present || p.Broken || !strings.Contains(p.Answer, "tsc was not found") {
		t.Errorf("not found: %+v", p)
	}
	if p := tooltest.Exec("sdk-types", good); p.Present {
		t.Errorf("a capability is no executable: %+v", p)
	}
	t.Setenv("PATH", dir)
	if p := tooltest.OnPath("git"); p.Present || !strings.Contains(p.Answer, "not on the PATH") {
		t.Errorf("not on the PATH: %+v", p)
	}
	if err := os.Rename(good, filepath.Join(dir, "git")); err != nil {
		t.Fatal(err)
	}
	if p := tooltest.OnPath("git"); !p.Present || p.Path != filepath.Join(dir, "git") {
		t.Errorf("on the PATH: %+v", p)
	}
}

// fake records what Need and Has did to a test.
type fake struct {
	testing.TB
	failed, skipped, logged string
}

func (f *fake) Helper()                        {}
func (f *fake) Fatal(args ...any)              { f.failed = strings.TrimSpace(sprint(args)) }
func (f *fake) Fatalf(format string, a ...any) { f.failed = format }
func (f *fake) Skip(args ...any)               { f.skipped = strings.TrimSpace(sprint(args)) }
func (f *fake) Log(args ...any)                { f.logged = strings.TrimSpace(sprint(args)) }
func sprint(args []any) string {
	var b strings.Builder
	for _, a := range args {
		if s, ok := a.(string); ok {
			b.WriteString(s + " ")
		}
	}
	return b.String()
}

// Need and Has read the variable in the test process and act on the
// decision: skip or fail the whole test, or answer a branch.
func TestNeedAndHasActOnTheVariable(t *testing.T) {
	missing := func() tooltest.Probe { return tooltest.Probe{Answer: "not built (make sdk-types)"} }

	t.Setenv(tooltest.Env, "")
	f := &fake{}
	tooltest.Need(f, "sdk-types", missing)
	if f.failed != "" || !strings.Contains(f.skipped, "sdk-types is not available here") {
		t.Errorf("unset: %+v", f)
	}
	f = &fake{}
	if tooltest.Has(f, "sdk-types", missing) || f.failed != "" || f.logged == "" {
		t.Errorf("unset, a branch: %+v", f)
	}

	t.Setenv(tooltest.Env, "git,sdk-types")
	f = &fake{}
	tooltest.Need(f, "sdk-types", missing)
	if !strings.Contains(f.failed, "ARBOR_REQUIRE_TOOLS=git,sdk-types: sdk-types must be present here") {
		t.Errorf("required: %+v", f)
	}
	f = &fake{}
	tooltest.Has(f, "sdk-types", missing)
	if f.failed == "" {
		t.Errorf("required, a branch: %+v", f)
	}

	t.Setenv(tooltest.Env, "gti")
	f = &fake{}
	tooltest.Need(f, "sdk-types", func() tooltest.Probe { return tooltest.Probe{Present: true} })
	if !strings.Contains(f.failed, `names "gti"`) {
		t.Errorf("a typo: %+v", f)
	}

	t.Setenv(tooltest.Env, "")
	f = &fake{}
	tooltest.Path(f, "sdk-types")
	if !strings.Contains(f.failed, "is not an executable") {
		t.Errorf("a capability asked for as a path: %+v", f)
	}
}

// A tool on the PATH that is found and does not run fails the test whether
// or not the variable names it; only a tool not found skips.
func TestABrokenToolFailsAndAMissingOneSkips(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake executable is a shell script")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte("#!/bin/sh\necho 'fatal: broken' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	for _, required := range []string{"", "git"} {
		t.Setenv(tooltest.Env, required)
		f := &fake{}
		tooltest.Path(f, "git")
		if !strings.Contains(f.failed, "git is present at "+filepath.Join(dir, "git")+" and broken") || !strings.Contains(f.failed, "fatal: broken") || f.skipped != "" {
			t.Errorf("%s=%q, a broken git: %+v", tooltest.Env, required, f)
		}
	}
	t.Setenv(tooltest.Env, "")
	f := &fake{}
	tooltest.Path(f, "python3")
	if f.failed != "" || !strings.Contains(f.skipped, "python3 is not available here") {
		t.Errorf("unset, a missing python3: %+v", f)
	}
}
