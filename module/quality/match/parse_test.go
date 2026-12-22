package match_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// fields is the fields a refusal names.
func fields(err error) []string {
	var out []string
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			out = append(out, d.Field)
		}
	}
	return out
}

// A matcher's JSON form is the design's words (docs/2026-11-08-design-eval-v2.md §4):
// when, a condition of the closed vocabulary or a compound of them; once;
// the window and the context. It reads back as written.
func TestAMatcherReadsTheDesignsVocabulary(t *testing.T) {
	for name, raw := range map[string]string{
		"an actor ran":       `{"when":{"actor_ran":{"definition":"triage"}}}`,
		"a tool was called":  `{"when":{"tool_called":{"name":"refund"}}}`,
		"a message arrived":  `{"when":{"message_arrived":{"kind":"user_msg","root":"support"}}}`,
		"a cap fired":        `{"when":{"cap_fired":{}}}`,
		"the session closed": `{"when":{"session_closed":{}}}`,
		"a label was set":    `{"when":{"label_set":{"key":"review","value":"needed"}}}`,
		"and, not":           `{"when":{"and":[{"actor_ran":{"definition":"triage"}},{"not":{"tool_called":{"name":"escalate"}}}]}}`,
		"or":                 `{"when":{"or":[{"tool_called":{"name":"refund"}},{"tool_called":{"name":"credit"}}]}}`,
		"once":               `{"when":{"actor_ran":{"definition":"triage"}},"once":true}`,
		"the subtree":        `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"subtree"}}`,
		"N steps past":       `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"steps","steps":3}}`,
		"to the close":       `{"when":{"actor_ran":{"definition":"triage"}},"window":{"extend":"close"}}`,
		"the last N turns":   `{"when":{"actor_ran":{"definition":"triage"}},"context":{"turns":4}}`,
		"this actor's turns": `{"when":{"actor_ran":{"definition":"triage"}},"context":{"actor":true}}`,
	} {
		m, err := match.Parse(json.RawMessage(raw))
		require.NoError(t, err, name)
		back, err := json.Marshal(m)
		require.NoError(t, err)
		assert.JSONEq(t, raw, string(back), "%s reads back as written", name)
	}
}

// Anything else is refused with req.invalid.matcher, a detail per field
// naming where in the tree it is.
func TestAMalformedMatcherIsRefusedByField(t *testing.T) {
	for name, c := range map[string]struct{ raw, field string }{
		"not an object":                {`[]`, ""},
		"no when":                      {`{}`, "when"},
		"an unknown field":             {`{"when":{"cap_fired":{}},"why":1}`, "why"},
		"an unknown condition":         {`{"when":{"vibes":{}}}`, "when"},
		"two conditions in one":        {`{"when":{"cap_fired":{},"session_closed":{}}}`, "when"},
		"no definition":                {`{"when":{"actor_ran":{}}}`, "when.actor_ran.definition"},
		"no tool":                      {`{"when":{"tool_called":{"name":" "}}}`, "when.tool_called.name"},
		"no kind":                      {`{"when":{"message_arrived":{"root":"support"}}}`, "when.message_arrived.kind"},
		"no root":                      {`{"when":{"message_arrived":{"kind":"user_msg"}}}`, "when.message_arrived.root"},
		"no key":                       {`{"when":{"label_set":{"value":"x"}}}`, "when.label_set.key"},
		"no value":                     {`{"when":{"label_set":{"key":"x"}}}`, "when.label_set.value"},
		"a field a condition lacks":    {`{"when":{"cap_fired":{"counter":"x"}}}`, "when.cap_fired.counter"},
		"an and of one":                {`{"when":{"and":[{"cap_fired":{}}]}}`, "when.and"},
		"an and led by a not":          {`{"when":{"and":[{"not":{"cap_fired":{}}},{"cap_fired":{}}]}}`, "when.and[0]"},
		"an or of one":                 {`{"when":{"or":[{"cap_fired":{}}]}}`, "when.or"},
		"a not in an or":               {`{"when":{"or":[{"cap_fired":{}},{"not":{"cap_fired":{}}}]}}`, "when.or[1]"},
		"a not alone":                  {`{"when":{"not":{"cap_fired":{}}}}`, "when"},
		"deep":                         {`{"when":{"and":[{"cap_fired":{}},{"or":[{"tool_called":{}},{"cap_fired":{}}]}]}}`, "when.and[1].or[0].tool_called.name"},
		"an unknown extension":         {`{"when":{"cap_fired":{}},"window":{"extend":"forever"}}`, "window.extend"},
		"steps without a count":        {`{"when":{"cap_fired":{}},"window":{"extend":"steps"}}`, "window.steps"},
		"a count without steps":        {`{"when":{"cap_fired":{}},"window":{"steps":2}}`, "window.steps"},
		"a negative count of turns":    {`{"when":{"cap_fired":{}},"context":{"turns":-1}}`, "context.turns"},
		"an unknown field of a window": {`{"when":{"cap_fired":{}},"window":{"to":"x"}}`, "window.to"},
	} {
		_, err := match.Parse(json.RawMessage(c.raw))
		if assert.True(t, domain.HasCode(err, match.CodeInvalid), "%s: %v", name, err) {
			assert.Contains(t, fields(err), c.field, name)
		}
	}
}
