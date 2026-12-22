package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// State-transition events (model.md §2 "Ledger"). The offered tool set,
// the loaded skills and an extension's own state change outside the
// transcript, so the ledger records each change as a typed event committed
// with the step that made it. (Notes, working memory among them, are the
// memory module's, which keeps its own store: module/memory.)

// Transcript-index kinds: the `{type}` of a `{type}:{key}` key of the
// loop's transcript index (MemoryEntry).
const (
	MemoryKindToolResult = "tr"
	MemoryKindSpan       = "span"
)

// ToolRef is one offered tool: its name and the hash of its parameter
// schema.
type ToolRef struct {
	Name       string `json:"name"`
	SchemaHash string `json:"schema_hash"`
}

// ToolsChangedPayload is a tools_changed event: what was added (or had its
// schema changed) and removed since the agent's previous model call, and the
// hash of the whole set (the step digest's tools_hash).
type ToolsChangedPayload struct {
	AgentID string    `json:"agent_id"`
	Added   []ToolRef `json:"added"`
	Removed []string  `json:"removed"`
	Hash    string    `json:"hash"`
}

// LedgerEvent is an event appended to a session's ledger outside a step
// commit (Steps.AppendEvents). AgentID is the agent the event
// concerns, empty for a session-wide one.
type LedgerEvent struct {
	AgentID string
	Kind    string
	Payload json.RawMessage
}

// ---- extension events ----------------------------------------------------------

// MaxEventPayloadBytes bounds one recorded event's payload.
const MaxEventPayloadBytes = 64 << 10

var eventKindRE = regexp.MustCompile(`^[a-z][a-z0-9_]*(\.[a-z][a-z0-9_]*)+$`)

// ValidEventKind reports whether kind is a namespaced extension event kind
// (`tldr.toolset_loaded`): lower snake case segments joined by dots, at least
// two. Platform kinds have no dot, so an extension cannot forge one.
func ValidEventKind(kind string) bool { return eventKindRE.MatchString(kind) }

// IsStateEventKind reports whether kind is a state transition: the
// platform's tool, skill, extraction and artifact events, and every
// extension event.
func IsStateEventKind(kind string) bool {
	switch kind {
	case LedgerEventToolsChanged, LedgerEventMemoryExtracted,
		LedgerEventSkillLoaded, LedgerEventSkillUnloaded,
		"artifact_written", "artifact_deleted":
		return true
	}
	return ValidEventKind(kind)
}

// ---- extraction: the terminate-time handoff (model.md §9 "Extraction", §14) ----

// Fact is one temporal fact triple: the shape a long-term extraction hands
// to a memory service, not prose. Customer facts supersede rather
// than accumulate; ValidFrom/ValidTo make "what was true when we last
// talked" answerable (nil means open-ended). Source is the writer:
// "agent:<id>" or "operator".
type Fact struct {
	Subject   string     `json:"subject"`
	Predicate string     `json:"predicate"`
	Object    string     `json:"object"`
	ValidFrom *time.Time `json:"valid_from,omitempty"`
	ValidTo   *time.Time `json:"valid_to,omitempty"`
	Source    string     `json:"source,omitempty"`
}

// MaxFactsPerExtract bounds one ctx.extract call.
const MaxFactsPerExtract = 100

// MaxFactFieldChars bounds each string field of a Fact passed to ctx.extract.
const MaxFactFieldChars = 400

// MemoryExtractedPayload is the memory_extracted ledger event: Arbor defines
// the shape and records the event; it runs no extraction model call and
// keeps no store of its own — a memory service outside the node subscribes to this
// event for its own storage (§9 "Extraction").
type MemoryExtractedPayload struct {
	AgentID string `json:"agent_id"`
	Facts   []Fact `json:"facts"`
}

// ValidateFacts validates facts for ctx.extract / the extract effect: at
// least one and at most MaxFactsPerExtract facts, each field at most
// MaxFactFieldChars, subject and predicate required.
func ValidateFacts(facts []Fact) error {
	if len(facts) == 0 {
		return Invalid("at least one fact is required", FieldDetail("facts", "required", "at least one fact is required"))
	}
	if len(facts) > MaxFactsPerExtract {
		return Invalid(fmt.Sprintf("at most %d facts per call; got %d", MaxFactsPerExtract, len(facts)),
			FieldDetail("facts", "range.size", fmt.Sprintf("at most %d", MaxFactsPerExtract)))
	}
	for i, f := range facts {
		if strings.TrimSpace(f.Subject) == "" {
			return Invalid(fmt.Sprintf("fact %d: subject is required", i), FieldDetail(fmt.Sprintf("facts[%d].subject", i), "required", "subject is required"))
		}
		if strings.TrimSpace(f.Predicate) == "" {
			return Invalid(fmt.Sprintf("fact %d: predicate is required", i), FieldDetail(fmt.Sprintf("facts[%d].predicate", i), "required", "predicate is required"))
		}
		fields := []struct{ name, value string }{
			{"subject", f.Subject}, {"predicate", f.Predicate}, {"object", f.Object}, {"source", f.Source},
		}
		for _, fl := range fields {
			if len(fl.value) > MaxFactFieldChars {
				return Invalid(fmt.Sprintf("fact %d: %s is %d chars; at most %d", i, fl.name, len(fl.value), MaxFactFieldChars),
					FieldDetail(fmt.Sprintf("facts[%d].%s", i, fl.name), "range.size", fmt.Sprintf("at most %d chars", MaxFactFieldChars)))
			}
		}
	}
	return nil
}

// ---- reading and folding -----------------------------------------------------------

// SessionLedger reads a session's ledger in position order; the coordination
// store is one.
type SessionLedger interface {
	LedgerSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]LedgerEntry, error)
	// LedgerEvents is LedgerSince narrowed to event rows (Ledger's
	// method of the same name).
	LedgerEvents(ctx context.Context, sessionID string, kinds []string, afterPos int64, limit int) ([]LedgerEntry, error)
}

// ledgerPage is how many rows SessionEvents reads per call.
const ledgerPage = 1000

// SessionEvents reads every ledger event of a session whose kind keep
// accepts (nil keeps every event), in position order, paging through the
// store's events-only read (LedgerEvents) rather than the whole ledger: a
// long session's steps, messages and outbox rows are never read just to
// find its events (docs/tasks.md §2 "Memory reads page the whole session
// ledger"). keep is applied in Go, since it may accept an open set of kinds
// (every namespaced extension kind, ValidEventKind).
func SessionEvents(ctx context.Context, r SessionLedger, sessionID string, keep func(kind string) bool) ([]LedgerEntry, error) {
	var out []LedgerEntry
	var after int64
	for {
		page, err := r.LedgerEvents(ctx, sessionID, nil, after, ledgerPage)
		if err != nil {
			return nil, err
		}
		for _, e := range page {
			if keep == nil || keep(e.Kind) {
				out = append(out, e)
			}
		}
		if len(page) < ledgerPage || page[len(page)-1].Pos <= after {
			return out, nil
		}
		after = page[len(page)-1].Pos
	}
}
