package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode"
)

// ModuleTools is the tools host module (model.md §6 "Tool sources"): the
// selectors the node's registry resolves, and how the resolved set reaches
// the model (progressive loading).
const ModuleTools = "tools"

// Tool loading modes.
const (
	// ToolLoadingProgressive offers the model a bounded set once the
	// selectors resolve to more than Threshold tools: the platform and
	// capability tools, the core tools, the loaded set, and tool_search,
	// tool_load and tool_unload to change it. Below the threshold it is
	// the same as all. The default.
	ToolLoadingProgressive = "progressive"
	// ToolLoadingAll offers every resolved tool on every call.
	ToolLoadingAll = "all"
)

// Progressive loading defaults.
const (
	DefaultToolThreshold = 24 // more resolved tools than this turns progressive loading on
	DefaultMaxLoaded     = 32 // the loaded set's bound; the least recently used leaves first
)

// ToolsConfig is the tools module's config on an agent row:
// `{select, loading?, threshold?, core?, max_loaded?}`.
type ToolsConfig struct {
	Select []string `json:"select"`
	// Loading is progressive (the default) or all.
	Loading string `json:"loading,omitempty"`
	// Threshold is how many resolved tools are offered whole; above it
	// loading is progressive. 0 = DefaultToolThreshold.
	Threshold int `json:"threshold,omitempty"`
	// Core are tools offered on every call whatever is loaded: names or
	// selectors over the resolved set.
	Core []string `json:"core,omitempty"`
	// MaxLoaded bounds the loaded set. 0 = DefaultMaxLoaded.
	MaxLoaded int `json:"max_loaded,omitempty"`
}

// ToolsConfigOf returns the agent's tools module config; ok is false
// without one.
func ToolsConfigOf(a Agent) (ToolsConfig, bool, error) {
	return ModuleConfig[ToolsConfig](a.Modules, ModuleTools)
}

// Progressive says whether resolved tools are offered progressively.
func (c ToolsConfig) Progressive(resolved int) bool {
	return c.Loading != ToolLoadingAll && resolved > c.ThresholdOrDefault()
}

// ThresholdOrDefault is Threshold, or DefaultToolThreshold when unset.
func (c ToolsConfig) ThresholdOrDefault() int {
	if c.Threshold > 0 {
		return c.Threshold
	}
	return DefaultToolThreshold
}

// MaxLoadedOrDefault is MaxLoaded, or DefaultMaxLoaded when unset.
func (c ToolsConfig) MaxLoadedOrDefault() int {
	if c.MaxLoaded > 0 {
		return c.MaxLoaded
	}
	return DefaultMaxLoaded
}

// toolsConfigDetails checks a tools module: selectors well formed, a known
// loading mode, positive bounds.
func toolsConfigDetails(field string, c ToolsConfig) []Detail {
	var details []Detail
	for i, s := range c.Select {
		if !ValidSelector(s) {
			details = append(details, FieldDetail(fmt.Sprintf("%s.select[%d]", field, i), "format.selector", fmt.Sprintf("%q is not a tool selector (a name, prefix.*, or *)", s)))
		}
	}
	for i, s := range c.Core {
		if !ValidSelector(s) {
			details = append(details, FieldDetail(fmt.Sprintf("%s.core[%d]", field, i), "format.selector", fmt.Sprintf("%q is not a tool selector (a name, prefix.*, or *)", s)))
		}
	}
	switch c.Loading {
	case "", ToolLoadingProgressive, ToolLoadingAll:
	default:
		details = append(details, FieldDetail(field+".loading", "enum", fmt.Sprintf("unknown loading %q; want progressive or all", c.Loading)))
	}
	if c.Threshold < 0 {
		details = append(details, FieldDetail(field+".threshold", "range", "threshold must be 0 (the default) or more"))
	}
	if c.MaxLoaded < 0 {
		details = append(details, FieldDetail(field+".max_loaded", "range", "max_loaded must be 0 (the default) or more"))
	}
	return details
}

