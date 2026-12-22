package chat_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/chat"
)

const (
	looseSchema  = `{"type":"object","properties":{"category":{"enum":["bug","billing"]},"note":{"type":"string","maxLength":200}},"required":["category"]}`
	strictSchema = `{"type":"object","properties":{"category":{"enum":["bug","billing"]}},"required":["category"],"additionalProperties":false}`
)

func typed(schema, structured string) model.Request {
	req := ask()
	req.Instructions = "Triage."
	req.Format, req.Schema, req.Structured = model.FormatSchema, &model.Schema{Name: "desk", Schema: json.RawMessage(schema)}, structured
	return req
}

// Chat Completions is the API pointed at arbitrary upstreams, so a typed
// reply goes out prompted by default: the instructions carry the schema,
// and the body asks for no format at all.
func TestTypedReplyIsPromptedByDefault(t *testing.T) {
	s := serve(t, "application/json", text(`{"category":"bug"}`))
	assert.False(t, s.provider().Capabilities().Schema)
	_, _, err := model.Collect(s.provider().Generate(context.Background(), typed(looseSchema, "")))
	require.NoError(t, err)
	body := s.body(0)
	assert.NotContains(t, body, "response_format")
	var sent struct {
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"messages"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &sent))
	require.NotEmpty(t, sent.Messages)
	assert.Equal(t, "system", sent.Messages[0].Role)
	assert.True(t, strings.HasPrefix(sent.Messages[0].Content, "Triage.\n\n"+model.SchemaParagraph), sent.Messages[0].Content)
	assert.True(t, strings.HasSuffix(sent.Messages[0].Content, looseSchema))
}

// Native: response_format json_schema with the schema as written, strict
// only when the schema meets OpenAI's rules for it.
func TestTypedReplyNativeIsJSONSchema(t *testing.T) {
	s := serve(t, "application/json", text(`{"category":"bug"}`))
	_, _, err := model.Collect(s.provider().Generate(context.Background(), typed(strictSchema, model.StructuredNative)))
	require.NoError(t, err)
	var sent struct {
		Messages       []json.RawMessage `json:"messages"`
		ResponseFormat json.RawMessage   `json:"response_format"`
	}
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &sent))
	assert.JSONEq(t, `{"type":"json_schema","json_schema":{"name":"desk","strict":true,"schema":`+strictSchema+`}}`, string(sent.ResponseFormat))
	assert.NotContains(t, string(sent.Messages[0]), model.SchemaParagraph, "native: the instructions are the agent's")

	s = serve(t, "application/json", text(`{"category":"bug"}`))
	_, _, err = model.Collect(s.provider().Generate(context.Background(), typed(looseSchema, model.StructuredNative)))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(s.body(0)), &sent))
	assert.JSONEq(t, `{"type":"json_schema","json_schema":{"name":"desk","schema":`+looseSchema+`}}`, string(sent.ResponseFormat), "not strict: the schema is not closed")
}

// An upstream that refuses the schema natively is the invalid class, and
// the reason names the knob.
func TestTypedReplyNativeRejectionNamesTheKnob(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":{"message":"response_format json_schema is not supported by this model"}}`)
	}))
	t.Cleanup(srv.Close)
	p, err := chat.New(model.Endpoint{BaseURL: srv.URL, HTTPClient: srv.Client()})
	require.NoError(t, err)
	_, _, err = model.Collect(p.Generate(context.Background(), typed(strictSchema, model.StructuredNative)))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Contains(t, err.Error(), "structured: prompted")
}
