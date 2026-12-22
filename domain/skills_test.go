package domain_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// Skills (model.md §6 "Skills", decided 2026-10-03).

const skillsManifest = `{
  "app": "rpg",
  "roots": ["narrator"],
  "session": {"exposed": ["narrator"]},
  "agents": {"narrator": {"instructions": "narrate", "modules": {}, "skills": [{"name": "combat"}, {"name": "travel", "loaded": true}], "max_skills": 2}},
  "skills": {
    "combat": {"description": "Resolving fights", "prompt": "prompt:file:combat-rules", "tools": ["attack", "initiative"]},
    "travel": {"description": "Journeys", "prompt": "prompt:file:travel-rules", "tools": ["travel_roll"]}
  },
  "prompt_files": {"combat-rules": "Fight fair.", "travel-rules": "Walk on."}
}`

func TestManifestSkillsParse(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(skillsManifest))
	require.NoError(t, err)
	assert.Equal(t, domain.SkillDecl{Description: "Resolving fights", Prompt: "prompt:file:combat-rules", Tools: []string{"attack", "initiative"}}, m.Skills["combat"])
	def := m.Agents["narrator"]
	assert.Equal(t, []domain.AgentSkill{{Name: "combat"}, {Name: "travel", Loaded: true}}, def.Skills)
	assert.Equal(t, 2, def.MaxSkillsOrDefault())
	assert.Equal(t, domain.DefaultMaxSkills, domain.AgentDef{}.MaxSkillsOrDefault())
}

// A skill's prompt is a declared prompt: every session pins it (and the
// requirements list it) like an instructions reference.
func TestSkillPromptsArePinnedLikeAnyPrompt(t *testing.T) {
	m, err := domain.ParseManifest(json.RawMessage(skillsManifest))
	require.NoError(t, err)
	var keys []string
	for _, d := range m.PromptDecls() {
		keys = append(keys, d.Key())
	}
	assert.Equal(t, []string{"file:combat-rules", "file:travel-rules"}, keys)
	assert.Equal(t, []string{"combat-rules", "travel-rules"}, m.SkillPromptIDs())
	req := catalog.RequirementsOf(nil, m, domain.AppSettings{}, nil, nil)
	var ids []string
	for _, p := range req.Prompts {
		ids = append(ids, p.ID)
	}
	assert.Equal(t, []string{"combat-rules", "travel-rules"}, ids)
}

func TestManifestSkillsRefuseMistakes(t *testing.T) {
	codes := detailCodes(t, func() error {
		_, err := domain.ParseManifest(json.RawMessage(`{
		  "app": "rpg", "roots": ["n"], "session": {"exposed": ["n"]},
		  "agents": {"n": {"modules": {}, "skills": [{"name": "combat"}, {"name": "combat"}, {"name": "ghost"}], "max_skills": -1}},
		  "skills": {
		    "combat": {"description": "", "prompt": "Fight fair.", "tools": ["spawn", "x", "x"]},
		    "Bad Name": {"description": "d", "prompt": "prompt:file:x"}
		  }
		}`))
		return err
	}())
	assert.Equal(t, "required", codes["skills.combat.description"])
	assert.Equal(t, "format", codes["skills.combat.prompt"], "a literal is not a declared prompt")
	assert.Equal(t, "format", codes["skills.Bad Name"])
	assert.Equal(t, "duplicate", codes["agents.n.skills[1]"])
	assert.Equal(t, "unknown_skill", codes["agents.n.skills[2]"])
	assert.Equal(t, "range", codes["agents.n.max_skills"])
	assert.Contains(t, []string{"reserved", "duplicate"}, codes["skills.combat.tools"])
}

func TestSkillToolNamesAreReserved(t *testing.T) {
	for _, n := range []string{"skill_list", "skill_load", "skill_unload", "doc_search", "doc_read"} {
		assert.True(t, domain.ReservedToolName(n), n)
		assert.Contains(t, domain.ReservedToolNames(), n)
	}
}

func TestSkillsStateRoundTrips(t *testing.T) {
	_, ok := domain.SkillsOf(json.RawMessage(`{"n":1}`))
	assert.False(t, ok)
	st := domain.WithSkills(json.RawMessage(`{"n":1}`), &domain.SkillsState{Loaded: []string{"travel", "combat"}})
	assert.JSONEq(t, `{"n":1,"arbor":{"skills":{"loaded":["travel","combat"]}}}`, string(st))
	got, ok := domain.SkillsOf(st)
	require.True(t, ok)
	assert.Equal(t, []string{"travel", "combat"}, got.Loaded)
	assert.JSONEq(t, `{"n":1,"arbor":{"skills":{"loaded":[]}}}`, string(domain.WithSkills(st, &domain.SkillsState{})))
}

func TestManifestDocFilesAreBounded(t *testing.T) {
	codes := detailCodes(t, func() error {
		_, err := domain.ParseManifest(json.RawMessage(`{
		  "app": "rpg", "roots": ["n"], "session": {"exposed": ["n"]},
		  "agents": {"n": {"modules": {"docs": {"search": true, "paths": ["rules/**"]}}}},
		  "doc_files": {"docs/a.md": "` + strings.Repeat("x", domain.MaxDocFilesBytes) + `", "notes/b.md": "x", "docs/c.pdf": "x"}
		}`))
		return err
	}())
	assert.Equal(t, "range.size", codes["doc_files"])
	assert.Equal(t, "format", codes["doc_files.notes/b.md"])
	assert.Equal(t, "format", codes["doc_files.docs/c.pdf"])
	assert.Equal(t, "format", codes["agents.n.modules.docs.paths"])
}
