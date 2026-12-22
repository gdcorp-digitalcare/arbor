package anthropic_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
)

const (
	closedSchema = `{"type":"object","properties":{"category":{"enum":["bug","billing"]},"tags":{"type":"array","items":{"type":"string"},"minItems":1}},"required":["category"],"additionalProperties":false}`
	openSchema   = `{"type":"object","properties":{"category":{"enum":["bug","billing"]}},"required":["category"]}`
	boundSchema  = `{"type":"object","properties":{"score":{"type":"number","minimum":0}},"required":["score"],"additionalProperties":false}`
)

func typed(schema, structured string) model.Request {
	req := ask()
	req.Instructions = "Triage."
	req.Format, req.Schema, req.Structured = model.FormatSchema, &model.Schema{Name: "desk", Schema: json.RawMessage(schema)}, structured
	return req
}

func systemText(t *testing.T, s *raw) string {
	t.Helper()
	var blocks []struct {
		Text string `json:"text"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.field(0, "system")), &blocks))
	var out []string
	for _, b := range blocks {
		out = append(out, b.Text)
	}
	return strings.Join(out, "\n")
}

// The Messages API's structured output is the default:
// output_config.format json_schema with the schema as written, beside the
// effort a reasoning level sets.
func TestTypedReplyIsNativeByDefault(t *testing.T) {
	s := serve(t, "application/json", text(`{"category":"bug"}`))
	assert.True(t, s.provider().Capabilities().Schema)
	req := typed(closedSchema, "")
	req.Model, req.Reasoning = "claude-sonnet-5", "high"
	resp := generate(t, s.provider(), req)
	assert.JSONEq(t, `{"effort":"high","format":{"type":"json_schema","schema":`+closedSchema+`}}`, s.field(0, "output_config"))
	assert.Equal(t, "Triage.", systemText(t, s))
	for _, a := range resp.Adjusted {
		assert.NotContains(t, a, "structured")
	}
}

// A schema the API's structured output does not take (an object left open,
// a numeric bound) goes out prompted, and the response says so; the
// author's schema is never rewritten.
func TestTypedReplyTheAPICannotTakeGoesOutPrompted(t *testing.T) {
	for schema, why := range map[string]string{openSchema: "additionalProperties", boundSchema: "minimum"} {
		s := serve(t, "application/json", text(`{"category":"bug"}`))
		resp := generate(t, s.provider(), typed(schema, ""))
		assert.False(t, s.has(0, "output_config"), schema)
		sys := systemText(t, s)
		assert.Contains(t, sys, model.SchemaParagraph)
		assert.True(t, strings.HasSuffix(sys, schema), sys)
		require.NotEmpty(t, resp.Adjusted)
		assert.Contains(t, strings.Join(resp.Adjusted, "; "), "structured: prompted")
		assert.Contains(t, strings.Join(resp.Adjusted, "; "), why)
	}
}

// Prompted when asked: no output_config, the schema in the system text.
func TestTypedReplyPromptedWhenAsked(t *testing.T) {
	s := serve(t, "application/json", text(`{"category":"bug"}`))
	generate(t, s.provider(), typed(closedSchema, model.StructuredPrompted))
	assert.False(t, s.has(0, "output_config"))
	assert.True(t, strings.HasSuffix(systemText(t, s), closedSchema))
}
