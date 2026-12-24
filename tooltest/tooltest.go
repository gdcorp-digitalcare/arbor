// Package tooltest owns one decision for every test that needs a tool CI is
// supposed to have (git, tsc, node, bash, python3, and the SDK's generated
// declarations): run it, skip it, or fail. Where ARBOR_REQUIRE_TOOLS is unset
// a test whose tool is absent here skips, as it always did, so a developer's
// machine is unchanged. Where it names the tool (CI's must-tools step proves
// each tool on its runner by running it, then exports the names it proved:
// ARBOR_REQUIRE_TOOLS=git,tsc,node,bash,python3,sdk-types), a test that
// would have skipped because that tool is absent fails instead, saying what
// the probe answered: a check that can pass by not running does not pass. A
// tool not named still skips. A name in the variable that is not one of
// Names() fails every test that consults the helper, so a typo cannot turn
// the rule off. Only a tool not found is absent: one that is found and does
// not run (its version fails) fails the test whether or not the variable
// names it, as the test would have failed running it.
//
// The variable is a comma-separated list (spaces trimmed, empty items
// ignored), read the same way as module/coding/sandboxtest's
// ARBOR_REQUIRE_SANDBOX. The two decisions are kept apart on purpose:
// sandboxtest falls under module/coding's import rule, and its strategies are
// whatever the machine's probes return, where the tools here are a closed
// list with probes of their own.
//
// docker names the executable only: a test that needs the daemon and an image
// asks the daemon itself (module/coding/provision/docker's tests), and fails
// where docker is required and the daemon does not answer.
//
// The known names are Names(), and names.txt beside this file holds the same
// names one per line for a shell step to read (TestTheNamesFileIsTheList
// holds the two equal). An executable is probed by running it for its
// version; a capability (sdk-types) is a fact only its caller can read, so
// the caller hands its probe to Need or Has.
//
// The package imports the standard library alone, so every test may use it.
package tooltest

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Env is the variable that names the tools that must be present here.
const Env = "ARBOR_REQUIRE_TOOLS"

// The known names.
const (
	Bash   = "bash"
	Docker = "docker"
	Git    = "git"
	// GitHTTPBackend is git's own HTTP server program (git-http-backend), which
	// a test serving a repository over HTTP needs: a capability, probed by
	// GitHTTPBackendProbe.
	GitHTTPBackend = "git-http-backend"
	Node           = "node"
	Python3        = "python3"
	SDKTypes       = "sdk-types"
	TSC            = "tsc"
)

// Names is every name the variable may hold, sorted.
func Names() []string {
	return []string{Bash, Docker, Git, GitHTTPBackend, Node, Python3, SDKTypes, TSC}
}

// versionArgs are the executables among the names and how each is run for
// its version.
func versionArgs(name string) ([]string, bool) {
	switch name {
	case Bash, Docker, Git, Node, Python3, TSC:
		return []string{"--version"}, true
	}
	return nil, false
}

// GitHTTPBackendProbe probes git-http-backend: the program in git's exec path,
// run with no request, which answers (a CGI refusal) and exits.
func GitHTTPBackendProbe() Probe {
	git, err := exec.LookPath("git")
	if err != nil {
		return Probe{Answer: "git is not on the PATH: " + err.Error()}
	}
	out, err := exec.Command(git, "--exec-path").Output()
	if err != nil {
		return Probe{Broken: true, Path: git, Answer: "git --exec-path failed: " + err.Error()}
	}
	path := strings.TrimSpace(string(out)) + "/git-http-backend"
	if _, err := os.Stat(path); err != nil {
		return Probe{Answer: path + " was not found: " + err.Error()}
	}
	return Probe{Present: true, Path: path, Answer: path}
}

// Probe is one tool as the machine answered it, in one of three states:
// present (found, and it runs), broken (found, and running it failed) or
// absent (not found: neither flag), with what was found (an executable's
// path) and the probe's answer (its version, why it is absent, or what
// running it answered).
type Probe struct {
	Present bool
	Broken  bool
	Path    string
	Answer  string
}

// Verdict is what a test does about one tool.
type Verdict int

const (
	// Run: the tool is present.
	Run Verdict = iota
	// Skip: it is absent, and nothing requires it.
	Skip
	// Fail: it is required and absent, it is broken, or a name is not
	// known.
	Fail
)

func (v Verdict) String() string {
	switch v {
	case Run:
		return "run"
	case Skip:
		return "skip"
	default:
		return "fail"
	}
}

// Required is the variable's value, read in the test process itself (Go's
// test cache keys a result on the variables a test reads).
func Required() string { return os.Getenv(Env) }

