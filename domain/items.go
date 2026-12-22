package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// Why this is still in domain (docs/2026-10-04-design-catalog.md 5d): the format is
// the loop's and the model adapters', not the kernel's (a step records
// json.RawMessage), but it cannot leave alone. domain's own types embed it
// (HeldCall.Items and the held-call state, ContextSnapshot, the Compactor,
// CostsOf, Exchange's Served and Usage, ModelMeter), and Item itself
// reaches back into domain (ItemMeta's Cost, Compaction, Speaker and
// StepDigest; Check's Invalid and Detail). A package that imports nothing
// of ours cannot hold it, and one that imports domain cannot be imported by
// it (a cycle). It leaves with that cluster, the agent's types, when they
// move to the loop.

// The item model is the one format of the journal, the loop, and the wire
// (model.md §6): the OpenAI Agents SDK protocol (@openai/agents-core 0.18).
// An Item is decoded with its known fields typed and everything else kept
// in Extra, so a document from a v1 history, a provider, or a newer SDK
// comes back out JSON-equivalent to what went in.

// ItemType discriminates items. The empty type is a message.
type ItemType string

const (
	ItemMessage            ItemType = "message"
	ItemFunctionCall       ItemType = "function_call"
	ItemFunctionCallResult ItemType = "function_call_result"
	ItemReasoning          ItemType = "reasoning"
	ItemCompaction         ItemType = "compaction"
	ItemUnknown            ItemType = "unknown"
)

// Role is who a message item is from.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleSystem    Role = "system"
)

// Item statuses.
const (
	StatusInProgress = "in_progress"
	StatusCompleted  = "completed"
	StatusIncomplete = "incomplete"
)

// Content part types.
const (
	PartInputText     = "input_text"
	PartInputImage    = "input_image"
	PartInputFile     = "input_file"
	PartAudio         = "audio"
	PartOutputText    = "output_text"
	PartRefusal       = "refusal"
	PartImage         = "image"
	PartReasoningText = "reasoning_text"
	PartText          = "text" // legacy tool output
	PartFile          = "file" // legacy tool output
)

// Item is one entry of a conversation: a message, a function call, its
// result, a reasoning summary, a compaction marker, or a type this package
// does not model (kept whole in Extra).
type Item struct {
	Type         ItemType        `json:"type,omitempty"`
	ID           string          `json:"id,omitempty"`
	ProviderData json.RawMessage `json:"providerData,omitempty"` // provider-opaque: encrypted reasoning, signatures, response ids

	// message
	Role    Role    `json:"role,omitempty"`
	Status  string  `json:"status,omitempty"` // also function_call and function_call_result
	Phase   string  `json:"phase,omitempty"`  // commentary | final_answer
	Content Content `json:"content,omitzero"` // also reasoning (its summaries); written only when the item has one (Content.IsZero)

	// function_call, function_call_result
	CallID    string          `json:"callId,omitempty"`
	Name      string          `json:"name,omitempty"`
	Namespace string          `json:"namespace,omitempty"`
	Arguments string          `json:"arguments,omitempty"` // a JSON document, as a string
	Output    json.RawMessage `json:"output,omitempty"`    // a string, one legacy output part, or an array of input_* parts

	// reasoning
	RawContent []Part `json:"rawContent,omitempty"`

	// compaction
	EncryptedContent string `json:"encrypted_content,omitempty"`
	CreatedBy        string `json:"created_by,omitempty"`

	// Arbor is the platform's own extension: provenance of an inbox
	// message, and for an assistant item what served it and what it used.
	Arbor *ItemMeta `json:"arbor,omitempty"`

	// Extra holds every field this struct does not name, verbatim.
	Extra map[string]json.RawMessage `json:"-"`
}