// ValidSelector says whether s is a tool selector: an exact name, a
// `prefix.*`, or `*`; never empty, never with spaces.
func ValidSelector(s string) bool {
	if s == "" || strings.ContainsFunc(s, unicode.IsSpace) {
		return false
	}
	if s == "*" {
		return true
	}
	return !strings.Contains(strings.TrimSuffix(s, ".*"), "*")
}

// MatchSelector says whether selector selects name: `*` selects everything,
// `prefix.*` every name under the prefix, anything else only itself.
func MatchSelector(selector, name string) bool {
	switch {
	case selector == "*":
		return true
	case strings.HasSuffix(selector, ".*"):
		return strings.HasPrefix(name, strings.TrimSuffix(selector, "*"))
	}
	return selector == name
}

// MatchAnySelector says whether any of selectors selects name.
func MatchAnySelector(selectors []string, name string) bool {
	for _, s := range selectors {
		if MatchSelector(s, name) {
			return true
		}
	}
	return false
}

// SchemaHash is one tool's parameter-schema hash: what a step digest's
// tool_schemas, a tools_changed event's schema_hash and a session's pinned
// tool signatures (SessionParams.Tools) all carry.
func SchemaHash(params json.RawMessage) string {
	sum := sha256.Sum256(params)
	return hex.EncodeToString(sum[:])[:16]
}

// ---- the loaded set -------------------------------------------------------------

// LoadedTool is one tool of the loaded set and the epoch it was last loaded
// or called in.
type LoadedTool struct {
	Name     string `json:"name"`
	LastUsed int64  `json:"last_used"`
}

// ToolsState is the loaded set (AgentState.Tools), least recently used first.
type ToolsState struct {
	Loaded []LoadedTool `json:"loaded"`
}

// Names is the loaded set's names, least recently used first.
func (s ToolsState) Names() []string {
	out := make([]string, 0, len(s.Loaded))
	for _, t := range s.Loaded {
		out = append(out, t.Name)
	}
	return out
}

// ToolsOf reads the loaded set from an agent's state; ok is false when the
// state carries none.
func ToolsOf(state json.RawMessage) (ToolsState, bool) {
	t := AgentStateOf(state).Tools
	if t == nil {
		return ToolsState{}, false
	}
	return *t, true
}

// WithTools returns state with the loaded set set to s, or removed when s
// is nil. Empty or null state is treated as {}; a non-object state is
// returned as is.
func WithTools(state json.RawMessage, s *ToolsState) json.RawMessage {
	return UpdateAgentState(state, func(st *AgentState) {
		if s == nil {
			st.Tools = nil
			return
		}
		c := ToolsState{Loaded: s.Loaded}
		if c.Loaded == nil {
			c.Loaded = []LoadedTool{}
		}
		st.Tools = &c
	})
}

// ---- search ---------------------------------------------------------------------

// ToolInfo is what a tool search ranks: a tool's name and description.
type ToolInfo struct {
	Name        string
	Description string
}

// ToolMatch is one ranked result of a tool search.
type ToolMatch struct {
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Score       float64 `json:"score"`
}

// ToolSearcher ranks candidate tools against a query (tool_search). The
// default is LexicalToolSearch; another ranking (embeddings) plugs in
// through the root's WithToolSearcher. Results are best first, at most limit, and only
// tools that match at all.
type ToolSearcher interface {
	SearchTools(ctx context.Context, query string, candidates []ToolInfo, limit int) ([]ToolMatch, error)
}

// LexicalToolSearch is the deterministic default ToolSearcher: an exact
// name beats a name prefix, which beats a name substring; every query
// token found among the name's tokens or the description's adds to that.
// Ties go to the shorter name, then alphabetical order.
type LexicalToolSearch struct{}

