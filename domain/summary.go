package domain

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// NoteSummary is a step's own one-line summary (docs/scripting.md
// "ctx.summary"): written by the behavior (ctx.summary in an actor's
// receive, an agent's hooks and tools; the shipped behaviors' own: the
// workspace, the relay, the A2A task), kept as a note of the step at the
// commit, one a step, the last written winning (OneSummary). The kernel
// stores it and reads nothing of it; the ledger view shows it on the row.
const NoteSummary = "arbor.summary"

// MaxSummaryChars is the characters (runes) a summary keeps.
const MaxSummaryChars = 120

// SummaryNote is the NoteSummary note of text: its whitespace folded, cut
// to MaxSummaryChars characters at a character, the cut marked.
func SummaryNote(text string) Note {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > MaxSummaryChars {
		text = strings.TrimRight(string([]rune(text)[:MaxSummaryChars-1]), " ") + "…"
	}
	body, _ := json.Marshal(struct {
		Text string `json:"text"`
	}{text})
	return Note{Type: NoteSummary, Body: body}
}

// summaryText is a summary note's (or fact's) text; "" for none.
func summaryText(body json.RawMessage) string {
	var b struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(body, &b)
	return b.Text
}

// SummaryOf is a step's summary: its last NoteSummary note's text, "" for
// none.
func SummaryOf(notes []Note) string {
	out := ""
	for _, n := range notes {
		if n.Type == NoteSummary {
			out = summaryText(n.Body)
		}
	}
	return out
}

// OneSummary is notes with their last NoteSummary note alone (the commit's
// rule: one a step, the last written wins), every other note as it is.
func OneSummary(notes []Note) []Note {
	last := -1
	for i, n := range notes {
		if n.Type == NoteSummary {
			last = i
		}
	}
	if last < 0 {
		return notes
	}
	out := make([]Note, 0, len(notes))
	for i, n := range notes {
		if n.Type != NoteSummary || i == last {
			out = append(out, n)
		}
	}
	return out
}