// ItemMeta is Arbor's extension on an item.
type ItemMeta struct {
	Kind   string  `json:"kind,omitempty"`   // the inbox message kind a user item came from
	From   string  `json:"from,omitempty"`   // the sending agent, empty for the client edge
	Seq    int64   `json:"seq,omitempty"`    // the inbox seq
	Served *Served `json:"served,omitempty"` // what actually answered: never assumed from the policy
	Usage  *Usage  `json:"usage,omitempty"`
	Cost   *Cost   `json:"cost,omitempty"`
	// Attempts is a tool call's attempts when its retry made more than one
	// (ToolRetry), on its result's item: each with its time, its duration
	// and how it failed; the last is the result's.
	Attempts []ToolAttempt `json:"attempts,omitempty"`
	// Exchange is the artifact ref of the model call's Exchange (what was
	// sent and what came back) on a response's item; empty when exchanges
	// are off or the record could not be written (CallsOf reads it).
	Exchange string `json:"exchange,omitempty"`
	// Compaction marks a summary item (§9): what it covers and where the
	// originals went.
	Compaction *Compaction `json:"compaction,omitempty"`
	// Speaker is who said a user message (model.md §4 "Participants"):
	// the payload's speaker, stamped by PostMessage.
	Speaker *Speaker `json:"speaker,omitempty"`
	// Digest is what the model was shown at the call an assistant item
	// answers (§11): on the response's first item. It is how a step's
	// digest is read back (DigestOf), so the step stores none of its own.
	Digest *StepDigest `json:"digest,omitempty"`
	// Intercepted is the mode that answered a call in the real one's place
	// (model.md §2.12 "Intercepts"): on a tool result's item, the mode that
	// stood in for the handler (InterceptRecorded, InterceptStub,
	// InterceptGenerate, also a mock tool's, InterceptFuzz, InterceptFault);
	// on a model response's first item, the mode that stood in for the provider
	// (recorded, stub). Empty: the real call answered.
	Intercepted string `json:"intercepted,omitempty"`
	// Handled is the result the handler (or the answer in its place)
	// returned, on a result's item whose tool's after hook changed it:
	// the item's output is what the model reads, this is the unit a
	// replay answers the call with, so the hook runs over it again.
	Handled json.RawMessage `json:"handled,omitempty"`
	// ActedFor is the subject of the participant a tool call's actor acted
	// for (its principal, docs/2026-11-10-design-connections.md §1), on the call's
	// result: never a token, nothing but the subject. Empty for the app.
	ActedFor string `json:"acted_for,omitempty"`
	// DurationMS is how long a tool call took in all, its retries and
	// their waits included, on its result's item: measured by the loop on
	// its injected clock; 0 (absent) when it took none or was not run here
	// (an answer in its place, a held call's later result).
	DurationMS int64 `json:"duration_ms,omitempty"`
}

// HandledText is a tool result's unit of record: what the handler (or the
// answer in its place) returned, before an after hook shaped it
// (ItemMeta.Handled); the output when no hook changed it.
func (it Item) HandledText() string {
	if it.Arbor != nil && len(it.Arbor.Handled) > 0 {
		return string(it.Arbor.Handled)
	}
	return it.OutputText()
}

// Served names the candidate that answered a model call: Provider the
// API that served it (the provider implementation's name: responses,
// chat, anthropic, or another the node registers), Record the fleet's
// provider record the candidate's config named (ModelConfig.Provider,
// docs/2026-10-08-design-providers.md; "" for a config that says everything itself).
type Served struct {
	Provider string `json:"provider"`
	Record   string `json:"record,omitempty"`
	Model    string `json:"model"`
	Rank     int    `json:"rank"` // 0 is the policy's primary
}

// Usage is token usage normalized across providers into five buckets.
// Input excludes cache reads and writes; Output includes Reasoning.
type Usage struct {
	Input      int64 `json:"input"`
	Output     int64 `json:"output"`
	CacheRead  int64 `json:"cache_read"`
	CacheWrite int64 `json:"cache_write"`
	Reasoning  int64 `json:"reasoning"`
	// ServerTools counts each of the provider's own tools' uses in the call
	// (web_search, web_fetch), by the tool's versionless name; absent when
	// the call used none.
	ServerTools map[string]int64 `json:"server_tools,omitempty"`
}

// Add returns the sum of two usages.
func (u Usage) Add(o Usage) Usage {
	sum := Usage{Input: u.Input + o.Input, Output: u.Output + o.Output, CacheRead: u.CacheRead + o.CacheRead,
		CacheWrite: u.CacheWrite + o.CacheWrite, Reasoning: u.Reasoning + o.Reasoning}
	for _, m := range []map[string]int64{u.ServerTools, o.ServerTools} {
		for k, v := range m {
			if sum.ServerTools == nil {
				sum.ServerTools = map[string]int64{}
			}
			sum.ServerTools[k] += v
		}
	}
	return sum
}

// IsZero is true when the usage reports nothing at all.
func (u Usage) IsZero() bool {
	if u.Input != 0 || u.Output != 0 || u.CacheRead != 0 || u.CacheWrite != 0 || u.Reasoning != 0 {
		return false
	}
	for _, v := range u.ServerTools {
		if v != 0 {
			return false
		}
	}
	return true
}

// Content is a message's content: a plain string or an array of parts.
type Content struct {
	IsString bool
	Text     string // when IsString
	Parts    []Part
	set      bool // the document carried a content field
}

