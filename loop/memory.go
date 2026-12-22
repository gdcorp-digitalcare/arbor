package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// The transcript index (model.md §9) is the loop's own recall table: the
// tool results, child reports and compacted spans a turn stored as
// artifacts rather than keep in the window, `key → description` entries the
// model brings back with recall(key). It is a pure function of the journal:
// every entry is derived from a journaled item (a large result's
// placeholder, a stored report's, a compaction's span), and a compaction
// item carries the table as of the fold, so a walk from it reproduces the
// table and the ledger records nothing else for it. Keys are
// `{type}:{key}`: `tr:<tool>:<call>` for a tool result, `report:<child>:<seq>`
// for a child's report, `span:e<from>-e<through>` for a compacted span.
//
// What an agent remembers on purpose is not here: notes, an agent's
// working memory among them, are the memory module's (module/memory), whose
// recall the loop's merges with this one (mergeMemoryTools).

// MemoryHeader opens the rendered transcript index: what each kind of key
// holds and when to recall (found by the soak rerun: recall was never
// called, and the model guessed what the summary had paraphrased away).
const MemoryHeader = "Stored earlier in this conversation: recall(key) brings an entry back into your context.\n" +
	"span:eA-eB#pos entries hold the conversation's exact earlier words (the user's turns verbatim, by position); tr: entries hold full tool results; report: entries a child's full report.\n" +
	recallRule

// recallRule is when to recall, in the index header and recall's description.
const recallRule = "When an answer depends on something said before the summary, call recall(key) before answering; never guess a reference, code, time window, name or number you cannot see."

const (
	recallToolName   = "recall"
	rememberToolName = "remember"
	forgetToolName   = "forget"
	// DefaultMaxMemory bounds the transcript index; the oldest entries leave
	// first.
	DefaultMaxMemory = 50
	memoryPreview    = 80
)

// memoryState is the turn's memory: the transcript index (§9, under the
// builder's mu), whether the agent has the memory module's remember tool,
// and whether it has its recall.
type memoryState struct {
	memoryIndex
	remembers    bool
	moduleRecall bool
}

// memoryIndex is the transcript index of one activation, oldest first, one
// entry per key.
type memoryIndex struct {
	entries []domain.MemoryEntry
}

func (m *memoryIndex) add(e domain.MemoryEntry) {
	for i, cur := range m.entries {
		if cur.Key == e.Key {
			m.entries = append(m.entries[:i], m.entries[i+1:]...)
			break
		}
	}
	m.entries = append(m.entries, e)
}

// scan adds the entries the items carry, in order. A compaction item
// carries the whole table as of the compaction, so it replaces what came
// before it.
func (m *memoryIndex) scan(items []domain.Item) {
	for _, it := range items {
		if it.Arbor != nil && it.Arbor.Kind == domain.ItemKindCompaction && it.Arbor.Compaction != nil {
			m.entries = m.entries[:0]
			for _, e := range it.Arbor.Compaction.Memory {
				if e.Ref != "" { // a fact a compaction recorded before facts were notes is not the index's
					m.entries = append(m.entries, e)
				}
			}
			continue
		}
		if e, ok := entryFromItem(it); ok {
			m.add(e)
		}
	}
}

// trim drops the oldest entries past max.
func (m *memoryIndex) trim(max int) {
	if max <= 0 || len(m.entries) <= max {
		return
	}
	m.entries = append([]domain.MemoryEntry(nil), m.entries[len(m.entries)-max:]...)
}

func (m *memoryIndex) snapshot() []domain.MemoryEntry {
	return append([]domain.MemoryEntry(nil), m.entries...)
}

