package coding_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module"
	"github.com/loaapp/arbor/module/coding"
)

// models is the agents' resolved model configs by definition name, as the
// session pins them (coding.Deps.Model).
type models map[string]domain.ModelConfig

func (ms models) of(_ context.Context, _ module.SessionRef, definition string) (domain.ModelConfig, bool, error) {
	c, ok := ms[definition]
	return c, ok, nil
}

func toolNames(m *coding.Module, a module.ActorScope) []string {
	var out []string
	for _, x := range m.For(a, nil).Tools() {
		out = append(out, x.Name)
	}
	sort.Strings(out)
	return out
}

// ws_patch, Codex's grammar, is offered by model family
// (docs/2026-11-09-design-coding-tools.md §2.10): an agent whose model speaks OpenAI's
// responses or chat API with a GPT (or o-series, or codex) model id gets it
// in place of ws_edit and ws_write; every other agent gets the replace
// tools. coding.tool.patch.enabled says otherwise for the environment, and
// actor.<name>.coding.tool.patch.enabled for one agent.
func TestThePatchToolIsOfferedByModelFamily(t *testing.T) {
	yes, no := true, false
	for name, tc := range map[string]struct {
		model   *domain.ModelConfig
		env     *bool
		actor   *bool
		patched bool
	}{
		"gpt on responses":      {model: &domain.ModelConfig{API: "responses", Model: "gpt-5.1-codex"}, patched: true},
		"gpt through a gateway": {model: &domain.ModelConfig{API: "chat", Model: "openai/gpt-4.1"}, patched: true},
		"o-series":              {model: &domain.ModelConfig{API: "responses", Model: "o4-mini"}, patched: true},
		"claude":                {model: &domain.ModelConfig{API: "anthropic", Model: "claude-sonnet-4-5"}},
		"an open model on chat": {model: &domain.ModelConfig{API: "chat", Model: "qwen3-30b"}},
		"gpt id, anthropic api": {model: &domain.ModelConfig{API: "anthropic", Model: "gpt-5"}},
		"no model known":        {},
		"the environment on":    {model: &domain.ModelConfig{API: "anthropic", Model: "claude-sonnet-4-5"}, env: &yes, patched: true},
		"the environment off":   {model: &domain.ModelConfig{API: "responses", Model: "gpt-5"}, env: &no},
		"the agent's own":       {model: &domain.ModelConfig{API: "responses", Model: "gpt-5"}, env: &no, actor: &yes, patched: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			set := &settings{}
			if tc.env != nil {
				set.s.Tool = &coding.Tools{Patch: &coding.ToolSwitch{Enabled: tc.env}}
			}
			if tc.actor != nil {
				set.actors = map[string]coding.Config{"fixer": {Tool: &coding.Tools{Patch: &coding.ToolSwitch{Enabled: tc.actor}}}}
			}
			ms := models{}
			if tc.model != nil {
				ms["fixer"] = *tc.model
			}
			m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Config: set, Model: ms.of, Actors: &actors{}})
			require.NoError(t, err)
			names := toolNames(m, agentScope())
			if tc.patched {
				assert.Contains(t, names, "ws_patch")
				assert.NotContains(t, names, "ws_edit")
				assert.NotContains(t, names, "ws_write")
			} else {
				assert.NotContains(t, names, "ws_patch")
				assert.Contains(t, names, "ws_edit")
				assert.Contains(t, names, "ws_write")
			}
		})
	}
}

func TestThePatchToolDescribesTheGrammar(t *testing.T) {
	f := newFixture(t)
	yes := true
	m, err := coding.New(coding.Deps{Store: f.store, Clock: f.clock, IDs: f.ids(), Actors: &actors{},
		Config: &settings{s: coding.Config{Tool: &coding.Tools{Patch: &coding.ToolSwitch{Enabled: &yes}}}}})
	require.NoError(t, err)
	tool := toolByName(t, m.For(agentScope(), nil).Tools(), "ws_patch")
	for _, s := range []string{"*** Begin Patch", "*** Add File: ", "*** Delete File: ", "*** Update File: ", "*** Move to: ", "@@", "*** End of File", "*** End Patch"} {
		assert.Contains(t, tool.Description, s)
	}
	// what each refusal means and what to call next, and the result's lines
	for _, s := range []string{"whole or not at all", "req.invalid.patch ", "req.invalid.patch_verification", "looks applied already", "conflict.exists",
		"conflict.stale_read", "ws_read", "R (moved)"} {
		assert.Contains(t, tool.Description, s)
	}
	var schema struct {
		Required []string `json:"required"`
	}
	require.NoError(t, json.Unmarshal(tool.Parameters, &schema))
	assert.Equal(t, []string{"patch"}, schema.Required)
}

// The SDK's workspace takes every operation the module has: a message of a
// kind it does not know is not an operation to it.
func TestTheSDKsWorkspaceKnowsEveryOperation(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "sdk", "src", "workspace.ts"))
	require.NoError(t, err)
	m := regexp.MustCompile(`workspaceOperations = \[([^\]]*)\]`).FindSubmatch(b)
	require.NotNil(t, m)
	var sdk []string
	for _, q := range regexp.MustCompile(`'([a-z]+)'`).FindAllSubmatch(m[1], -1) {
		sdk = append(sdk, string(q[1]))
	}
	assert.Equal(t, coding.Operations(), sdk)
}