// SearchTools implements ToolSearcher.
func (LexicalToolSearch) SearchTools(_ context.Context, query string, candidates []ToolInfo, limit int) ([]ToolMatch, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	qTokens := tokenSet(q)
	if q == "" {
		return []ToolMatch{}, nil
	}
	out := []ToolMatch{}
	for _, c := range candidates {
		name := strings.ToLower(c.Name)
		score := 0.0
		switch {
		case name == q || normalizeName(name) == normalizeName(q):
			score += 100
		case strings.HasPrefix(name, q):
			score += 50
		case strings.Contains(name, q):
			score += 30
		}
		nameTokens, descTokens := tokenSet(name), tokenSet(strings.ToLower(c.Description))
		for t := range qTokens {
			if nameTokens[t] {
				score += 10
			} else if descTokens[t] {
				score += 3
			}
		}
		if score > 0 {
			out = append(out, ToolMatch{Name: c.Name, Description: c.Description, Score: score})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		if len(out[i].Name) != len(out[j].Name) {
			return len(out[i].Name) < len(out[j].Name)
		}
		return out[i].Name < out[j].Name
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// tokenSet is the lower-case words of s: runs of letters and digits, with
// a trailing plural "s" also counted without it.
func tokenSet(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) < 2 {
			continue
		}
		out[w] = true
		if len(w) > 3 && strings.HasSuffix(w, "s") {
			out[strings.TrimSuffix(w, "s")] = true
		}
	}
	return out
}

// normalizeName folds the separators tool names use (`.`, `_`, `-`, space).
func normalizeName(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '.', '_', '-', ' ':
			return -1
		}
		return r
	}, s)
}

// reservedTools are the platform's capability tools (model.md §6): the
// runtime builds them from host modules and their guarantees live in the
// loop (spawn's per-call commit, cap and duplicate guard, send's recipient
// check, a label's validation, the toolset's own tools). No bundle or
// registry tool may take one of these names; the harmless built-ins
// (get_time, and the demo echo and wait) are not reserved.
var reservedTools = []string{
	"spawn", "send", "join", "close", "broadcast",
	"set_label", "set_status",
	"end_session",                  // a root that ends its own session (model.md §7.5)
	"recall", "remember", "forget", // the memory module's (module/memory)
	"tool_search", "tool_load", "tool_unload",
	"skill_list", "skill_load", "skill_unload",
	"doc_search", "doc_read", // replaced by search and read (model.md §9 "Artifacts"); still reserved for a release
	"search", "read",
	"artifact_list", "artifact_write", "artifact_patch", "artifact_delete", "artifact_pin", "artifact_unpin",
	RunToolName, // a program over the agent's tools (program.go)
}

// reservedToolPrefix reserves the supervisor's whole toolbelt.
const reservedToolPrefix = "supervisor."

// ReservedToolName says whether name is a platform capability tool's, which
// a bundle or registry tool may not take (model.md §6).
func ReservedToolName(name string) bool {
	if strings.HasPrefix(name, reservedToolPrefix) {
		return true
	}
	for _, r := range reservedTools {
		if r == name {
			return true
		}
	}
	return false
}

// ReservedToolNames lists the reserved names, the supervisor's as "supervisor.*".
func ReservedToolNames() []string {
	return append(append([]string(nil), reservedTools...), reservedToolPrefix+"*")
}

// MaxWireToolName is the longest tool name every provider accepts
// (Anthropic's limit; OpenAI's is the same). Moved here from model.WireName
// (which is now an alias) so script/build's linter, which may not import
// model (internal/boundaries), can warn on a wire collision too.
const MaxWireToolName = 64

// wireToolNameHash is how many hex characters of the name's hash end a
// truncated wire name.
const wireToolNameHash = 8

// WireToolName is a tool name as providers accept it (model.md §6): `.`
// becomes `__`, any other character outside [A-Za-z0-9_-] becomes `_` and
// its byte in two lowercase hex digits (per UTF-8 byte), and a result
// longer than MaxWireToolName keeps its first characters and ends in `_`
// and a short hash of the Arbor name. A name already in the rule is its own
// wire name.
//
// The encoding is not injective (`a.b` and `a__b` both become `a__b`), so a
// reply is decoded through the table of the request's tools
// (model.WireNames), never by reversing the string.
func WireToolName(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_', c == '-':
			b.WriteByte(c)
		case c == '.':
			b.WriteString("__")
		default:
			fmt.Fprintf(&b, "_%02x", c)
		}
	}
	wire := b.String()
	if len(wire) <= MaxWireToolName {
		return wire
	}
	sum := sha256.Sum256([]byte(name))
	return wire[:MaxWireToolName-wireToolNameHash-1] + "_" + hex.EncodeToString(sum[:])[:wireToolNameHash]
}
