package model_test

import (
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

const replySchema = `{"type":"object","properties":{"category":{"enum":["bug","billing"]}},"required":["category"]}`

func schemaRequest(structured string) model.Request {
	return model.Request{Model: "m", Instructions: "Triage the message.", Items: []domain.Item{domain.UserText("hi")},
		Format: model.FormatSchema, Schema: &model.Schema{Name: "desk", Schema: json.RawMessage(replySchema)}, Structured: structured}
}

// sent records what Structured hands the provider, and answers with resp
// or fails with err.
type sent struct {
	got  []model.Request
	resp *model.Response
	err  error
}

func (s *sent) gen(req model.Request) iter.Seq2[model.Event, error] {
	s.got = append(s.got, req)
	return func(yield func(model.Event, error) bool) {
		if s.err != nil {
			yield(model.Event{}, s.err)
			return
		}
		resp := s.resp
		if resp == nil {
			resp = &model.Response{}
		}
		yield(model.Event{Type: model.EventDone, Response: resp}, nil)
	}
}

// Prompted: nothing in the request body but text. The instructions end
// with one paragraph and the schema; the format and the schema are gone,
// so no provider sends a mode for them.
func TestStructuredPromptedPutsTheSchemaInTheInstructions(t *testing.T) {
	s := &sent{}
	_, _, err := model.Collect(model.Structured("p", schemaRequest(model.StructuredPrompted), model.Capabilities{Schema: true}, nil, s.gen))
	require.NoError(t, err)
	require.Len(t, s.got, 1)
	got := s.got[0]
	assert.Empty(t, got.Format, "no JSON mode: some gateways refuse it on a streamed call")
	assert.Nil(t, got.Schema)
	assert.True(t, strings.HasPrefix(got.Instructions, "Triage the message.\n\n"), got.Instructions)
	assert.Contains(t, got.Instructions, "one JSON object")
	assert.True(t, strings.HasSuffix(got.Instructions, replySchema), "the schema closes the instructions: %s", got.Instructions)
	assert.Equal(t, model.PromptSchema(schemaRequest("")).Instructions, got.Instructions, "one helper writes the paragraph")
}

// The default is the provider's: native where Capabilities.Schema says
// so, prompted where it does not; a candidate's structured overrides it.
func TestStructuredDefaultsToTheProvidersWay(t *testing.T) {
	for name, tc := range map[string]struct {
		structured string
		caps       model.Capabilities
		native     bool
	}{
		"native by default":   {"", model.Capabilities{Schema: true}, true},
		"prompted by default": {"", model.Capabilities{}, false},
		"asked native":        {model.StructuredNative, model.Capabilities{}, true},
		"asked prompted":      {model.StructuredPrompted, model.Capabilities{Schema: true}, false},
		"not a typed reply":   {"", model.Capabilities{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			s := &sent{}
			req := schemaRequest(tc.structured)
			if name == "not a typed reply" {
				req.Format, req.Schema = "", nil
			}
			_, _, err := model.Collect(model.Structured("p", req, tc.caps, nil, s.gen))
			require.NoError(t, err)
			if tc.native {
				want := req
				if want.Format == model.FormatSchema {
					want.Structured = model.StructuredNative // the way it went, resolved
				}
				assert.Equal(t, want, s.got[0], "native: the request as it is")
			} else {
				assert.Empty(t, s.got[0].Format)
			}
		})
	}
}

// A provider whose structured output cannot take the schema says why
// (accepts); the call goes out prompted, and the response says what was
// changed (Response.Adjusted).
func TestStructuredFallsBackToPromptedWhenTheProviderCannotTakeTheSchema(t *testing.T) {
	s := &sent{}
	accepts := func(json.RawMessage) string { return "minimum is not supported" }
	_, resp, err := model.Collect(model.Structured("p", schemaRequest(""), model.Capabilities{Schema: true}, accepts, s.gen))
	require.NoError(t, err)
	assert.Empty(t, s.got[0].Format)
	require.Len(t, resp.Adjusted, 1)
	assert.Contains(t, resp.Adjusted[0], "structured: prompted")
	assert.Contains(t, resp.Adjusted[0], "minimum is not supported")
}

// A provider's rejection of a schema under native stays the invalid class,
// and its message points the author at the structured knob.
func TestStructuredNativeRejectionNamesTheKnob(t *testing.T) {
	s := &sent{err: model.FromStatus("p", 400, nil, "response_format is not supported")}
	_, _, err := model.Collect(model.Structured("p", schemaRequest(model.StructuredNative), model.Capabilities{}, nil, s.gen))
	require.Error(t, err)
	assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
	assert.Contains(t, err.Error(), "response_format is not supported")
	assert.Contains(t, err.Error(), "structured: prompted")

	s = &sent{err: model.FromStatus("p", 503, nil, "down")}
	_, _, err = model.Collect(model.Structured("p", schemaRequest(model.StructuredNative), model.Capabilities{}, nil, s.gen))
	assert.NotContains(t, err.Error(), "structured", "only a rejection of the request names it")

	s = &sent{err: model.FromStatus("p", 400, nil, "bad")}
	_, _, err = model.Collect(model.Structured("p", schemaRequest(model.StructuredPrompted), model.Capabilities{}, nil, s.gen))
	assert.NotContains(t, err.Error(), "structured: prompted", "a prompted call asked for nothing to reject")
}

// A schema request without a schema, or with one that is not JSON, is a
// request the provider cannot express.
func TestStructuredNeedsASchema(t *testing.T) {
	for _, sch := range []*model.Schema{nil, {Name: "x", Schema: json.RawMessage(`{`)}} {
		req := schemaRequest("")
		req.Schema = sch
		s := &sent{}
		_, _, err := model.Collect(model.Structured("p", req, model.Capabilities{Schema: true}, nil, s.gen))
		assert.Equal(t, model.ClassInvalid, model.ClassOf(err))
		assert.Empty(t, s.got)
	}
}

// OpenAI's strict mode takes a schema in which every object closes its
// properties (additionalProperties false) and requires every one, using
// only the keywords strict mode is known to take.
func TestOpenAIStrict(t *testing.T) {
	for schema, strict := range map[string]bool{
		`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"],"additionalProperties":false}`:                                                                                                          true,
		`{"type":"object","properties":{"a":{"type":"array","items":{"type":"object","properties":{"b":{"enum":[1,2]}},"required":["b"],"additionalProperties":false}}},"required":["a"],"additionalProperties":false}`: true,
		`{"type":"object","properties":{"a":{"type":["string","null"],"description":"x"}},"required":["a"],"additionalProperties":false}`:                                                                               true,
		`{"type":"object","properties":{"a":{"type":"string"}},"required":["a"]}`:                                                                                                                                       false,
		`{"type":"object","properties":{"a":{"type":"string"},"b":{"type":"string"}},"required":["a"],"additionalProperties":false}`:                                                                                    false,
		`{"type":"object","properties":{"a":{"type":"string","minLength":1}},"required":["a"],"additionalProperties":false}`:                                                                                            false,
		`{"type":"object","properties":{"a":{"type":"object","properties":{}}},"required":["a"],"additionalProperties":false}`:                                                                                          false,
		`{"type":"string"}`: false,
		`not json`:          false,
	} {
		assert.Equal(t, strict, model.OpenAIStrict(json.RawMessage(schema)), schema)
	}
}
