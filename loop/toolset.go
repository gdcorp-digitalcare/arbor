package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// Progressive tool loading (model.md §6 "Tool sources"). When an agent's
// selectors resolve to more registry tools than its threshold, the model is
// offered the platform and capability tools, the bundle's own, the core
// tools, the loaded set, and tool_search, tool_load and tool_unload to
// change it. The offered list is recomputed before every model call, so a
// tool loaded mid-turn is in the next call (and a tools_changed event says
// so). The loaded set lives in agent state (domain.ToolsState), least
// recently used first, and commits with the turn's final step; a turn that
// crashed is replayed from the tool_load and tool_unload results its
// resumed epoch journaled.

// Platform tool names of progressive loading.
const (
	ToolSearch = "tool_search"
	ToolLoad   = "tool_load"
	ToolUnload = "tool_unload"
)

// Search bounds.
const (
	defaultSearchLimit = 8
	maxSearchLimit     = 25
	maxSearchDescChars = 240
)

// toolset is what of the table the model is offered. Without progressive
// loading it offers everything; with it, a deferrable (registry) tool is
// offered only when it is core or loaded. Tool calls run concurrently, so
// it has its own lock.
type toolset struct {
	mu          sync.Mutex
	progressive bool
	deferrable  map[string]bool // registry tools the selectors resolved, the bundle's own aside
	core        map[string]bool
	maxLoaded   int
	epoch       int64
	loaded      []domain.LoadedTool // least recently used first
	changed     bool                // the loaded set differs from the state the activation read
}

// offers says whether the model is offered name.
func (s *toolset) offers(name string) bool {
	if s == nil || !s.progressive || !s.deferrable[name] {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.core[name] || s.indexOf(name) >= 0
}

// deferred says whether name is a resolved tool the model is not offered
// now (tool_load would add it).
func (s *toolset) deferred(name string) bool {
	return s != nil && s.progressive && s.deferrable[name] && !s.offers(name)
}

// hidden is how many resolved tools are not offered now.
func (s *toolset) hidden() int {
	if s == nil || !s.progressive {
		return 0
	}
	n := 0
	for name := range s.deferrable {
		if !s.offers(name) {
			n++
		}
	}
	return n
}

// indexOf is name's position in the loaded set, or -1. Callers hold mu.
func (s *toolset) indexOf(name string) int {
	return slices.IndexFunc(s.loaded, func(t domain.LoadedTool) bool { return t.Name == name })
}

// load adds names to the loaded set (most recently used last), then evicts
// the least recently used beyond the bound; what this call loaded is
// evicted only when the call alone exceeds it. A name already offered (core,
// or loaded: then it is touched) is reported as such; one the selectors did
// not resolve is unknown.
func (s *toolset) load(names []string) (loaded, already, unknown, evicted []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fresh := map[string]bool{}
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		switch {
		case name == "" || slices.Contains(loaded, name) || slices.Contains(already, name) || slices.Contains(unknown, name):
			continue
		case !s.deferrable[name]:
			unknown = append(unknown, name)
		case s.core[name]:
			already = append(already, name)
		case s.indexOf(name) >= 0:
			s.touchLocked(name)
			already = append(already, name)
		default:
			s.loaded = append(s.loaded, domain.LoadedTool{Name: name, LastUsed: s.epoch})
			s.changed = true
			fresh[name] = true
			loaded = append(loaded, name)
		}
	}
	for len(s.loaded) > s.maxLoaded {
		i := slices.IndexFunc(s.loaded, func(t domain.LoadedTool) bool { return !fresh[t.Name] })
		if i < 0 {
			i = 0 // the call alone exceeds the bound: its own oldest go
		}
		evicted = append(evicted, s.loaded[i].Name)
		if fresh[s.loaded[i].Name] {
			loaded = slices.DeleteFunc(loaded, func(n string) bool { return n == s.loaded[i].Name })
		}
		s.loaded = slices.Delete(s.loaded, i, i+1)
	}
	return loaded, already, unknown, evicted
}

// unload removes names from the loaded set.
func (s *toolset) unload(names []string) (unloaded, notLoaded []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		if i := s.indexOf(name); i >= 0 {
			s.loaded = slices.Delete(s.loaded, i, i+1)
			s.changed = true
			unloaded = append(unloaded, name)
			continue
		}
		notLoaded = append(notLoaded, name)
	}
	return unloaded, notLoaded
}

