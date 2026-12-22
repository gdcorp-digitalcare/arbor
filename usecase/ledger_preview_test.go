package usecase_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// previewFixture is the journal's fixture with content: the customer's
// message, front's model call (its text, a tool it asked for, its tokens),
// the call's arguments and its result, the peer message it sent, a long
// reply, and the scout's held call whose call_waiting carries its link.
func previewFixture() *journalFixture {
	f := newJournalFixture()
	f.rows[3].Payload = json.RawMessage(`{"text":"where   is\nmy order?"}`)
	usage := &domain.Usage{Input: 100, CacheRead: 20, Output: 7}
	items, _ := json.Marshal([]domain.Item{
		{Type: domain.ItemMessage, Role: domain.RoleAssistant, Content: domain.Text("Let me look that up."),
			Arbor: &domain.ItemMeta{Served: &domain.Served{Provider: "anthropic", Record: "claude", Model: "sonnet"}, Usage: usage}},
		{Type: domain.ItemFunctionCall, CallID: "k1", Name: "lookup", Arguments: `{"order": 42}`},
		{Type: domain.ItemFunctionCallResult, CallID: "k1", Name: "lookup", Output: json.RawMessage(`"shipped on Monday"`), Arbor: &domain.ItemMeta{DurationMS: 35}},
	})
	f.rows[4].Step.Entries = items
	f.rows[5].Payload = json.RawMessage(`{"order":42,"note":"archive it"}`)
	f.rows[12].Payload = json.RawMessage(`{"call_id":"c1","tool":"refund","reason":"client","arguments":{"amount":12},"url":"https://idp.example/authorize?state=s3cr3t"}`)
	f.rows[14].Payload = json.RawMessage(`{"text":"` + strings.Repeat("ü", 300) + `"}`)
	return f
}

// Each row carries its content in short: a message's text, a payload as
// compact JSON, a call's arguments and result with its duration, the
// model's provider, model, text, the tools it asked for and its tokens;
// a preview is cut at PreviewMax characters on a character boundary.
func TestLedgerRowsCarryTheirContentInShort(t *testing.T) {
	f := previewFixture()
	v, err := f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	require.Len(t, v.Rows, 4)
	front := v.Rows[0]
	require.Len(t, front.Consumed, 1)
	assert.Equal(t, "where is my order?", front.Consumed[0].Preview, "a message's text, its whitespace folded")
	require.Len(t, front.Calls, 1)
	c := front.Calls[0]
	assert.Equal(t, `{"order":42}`, c.ArgsPreview)
	assert.Equal(t, "shipped on Monday", c.ResultPreview)
	require.NotNil(t, c.DurationMS)
	assert.EqualValues(t, 35, *c.DurationMS)
	assert.Empty(t, c.Error)
	require.Len(t, front.Sent, 2)
	assert.Equal(t, `{"order":42,"note":"archive it"}`, front.Sent[0].Preview, "a payload without a text, as compact JSON")
	require.NotNil(t, front.Model)
	assert.Equal(t, usecase.LedgerModel{Provider: "claude", Model: "sonnet", TextPreview: "Let me look that up.", ToolCalls: []string{"lookup"}, TokensIn: 120, TokensOut: 7}, *front.Model)

	assert.Nil(t, v.Rows[1].Model, "a step with no model call has none")

	reply := v.Rows[3]
	require.Len(t, reply.Sent, 1)
	p := reply.Sent[0].Preview
	assert.Equal(t, usecase.PreviewMax, utf8.RuneCountInString(p))
	assert.True(t, utf8.ValidString(p), "cut at a character boundary")
	assert.True(t, strings.HasSuffix(p, "…"))
}

// A failed call's result is its error, not a preview.
func TestALedgerCallsFailureIsItsError(t *testing.T) {
	f := previewFixture()
	items, _ := json.Marshal([]domain.Item{
		{Type: domain.ItemFunctionCall, CallID: "k1", Name: "lookup", Arguments: `{}`},
		{Type: domain.ItemFunctionCallResult, CallID: "k1", Name: "lookup", Output: json.RawMessage(`"{\"error\":\"the order service is down\"}"`)},
	})
	f.rows[4].Step.Entries = items
	v, err := f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	c := v.Rows[0].Calls[0]
	assert.Equal(t, "the order service is down", c.Error)
	assert.Empty(t, c.ResultPreview)
	assert.Nil(t, c.DurationMS, "no duration recorded, none invented")
}