// List is a value of the variable as its names: split on commas, spaces
// trimmed, empty items dropped.
func List(value string) []string {
	var out []string
	for _, s := range strings.Split(value, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func known(name string) bool {
	for _, n := range Names() {
		if n == name {
			return true
		}
	}
	return false
}

// Decide is the decision, with nothing read: required is the variable's
// value, name the tool a test needs, p what its probe answered. Only an
// absent tool is skipped; a broken one fails, named or not. The message
// says why.
func Decide(required, name string, p Probe) (Verdict, string) {
	list := List(required)
	for _, r := range list {
		if !known(r) {
			return Fail, fmt.Sprintf("%s=%q names %q, which is no tool this helper knows (one of %s): unset it, or name only tools that must be present", Env, required, r, strings.Join(Names(), ", "))
		}
	}
	if !known(name) {
		return Fail, fmt.Sprintf("the test needs %q, which is no tool this helper knows (one of %s)", name, strings.Join(Names(), ", "))
	}
	if p.Broken {
		return Fail, fmt.Sprintf("%s is present at %s and broken (whether or not %s names it): %s", name, p.Path, Env, p.Answer)
	}
	if p.Present {
		return Run, ""
	}
	for _, r := range list {
		if r == name {
			return Fail, fmt.Sprintf("%s=%s: %s must be present here, and its probe answered: %s", Env, required, name, p.Answer)
		}
	}
	return Skip, fmt.Sprintf("%s is not available here: %s", name, p.Answer)
}

// Exec probes the executable at path by running it for its version, as the
// tests that need name find it ("" is not found).
func Exec(name, path string) Probe {
	args, ok := versionArgs(name)
	if !ok {
		return Probe{Answer: fmt.Sprintf("%s is not an executable this helper probes", name)}
	}
	if path == "" {
		return Probe{Answer: fmt.Sprintf("%s was not found", name)}
	}
	out, err := exec.Command(path, args...).CombinedOutput()
	answer := strings.TrimSpace(string(out))
	if i := strings.IndexByte(answer, '\n'); i >= 0 {
		answer = answer[:i]
	}
	if err != nil {
		return Probe{Broken: true, Path: path, Answer: fmt.Sprintf("running %s %s failed: %v: %s", path, strings.Join(args, " "), err, answer)}
	}
	return Probe{Present: true, Path: path, Answer: answer}
}

// OnPath probes name on the PATH: found by exec.LookPath, then run for its
// version.
func OnPath(name string) Probe {
	p, err := exec.LookPath(name)
	if err != nil {
		return Probe{Answer: fmt.Sprintf("%s is not on the PATH: %v", name, err)}
	}
	return Exec(name, p)
}

// Need runs the rest of the test only where name is present (probe answers
// it): it skips where name is absent and not required, and fails where it
// is required or a name is unknown.
func Need(t testing.TB, name string, probe func() Probe) Probe {
	t.Helper()
	p := probe()
	switch v, msg := Decide(Required(), name, p); v {
	case Fail:
		t.Fatal(msg)
	case Skip:
		t.Skip(msg)
	}
	return p
}

// Has is Need for a branch of a test, not the whole of it: true where name
// is present, false (and a log line) where it is absent and not required, a
// failure where it is required or a name is unknown.
func Has(t testing.TB, name string, probe func() Probe) bool {
	t.Helper()
	switch v, msg := Decide(Required(), name, probe()); v {
	case Fail:
		t.Fatal(msg)
	case Skip:
		t.Log(msg)
		return false
	}
	return true
}

// Path is an executable on the PATH (exec.LookPath, then run for its
// version), or the test is skipped, or it fails where name is required.
func Path(t testing.TB, name string) string {
	t.Helper()
	executable(t, name)
	return Need(t, name, func() Probe { return OnPath(name) }).Path
}

// At is the executable at path (found by the test's own search; "" is not
// found), run for its version, or the test is skipped, or it fails where
// name is required.
func At(t testing.TB, name, path string) string {
	t.Helper()
	executable(t, name)
	return Need(t, name, func() Probe { return Exec(name, path) }).Path
}

// HasAt is At for a branch: true where the executable at path runs.
func HasAt(t testing.TB, name, path string) bool {
	t.Helper()
	executable(t, name)
	return Has(t, name, func() Probe { return Exec(name, path) })
}

// executable fails a test that asks for a capability (sdk-types) as if it
// were an executable: its caller hands Need its own probe.
func executable(t testing.TB, name string) {
	t.Helper()
	if _, ok := versionArgs(name); !ok && known(name) {
		t.Fatalf("%s is not an executable: hand Need its own probe", name)
	}
}