// touch marks a loaded tool used this epoch: it moves to the most recently
// used end. A tool not in the loaded set is left alone.
func (s *toolset) touch(name string) {
	if s == nil || !s.progressive {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touchLocked(name)
}

func (s *toolset) touchLocked(name string) {
	i := s.indexOf(name)
	if i < 0 {
		return
	}
	t := s.loaded[i]
	if i == len(s.loaded)-1 && t.LastUsed == s.epoch {
		return
	}
	t.LastUsed = s.epoch
	s.loaded = append(slices.Delete(s.loaded, i, i+1), t)
	s.changed = true
}

// state is the loaded set to commit, and whether it changed.
func (s *toolset) state() (domain.ToolsState, bool) {
	if s == nil {
		return domain.ToolsState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return domain.ToolsState{Loaded: slices.Clone(s.loaded)}, s.changed
}

// current is the loaded set and whether it differs from the state the
// activation read; nil-safe.
func (s *toolset) current() (domain.ToolsState, bool) { return s.state() }

// setupToolset decides how the table reaches the model: registry are the
// tools the selectors resolved (the bundle's own aside). Progressive loading
// adds the three loader tools to the table and reads the loaded set from
// state, dropping what the selectors no longer resolve.
func (r *run) setupToolset(registry map[string]domain.LoopTool) error {
	cfg, _, err := domain.ToolsConfigOf(r.agent)
	if err != nil {
		return fmt.Errorf("tools module: %w", err)
	}
	if !cfg.Progressive(len(registry)) {
		return nil
	}
	s := &toolset{progressive: true, deferrable: map[string]bool{}, core: map[string]bool{}, maxLoaded: cfg.MaxLoadedOrDefault(), epoch: r.agent.Epoch}
	for name := range registry {
		s.deferrable[name] = true
		if domain.MatchAnySelector(cfg.Core, name) {
			s.core[name] = true
		}
	}
	if st, ok := domain.ToolsOf(r.b.state); ok {
		for _, t := range st.Loaded {
			if s.deferrable[t.Name] && !s.core[t.Name] && s.indexOf(t.Name) < 0 {
				s.loaded = append(s.loaded, t)
				continue
			}
			s.changed = true // no longer resolved (or now core): it leaves the set
		}
		for len(s.loaded) > s.maxLoaded {
			s.loaded, s.changed = s.loaded[1:], true
		}
	}
	r.tools.set = s
	r.tools.add(r.loaderTools(registry)...)
	return nil
}

// toolsTail is the line the system tail carries while tools are deferred.
func (r *run) toolsTail() string {
	n := r.tools.set.hidden()
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("%d more tools are available: %s(query) finds them, %s(names) adds them for this conversation.", n, ToolSearch, ToolLoad)
}

// toolsState puts the loaded set in the agent's state, when it changed
// (an end-of-turn stage: the set commits with the final step).
func (r *run) toolsState() bool {
	st, changed := r.tools.set.state()
	if !changed {
		return false
	}
	r.b.state = domain.WithTools(r.b.state, &st)
	return true
}

// loaderTools are tool_search, tool_load and tool_unload over the resolved
// registry tools.
func (r *run) loaderTools(registry map[string]domain.LoopTool) []domain.LoopTool {
	set := r.tools.set
	searcher := r.e.cfg.Searcher
	if searcher == nil {
		searcher = domain.LexicalToolSearch{}
	}
	names := make([]string, 0, len(registry))
	for n := range registry {
		names = append(names, n)
	}
	slices.Sort(names)
	cands := make([]domain.ToolInfo, 0, len(names))
	for _, n := range names {
		cands = append(cands, domain.ToolInfo{Name: n, Description: registry[n].Description})
	}
	namesSchema := map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1}
	return []domain.LoopTool{
		{Name: ToolSearch, Description: "Searches the tools you can load (more exist than you are shown). Returns the best matches by name and description, and whether each is loaded. Load what you need with tool_load.",
			Parameters:  schema(map[string]any{"query": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer", "minimum": 1, "maximum": maxSearchLimit}}, "query"),
			Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Query string `json:"query"`
					Limit int    `json:"limit"`
				}
				_ = json.Unmarshal(args, &in)
				if strings.TrimSpace(in.Query) == "" {
					return nil, errors.New("query is required: words describing the tool you need")
				}
				limit := in.Limit
				if limit <= 0 {
					limit = defaultSearchLimit
				}
				limit = min(limit, maxSearchLimit)
				found, err := searcher.SearchTools(ctx, in.Query, cands, limit)
				if err != nil {
					return nil, fmt.Errorf("tool search failed: %w", err)
				}
				type match struct {
					Name        string `json:"name"`
					Description string `json:"description"`
					Loaded      bool   `json:"loaded"`
				}
				out := []match{}
				for _, m := range found {
					if !set.deferrable[m.Name] {
						continue // a searcher may not invent tools
					}
					desc := m.Description
					if len(desc) > maxSearchDescChars {
						desc = desc[:maxSearchDescChars] + "…"
					}
					out = append(out, match{Name: m.Name, Description: desc, Loaded: set.offers(m.Name)})
				}
				return mustJSON(map[string]any{"query": in.Query, "matches": out}), nil
			}},
		{Name: ToolLoad, Description: fmt.Sprintf("Loads tools by name (from tool_search) so you can call them from your next step on, for the rest of this conversation. At most %d stay loaded; the least recently used leave first.", set.maxLoaded),
			Parameters:  schema(map[string]any{"names": namesSchema}, "names"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(_ context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Names []string `json:"names"`
				}
				_ = json.Unmarshal(args, &in)
				loaded, already, unknown, evicted := set.load(in.Names)
				if len(loaded) > 0 || len(evicted) > 0 {
					r.agentStateChanged(call) // the loaded set commits with this result
				}
				if len(loaded) == 0 && len(already) == 0 {
					if len(unknown) == 0 {
						return nil, errors.New("names is required: the tools to load, as tool_search names them")
					}
					return nil, fmt.Errorf("no such tools: %s; tool_search finds the ones you can load", strings.Join(unknown, ", "))
				}
				return mustJSON(map[string]any{"loaded": nonNil(loaded), "already": nonNil(already), "unknown": nonNil(unknown), "evicted": nonNil(evicted)}), nil
			}},
		{Name: ToolUnload, Description: "Unloads tools you no longer need, by name, so they stop taking up your tool list.",
			Parameters:  schema(map[string]any{"names": namesSchema}, "names"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(_ context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Names []string `json:"names"`
				}
				_ = json.Unmarshal(args, &in)
				unloaded, notLoaded := set.unload(in.Names)
				if len(unloaded) > 0 {
					r.agentStateChanged(call)
				}
				return mustJSON(map[string]any{"unloaded": nonNil(unloaded), "not_loaded": nonNil(notLoaded)}), nil
			}},
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// windowDeferredTools is progressive loading (§6): how many tools wait
// behind tool_search (a window source).
func windowDeferredTools(_ context.Context, r *run, w *window) {
	if line := r.toolsTail(); line != "" {
		w.items = append(w.items, domain.SystemText(line))
	}
}
