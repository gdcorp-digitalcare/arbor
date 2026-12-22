package domain_test

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A step's summary is its arbor.summary note: {text}, at most
// MaxSummaryChars characters (cut at a character, marked), one a step, the
// last written winning; a summary staged as a fact (a tool's, through its
// call's handle) becomes the note and is never emitted.
func TestAStepsSummaryIsOneNote(t *testing.T) {
	n := domain.SummaryNote("  ran go test ./...:\n exit 1 ")
	assert.Equal(t, domain.NoteSummary, n.Type)
	assert.JSONEq(t, `{"text":"ran go test ./...: exit 1"}`, string(n.Body))

	long := domain.SummaryNote(strings.Repeat("é", 300))
	text := domain.SummaryOf([]domain.Note{long})
	assert.Equal(t, domain.MaxSummaryChars, utf8.RuneCountInString(text))
	assert.True(t, strings.HasSuffix(text, "…"))

	notes := domain.OneSummary([]domain.Note{domain.SummaryNote("first"), {Type: "loop.x"}, domain.SummaryNote("last")})
	require.Len(t, notes, 2)
	assert.Equal(t, "loop.x", notes[0].Type)
	assert.Equal(t, "last", domain.SummaryOf(notes))
	assert.Empty(t, domain.SummaryOf([]domain.Note{{Type: "loop.x"}}))

	ns, sends := domain.LoopEntries([]domain.LedgerEventInput{{Kind: domain.NoteSummary, Payload: json.RawMessage(`{"text":"edited a.go (+3 −1)"}`)}})
	assert.Empty(t, sends, "never emitted")
	require.Len(t, ns, 1)
	assert.Equal(t, "edited a.go (+3 −1)", domain.SummaryOf(ns))
	ns, _ = domain.LoopEntries([]domain.LedgerEventInput{{Kind: domain.NoteSummary, Payload: json.RawMessage(`{"text":""}`)}})
	assert.Empty(t, ns, "an empty summary writes none")
}

// A3: an app's declared summary is one line of at most MaxAppSummary
// characters; the manifest carries it.
func TestAManifestsSummaryIsOneShortLine(t *testing.T) {
	parse := func(summary string) error {
		raw, _ := json.Marshal(map[string]any{"app": "desk", "roots": []string{"front"}, "agents": map[string]any{"front": map[string]any{}}, "session": map[string]any{"exposed": []string{"front"}}, "summary": summary})
		_, err := domain.ParseManifest(raw)
		return err
	}
	require.NoError(t, parse("Books travel for the team."))
	raw, _ := json.Marshal(map[string]any{"app": "desk", "roots": []string{"front"}, "agents": map[string]any{"front": map[string]any{}}, "session": map[string]any{"exposed": []string{"front"}}, "summary": "Books travel."})
	m, err := domain.ParseManifest(raw)
	require.NoError(t, err)
	assert.Equal(t, "Books travel.", m.Summary)
	assert.True(t, domain.HasCode(parse(strings.Repeat("é", domain.MaxAppSummary+1)), "req.invalid"))
	assert.True(t, domain.HasCode(parse("two\nlines"), "req.invalid"))
}
