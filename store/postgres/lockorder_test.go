package postgres

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The lock order of 002_procs.sql (its header, K-88), held by what the text
// of the SQL can say, with no server: the procedures that take many agent
// rows are the listed walks, each under the session's row (so they serialize
// among themselves, and their order among rows is free), and the one
// procedure that holds no session row and touches many agent rows is
// renew_leases, which COMMITs after each, so holds one at a time.

type sqlDef struct{ kind, name, head, body string }

func procDefs(t *testing.T) []sqlDef {
	t.Helper()
	b, err := sqlFiles.ReadFile("sql/002_procs.sql")
	require.NoError(t, err)
	var lines []string
	for _, l := range strings.Split(string(b), "\n") {
		if i := strings.Index(l, "--"); i >= 0 {
			l = l[:i]
		}
		lines = append(lines, l)
	}
	text := strings.Join(lines, "\n")
	re := regexp.MustCompile(`(?m)^CREATE OR REPLACE (FUNCTION|PROCEDURE) (\w+)\(`)
	locs := re.FindAllStringSubmatchIndex(text, -1)
	var out []sqlDef
	for i, m := range locs {
		end := len(text)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		def := text[m[0]:end]
		head := def
		if j := strings.Index(def, "$$"); j >= 0 {
			head = def[:j]
		}
		out = append(out, sqlDef{kind: text[m[2]:m[3]], name: text[m[4]:m[5]], head: head, body: def[len(head):]})
	}
	require.NotEmpty(t, out)
	return out
}

func TestLockOrder_RenewLeasesIsTheOneProcedureThatCommits(t *testing.T) {
	var procs, commits []string
	for _, d := range procDefs(t) {
		if d.kind == "PROCEDURE" {
			procs = append(procs, d.name)
		}
		if regexp.MustCompile(`(?m)^\s*COMMIT;`).MatchString(d.body) {
			commits = append(commits, d.name)
		}
		if d.name == "renew_leases" {
			assert.Equal(t, "PROCEDURE", d.kind)
			assert.NotRegexp(t, `(?i)\bSET\b`, d.head, "a procedure with a SET clause cannot COMMIT")
		}
	}
	assert.Equal(t, []string{"renew_leases"}, procs)
	assert.Equal(t, []string{"renew_leases"}, commits)
}

func TestLockOrder_TheSubtreeWalksRunUnderTheSessionsRow(t *testing.T) {
	walkers := regexp.MustCompile(`\b(_subtree|_terminate_subtree|_terminate_by)\(`)
	sessionLock := regexp.MustCompile(`(?s)FROM session [a-z]+\s+WHERE[^;]*FOR (NO KEY )?UPDATE`)
	helpers := map[string]bool{"_subtree": true, "_terminate_subtree": true, "_terminate_by": true}
	var callers []string
	for _, d := range procDefs(t) {
		if helpers[d.name] || !walkers.MatchString(d.body) {
			continue
		}
		callers = append(callers, d.name)
		assert.True(t, sessionLock.MatchString(d.body), "%s walks a subtree (many agent rows, in the walk's order) and takes no session row first", d.name)
	}
	sort.Strings(callers)
	assert.Equal(t, []string{"commit_step", "kill_subtree", "sweep", "terminate_session", "terminate_subtree"}, callers,
		"a new walker of agent rows names its place in the lock order (002_procs.sql's header) and joins this list")
}

// The deferred close (K-88): a move to closed hands the outcome blob's body
// back unput only to commit_step, which puts it with its other blobs in sha
// order. No other caller passes p_defer, so every other close puts its one
// blob itself.
func TestLockOrder_OnlyCommitStepDefersTheClosingBlob(t *testing.T) {
	deferring := regexp.MustCompile(`_(transition|maybe_close_session)\([^;]*\b(true|p_defer)\)`)
	var who []string
	for _, d := range procDefs(t) {
		if d.name == "_transition" || d.name == "_maybe_close_session" {
			continue
		}
		if deferring.MatchString(d.body) {
			who = append(who, d.name)
		}
	}
	assert.Equal(t, []string{"commit_step"}, who)
}