// entryFromItem is the entry a journaled item stands for: a tool result or
// a child report stored as an artifact. A recall's own result is not an
// entry (its placeholder has no key).
func entryFromItem(it domain.Item) (domain.MemoryEntry, bool) {
	if e, ok := reportEntry(it); ok {
		return e, true // a child report stored past the cap (strategy.go)
	}
	if it.Kind() != domain.ItemFunctionCallResult {
		return domain.MemoryEntry{}, false
	}
	out := strings.TrimSpace(it.OutputText())
	if !strings.HasPrefix(out, "{") {
		return domain.MemoryEntry{}, false
	}
	var ph Placeholder
	if json.Unmarshal([]byte(out), &ph) == nil && ph.Kind == "tool_result" && ph.Ref != "" && ph.Key != "" {
		return entryFromPlaceholder(it.Name, ph), true
	}
	return domain.MemoryEntry{}, false
}

func entryFromPlaceholder(tool string, ph Placeholder) domain.MemoryEntry {
	preview := strings.Join(strings.Fields(ph.Preview), " ")
	if len(preview) > memoryPreview {
		preview = preview[:memoryPreview] + "…"
	}
	return domain.MemoryEntry{Key: ph.Key, Description: fmt.Sprintf("%s result, %d bytes: %s", tool, ph.Bytes, preview), Ref: ph.Ref}
}

// renderMemory formats the index as one block for the model.
func renderMemory(entries []domain.MemoryEntry) string {
	var sb strings.Builder
	sb.WriteString(MemoryHeader)
	for _, e := range entries {
		sb.WriteString("\n- ")
		sb.WriteString(e.Key)
		sb.WriteString(" — ")
		sb.WriteString(e.Description)
	}
	return sb.String()
}

// placeholderFor is the placeholder a large result becomes: a preview and
// the size, plus the ref and key once the bytes are stored.
func placeholderFor(text string) Placeholder {
	preview := text
	if len(preview) > PlaceholderPreview {
		preview = preview[:PlaceholderPreview]
	}
	return Placeholder{Kind: "tool_result", Bytes: len(text), Preview: preview}
}

// resultOutput is what a tool result becomes in the journal: the text itself
// when it fits, otherwise a placeholder. With an artifact store the bytes are
// stored once (content-addressed per session) and the placeholder carries
// the ref and a transcript-index key; a recall's result points back at the
// artifact it re-inlined and gets no key. The model still receives the full
// text this turn.
func (r *run) resultOutput(ctx context.Context, c domain.Item, text string) (journal string, placeholder bool) {
	if ph, ok := r.takeJournalAs(c.CallID); ok {
		return ph, true // a result the turn has (a read artifact), the journal its placeholder (§9 "Artifacts")
	}
	if len(text) <= PlaceholderThreshold {
		return text, false
	}
	ph := placeholderFor(text)
	switch {
	case c.Name == recallToolName:
		ph.Kind = "recall"
		ph.Ref = domain.ArtifactRef([]byte(text))
	case r.e.cfg.Artifacts != nil:
		art, err := r.e.cfg.Artifacts.Put(ctx, r.agent.SessionID, "text/plain", []byte(text), r.agent.ID, r.e.cfg.Clock.Now())
		if err != nil {
			r.log.WarnContext(ctx, "tool result not stored as an artifact; the journal keeps the preview only", slog.String("tool", c.Name), slog.Any("error", err))
			break
		}
		ph.Ref, ph.Key = art.Ref, "tr:"+c.Name+":"+c.CallID
		r.b.mu.Lock()
		r.memory.add(entryFromPlaceholder(c.Name, ph))
		r.b.mu.Unlock()
	}
	return string(mustJSON(ph)), true
}

// memoryEntries is the index as it stands, for the request and the tools.
func (r *run) memoryEntries() []domain.MemoryEntry {
	r.b.mu.Lock()
	defer r.b.mu.Unlock()
	return r.memory.snapshot()
}