// Part is one piece of content.
type Part struct {
	Type                  string                 `json:"type,omitempty"`
	Text                  string                 `json:"text,omitempty"`
	Refusal               string                 `json:"refusal,omitempty"`
	Image                 json.RawMessage        `json:"image,omitempty"` // a string or an object
	File                  json.RawMessage        `json:"file,omitempty"`  // a string or an object
	Audio                 json.RawMessage        `json:"audio,omitempty"` // a string or an object
	Detail                string                 `json:"detail,omitempty"`
	Filename              string                 `json:"filename,omitempty"`
	PromptCacheBreakpoint *PromptCacheBreakpoint `json:"promptCacheBreakpoint,omitempty"`
	ProviderData          json.RawMessage        `json:"providerData,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

// PromptCacheBreakpoint marks the end of a reusable prompt prefix.
type PromptCacheBreakpoint struct {
	Mode string `json:"mode"` // always "explicit"
}

// ---- constructors ---------------------------------------------------------

// UserText is a user message with one text part.
func UserText(text string) Item {
	return Item{Type: ItemMessage, Role: RoleUser, Content: Parts(Part{Type: PartInputText, Text: text})}
}

// AssistantText is a completed assistant message with one text part.
func AssistantText(text string) Item {
	return Item{Type: ItemMessage, Role: RoleAssistant, Status: StatusCompleted, Content: Parts(Part{Type: PartOutputText, Text: text})}
}

// SystemText is a system message.
func SystemText(text string) Item {
	return Item{Type: ItemMessage, Role: RoleSystem, Content: Text(text)}
}

// FunctionCall is a completed call request; arguments is a JSON document.
func FunctionCall(callID, name, arguments string) Item {
	return Item{Type: ItemFunctionCall, CallID: callID, Name: name, Status: StatusCompleted, Arguments: arguments}
}

// FunctionResult is a completed call result with a plain string output.
func FunctionResult(callID, name, output string) Item {
	raw, _ := json.Marshal(output)
	return Item{Type: ItemFunctionCallResult, CallID: callID, Name: name, Status: StatusCompleted, Output: raw}
}

// Reasoning is a reasoning item with one summary.
func Reasoning(summary string) Item {
	return Item{Type: ItemReasoning, Content: Parts(Part{Type: PartInputText, Text: summary})}
}

// Text is string content.
func Text(s string) Content { return Content{IsString: true, Text: s, set: true} }

// Parts is array content.
func Parts(parts ...Part) Content { return Content{Parts: parts, set: true} }

// ---- reading --------------------------------------------------------------

// Kind is the item's type with the protocol's default applied: an item
// without a type is a message.
func (i Item) Kind() ItemType {
	if i.Type == "" {
		return ItemMessage
	}
	return i.Type
}

// Text is the item's text: string content, or the text and refusal parts
// joined by newlines.
func (i Item) Text() string { return i.Content.String() }

// String renders content as text.
func (c Content) String() string {
	if c.IsString {
		return c.Text
	}
	return joinText(c.Parts)
}

func joinText(parts []Part) string {
	var out []string
	for _, p := range parts {
		switch {
		case p.Text != "":
			out = append(out, p.Text)
		case p.Refusal != "":
			out = append(out, p.Refusal)
		}
	}
	return strings.Join(out, "\n")
}

// OutputText is a function_call_result's output as text: the string, the
// legacy part's text, or the structured parts' text joined by newlines.
func (i Item) OutputText() string {
	raw := bytes.TrimSpace(i.Output)
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s
		}
	case '{':
		var p Part
		if json.Unmarshal(raw, &p) == nil {
			return joinText([]Part{p})
		}
	case '[':
		var ps []Part
		if json.Unmarshal(raw, &ps) == nil {
			return joinText(ps)
		}
	}
	return string(raw)
}

// ---- validation -----------------------------------------------------------

// Check validates the fields the protocol requires for the item's type and
// reports every violation as a req.invalid.params detail bound to its field.
// Types this package does not model are accepted as they are.
func (i Item) Check() error {
	var ds []Detail
	need := func(field, value string) {
		if value == "" {
			ds = append(ds, FieldDetail(field, "required", field+" is required for "+string(i.Kind())))
		}
	}
	switch i.Kind() {
	case ItemMessage:
		switch i.Role {
		case "":
			need("role", "")
		case RoleAssistant:
			need("status", i.Status)
			if i.Content.IsString || !i.Content.set {
				ds = append(ds, FieldDetail("content", "format.array", "assistant content is an array of parts"))
			}
		case RoleUser:
			if !i.Content.set {
				need("content", "")
			}
		case RoleSystem:
			if !i.Content.IsString {
				ds = append(ds, FieldDetail("content", "format.string", "system content is a string"))
			}
		default:
			ds = append(ds, FieldDetail("role", "enum", fmt.Sprintf("role %q is not user, assistant, or system", i.Role)))
		}
		ds = append(ds, checkParts("content", i.Content.Parts)...)
	case ItemFunctionCall:
		need("callId", i.CallID)
		need("name", i.Name)
		if !json.Valid([]byte(i.Arguments)) {
			ds = append(ds, FieldDetail("arguments", "format.json", "arguments is a JSON document encoded as a string"))
		}
	case ItemFunctionCallResult:
		need("callId", i.CallID)
		need("name", i.Name)
		need("status", i.Status)
		if len(bytes.TrimSpace(i.Output)) == 0 {
			need("output", "")
		}
	case ItemReasoning:
		ds = append(ds, checkParts("content", i.Content.Parts)...)
		ds = append(ds, checkParts("rawContent", i.RawContent)...)
	case ItemCompaction:
		need("encrypted_content", i.EncryptedContent)
	}
	if len(ds) == 0 {
		return nil
	}
	return Invalid("invalid "+string(i.Kind())+" item", ds...)
}

func checkParts(field string, parts []Part) []Detail {
	var ds []Detail
	for n, p := range parts {
		if p.Type == "" {
			ds = append(ds, FieldDetail(fmt.Sprintf("%s[%d].type", field, n), "required", "a content part needs a type"))
		}
	}
	return ds
}

// ---- JSON -----------------------------------------------------------------

// itemFields and partFields are the JSON names the structs own; every other
// key of a document lands in Extra.
var (
	itemFields = []string{"type", "id", "providerData", "role", "status", "phase", "content", "callId", "name",
		"namespace", "arguments", "output", "rawContent", "encrypted_content", "created_by", "arbor"}
	partFields = []string{"type", "text", "refusal", "image", "file", "audio", "detail", "filename",
		"promptCacheBreakpoint", "providerData"}
)

type (
	itemAlias Item
	partAlias Part
)

// UnmarshalJSON decodes an item, keeping unknown fields in Extra.
func (i *Item) UnmarshalJSON(raw []byte) error {
	all, err := object(raw, "item")
	if err != nil {
		return err
	}
	var a itemAlias
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	*i = Item(a)
	_, i.Content.set = all["content"]
	i.Extra = extras(all, itemFields)
	return nil
}

// MarshalJSON encodes an item with its extras in one pass: the fields as
// declared (content only when the item has one, so a function call never
// grows a content field), then the extras sorted.
func (i Item) MarshalJSON() ([]byte, error) {
	return withExtras(itemAlias(i), i.Extra, itemFields)
}

// UnmarshalJSON decodes a part, keeping unknown fields in Extra.
func (p *Part) UnmarshalJSON(raw []byte) error {
	all, err := object(raw, "content part")
	if err != nil {
		return err
	}
	var a partAlias
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	*p = Part(a)
	p.Extra = extras(all, partFields)
	return nil
}

// MarshalJSON encodes a part with its extras.
func (p Part) MarshalJSON() ([]byte, error) {
	return withExtras(partAlias(p), p.Extra, partFields)
}

// UnmarshalJSON decodes content: a string or an array of parts.
func (c *Content) UnmarshalJSON(raw []byte) error {
	s := bytes.TrimSpace(raw)
	*c = Content{set: true}
	switch {
	case len(s) == 0 || bytes.Equal(s, []byte("null")):
		c.set = false
		return nil
	case s[0] == '"':
		c.IsString = true
		return json.Unmarshal(s, &c.Text)
	case s[0] == '[':
		c.Parts = []Part{}
		return json.Unmarshal(s, &c.Parts)
	}
	return fmt.Errorf("content is a string or an array of parts, got %s", preview(s))
}

// MarshalJSON encodes content in the form it was given.
func (c Content) MarshalJSON() ([]byte, error) {
	if c.IsString {
		return json.Marshal(c.Text)
	}
	if c.Parts == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(c.Parts)
}

func (c Content) present() bool { return c.set || c.IsString || len(c.Parts) > 0 }

// IsZero is a content the item does not have: the content field is omitted.
func (c Content) IsZero() bool { return !c.present() }

func object(raw []byte, what string) (map[string]json.RawMessage, error) {
	s := bytes.TrimSpace(raw)
	if len(s) == 0 || s[0] != '{' {
		return nil, fmt.Errorf("%s is a JSON object, got %s", what, preview(s))
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(s, &all); err != nil {
		return nil, err
	}
	return all, nil
}

func extras(all map[string]json.RawMessage, known []string) map[string]json.RawMessage {
	for _, k := range known {
		delete(all, k)
	}
	if len(all) == 0 {
		return nil
	}
	return all
}

// withExtras marshals v, a struct whose fields are the known names, and adds
// the extras after them, sorted. An extra that names a known field is the
// rare case: whether the struct's own field wins depends on whether it was
// written, so that goes through merged.
func withExtras(v any, extra map[string]json.RawMessage, known []string) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil || len(extra) == 0 {
		return raw, err
	}
	names := make([]string, 0, len(extra))
	for k := range extra {
		if slices.Contains(known, k) {
			return merged(v, extra)
		}
		names = append(names, k)
	}
	sort.Strings(names)
	n := len(raw) - 1 // the closing brace
	size := n
	for _, k := range names {
		size += len(k) + len(extra[k]) + 8
	}
	out := make([]byte, 0, size+1)
	out = append(out, raw[:n]...)
	for _, k := range names {
		if len(out) > 1 {
			out = append(out, ',')
		}
		key, _ := json.Marshal(k)
		out = append(out, key...)
		out = append(out, ':')
		out = append(out, extra[k]...)
	}
	return append(out, '}'), nil
}

// merged marshals v, overlays the extras, and writes the keys in a stable
// order: the struct's own fields as declared, then the extras sorted.
func merged(v any, extra map[string]json.RawMessage) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var own map[string]json.RawMessage
	if err := json.Unmarshal(raw, &own); err != nil {
		return nil, err
	}
	order := keysInOrder(raw, own)
	names := make([]string, 0, len(extra))
	for k := range extra {
		if _, taken := own[k]; !taken {
			names = append(names, k)
		}
	}
	sort.Strings(names)
	var b bytes.Buffer
	b.WriteByte('{')
	n := 0
	write := func(k string, v json.RawMessage) {
		if n > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		b.Write(v)
		n++
	}
	for _, k := range order {
		write(k, own[k])
	}
	for _, k := range names {
		write(k, extra[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// keysInOrder lists the keys of a marshalled object in document order,
// limited to those still present in keep.
func keysInOrder(raw []byte, keep map[string]json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	var out []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		k, _ := tok.(string)
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			return out
		}
		if _, ok := keep[k]; ok {
			out = append(out, k)
		}
	}
	return out
}

func preview(s []byte) string {
	if len(s) > 40 {
		return string(s[:40]) + "…"
	}
	return string(s)
}

// ToolResultParts reads a tool's result as parts (docs/2026-11-09-design-coding-tools.md
// §5): {"parts": [...]} with that key alone, every part input_text or
// input_image; ok false for any other result, which is a plain one. An
// image part names its bytes by an artifact, {"artifact", "scope", "mime"}
// (the loop hands the model the bytes), or carries a URL.
func ToolResultParts(raw json.RawMessage) ([]Part, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, false
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) != 1 {
		return nil, false
	}
	var parts []Part
	if json.Unmarshal(obj["parts"], &parts) != nil || len(parts) == 0 {
		return nil, false
	}
	for _, p := range parts {
		if p.Type != PartInputText && p.Type != PartInputImage {
			return nil, false
		}
	}
	return parts, true
}

// FunctionResultParts is a completed call result whose output is parts.
func FunctionResultParts(callID, name string, parts []Part) Item {
	raw, _ := json.Marshal(parts)
	return Item{Type: ItemFunctionCallResult, CallID: callID, Name: name, Status: StatusCompleted, Output: raw}
}

// ImageRef is an image part's artifact: its handle, the scope the artifact
// store keeps it under, its media type.
type ImageRef struct {
	Artifact string `json:"artifact"`
	Scope    string `json:"scope"`
	MIME     string `json:"mime,omitempty"`
}

// OutputImages is a result's output as parts when it carries an image (a
// tool result with parts, docs/2026-11-09-design-coding-tools.md §5): what a provider
// carries as parts of the tool's result; ok false for a text output.
func (i Item) OutputImages() ([]Part, bool) {
	raw := bytes.TrimSpace(i.Output)
	if len(raw) == 0 || raw[0] != '[' {
		return nil, false
	}
	var parts []Part
	if json.Unmarshal(raw, &parts) != nil {
		return nil, false
	}
	for _, p := range parts {
		if p.Type == PartInputImage {
			return parts, true
		}
	}
	return nil, false
}
