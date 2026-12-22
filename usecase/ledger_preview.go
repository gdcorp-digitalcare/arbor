package usecase

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// The ledger's rows in short (view/ledger, docs/2026-11-08-design-console-views.md §6.1):
// what a step consumed and sent, what its calls were asked and returned,
// and what its model said, each cut to PreviewMax characters. A preview is
// cut from exactly what the step read (view/ledger/{step}) shows the same
// caller: the same rows of the same ledger read, the same payload function
// (shownPayload), the same call arguments and results. So it carries
// nothing the drawer does not: a resolved credential never reaches the
// ledger (arbor:http scrubs it at the write, docs/2026-10-10-design-http.md §3), and
// a call_waiting the caller may not answer loses its arguments as the
// outbox read's does (domain.Caller.OutboxPayload). A row the caller's
// read filter does not reach whole gets no preview at all.

// PreviewMax is the characters (runes) a preview keeps; a cut one ends
// with an ellipsis.
const PreviewMax = 160

// shownPayload is a ledger row's payload as the journal shows it to c: an
// outbox row's through the caller's outbox reading (a call_waiting it may
// not answer without its arguments, its schema, its correlation and its
// link), every other row's as stored. The step read's payloads and the
// ledger's previews both read it.
func shownPayload(c domain.Caller, e domain.LedgerEntry) json.RawMessage {
	p := e.Payload
	if e.Entry == "outbox" {
		p = c.OutboxPayload(e.Kind, p)
	}
	return rawOrNull(p)
}

// previewText is s in short: its whitespace runs folded to one space, cut
// to PreviewMax characters at a character boundary, the cut marked.
func previewText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= PreviewMax {
		return s
	}
	r := []rune(s)
	return strings.TrimRight(string(r[:PreviewMax-1]), " ") + "…"
}

// PayloadPreview is a payload in short: its text when it is an object
// with a text (a user's message, a reply), a string's own text, else the
// payload as compact JSON; "" for none.
func PayloadPreview(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return previewText(s)
		}
	case '{':
		var p struct {
			Text *string `json:"text"`
		}
		if json.Unmarshal(raw, &p) == nil && p.Text != nil && *p.Text != "" {
			return previewText(*p.Text)
		}
	}
	var buf bytes.Buffer
	if json.Compact(&buf, raw) == nil {
		return previewText(buf.String())
	}
	return previewText(string(raw))
}

// argsPreview is a call's arguments in short (a JSON document as a
// string, the item's).
func argsPreview(args string) string {
	return PayloadPreview(json.RawMessage(args))
}

// resultOf is a call's result in short: its preview, or the error a
// failed result carries ({"error": ...} and nothing else, the loop's form
// of a tool's failure), and its duration when the loop recorded one.
func resultOf(it domain.Item) (preview, errText string, ms *int64) {
	text := it.OutputText()
	if e, ok := resultError(text); ok {
		errText = previewText(e)
	} else {
		preview = PayloadPreview(json.RawMessage(strings.TrimSpace(text)))
		if preview == "" && strings.TrimSpace(text) != "" {
			preview = previewText(text)
		}
	}
	if it.Arbor != nil && it.Arbor.DurationMS > 0 {
		d := it.Arbor.DurationMS
		ms = &d
	}
	return preview, errText, ms
}

// resultError is the error a failed result carries: an object whose one
// member is error, its text (a string, or an object's reason, else the
// object's JSON).
func resultError(text string) (string, bool) {
	var v map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &v) != nil || len(v) != 1 {
		return "", false
	}
	raw, ok := v["error"]
	if !ok {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var o struct {
		Code   string `json:"code"`
		Reason string `json:"reason"`
	}
	if json.Unmarshal(raw, &o) == nil && o.Reason != "" {
		if o.Code != "" {
			return o.Reason + " (" + o.Code + ")", true
		}
		return o.Reason, true
	}
	return string(raw), true
}

// LedgerModel is a step's model call in short: the provider record that
// served it (the step read's provider, else the API), the model, what the
// model said (its message text, cut), the tools it asked for, and its
// tokens (in: the prompt with its cache reads and writes; out: the
// completion, its reasoning included).
type LedgerModel struct {
	Provider    string   `json:"provider,omitempty"`
	Model       string   `json:"model"`
	TextPreview string   `json:"text_preview,omitempty"`
	ToolCalls   []string `json:"tool_calls"`
	TokensIn    int64    `json:"tokens_in"`
	TokensOut   int64    `json:"tokens_out"`
}

// modelOf is a step's items' model call in short; nil when no item of the
// step says a model served it.
func modelOf(items []domain.Item) *LedgerModel {
	var out *LedgerModel
	var text []string
	for _, it := range items {
		if it.Arbor == nil || it.Arbor.Served == nil {
			continue
		}
		if out == nil {
			s := it.Arbor.Served
			out = &LedgerModel{Provider: s.Record, Model: s.Model, ToolCalls: []string{}}
			if out.Provider == "" {
				out.Provider = s.Provider
			}
		}
		if u := it.Arbor.Usage; u != nil {
			out.TokensIn += u.Input + u.CacheRead + u.CacheWrite
			out.TokensOut += u.Output
		}
	}
	if out == nil {
		return nil
	}
	for _, it := range items {
		switch {
		case it.Type == domain.ItemFunctionCall:
			out.ToolCalls = append(out.ToolCalls, it.Name)
		case it.Kind() == domain.ItemMessage && it.Role == domain.RoleAssistant:
			if t := strings.TrimSpace(it.Text()); t != "" {
				text = append(text, t)
			}
		}
	}
	out.TextPreview = previewText(strings.Join(text, " "))
	return out
}
