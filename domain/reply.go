package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// A typed final reply: an agent declares the JSON Schema of what it finally
// says (the SDK's agent(...).reply(schema, { retries })), and the loop
// holds the model to it. Every model call of the agent's turn asks for the
// schema (model.Request.Schema; the provider's structured output or the
// instructions, by the candidate's ModelConfig.Structured); a final reply
// is read as JSON and validated, and one that breaks the schema costs one
// of the declaration's retries: the model is called again with a note
// naming every problem. Past the retries the turn fails with
// CodeInvalidReply. The reply that leaves the agent is {text, value}: the
// JSON text as the model wrote it, and the value it parsed to.

// ReplyDecl is a definition's typed reply (AgentDef.Reply).
type ReplyDecl struct {
	// Schema is the reply's JSON Schema, an object schema of the node's
	// subset (jsonschema; the build checks the subset, domain the root).
	Schema json.RawMessage `json:"schema"`
	// Retries is how many further model calls a reply that breaks the
	// schema may cost, 0 to MaxReplyRetries; absent is
	// DefaultReplyRetries.
	Retries *int `json:"retries,omitempty"`
}

// The retries' default and bound.
const (
	DefaultReplyRetries = 2
	MaxReplyRetries     = 5
)

// CodeInvalidReply is the failure of a turn whose model kept replying
// against the agent's reply schema until its retries ran out: not
// retryable, the "model.<class>" family a failed call's exchange records.
const CodeInvalidReply = "model.invalid_reply"

// RetriesOrDefault is the declaration's retries, DefaultReplyRetries when
// it states none.
func (d *ReplyDecl) RetriesOrDefault() int {
	if d == nil || d.Retries == nil {
		return DefaultReplyRetries
	}
	return *d.Retries
}

// replyDetails checks a definition's reply as far as domain can: a schema
// that is a JSON object whose root is `type: object`, and retries in range.
// That the schema is of the node's subset is the build's check
// (script/build's agents/bad-reply), as a tool's output schema is.
func replyDetails(field string, d *ReplyDecl) []Detail {
	if d == nil {
		return nil
	}
	var out []Detail
	raw := bytes.TrimSpace(d.Schema)
	switch {
	case len(raw) == 0 || string(raw) == "null":
		out = append(out, FieldDetail(field+".schema", "required", "a typed reply declares its JSON Schema"))
	case raw[0] != '{':
		out = append(out, FieldDetail(field+".schema", "format.schema", "the reply's schema is a JSON Schema object"))
	default:
		var root struct {
			Type json.RawMessage `json:"type"`
		}
		var t string
		if json.Unmarshal(raw, &root) != nil || json.Unmarshal(root.Type, &t) != nil || t != "object" {
			out = append(out, FieldDetail(field+".schema.type", "format.schema", `the reply is one JSON object: its schema's root is "type": "object"`))
		}
	}
	if d.Retries != nil && (*d.Retries < 0 || *d.Retries > MaxReplyRetries) {
		out = append(out, FieldDetail(field+".retries", "range", fmt.Sprintf("retries is how many further model calls a reply that breaks the schema may cost: 0 to %d", MaxReplyRetries)))
	}
	return out
}

// ReplyInvalidPayload is a reply_invalid note (LedgerEventReplyInvalid): the
// agent, which refusal of the turn it is (1 first), and each problem as the
// note the model was given names it (never the value).
type ReplyInvalidPayload struct {
	AgentID  string   `json:"agent_id"`
	Attempt  int      `json:"attempt"`
	Problems []string `json:"problems"`
}
