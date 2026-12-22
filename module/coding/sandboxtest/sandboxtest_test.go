package sandboxtest_test

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding/sandboxtest"
)

// A Mac's probes: Seatbelt runs, bubblewrap is Linux's.
var mac = []sandboxtest.Probe{
	{Name: "seatbelt", Available: true},
	{Name: "bubblewrap", Reason: "bubblewrap is Linux's sandbox; this node runs darwin"},
	{Name: "none", Available: true},
}

// A Linux runner's probes: bubblewrap runs, Seatbelt is macOS's.
var linux = []sandboxtest.Probe{
	{Name: "seatbelt", Reason: "Seatbelt is macOS's sandbox; this node runs linux"},
	{Name: "bubblewrap", Available: true},
	{Name: "none", Available: true},
}

// A Mac whose Seatbelt refuses: sandbox-exec is there and its probe failed.
var macRefused = []sandboxtest.Probe{
	{Name: "seatbelt", Reason: "sandbox-exec: sandbox_apply: Operation not permitted"},
	{Name: "bubblewrap", Reason: "bubblewrap is Linux's sandbox; this node runs darwin"},
	{Name: "none", Available: true},
}

// A machine where both run (no such machine exists; the decision does not care).
var bothRun = []sandboxtest.Probe{
	{Name: "seatbelt", Available: true},
	{Name: "bubblewrap", Available: true},
	{Name: "none", Available: true},
}

// The decision is a table: unset skips what is absent; a required strategy
// present runs and absent fails, saying what the probe answered; another
// strategy still skips; the value is a list, spaces trimmed and empty items
// dropped; a name in it that no probe answers for fails everywhere.
func TestTheDecision(t *testing.T) {
	for _, c := range []struct {
		name, required, strategy string
		probes                   []sandboxtest.Probe
		want                     sandboxtest.Verdict
		says                     []string
	}{
		{"unset, absent: skip", "", "bubblewrap", mac, sandboxtest.Skip, []string{"bubblewrap is not available here", "this node runs darwin"}},
		{"unset, present: run", "", "seatbelt", mac, sandboxtest.Run, nil},
		{"required and present: run", "bubblewrap", "bubblewrap", linux, sandboxtest.Run, nil},
		{"required and absent: fail", "bubblewrap", "bubblewrap", mac, sandboxtest.Fail, []string{"ARBOR_REQUIRE_SANDBOX=bubblewrap", "its probe refused it", "this node runs darwin"}},
		{"another strategy absent: skip", "bubblewrap", "seatbelt", linux, sandboxtest.Skip, []string{"seatbelt is not available here"}},
		{"another strategy present: run", "seatbelt", "none", mac, sandboxtest.Run, nil},
		{"unknown value, present: fail", "bubblewarp", "seatbelt", mac, sandboxtest.Fail, []string{`ARBOR_REQUIRE_SANDBOX="bubblewarp"`, `names "bubblewarp"`, "seatbelt, bubblewrap, none"}},
		{"unknown value, absent: fail", "bubblewarp", "bubblewrap", mac, sandboxtest.Fail, []string{`names "bubblewarp"`}},
		{"seatbelt required, present: run", "seatbelt", "seatbelt", mac, sandboxtest.Run, nil},
		{"seatbelt required, refused: fail", "seatbelt", "seatbelt", macRefused, sandboxtest.Fail, []string{"ARBOR_REQUIRE_SANDBOX=seatbelt", "seatbelt must run here", "sandbox-exec: sandbox_apply: Operation not permitted"}},
		{"seatbelt required, missing: fail", "seatbelt", "seatbelt", linux, sandboxtest.Fail, []string{"seatbelt must run here", "this node runs linux"}},
		{"a list, both present: run", "seatbelt, bubblewrap", "seatbelt", bothRun, sandboxtest.Run, nil},
		{"a list on a Mac: seatbelt runs", "seatbelt,bubblewrap", "seatbelt", mac, sandboxtest.Run, nil},
		{"a list on a Mac: bubblewrap fails", "seatbelt,bubblewrap", "bubblewrap", mac, sandboxtest.Fail, []string{"ARBOR_REQUIRE_SANDBOX=seatbelt,bubblewrap", "bubblewrap must run here", "this node runs darwin"}},
		{"a list, empty items ignored", ",bubblewrap,,", "bubblewrap", mac, sandboxtest.Fail, []string{"bubblewrap must run here"}},
		{"a list, a strategy not in it: skip", "seatbelt", "bubblewrap", mac, sandboxtest.Skip, []string{"bubblewrap is not available here"}},
		{"a typo in a list: fail", "seatbelt,bubblewarp", "seatbelt", mac, sandboxtest.Fail, []string{`names "bubblewarp"`}},
		{"only commas: as unset", " , ", "bubblewrap", mac, sandboxtest.Skip, nil},
		{"a strategy no probe names: fail", "", "chroot", mac, sandboxtest.Fail, []string{"needs chroot"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, msg := sandboxtest.Decide(c.required, c.strategy, c.probes)
			assert.Equal(t, c.want, got, msg)
			for _, s := range c.says {
				assert.Contains(t, msg, s)
			}
		})
	}
}

// fake records what Available did to a test.
type fake struct {
	testing.TB
	fatal, errs []string
}

func (f *fake) Helper()           {}
func (f *fake) Fatal(args ...any) { f.fatal = append(f.fatal, fmt.Sprint(args...)) }
func (f *fake) Error(args ...any) { f.errs = append(f.errs, fmt.Sprint(args...)) }

// Available runs what runs and fails the test for a required strategy that
// does not, without stopping the others; a name no probe answers for stops
// the test at once.
func TestAvailableRunsWhatRunsAndFailsWhatIsRequired(t *testing.T) {
	t.Setenv(sandboxtest.Env, "seatbelt,bubblewrap")
	f := &fake{}
	got := sandboxtest.Available(f, mac)
	assert.Equal(t, []string{"seatbelt", "none"}, got, "the Seatbelt cases still run")
	assert.Empty(t, f.fatal)
	require.Len(t, f.errs, 1)
	assert.Contains(t, f.errs[0], "bubblewrap must run here")

	t.Setenv(sandboxtest.Env, "seatbelt")
	f = &fake{}
	assert.Equal(t, []string{"seatbelt", "none"}, sandboxtest.Available(f, mac))
	assert.Empty(t, f.fatal)
	assert.Empty(t, f.errs, "bubblewrap is not named: omitted, as a skip")

	t.Setenv(sandboxtest.Env, "seatbelt,bubblewarp")
	f = &fake{}
	sandboxtest.Available(f, mac)
	assert.NotEmpty(t, f.fatal, "a typo stops the test")
}
