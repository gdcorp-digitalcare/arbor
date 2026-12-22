// Package sandboxtest owns one decision for every test that needs a sandbox
// strategy: run it, skip it, or fail. Where ARBOR_REQUIRE_SANDBOX is unset
// a test whose strategy did not probe available here skips, as it always
// did, so a developer's machine is unchanged. Where it names strategies
// (CI sets ARBOR_REQUIRE_SANDBOX=bubblewrap once its runner has proved it
// can sandbox; a nightly run on a Mac sets seatbelt), a test that would have
// skipped because a named strategy is missing or refused fails instead,
// saying what was probed and what the probe answered: a check that can pass
// by not running does not pass. A test for a strategy not named still
// skips. The value is a comma-separated list (spaces trimmed, empty items
// ignored), read as tooltest reads ARBOR_REQUIRE_TOOLS; a name in it that no
// probe of the machine answers for fails every test that consults it, so a
// typo cannot turn the rule off.
//
// The strategies are whatever the caller's probes name (the engine's
// sandbox.Detect), not a closed list of this package's, so there is no file
// of known names beside it as there is beside tooltest.
//
// The package imports nothing of ours or of the workspace module: a caller
// hands it the probes (the engine's sandbox.Detect, or a node's reflection)
// as Probe values. It keeps its own decision rather than sharing tooltest's:
// it falls under module/coding's import rule, and its names come from the
// probes, where tooltest's are a closed list.
package sandboxtest

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// Env is the variable that names the strategy that must work here.
const Env = "ARBOR_REQUIRE_SANDBOX"

// Probe is one strategy as the machine's detection answered it.
type Probe struct {
	Name      string
	Available bool
	Reason    string
}

// Verdict is what a test does about one strategy.
type Verdict int

const (
	// Run: the strategy probed available.
	Run Verdict = iota
	// Skip: it did not, and nothing requires it.
	Skip
	// Fail: it is required and did not, or the requirement names no
	// strategy.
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

// Requires says the variable names strategy.
func Requires(strategy string) bool { return listNames(Required(), strategy) }

// listNames says the value required names strategy.
func listNames(required, strategy string) bool {
	for _, r := range List(required) {
		if r == strategy {
			return true
		}
	}
	return false
}

// Decide is the decision, with nothing read: required is the variable's
// value, strategy the one a test needs, probes what the machine's detection
// answered for every strategy. The message says why.
func Decide(required, strategy string, probes []Probe) (Verdict, string) {
	var names []string
	var p *Probe
	for i := range probes {
		names = append(names, probes[i].Name)
		if probes[i].Name == strategy {
			p = &probes[i]
		}
	}
	if msg := unknown(required, probes); msg != "" {
		return Fail, msg
	}
	named := listNames(required, strategy)
	if p == nil {
		return Fail, fmt.Sprintf("the test needs %s, and the probes name none such (%s)", strategy, strings.Join(names, ", "))
	}
	if p.Available {
		return Run, ""
	}
	if named {
		return Fail, fmt.Sprintf("%s=%s: %s must run here, and its probe refused it: %s", Env, required, strategy, p.Reason)
	}
	return Skip, fmt.Sprintf("%s is not available here: %s", strategy, p.Reason)
}

// unknown is the failure of a value naming a strategy no probe answers
// for, or "".
func unknown(required string, probes []Probe) string {
	var names []string
	for _, p := range probes {
		names = append(names, p.Name)
	}
	for _, r := range List(required) {
		found := false
		for _, n := range names {
			found = found || n == r
		}
		if !found {
			return fmt.Sprintf("%s=%q names %q, a strategy this machine does not probe (the probes name %s): unset it, or name only strategies that must work", Env, required, r, strings.Join(names, ", "))
		}
	}
	return ""
}

// Need runs the rest of the test only where strategy runs: it skips where
// strategy is unavailable and not required (why says what still covers the
// case), and fails where it is required.
func Need(t testing.TB, strategy string, probes []Probe, why string) {
	t.Helper()
	switch v, msg := Decide(Required(), strategy, probes); v {
	case Fail:
		t.Fatal(msg)
	case Skip:
		if why != "" {
			msg += ": " + why
		}
		t.Skip(msg)
	}
}

// Available is the strategies to run, in the probes' order: each that probed
// available. A per-strategy loop that drops a strategy it cannot run skips
// it by omission, so a required strategy that did not probe available fails
// the test here (marked failed, naming the strategy, while the strategies
// that run still run: with seatbelt,bubblewrap on a Mac the Seatbelt cases
// run and the test fails for bubblewrap), and a requirement that names no
// strategy fails it at once.
func Available(t testing.TB, probes []Probe) []string {
	t.Helper()
	var out []string
	for _, p := range probes {
		switch v, msg := Decide(Required(), p.Name, probes); v {
		case Fail:
			if unknown(Required(), probes) != "" {
				t.Fatal(msg)
			}
			t.Error(msg)
		case Run:
			out = append(out, p.Name)
		}
	}
	return out
}
