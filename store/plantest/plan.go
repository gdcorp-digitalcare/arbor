package plantest

import (
	"fmt"
	"regexp"
	"strings"
)

// The readings of a plan, and the figures of one, that the plan tests of
// both packages take.

// KeptCalls is the call whose plans are the connection's kept ones: past
// plpgsql's five custom plans and its comparison.
const KeptCalls = 11

// SweepProbeTables is every table the sweeper's read reads, derived from
// its plans (TestTheSweepersReadKeepsPositionOrderWhateverTheTablesSize
// asserts no plan reads another): the tables a VACUUM mid-seed is probed
// with.
func SweepProbeTables() []string {
	return []string{"agent", "binding", "ledger_blob", "outbox_event", "session"}
}

// RemovedByFilter matches the rows a plan node's filter removed.
var RemovedByFilter = regexp.MustCompile(`Rows Removed by Filter: ([0-9]+)`)

// PageScan is the plan's read of the outbox in the page step (the first
// node on outbox_event o) and the rows its filter removed.
func PageScan(plan string) (string, int) {
	lines := strings.Split(plan, "\n")
	for i, l := range lines {
		if !strings.Contains(l, "on outbox_event o ") {
			continue
		}
		removed := 0
		for _, n := range lines[i+1 : min(i+6, len(lines))] {
			if strings.Contains(n, "->") {
				break
			}
			if m := RemovedByFilter.FindStringSubmatch(n); m != nil {
				fmt.Sscan(m[1], &removed)
			}
		}
		return strings.TrimSpace(l), removed
	}
	return "", -1
}

// PlanLineRe matches a plan's node line (its cost).
var PlanLineRe = regexp.MustCompile(`\(cost=[0-9]`)

// queryText is a plan's statement, its whitespace folded.
// QueryText is a plan's statement, its whitespace folded.
func QueryText(plan string) string { return queryText(plan) }

func queryText(plan string) string {
	_, rest, ok := strings.Cut(plan, "Query Text:")
	if !ok {
		return "?"
	}
	var q []string
	for _, l := range strings.Split(rest, "\n") {
		if PlanLineRe.MatchString(l) || strings.HasPrefix(strings.TrimSpace(l), "Query Parameters:") {
			break
		}
		q = append(q, l)
	}
	return strings.Join(strings.Fields(strings.Join(q, " ")), " ")
}

// Marker is a statement's name in the survey: its text's first 90
// characters, its whitespace folded.
func Marker(plan string) string {
	q := queryText(plan)
	if len(q) > 90 {
		q = q[:90]
	}
	return q
}

// PrevSearchMarker is the text of the statement of the search, the old
// _stream_prev (a typed binding's), for a test reading its plans.
const PrevSearchMarker = "ORDER BY o.pos DESC LIMIT 64"

// PlanRowsRe reads the actual rows and loops of a plan's node line.
var PlanRowsRe = regexp.MustCompile(`actual time=[0-9.]+\.\.[0-9.]+ rows=([0-9]+) loops=([0-9]+)`)
