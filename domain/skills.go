package domain

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
)

// Skills (model.md §6 "Skills"): a loadable pair of a context fragment and
// tools. A bundle declares skills once (Manifest.Skills: a description, a
// declared prompt, and the names of the tools the skill brings), an agent
// lists the skills it MAY load (AgentDef.Skills), and the model loads and
// unloads them with skill_list, skill_load and skill_unload. A loaded
// skill's prompt is a labelled block of the dynamic tail, never the
// instructions (the instruction prefix stays stable for caching), and its
// tools join the offered set; unloading removes both. The loaded set lives
// in the agent's own state (AgentState.Skills) and commits with the step
// that loads or unloads; each change is also a skill_loaded /
// skill_unloaded entry for the record.

// SkillDecl is one skill the bundle declares (manifest.skills[name]).
type SkillDecl struct {
	// Description is what skill_list shows the model: when to load it.
	Description string `json:"description"`
	// Prompt is a declared prompt reference, "prompt:<source>:<id>[@ref]"
	// (the SDK's fromPrompt('combat-rules') emits "prompt:file:combat-rules"):
	// pinned at session creation like any prompt and overridable in settings.
	Prompt string `json:"prompt"`
	// Tools names the tools the skill brings: the bundle's own script tools,
	// offered only while the skill is loaded.
	Tools []string `json:"tools,omitempty"`
}

// PromptDecl is the declaration the skill's prompt reference makes; ok is
// false when Prompt is not a prompt reference.
func (d SkillDecl) PromptDecl() (PromptDecl, bool) {
	kind, target := InstructionRef(d.Prompt)
	if kind != InstructionPrompt {
		return PromptDecl{}, false
	}
	return ParsePromptReference(target)
}

// AgentSkill is one skill an agent may load (agents[].skills[]); Loaded
// says it is loaded when the agent starts.
type AgentSkill struct {
	Name   string `json:"name"`
	Loaded bool   `json:"loaded,omitempty"`
}

// DefaultMaxSkills bounds the skills loaded at once when the agent's
// .skills() options set none (AgentDef.MaxSkills).
const DefaultMaxSkills = 3

// MaxSkillsOrDefault is the agent's bound on simultaneously loaded skills.
func (d AgentDef) MaxSkillsOrDefault() int {
	if d.MaxSkills > 0 {
		return d.MaxSkills
	}
	return DefaultMaxSkills
}

var skillNameRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// ValidSkillName reports whether name can name a skill: a lower-case
// letter, then up to 31 of a-z, 0-9, '_' or '-'.
func ValidSkillName(name string) bool { return skillNameRE.MatchString(name) }

// skillDetails validates the bundle's skills and the agents' lists: valid
// names, a description, a prompt reference, tool names that are not
// platform tools; an agent lists only declared skills, each once, and its
// bound is not negative.
func skillDetails(m Manifest) []Detail {
	var details []Detail
	for _, name := range sortedKeys(m.Skills) {
		d := m.Skills[name]
		f := "skills." + name
		if !ValidSkillName(name) {
			details = append(details, FieldDetail(f, "format", fmt.Sprintf("skill name %q: a lower-case letter then up to 31 of a-z, 0-9, '_' or '-'", name)))
			continue
		}
		if d.Description == "" {
			details = append(details, FieldDetail(f+".description", "required", "a skill says what it is for: skill_list shows the model its description"))
		}
		if _, ok := d.PromptDecl(); !ok {
			details = append(details, FieldDetail(f+".prompt", "format", fmt.Sprintf("a skill's prompt is a declared prompt reference (prompt:<source>:<id>, fromPrompt('<id>')); got %q", d.Prompt)))
		}
		seen := map[string]bool{}
		for _, t := range d.Tools {
			switch {
			case t == "":
				details = append(details, FieldDetail(f+".tools", "empty_value", "tool names must not be empty"))
			case ReservedToolName(t):
				details = append(details, FieldDetail(f+".tools", "reserved", fmt.Sprintf("%s is a platform tool", t)))
			case seen[t]:
				details = append(details, FieldDetail(f+".tools", "duplicate", fmt.Sprintf("tool %q is listed twice", t)))
			}
			seen[t] = true
		}
	}
	for _, n := range sortedKeys(m.Agents) {
		def := m.Agents[n]
		f := "agents." + n
		seen := map[string]bool{}
		for i, s := range def.Skills {
			sf := fmt.Sprintf("%s.skills[%d]", f, i)
			switch _, ok := m.Skills[s.Name]; {
			case !ok:
				details = append(details, FieldDetail(sf, "unknown_skill", fmt.Sprintf("agent %q lists skill %q, which the bundle's skills do not declare", n, s.Name)))
			case seen[s.Name]:
				details = append(details, FieldDetail(sf, "duplicate", fmt.Sprintf("skill %q is listed twice", s.Name)))
			}
			seen[s.Name] = true
		}
		if def.MaxSkills < 0 {
			details = append(details, FieldDetail(f+".max_skills", "range", "max_skills is a positive number (0 = the default, 3)"))
		}
	}
	return details
}

// skillPromptDecls is every declaration the bundle's skills make, by key.
func (m Manifest) skillPromptDecls() []PromptDecl {
	var out []PromptDecl
	for _, name := range sortedKeys(m.Skills) {
		if d, ok := m.Skills[name].PromptDecl(); ok {
			out = append(out, d)
		}
	}
	return out
}

// SkillPromptIDs is the prompt ids the bundle's skills read, sorted.
func (m Manifest) SkillPromptIDs() []string {
	set := map[string]bool{}
	for _, d := range m.skillPromptDecls() {
		set[d.ID] = true
	}
	out := make([]string, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// ---- state ---------------------------------------------------------------------

// SkillsState is the loaded skills (AgentState.Skills), in load order. An
// agent whose state has none starts with its definition's Loaded skills.
type SkillsState struct {
	Loaded []string `json:"loaded"`
}

// SkillsOf reads the loaded skills from an agent's state; ok is false when
// the state carries none.
func SkillsOf(state json.RawMessage) (SkillsState, bool) {
	s := AgentStateOf(state).Skills
	if s == nil {
		return SkillsState{}, false
	}
	return *s, true
}

// WithSkills returns state with the loaded skills set to s, or removed when
// s is nil.
func WithSkills(state json.RawMessage, s *SkillsState) json.RawMessage {
	return UpdateAgentState(state, func(st *AgentState) {
		if s == nil {
			st.Skills = nil
			return
		}
		c := SkillsState{Loaded: s.Loaded}
		if c.Loaded == nil {
			c.Loaded = []string{}
		}
		st.Skills = &c
	})
}

// SkillEventPayload is a skill_loaded or skill_unloaded entry the loop
// emits for the record (no member reads state back from it). Initial marks
// a skill the definition loads at start.
type SkillEventPayload struct {
	AgentID string `json:"agent_id"`
	Skill   string `json:"skill"`
	Initial bool   `json:"initial,omitempty"`
}

// ---- the loop's view -------------------------------------------------------------

// LoopSkill is one skill an agent may load, as the host resolved it for a
// turn (LoopRequest.Skills): the pinned prompt text and the skill's own
// tools (those of its declared tools not already in the agent's base list).
type LoopSkill struct {
	Name        string
	Description string
	Prompt      string // the pinned text
	Tools       []LoopTool
	Loaded      bool // loaded when the agent starts (AgentSkill.Loaded)
}
