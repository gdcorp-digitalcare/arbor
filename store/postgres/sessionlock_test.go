package postgres_test

import (
	"io/fs"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/store/postgres"
)

// The per-session order (docs/read-write.md §3.2, 002_procs.sql's
// conventions; docs/tasks.md K-38): a session's positions become visible in
// the order they were drawn from ledger_pos because every procedure that
// draws one first takes that session's row (FOR [NO KEY] UPDATE) and holds
// it to its commit. Nothing but this test checks that a new procedure does.
//
// A drawer is a function whose text draws from the sequence (nextval of
// ledger_pos, or an insert into message or ledger_event, whose position
// defaults to one), or calls a drawer. A drawer must take the session's row,
// at the top level of its body (not in a branch or a loop), before its first
// draw or call of a drawer, unless it is named below.

// sessionLockCreators draw for a session no one else can see yet.
var sessionLockCreators = map[string]string{
	"create_session": "inserts the session row in this transaction and draws for it: no other transaction can see or lock it until it commits",
	"import_session": "inserts the session row in this transaction (its positions drawn by the store just before, store/postgres/import.go, for a session that does not exist yet) and writes for it: invisible until it commits",
}

// sessionLockHelpers are called only by drawers that hold the lock (or by
// creators, or by another helper): the test checks every caller, from the
// functions' text, and that the helper has one.
var sessionLockHelpers = map[string]string{
	"_bounce":              "called by _transition, itself called only under a lock",
	"_deliver":             "the binding delivery of a write, called by the procedures that write under the session's lock",
	"_insert_binding":      "called by create_session, ensure_root_instance and commit_step",
	"_insert_message":      "called by create_session, ensure_root_instance and insert_message",
	"_maybe_close_session": "called by _transition, terminate_session and fork_session",
	"_terminate_by":        "called by commit_step",
	"_terminate_subtree":   "called by commit_step, terminate_subtree, terminate_session and sweep",
	"_transition":          "called by commit_step, kill_subtree and the terminate helpers",
}

var (
	sqlFuncRe   = regexp.MustCompile(`(?s)CREATE OR REPLACE FUNCTION (\w+)\(.*?\$\$(.*?)\$\$;`)
	sqlCommentR = regexp.MustCompile(`--[^\n]*`)
	drawTokenRe = regexp.MustCompile(`(?i)nextval\('ledger_pos'\)|\bINSERT\s+INTO\s+(?:message|ledger_event)\b`)
	lockRe      = regexp.MustCompile(`(?i)\bFOR\s+(?:NO\s+KEY\s+)?UPDATE\b`)
	fromRe      = regexp.MustCompile(`(?i)\bFROM\s+(\w+)`)
	ifRe        = regexp.MustCompile(`(?i)\bIF\b`)
	endIfRe     = regexp.MustCompile(`(?i)\bEND\s+IF\b`)
	loopRe      = regexp.MustCompile(`(?i)\bLOOP\b`)
	endLoopRe   = regexp.MustCompile(`(?i)\bEND\s+LOOP\b`)
)

func sqlFunctions(t *testing.T, src string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, m := range sqlFuncRe.FindAllStringSubmatch(src, -1) {
		out[m[1]] = sqlCommentR.ReplaceAllString(m[2], "")
	}
	require.NotEmpty(t, out)
	return out
}

