package domain

import "encoding/json"

// DigestOf is the digest of the last model call a step recorded: read from
// its recorded items (ItemMeta.Digest), nil when it recorded none. Entries
// that are not items (a host's transcript lines) are skipped.
func DigestOf(recorded json.RawMessage) *StepDigest {
	var items []struct {
		Arbor *struct {
			Digest *StepDigest `json:"digest"`
		} `json:"arbor"`
	}
	if json.Unmarshal(recorded, &items) != nil {
		return nil
	}
	for i := len(items) - 1; i >= 0; i-- {
		if a := items[i].Arbor; a != nil && a.Digest != nil {
			return a.Digest
		}
	}
	return nil
}

// StepDigest is what the agent saw at the model call a step journals
// (model.md §2, §11): enough to tell two calls apart and to say what the
// model was shown, without repeating the content. The context hash covers
// the instructions and every rendered item; the tools hash the tool list
// offered; the counts say where the window came from.
type StepDigest struct {
	ContextHash string `json:"context_hash"` // sha256 of the instructions and the rendered items
	ToolsHash   string `json:"tools_hash"`   // sha256 of the tools offered (names and schemas)
	// PrefixHash is the sha256 of the instructions and the window's head:
	// the pinned summary, if any, and the oldest prior item the window kept.
	// The history is append-only between cuts (§9, trim in steps), so two
	// requests with the same prefix hash share their history up to the
	// shorter one (a provider's prompt cache can serve it); a change marks a
	// fold or a cut. Empty for a call without prior history.
	PrefixHash string      `json:"prefix_hash,omitempty"`
	Items      DigestItems `json:"items"`
	// Chars is the request's characters as the model reads them: the
	// instructions, every item's text, call arguments and outputs, and the
	// tool definitions (§9: the context strategy's tokens-per-char ratio is
	// a call's prompt tokens over this).
	Chars int      `json:"chars"`
	Tools []string `json:"tools"` // the tool names offered, in order
	// ToolSchemas is the parameter-schema hash of each tool in Tools, in
	// the same order: what a tools_changed event diffs against.
	ToolSchemas []string `json:"tool_schemas,omitempty"`
	Candidates  []string `json:"candidates"`         // the policy's models, primary first
	Notes       bool     `json:"notes,omitempty"`    // notes were shown
	Memory      int      `json:"memory,omitempty"`   // working-memory entries listed
	Withheld    int      `json:"withheld,omitempty"` // items of the journal outside the window
}

// DigestItems counts the items of the model's view by where they came from.
type DigestItems struct {
	History int `json:"history"` // prior turns, through the window
	Journal int `json:"journal"` // this turn so far
	Pending int `json:"pending"` // the batch and mid-turn messages not yet journaled
	Total   int `json:"total"`
}

// ToolRefs is the offered tool set the digest records: names with their
// schema hashes; ok is false for a digest without schemas (recorded before
// they were) or of a call offered no tools (a compaction).
func (d *StepDigest) ToolRefs() (refs []ToolRef, ok bool) {
	if d == nil || len(d.Tools) == 0 || len(d.ToolSchemas) != len(d.Tools) {
		return nil, false
	}
	refs = make([]ToolRef, len(d.Tools))
	for i, n := range d.Tools {
		refs[i] = ToolRef{Name: n, SchemaHash: d.ToolSchemas[i]}
	}
	return refs, true
}
