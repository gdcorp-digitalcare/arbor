package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// Skills (model.md §6 "Skills"): a loadable pair of a context fragment and
// tools. The host resolves the skills an agent may load (LoopRequest.Skills:
// the pinned prompt text, the skill's own tools); the loop offers
// skill_list, skill_load and skill_unload, shows each loaded skill's prompt
// as a labelled block of the dynamic tail (never in the instructions: the
// instruction prefix stays stable for caching), and offers a loaded skill's
// tools from the next model call on, the way tool_load's are. The loaded set
// is the agent's own state (domain.AgentState.Skills) and commits with the
// call that changes it (docs/2026-10-04-design-agent.md 3b), so a node that claims the
// agent next reads it from the row with nothing to replay; each change is
// also a skill_loaded / skill_unloaded entry for the record.

// Platform tool names of skills.
const (
	SkillList   = "skill_list"
	SkillLoad   = "skill_load"
	SkillUnload = "skill_unload"
)

// skillset is the skills an agent may load and which are loaded. Tool
// calls run concurrently, so it has its own lock.
type skillset struct {
	mu     sync.Mutex
	order  []string // the definition's order
	skills map[string]domain.LoopSkill
	toolOf map[string]string // a skill tool's name -> its skill
	max    int
	loaded []string // load order
	// changed says the loaded set differs from the state the activation
	// read; initial is the definition's loaded-at-start skills, recorded as
	// events on the activation that first sees them.
	changed bool
	initial []string
}

// offers says whether the model is offered name: anything that is not a
// skill's tool, and a skill's tool while its skill is loaded.
func (s *skillset) offers(name string) bool {
	if s == nil {
		return true
	}
	skill, ok := s.toolOf[name]
	if !ok {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Contains(s.loaded, skill)
}

// hides is the skill whose tool name is, when that skill is not loaded.
func (s *skillset) hides(name string) (string, bool) {
	if s == nil || s.offers(name) {
		return "", false
	}
	return s.toolOf[name], true
}

// load adds a skill; already says it was loaded, full that the bound
// refused it (with the loaded set, for the error).
func (s *skillset) load(name string) (already bool, full []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.Contains(s.loaded, name) {
		return true, nil
	}
	if len(s.loaded) >= s.max {
		return false, slices.Clone(s.loaded)
	}
	s.loaded = append(s.loaded, name)
	s.changed = true
	return false, nil
}

// unload removes a skill, reporting whether it was loaded.
func (s *skillset) unload(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(s.loaded, name)
	if i < 0 {
		return false
	}
	s.loaded = slices.Delete(s.loaded, i, i+1)
	s.changed = true
	return true
}

func (s *skillset) loadedNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.loaded)
}