func callRe(name string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\s*\(`)
}

// sessionLockOffset is where the body takes the session's row at its top
// level, or -1: a statement whose first FROM names session and that ends in
// FOR [NO KEY] UPDATE, with no IF or LOOP open before it.
func sessionLockOffset(body string) int {
	off := 0
	for _, stmt := range strings.SplitAfter(body, ";") {
		start := off
		off += len(stmt)
		if !lockRe.MatchString(stmt) {
			continue
		}
		m := fromRe.FindStringSubmatch(stmt)
		if m == nil || strings.ToLower(m[1]) != "session" {
			continue
		}
		before := body[:start+len(stmt)] // the statement's own IF or LOOP opens before it
		depth := len(ifRe.FindAllString(before, -1)) - 2*len(endIfRe.FindAllString(before, -1)) +
			len(loopRe.FindAllString(before, -1)) - 2*len(endLoopRe.FindAllString(before, -1))
		if depth == 0 {
			return start
		}
	}
	return -1
}

// sessionLockFindings is every way src's functions break the rule, and the
// drawers it saw.
func sessionLockFindings(t *testing.T, src string) (findings []string, drawers []string) {
	t.Helper()
	fns := sqlFunctions(t, src)
	isDrawer := map[string]bool{}
	for n, b := range fns {
		if drawTokenRe.MatchString(b) {
			isDrawer[n] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for n, b := range fns {
			if isDrawer[n] {
				continue
			}
			for d := range isDrawer {
				if callRe(d).MatchString(b) {
					isDrawer[n], changed = true, true
					break
				}
			}
		}
	}
	for n := range isDrawer {
		drawers = append(drawers, n)
	}
	sort.Strings(drawers)

	valid := map[string]bool{}
	for _, n := range drawers {
		if _, ok := sessionLockCreators[n]; ok {
			valid[n] = true
			continue
		}
		if _, ok := sessionLockHelpers[n]; ok {
			continue
		}
		b := fns[n]
		first := -1
		if m := drawTokenRe.FindStringIndex(b); m != nil {
			first = m[0]
		}
		for d := range isDrawer {
			if d == n {
				continue
			}
			if m := callRe(d).FindStringIndex(b); m != nil && (first < 0 || m[0] < first) {
				first = m[0]
			}
		}
		lock := sessionLockOffset(b)
		switch {
		case lock < 0:
			findings = append(findings, n+" draws a ledger position and takes no session row (FROM session ... FOR [NO KEY] UPDATE, at its top level)")
		case first >= 0 && lock > first:
			findings = append(findings, n+" draws a ledger position before it takes the session's row")
		default:
			valid[n] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for h := range sessionLockHelpers {
			if valid[h] || !isDrawer[h] {
				continue
			}
			callers := 0
			ok := true
			for n, b := range fns {
				if n != h && callRe(h).MatchString(b) {
					callers++
					ok = ok && valid[n]
				}
			}
			if callers > 0 && ok {
				valid[h], changed = true, true
			}
		}
	}
	for h := range sessionLockHelpers {
		switch {
		case !isDrawer[h]:
			findings = append(findings, "sessionLockHelpers names "+h+", which draws no position")
		case !valid[h]:
			findings = append(findings, h+" is named a helper but has no caller, or a caller that is not under the session's lock")
		}
	}
	for c := range sessionLockCreators {
		if !isDrawer[c] {
			findings = append(findings, "sessionLockCreators names "+c+", which draws no position")
		}
	}
	sort.Strings(findings)
	return findings, drawers
}

func procsSQL(t *testing.T) string {
	t.Helper()
	b, err := fs.ReadFile(postgres.SQL(), "002_procs.sql")
	require.NoError(t, err)
	return string(b)
}

func TestEveryProcedureThatDrawsAPositionTakesTheSessionRowFirst(t *testing.T) {
	findings, drawers := sessionLockFindings(t, procsSQL(t))
	assert.Empty(t, findings)
	t.Logf("%d drawers: %s", len(drawers), strings.Join(drawers, ", "))
}

// The rule can fail: the real text with the lock taken away, taken late,
// taken in a branch, and a new drawer that never takes it.
func TestTheSessionLockRuleCatchesWhatItIsFor(t *testing.T) {
	src := procsSQL(t)
	lock := "PERFORM 1 FROM session x WHERE x.id = p_session FOR NO KEY UPDATE;"
	require.Equal(t, 1, strings.Count(src, lock), "append_events' lock statement, the mutations' anchor")

	cases := map[string]string{
		"no lock":          strings.Replace(src, lock, "PERFORM 1;", 1),
		"lock in a branch": strings.Replace(src, lock, "IF p_session IS NOT NULL THEN "+lock+" END IF;", 1),
		"a new drawer":     src + "\nCREATE OR REPLACE FUNCTION fresh_writer(p_agent text) RETURNS void LANGUAGE plpgsql AS $$\nBEGIN\n    INSERT INTO ledger_event (session_id, agent_id, kind) VALUES ('s', p_agent, 'k');\nEND;\n$$;\n",
	}
	for name, mutated := range cases {
		t.Run(name, func(t *testing.T) {
			require.NotEqual(t, src, mutated)
			findings, _ := sessionLockFindings(t, mutated)
			assert.NotEmpty(t, findings)
		})
	}
	t.Run("lock after the draw", func(t *testing.T) {
		late := "    PERFORM _deliver(p_session, v_after, NULL);\n    IF jsonb_array_length(_jsonb_array(p_events)) > 0 THEN"
		require.Equal(t, 1, strings.Count(src, late))
		mutated := strings.Replace(strings.Replace(src, lock, "PERFORM 1;", 1), late, lock+"\n"+late, 1)
		findings, _ := sessionLockFindings(t, mutated)
		assert.NotEmpty(t, findings)
	})
}
