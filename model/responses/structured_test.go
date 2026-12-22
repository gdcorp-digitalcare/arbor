package responses_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
)

const (
	looseSchema  = `{"type":"object","properties":{"category":{"enum":["bug","billing"]},"score":{"type":"number","minimum":0.5}},"required":["category"]}`
	strictSchema = `{"type":"object","properties":{"category":{"enum":["bug","billing"]}},"required":["category"],"additionalProperties":false}`
)

func typed(schema, structured string) model.Request {
	req := ask()
	req.Instructions = "Triage."
	req.Format, req.Schema, req.Structured = model.FormatSchema, &model.Schema{Name: "desk", Schema: json.RawMessage(schema)}, structured
	return req
}

type sentBody struct {
	Instructions string          `json:"instructions"`
	Text         json.RawMessage `json:"text"`
}

func sentOf(t *testing.T, s *raw) sentBody {
	t.Helper()
	var b sentBody
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &b))
	return b
}

// The Responses API's structured output is the default: text.format
// json_schema with the schema as written (its numbers unrounded), strict
// only when the schema meets OpenAI's rules; the instructions are the
// agent's own.
func TestTypedReplyIsNativeByDefault(t *testing.T) {
	s := serve(t, "application/json", completed(message(`{"category":"bug"}`)))
	assert.True(t, s.provider().Capabilities().Schema)
	_, _, err := model.Collect(s.provider().Generate(context.Background(), typed(strictSchema, "")))
	require.NoError(t, err)
	b := sentOf(t, s)
	assert.JSONEq(t, `{"format":{"type":"json_schema","name":"desk","strict":true,"schema":`+strictSchema+`}}`, string(b.Text))
	assert.Equal(t, "Triage.", b.Instructions)

	s = serve(t, "application/json", completed(message(`{"category":"bug"}`)))
	_, _, err = model.Collect(s.provider().Generate(context.Background(), typed(looseSchema, "")))
	require.NoError(t, err)
	b = sentOf(t, s)
	assert.JSONEq(t, `{"format":{"type":"json_schema","name":"desk","schema":`+looseSchema+`}}`, string(b.Text), "not strict")
	assert.Contains(t, string(b.Text), `"minimum":0.5`)
}

// Prompted: no text.format; the instructions carry the paragraph and the
// schema.
func TestTypedReplyPrompted(t *testing.T) {
	s := serve(t, "application/json", completed(message(`{"category":"bug"}`)))
	_, _, err := model.Collect(s.provider().Generate(context.Background(), typed(strictSchema, model.StructuredPrompted)))
	require.NoError(t, err)
	b := sentOf(t, s)
	assert.Empty(t, b.Text)
	assert.True(t, strings.HasPrefix(b.Instructions, "Triage.\n\n"+model.SchemaParagraph), b.Instructions)
	assert.True(t, strings.HasSuffix(b.Instructions, strictSchema))
}
