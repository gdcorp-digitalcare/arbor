package match_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/module/quality/match"
)

// lines is the transcript's lines that start with a position, by the
// actor they name, and where the window's marks are.
func positions(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		switch {
		case strings.HasPrefix(l, "["):
			out = append(out, l[:strings.Index(l, "]")+1])
		case strings.HasPrefix(l, match.WindowBegins):
			out = append(out, "begin")
		case strings.HasPrefix(l, match.WindowEnds):
			out = append(out, "end")
		}
	}
	return out
}

// A judge reads the ledger up to the window's end, the window marked
// (docs/2026-11-08-design-eval-v2.md §4): by default everything before it, narrowed
// to the last N turns before the window, or to the window's actors'.
func TestTheContextIsTheLedgerUpToTheWindowWithTheWindowMarked(t *testing.T) {
	l := support()
	triage := slice(5, 13, 4, "c")
	text := match.Transcript(l.agents, l.entries, nil, triage, match.Context{})
	assert.Equal(t, []string{"[3]", "begin", "[6]", "[9]", "[12]", "end"}, positions(text), "every step before, the window's span marked, nothing after:\n%s", text)
	assert.Contains(t, text, "[3] support (r) step 1", "a step names its actor's definition and id")
	assert.Contains(t, text, "positions 5 to 13, of triage (c)", "the mark names the window's actors")
	assert.Contains(t, text, "call lookup", "the calls")
	assert.Contains(t, text, `reply "found"`, "the replies")
	assert.Contains(t, text, "user_msg", "what was consumed")

	text = match.Transcript(l.agents, l.entries, nil, triage, match.Context{Actor: true})
	assert.Equal(t, []string{"begin", "[6]", "[12]", "end"}, positions(text), "the window's actor's steps only, in the window too:\n%s", text)

	last := slice(14, 16, 13, "r")
	text = match.Transcript(l.agents, l.entries, nil, last, match.Context{Turns: 2})
	assert.Equal(t, []string{"[6]", "[9]", "[12]", "begin", "[15]", "end"}, positions(text), "the last two turns before the window (triage's, the worker's), not support's first:\n%s", text)
}
