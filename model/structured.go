package model

import (
	"bytes"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// A typed reply on the wire (domain.ReplyDecl, model.md §17.1 "Structured
// output"). A request with Format FormatSchema asks for one JSON object
// that matches Request.Schema, and goes out one of two ways:
//
//   - native: the API's own structured output (chat's response_format and
//     responses' text.format of type json_schema, strict where the schema
//     meets OpenAI's rules for it; the Messages API's output_config.format).
//     The provider maps it in its request body.
//   - prompted: nothing in the body but text. The instructions end with a
//     paragraph that asks for one JSON object matching the schema and with
//     the schema itself (PromptSchema); no JSON mode either, since some
//     gateways refuse JSON mode on a streamed call.
//
// The candidate's structured (domain.ModelConfig.Structured) chooses; ""
// is the provider's default (Capabilities.Schema). Whichever way it went,
// the loop checks the reply against the schema itself: native makes a
// broken reply rarer, never impossible.

// Structured's values (domain.ModelConfig.Structured).
const (
	StructuredNative   = domain.StructuredNative
	StructuredPrompted = domain.StructuredPrompted
)

// SchemaParagraph opens what a prompted request appends to its
// instructions; the schema follows it.
const SchemaParagraph = "Your final reply (the reply that calls no tools) must be one JSON object that matches the JSON Schema below, with nothing before or after it: no prose and no code fence."

// PromptSchema is req asked for its schema in text: the instructions with
// SchemaParagraph and the schema appended, and no format or schema left
// for a provider to send. Every provider's prompted way is this one
// function (Structured calls it).
func PromptSchema(req Request) Request {
	if req.Schema == nil {
		return req
	}
	text := SchemaParagraph + "\n\n" + string(bytes.TrimSpace(req.Schema.Schema))
	if s := strings.TrimSpace(req.Instructions); s != "" {
		text = req.Instructions + "\n\n" + text
	}
	req.Instructions, req.Format, req.Schema, req.Structured = text, "", nil, StructuredPrompted
	return req
}

// Structured is how every provider meets a request for a typed reply: the
// one place the way is chosen. A request that is not FormatSchema goes to
// gen as it is. Otherwise the way is req.Structured, or by caps.Schema when
// it is unset; under native, accepts (nil: anything) may say why the API's
// structured output cannot take this schema, and the call goes out
// prompted instead, its response saying so (Response.Adjusted). A prompted
// call is PromptSchema(req); a native one is req as it is, and its
// rejection as invalid names the structured knob, so an author whose
// endpoint refuses a schema finds the setting that avoids it.
func Structured(provider string, req Request, caps Capabilities, accepts func(schema json.RawMessage) string, gen func(Request) iter.Seq2[Event, error]) iter.Seq2[Event, error] {
	if req.Format != FormatSchema {
		return gen(req)
	}
	if req.Schema == nil || !json.Valid(req.Schema.Schema) {
		return failWith(Invalid(provider, "the request asks for a typed reply without a JSON Schema"))
	}
	mode := req.Structured
	if mode == "" {
		mode = StructuredPrompted
		if caps.Schema {
			mode = StructuredNative
		}
	}
	adjusted := ""
	if mode == StructuredNative && accepts != nil {
		if why := accepts(req.Schema.Schema); why != "" {
			mode, adjusted = StructuredPrompted, "structured: prompted, not native ("+why+")"
		}
	}
	if mode == StructuredPrompted {
		return withAdjusted(gen(PromptSchema(req)), adjusted)
	}
	req.Structured = StructuredNative
	return hintNative(gen(req))
}

// failWith is a generation that fails at once with err.
func failWith(err error) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) { yield(Event{}, err) }
}

// withAdjusted adds note to the response's Adjusted ("" adds nothing).
func withAdjusted(seq iter.Seq2[Event, error], note string) iter.Seq2[Event, error] {
	if note == "" {
		return seq
	}
	return func(yield func(Event, error) bool) {
		for ev, err := range seq {
			if err == nil && ev.Type == EventDone && ev.Response != nil {
				ev.Response.Adjusted = append(ev.Response.Adjusted, note)
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// NativeSchemaHint is what a native typed reply's rejection adds to the
// provider's words.
const NativeSchemaHint = "the call asked for the reply's JSON Schema as the API's structured output (structured: native); if this model or endpoint does not take it, set structured: prompted on the model's config"

// hintNative adds NativeSchemaHint to an invalid-class failure.
func hintNative(seq iter.Seq2[Event, error]) iter.Seq2[Event, error] {
	return func(yield func(Event, error) bool) {
		for ev, err := range seq {
			var pe *Error
			if err != nil && errors.As(err, &pe) && pe.Class == ClassInvalid {
				hinted := *pe
				hinted.Message = strings.TrimSpace(pe.Message + " (" + NativeSchemaHint + ")")
				err = &hinted
			}
			if !yield(ev, err) {
				return
			}
		}
	}
}

// OpenAIStrict reports whether a schema meets OpenAI's rules for strict
// structured output (chat's and responses' json_schema, strict: true): the
// root and every object a closed object (additionalProperties false) that
// requires every property it declares and declares at least one, and only
// the keywords strict mode is known to take (type, properties, required,
// additionalProperties, items, enum, const, description, title), nested
// at most 10 deep. Anything else goes out not strict: the API then follows
// the schema without the guarantee, and the loop's check stands behind
// it. The author's schema is never rewritten to fit.
func OpenAIStrict(schema json.RawMessage) bool {
	var root map[string]any
	if json.Unmarshal(schema, &root) != nil || root["type"] != "object" {
		return false
	}
	return openAIStrictNode(root, 0)
}

var openAIStrictKeys = []string{"type", "properties", "required", "additionalProperties", "items", "enum", "const", "description", "title"}

func openAIStrictNode(n map[string]any, depth int) bool {
	if depth > 10 {
		return false
	}
	for k := range n {
		if !slices.Contains(openAIStrictKeys, k) {
			return false
		}
	}
	if typeHas(n["type"], "object") {
		props, _ := n["properties"].(map[string]any)
		if len(props) == 0 || n["additionalProperties"] != false {
			return false
		}
		req, _ := n["required"].([]any)
		for name, p := range props {
			if !slices.Contains(req, any(name)) {
				return false
			}
			child, ok := p.(map[string]any)
			if !ok || !openAIStrictNode(child, depth+1) {
				return false
			}
		}
	} else if _, ok := n["properties"]; ok {
		return false
	}
	if items, ok := n["items"]; ok {
		child, ok := items.(map[string]any)
		if !ok || !openAIStrictNode(child, depth+1) {
			return false
		}
	}
	return true
}

// typeHas reports whether a schema's type (a name or a list of names)
// includes name.
func typeHas(t any, name string) bool {
	switch v := t.(type) {
	case string:
		return v == name
	case []any:
		return slices.Contains(v, any(name))
	}
	return false
}
