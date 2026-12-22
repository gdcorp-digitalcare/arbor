package integtest

import (
	"strings"
	"testing"
)

func TestValkeyDecision(t *testing.T) {
	for _, c := range []struct {
		name, server, require string
		skip                  bool
		fatal                 string // substring; "" for none
	}{
		{"unset, unset: skips", "", "", true, ""},
		{"unset, 1: fails", "", "1", false, "ARBOR_VALKEY_SERVER is unset"},
		{"unset, true: fails", "", "true", false, "ARBOR_VALKEY_SERVER is unset"},
		{"unset, TRUE: fails", "", "TRUE", false, "ARBOR_VALKEY_SERVER is unset"},
		{"set, 1: runs", "/bin/x", "1", false, ""},
		{"set, unset: runs", "/bin/x", "", false, ""},
		{"unset, yes (typo): fails", "", "yes", false, `ARBOR_REQUIRE_VALKEY="yes" is not a true value`},
		{"set, yes (typo): fails", "/bin/x", "yes", false, "is not a true value"},
		{"unset, 0: fails as a typo", "", "0", false, "is not a true value"},
	} {
		t.Run(c.name, func(t *testing.T) {
			skip, fatal := valkeyDecision(c.server, c.require)
			if skip != c.skip {
				t.Fatalf("skip = %v, want %v (msg %q)", skip, c.skip, fatal)
			}
			if c.fatal == "" {
				if !skip && fatal != "" {
					t.Fatalf("unexpected failure %q", fatal)
				}
				return
			}
			if skip || !strings.Contains(fatal, c.fatal) {
				t.Fatalf("fatal = %q, want it to contain %q", fatal, c.fatal)
			}
		})
	}
}

func TestRequireValkeyNamedBinaryMissingFailsEitherWay(t *testing.T) {
	for _, req := range []string{"", "1"} {
		t.Setenv(ValkeyEnv, t.TempDir()+"/no-such-valkey")
		t.Setenv(RequireValkeyEnv, req)
		ft := &recorder{TB: t}
		func() {
			defer func() { _ = recover() }()
			RequireValkey(ft)
		}()
		if !ft.failed || ft.skipped {
			t.Fatalf("require=%q: failed=%v skipped=%v, want a failure", req, ft.failed, ft.skipped)
		}
	}
}

// recorder records Fatal/Skip and stops the caller by panic.
type recorder struct {
	testing.TB
	failed, skipped bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Fatalf(string, ...any) { r.failed = true; panic("fatal") }
func (r *recorder) Fatal(...any)          { r.failed = true; panic("fatal") }
func (r *recorder) Skip(...any)           { r.skipped = true; panic("skip") }
