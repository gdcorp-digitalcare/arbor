package postgres_test

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// session_head is a session's newest write_end row (002_procs.sql), so every
// write that gives a session a position records the end of it there in its
// own transaction. The contract suite checks the heads on what each case
// left (requireSessionHeadsAfter), which catches a writer only on a path a
// case runs; this reads the procedures' sources, so a new allocator with no
// case yet fails here first.
//
// A position is allocated by the sequence (nextval('ledger_pos')) or by an
// insert into the two tables whose key defaults to it (message.seq,
// ledger_event.pos). A function allocates when its body does, or calls one
// that does. Each such function either records an end after its last
// allocation (_end_write, _end_write_since, or an INSERT INTO write_end of
// its own) or is a helper that allocates for its caller, which records it;
// both lists are named here, as internal/boundaries names its exceptions,
// and the test fails when the sources and the lists part. Changing either
// list is a reviewed change: a new recorder or helper is checked against the
// contract hook before it is listed.
//
// The order is read from the text (the last end after the last allocation),
// so a write in a loop is read as its body's text; which session an end is
// for is the contract hook's to check, not this one's.
var writeEndRecorders = map[string]string{
	"create_session":       "_end_write after the session's first rows",
	"ensure_root_instance": "_end_write after the instance and its deliveries",
	"join_participant":     "_end_write after the join's event and deliveries",
	"leave_participant":    "_end_write after the leave's event and deliveries",
	"identify_participant": "_end_write after the identity's event and deliveries",
	"append_events":        "_end_write after the events and deliveries",
	"insert_message":       "its own INSERT INTO write_end at the message's seq",
	"advance_clock":        "_end_write after the clock's event and deliveries",
	"commit_step":          "its own INSERT INTO write_end at currval, after every row of the step",
	"terminate_subtree":    "_end_write after the terminates and deliveries",
	"terminate_session":    "_end_write_since after the terminates, the close and deliveries",
	"kill_subtree":         "_end_write after the kills and deliveries",
	"sweep":                "_end_write_since in each session it wrote in",
	"fork_session":         "the copied ends, the fork's event in the origin, and the end of a close it writes anew",
	"import_session":       "the archive's ends, at the positions the store reserved for them (import.go)",
}

// writeEndHelpers allocate for their caller, which records the end (each is
// reached only from a recorder: the test checks every caller).
var writeEndHelpers = map[string]string{
	"_bounce":              "a bounced message, in the transition that bounced it",
	"_maybe_close_session": "the session's outcome, in the write that closed its last actor",
	"_transition":          "an actor's close (closed_pos) and what it bounces",
	"_deliver":             "the bindings' deliveries, in the write that made them due",
	"_insert_binding":      "a binding's first deliveries (_deliver)",
	"_insert_message":      "a message's seq, for create_session, ensure_root_instance and insert_message",
	"_terminate_subtree":   "the subtree's closes (_transition)",
	"_terminate_by":        "a terminate's closes (_transition)",
}

var (
	sqlFunction   = regexp.MustCompile(`(?s)CREATE OR REPLACE FUNCTION\s+([a-z_][a-z0-9_]*)\s*\(.*?\$\$(.*?)\$\$`)
	sqlComment    = regexp.MustCompile(`--[^\n]*`)
	sqlAllocation = regexp.MustCompile(`nextval\('ledger_pos'\)|INSERT INTO message\b|INSERT INTO ledger_event\b`)
	sqlEnd        = regexp.MustCompile(`\b_end_write\s*\(|\b_end_write_since\s*\(|INSERT INTO write_end\b`)
)

type sqlFunc struct{ name, body string }

func procedureSources(t *testing.T) []sqlFunc {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("sql", "002_procs.sql"))
	require.NoError(t, err)
	var out []sqlFunc
	for _, m := range sqlFunction.FindAllStringSubmatch(string(raw), -1) {
		out = append(out, sqlFunc{name: m[1], body: sqlComment.ReplaceAllString(m[2], "")})
	}
	require.NotEmpty(t, out)
	return out
}

func calls(body, name string) []int {
	var at []int
	for _, m := range regexp.MustCompile(`\b`+regexp.QuoteMeta(name)+`\s*\(`).FindAllStringIndex(body, -1) {
		at = append(at, m[0])
	}
	return at
}

func TestEveryWriteOfASessionPositionRecordsItsEnd(t *testing.T) {
	fns := procedureSources(t)
	// the allocating functions, to a fixpoint over their calls
	allocates := map[string]bool{}
	for _, f := range fns {
		if sqlAllocation.MatchString(f.body) {
			allocates[f.name] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, f := range fns {
			if allocates[f.name] {
				continue
			}
			for g := range allocates {
				if g != f.name && len(calls(f.body, g)) > 0 {
					allocates[f.name], changed = true, true
					break
				}
			}
		}
	}
	var recorders, helpers []string
	for _, f := range fns {
		if !allocates[f.name] {
			continue
		}
		last := -1
		for _, m := range sqlAllocation.FindAllStringIndex(f.body, -1) {
			last = max(last, m[0])
		}
		for g := range allocates {
			if g == f.name {
				continue
			}
			for _, at := range calls(f.body, g) {
				last = max(last, at)
			}
		}
		end := -1
		for _, m := range sqlEnd.FindAllStringIndex(f.body, -1) {
			end = max(end, m[0])
		}
		if end > last {
			recorders = append(recorders, f.name)
		} else {
			helpers = append(helpers, f.name)
		}
	}
	sort.Strings(recorders)
	sort.Strings(helpers)
	assert.Equal(t, sortedNames(writeEndRecorders), recorders,
		"the functions that allocate a session position and record its end after their last allocation (writeEndRecorders)")
	assert.Equal(t, sortedNames(writeEndHelpers), helpers,
		"the functions that allocate a session position and leave its end to their caller (writeEndHelpers): a new one is a writer that records no end, unless every caller is a recorder")
	// a helper is reached only from functions that allocate, so its caller is
	// checked as one of them; and the node's Go code calls no helper itself
	goFiles, err := filepath.Glob("*.go")
	require.NoError(t, err)
	for _, h := range helpers {
		for _, f := range goFiles {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			require.NoError(t, err)
			assert.Empty(t, calls(string(src), h), "%s calls the helper %s, which leaves its end to a recorder", f, h)
		}
	}
}

// sortedNames is the list's names, sorted.
func sortedNames(m map[string]string) []string {
	return slices.Sorted(maps.Keys(m))
}