// A preview is cut from what the step read shows the same caller, never
// from more: every preview of a row is the preview of the drawer's
// payload, arguments or result for that step.
func TestALedgerPreviewIsTheStepReadInShort(t *testing.T) {
	f := previewFixture()
	ops := domain.SessionCaller(employee, f.session)
	views := f.views()
	v, err := views.Ledger(context.Background(), ops, usecase.LedgerViewQuery{})
	require.NoError(t, err)
	for _, row := range v.Rows {
		sv, err := views.Step(context.Background(), ops, row.SessionStep)
		require.NoError(t, err)
		for i, c := range row.Consumed {
			assert.Equal(t, usecase.PayloadPreview(sv.Consumed[i].Payload), c.Preview)
		}
		for i, s := range row.Sent {
			if s.Spawn {
				assert.Empty(t, s.Preview, "a spawn's payload is its child's id, the row's to_agent already")
				continue
			}
			assert.Equal(t, usecase.PayloadPreview(sv.Sent[i].Payload), s.Preview)
		}
		for i, c := range row.Calls {
			assert.Equal(t, usecase.PayloadPreview(sv.Calls[i].Arguments), c.ArgsPreview)
			if len(sv.Calls[i].Result) > 0 {
				assert.NotEmpty(t, c.ResultPreview+c.Error)
			}
		}
	}
}

// The journal is a ledger reader's, its previews with it: a participant
// without ledger.read is refused the page, previews and all.
func TestLedgerPreviewsAreALedgerReaders(t *testing.T) {
	f := previewFixture()
	ana := domain.SessionCaller(domain.Identity{Subject: "ana", Audience: domain.AudienceCustomer}, f.session)
	v, err := f.views().Ledger(context.Background(), ana, usecase.LedgerViewQuery{})
	assert.True(t, domain.HasCode(err, "auth"), "%v", err)
	assert.Empty(t, v.Rows)
}

// S9: the results a step recorded are on its row: each function_call_result
// of its items with its call, its tool and the result in short (or its
// error) and duration, whether its call is on this row or an earlier one.
func TestALedgerRowCarriesTheResultsItRecorded(t *testing.T) {
	f := previewFixture()
	// front's last step records the result of a call its first step made
	items, _ := json.Marshal([]domain.Item{
		{Type: domain.ItemFunctionCallResult, CallID: "k0", Name: "search", Output: json.RawMessage(`"3 hits"`), Arbor: &domain.ItemMeta{DurationMS: 12}},
		{Type: domain.ItemFunctionCallResult, CallID: "k9", Name: "fetch", Output: json.RawMessage(`"{\"error\":\"timed out\"}"`)},
	})
	f.rows[13].Step.Entries = items
	v, err := f.views().Ledger(context.Background(), domain.SessionCaller(employee, f.session), usecase.LedgerViewQuery{})
	require.NoError(t, err)
	ms := int64(35)
	assert.Equal(t, []usecase.LedgerResult{{CallID: "k1", Tool: "lookup", Preview: "shipped on Monday", DurationMS: &ms}}, v.Rows[0].Results, "the call's own row")
	twelve := int64(12)
	assert.Equal(t, []usecase.LedgerResult{{CallID: "k0", Tool: "search", Preview: "3 hits", DurationMS: &twelve}, {CallID: "k9", Tool: "fetch", Error: "timed out"}}, v.Rows[3].Results)
	assert.NotNil(t, v.Rows[1].Results, "an empty list, never null")
	assert.Empty(t, v.Rows[1].Results)
}

// S8: a step's summary, its arbor.summary note, is on its row (and the
// step read's row); a step that wrote none has none.
func TestALedgerRowCarriesTheStepsSummary(t *testing.T) {
	f := previewFixture()
	f.rows[4].Step.Notes = []domain.Note{domain.SummaryNote("looked up order 42")}
	ops := domain.SessionCaller(employee, f.session)
	v, err := f.views().Ledger(context.Background(), ops, usecase.LedgerViewQuery{})
	require.NoError(t, err)
	assert.Equal(t, "looked up order 42", v.Rows[0].Summary)
	assert.Equal(t, []string{domain.NoteSummary}, v.Rows[0].Notes)
	assert.Empty(t, v.Rows[1].Summary)
	sv, err := f.views().Step(context.Background(), ops, 1)
	require.NoError(t, err)
	assert.Equal(t, "looked up order 42", sv.Row.Summary)
}