// current is the loaded skills and whether they differ from the state the
// activation read; nil-safe.
func (s *skillset) current() (domain.SkillsState, bool) {
	if s == nil {
		return domain.SkillsState{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return domain.SkillsState{Loaded: slices.Clone(s.loaded)}, s.changed
}

// setupSkills reads the skills the host resolved and the loaded set from
// state (the definition's loaded-at-start skills when the state has none),
// adds every skill's tools to the table (offered only while loaded) and the
// three skill tools. A skill's tool named like one the table already has is
// that tool: the base one is always offered.
func (r *run) setupSkills(ctx context.Context) {
	if len(r.req.Skills) == 0 {
		return
	}
	s := &skillset{skills: map[string]domain.LoopSkill{}, toolOf: map[string]string{}, max: r.req.MaxSkills}
	if s.max <= 0 {
		s.max = domain.DefaultMaxSkills
	}
	for _, sk := range r.req.Skills {
		if sk.Name == "" || s.skills[sk.Name].Name != "" {
			continue
		}
		s.order = append(s.order, sk.Name)
		own := r.unreserved(ctx, sk.Tools, "skill "+sk.Name)
		sk.Tools = nil
		for _, t := range own {
			if _, base := r.tools.get(t.Name); base {
				continue
			}
			if _, taken := s.toolOf[t.Name]; taken {
				continue // two skills sharing one tool: the first one's
			}
			s.toolOf[t.Name] = sk.Name
			sk.Tools = append(sk.Tools, t)
			r.tools.add(t)
			r.tools.external[t.Name] = true
		}
		s.skills[sk.Name] = sk
	}
	if st, ok := domain.SkillsOf(r.b.state); ok {
		for _, name := range st.Loaded {
			if s.skills[name].Name != "" && !slices.Contains(s.loaded, name) {
				s.loaded = append(s.loaded, name)
				continue
			}
			s.changed = true // no longer declared: it leaves the set
		}
	} else {
		for _, name := range s.order {
			if s.skills[name].Loaded {
				s.loaded = append(s.loaded, name)
				s.initial = append(s.initial, name)
			}
		}
		s.changed = len(s.initial) > 0
	}
	for len(s.loaded) > s.max {
		s.loaded, s.changed = s.loaded[1:], true
	}
	r.tools.skills = s
	r.tools.add(r.skillTools()...)
	// The loaded-at-start skills are recorded once, on the activation that
	// first commits the set: the ledger alone then says what is loaded.
	for _, name := range s.initial {
		if slices.Contains(s.loaded, name) {
			r.b.staged.events = append(r.b.staged.events, skillEvent(domain.LedgerEventSkillLoaded, r.agent.ID, name, true))
		}
	}
}

func skillEvent(kind, agent, skill string, initial bool) domain.LedgerEventInput {
	return domain.LedgerEventInput{Kind: kind, Payload: mustJSON(domain.SkillEventPayload{AgentID: agent, Skill: skill, Initial: initial})}
}

// skillsTail is the dynamic tail's skill block: each loaded skill's prompt
// under its label, in load order; "" when none is loaded.
func (r *run) skillsTail() string {
	s := r.tools.skills
	if s == nil {
		return ""
	}
	var blocks []string
	for _, name := range s.loadedNames() {
		blocks = append(blocks, RenderSkillBlock(name, s.skills[name].Prompt))
	}
	return strings.Join(blocks, "\n\n")
}

// RenderSkillBlock is one loaded skill as the tail shows it.
func RenderSkillBlock(name, prompt string) string {
	return "[skill: " + name + "]\n" + strings.TrimSpace(prompt)
}

// skillsState puts the loaded skills in the agent's state, when they
// changed (an end-of-turn stage).
func (r *run) skillsState() bool {
	s := r.tools.skills
	if s == nil {
		return false
	}
	s.mu.Lock()
	changed, loaded := s.changed, slices.Clone(s.loaded)
	s.mu.Unlock()
	if !changed {
		return false
	}
	r.b.state = domain.WithSkills(r.b.state, &domain.SkillsState{Loaded: loaded})
	return true
}

// skillTools are skill_list, skill_load and skill_unload.
func (r *run) skillTools() []domain.LoopTool {
	s := r.tools.skills
	nameSchema := map[string]any{"type": "string", "enum": slices.Clone(s.order)}
	toolNames := func(sk domain.LoopSkill) []string {
		out := []string{}
		for _, t := range sk.Tools {
			out = append(out, t.Name)
		}
		return out
	}
	return []domain.LoopTool{
		{Name: SkillList, Description: "Lists the skills you can load: each brings rules into your context and the tools that go with them. Load one when the conversation needs it, unload it when done.",
			Parameters:  schema(map[string]any{}),
			Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(context.Context, domain.ToolCall, json.RawMessage) (json.RawMessage, error) {
				loaded := s.loadedNames()
				type item struct {
					Name        string   `json:"name"`
					Description string   `json:"description"`
					Loaded      bool     `json:"loaded"`
					Tools       []string `json:"tools"`
				}
				out := []item{}
				for _, n := range s.order {
					sk := s.skills[n]
					out = append(out, item{Name: n, Description: sk.Description, Loaded: slices.Contains(loaded, n), Tools: toolNames(sk)})
				}
				return mustJSON(map[string]any{"skills": out, "max_loaded": s.max}), nil
			}},
		{Name: SkillLoad, Description: fmt.Sprintf("Loads a skill by name (from skill_list): its rules join your context and its tools are yours from your next step on, until you unload it. At most %d skills are loaded at once.", s.max),
			Parameters:  schema(map[string]any{"name": nameSchema}, "name"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(args, &in)
				name := strings.TrimSpace(in.Name)
				sk, ok := s.skills[name]
				if !ok {
					return nil, fmt.Errorf("no skill %q; skills: %s", name, strings.Join(s.order, ", "))
				}
				already, full := s.load(name)
				if full != nil {
					return nil, fmt.Errorf("at most %d skills are loaded at once (loaded: %s); skill_unload one first", s.max, strings.Join(full, ", "))
				}
				if !already {
					r.b.stageWith(call, func(st *effects) {
						st.events = append(st.events, skillEvent(domain.LedgerEventSkillLoaded, r.agent.ID, name, false))
						st.stateChanged = true // the loaded set commits with this result
					})
				}
				return mustJSON(map[string]any{"skill": name, "loaded": true, "already": already, "tools": toolNames(sk)}), nil
			}},
		{Name: SkillUnload, Description: "Unloads a skill you no longer need: its rules leave your context and its tools your tool list.",
			Parameters:  schema(map[string]any{"name": nameSchema}, "name"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Name string `json:"name"`
				}
				_ = json.Unmarshal(args, &in)
				name := strings.TrimSpace(in.Name)
				if _, ok := s.skills[name]; !ok {
					return nil, fmt.Errorf("no skill %q; skills: %s", name, strings.Join(s.order, ", "))
				}
				unloaded := s.unload(name)
				if unloaded {
					r.b.stageWith(call, func(st *effects) {
						st.events = append(st.events, skillEvent(domain.LedgerEventSkillUnloaded, r.agent.ID, name, false))
						st.stateChanged = true
					})
				}
				return mustJSON(map[string]any{"skill": name, "unloaded": unloaded}), nil
			}},
	}
}

// windowSkills is the loaded skills' blocks (§6 "Skills"), the head of the
// dynamic tail (a window source).
func windowSkills(_ context.Context, r *run, w *window) {
	if block := r.skillsTail(); block != "" {
		w.items = append(w.items, domain.SystemText(block))
	}
}