// memoryTools is the agent's recall and remember: the memory module's
// (mods, when the agent's app declares it) merged with the transcript
// index's recall (an agent with an artifact store). One recall answers
// both: a key of the transcript index (or a span position) is the loop's,
// any other the module's. The module's remember gets the echo check, which
// needs the conversation (model.md §9 "Memory hygiene" (c)).
func (r *run) memoryTools(mods []domain.LoopTool) []domain.LoopTool {
	var modRecall *domain.LoopTool
	out := make([]domain.LoopTool, 0, len(mods)+1)
	for _, t := range mods {
		t := t
		switch t.Name {
		case recallToolName:
			modRecall = &t
			continue
		case rememberToolName:
			r.memory.remembers = true
			inner := t.Call
			t.Call = func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				// the echo check needs the conversation: the module
				// applies it (to what the app did not declare) with the
				// last message the loop hands it
				var in map[string]any
				if json.Unmarshal(args, &in) == nil && in != nil {
					in["_conversation"] = r.lastConversationText()
					args = mustJSON(in)
				}
				return inner(ctx, call, args)
			}
		}
		out = append(out, t)
	}
	if r.e.cfg.Artifacts == nil {
		if modRecall != nil {
			r.memory.moduleRecall = true
			out = append(out, *modRecall)
		}
		return out
	}
	recall := domain.LoopTool{
		Name:        recallToolName,
		Description: "Brings an entry stored earlier in this conversation back into your context by its key: span:eA-eB#pos holds the conversation's exact earlier words (the user's turns verbatim, by position), tr:<tool>:<call> a full tool result, report:<child>:<n> a child's full report. " + recallRule,
		Parameters:  schema(map[string]any{"key": map[string]any{"type": "string", "description": "a key from the index, e.g. tr:lookup:call_1"}}, "key"),
		Annotations: domain.ToolAnnotations{ReadOnly: true, Idempotent: true},
	}
	recall.Call = func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
		var in struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(args, &in)
		key := strings.TrimSpace(in.Key)
		if modRecall != nil && !r.transcriptKey(key) {
			return modRecall.Call(ctx, call, args)
		}
		return r.recall(ctx, key)
	}
	if modRecall != nil {
		r.memory.moduleRecall = true
		recall.Description = modRecall.Description + " It also brings back what was stored earlier in this conversation: span:eA-eB#pos (the conversation's exact earlier words), tr:<tool>:<call> (a full tool result), report:<child>:<n> (a child's full report)."
		recall.Parameters = modRecall.Parameters
	}
	return append(out, recall)
}

// transcriptKey reports whether key is the transcript index's: one of its
// entries, or a position in a stored span.
func (r *run) transcriptKey(key string) bool {
	if _, _, ok := domain.PositionKey(key); ok {
		return true
	}
	for _, e := range r.memoryEntries() {
		if e.Key == key {
			return true
		}
	}
	return false
}

// NoMemoryDisclaimer is the honesty check for an agent with no durable
// memory of its own (§1 "the 'I'll remember' trap", found 2026-10-02): kept
// simple, it is added to the tail on every call while the agent has no
// remember tool (its app declares no memory module), whether or not the
// model has just been asked to remember anything.
const NoMemoryDisclaimer = "You have no durable memory of your own: do not promise to remember anything beyond this conversation."

// noMemoryDisclaimer is NoMemoryDisclaimer without a remember tool, else "".
func (r *run) noMemoryDisclaimer() string {
	if r.memory.remembers {
		return ""
	}
	return NoMemoryDisclaimer
}

// recall resolves a key of the transcript index: it reads the artifact. The
// result is re-inlined for this activation only (a large one is journaled
// as a recall placeholder, see resultOutput).
func (r *run) recall(ctx context.Context, key string) (json.RawMessage, error) {
	if base, pos, ok := domain.PositionKey(key); ok {
		return r.recallAt(ctx, base, pos) // one item of a stored span (strategy.go)
	}
	entries := r.memoryEntries()
	var e domain.MemoryEntry
	found := false
	for _, cur := range entries {
		if cur.Key == key {
			e, found = cur, true
			break
		}
	}
	if !found {
		if len(entries) == 0 {
			return nil, fmt.Errorf("no entry %q: nothing was stored earlier in this conversation", key)
		}
		keys := make([]string, 0, len(entries))
		for _, cur := range entries {
			keys = append(keys, cur.Key)
		}
		return nil, fmt.Errorf("no entry %q; entries: %s", key, strings.Join(keys, ", "))
	}
	if e.Ref == "" {
		return mustJSON(e.Value), nil
	}
	if r.e.cfg.Artifacts == nil {
		return nil, fmt.Errorf("entry %q is an artifact and this node has no artifact store", key)
	}
	data, err := r.readArtifact(ctx, e.Ref) // the session's own home (fork.go)
	if err != nil {
		return nil, fmt.Errorf("read artifact %s: %w", e.Ref, err)
	}
	return mustJSON(string(data)), nil
}

// lastConversationText is the last user or assistant message among what
// this run has journaled or is about to (model.md §9 "Memory hygiene" (c)):
// what remember must not be a near-copy of.
func (r *run) lastConversationText() string {
	if t := lastMessageText(r.conv.pending); t != "" {
		return t
	}
	return lastMessageText(r.conv.journal)
}

func lastMessageText(items []domain.Item) string {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Kind() == domain.ItemMessage && (it.Role == domain.RoleUser || it.Role == domain.RoleAssistant) {
			if t := strings.TrimSpace(it.Text()); t != "" {
				return t
			}
		}
	}
	return ""
}

// trimMemory bounds the index.
func (r *run) trimMemory() {
	r.b.mu.Lock()
	r.memory.trim(r.maxMemory())
	r.b.mu.Unlock()
}

// schemaHash is one tool's parameter-schema hash (a tools_changed event's
// schema_hash and the digest's tool_schemas).
func schemaHash(params json.RawMessage) string { return domain.SchemaHash(params) }

// announceTools stages a tools_changed event when the tool set the model is
// offered differs (names, or a schema) from the agent's last committed model
// call's; with nothing to compare (a first activation, a digest recorded
// before schemas were) every tool is added.
func (r *run) announceTools(d *domain.StepDigest) {
	cur, _ := d.ToolRefs()
	if len(cur) == 0 {
		return
	}
	added := []domain.ToolRef{}
	removed := []string{}
	if !r.tools.prevKnown {
		added = append(added, cur...)
	} else {
		prev := make(map[string]string, len(r.tools.prev))
		for _, t := range r.tools.prev {
			prev[t.Name] = t.SchemaHash
		}
		now := make(map[string]bool, len(cur))
		for _, t := range cur {
			now[t.Name] = true
			if h, ok := prev[t.Name]; !ok || h != t.SchemaHash {
				added = append(added, t)
			}
		}
		for _, t := range r.tools.prev {
			if !now[t.Name] {
				removed = append(removed, t.Name)
			}
		}
	}
	r.tools.prev, r.tools.prevKnown = cur, true
	if len(added) == 0 && len(removed) == 0 {
		return
	}
	r.b.stageEvent(domain.LedgerEventToolsChanged, domain.ToolsChangedPayload{AgentID: r.agent.ID, Added: added, Removed: removed, Hash: d.ToolsHash})
}

// windowMemory is the working-memory index (a window source). The
// no-durable-memory disclaimer (§1, found 2026-10-02) piggybacks on
// whichever of the memory block or the instructions already carries the
// tail this call, rather than becoming an item of its own.
func windowMemory(_ context.Context, r *run, w *window) {
	w.memory = r.memoryEntries()
	disclaimer := r.noMemoryDisclaimer()
	switch {
	case len(w.memory) > 0 && disclaimer != "":
		w.items = append(w.items, domain.SystemText(renderMemory(w.memory)+"\n"+disclaimer))
	case len(w.memory) > 0:
		w.items = append(w.items, domain.SystemText(renderMemory(w.memory)))
	case disclaimer != "":
		if w.instructions != "" {
			w.instructions += "\n\n" + disclaimer
		} else {
			w.instructions = disclaimer
		}
	}
}
