package domain

import (
	"bytes"
	"fmt"
	"sort"
)

// Mock tools (docs/2026-10-21-design-eval.md §5.6): a tool declared with an output
// schema and no handler. Like a client tool it is answered by someone
// else; here by the model in JSON mode, against the schema. Whether a node
// runs one is the environment's decision: settings tools.mock, generate on
// a dev node, refuse (the default) in production, where a revision or a
// session that declares one is refused as a missing capability is
// (MockToolDetails).

// ToolSettings is how the environment treats the bundle's tools
// (settings.tools).
type ToolSettings struct {
	// Mock is what becomes of a mock tool: ToolsMockGenerate answers its
	// calls with the model; ToolsMockRefuse (the default) refuses a
	// revision or a session that declares one.
	Mock string `json:"mock,omitempty" arbor:""`
}

// The mock-tool policies (ToolSettings.Mock).
const (
	ToolsMockGenerate = "generate"
	ToolsMockRefuse   = "refuse"
)

// MockOrDefault is the mock-tool policy; a nil or empty setting is
// ToolsMockRefuse.
func (s *ToolSettings) MockOrDefault() string {
	if s == nil || s.Mock == "" {
		return ToolsMockRefuse
	}
	return s.Mock
}

func (s ToolSettings) details(field string) []Detail {
	switch s.Mock {
	case "", ToolsMockGenerate, ToolsMockRefuse:
		return nil
	}
	return []Detail{FieldDetail(field+".mock", "enum", fmt.Sprintf("mock is %q or %q, not %q", ToolsMockGenerate, ToolsMockRefuse, s.Mock))}
}

// MockTool is one mock tool a manifest declares: the definition that
// offers it and its name.
type MockTool struct {
	Agent string
	Tool  string
}

// MockTools is every mock tool the manifest declares (AgentDef.MockTools),
// by definition name, then tool name.
func (m Manifest) MockTools() []MockTool {
	var out []MockTool
	for _, name := range sortedKeys(m.Agents) {
		tools := append([]string(nil), m.Agents[name].MockTools...)
		sort.Strings(tools)
		for _, t := range tools {
			out = append(out, MockTool{Agent: name, Tool: t})
		}
	}
	return out
}

// MockToolDetails is the refusal of the manifest's mock tools under the
// environment's settings: one detail per mock tool on tools.mock (code
// "refused") unless tools.mock is generate.
func MockToolDetails(m Manifest, s AppSettings) []Detail {
	if s.ToolPolicy.MockOrDefault() == ToolsMockGenerate {
		return nil
	}
	var out []Detail
	for _, t := range m.MockTools() {
		out = append(out, FieldDetail("app.tools.mock", "refused", fmt.Sprintf(
			"agent %s's tool %s is a mock (an output schema and no handler) and the environment's tools.mock is %s: write its handler, or set tools.mock to %s where the model may answer it",
			t.Agent, t.Tool, s.ToolPolicy.MockOrDefault(), ToolsMockGenerate)))
	}
	return out
}

// toolOutputDetails checks a definition's output schemas and mock tools as
// far as domain can: each schema is a JSON object (the build checks it
// against the node's subset), and each mock tool declares one, since it is
// what the model answers against.
func toolOutputDetails(field string, def AgentDef) []Detail {
	var out []Detail
	for _, name := range sortedKeys(def.ToolOutput) {
		if raw := bytes.TrimSpace(def.ToolOutput[name]); len(raw) == 0 || raw[0] != '{' {
			out = append(out, FieldDetail(field+".tool_output."+name, "format.schema", fmt.Sprintf("tool %s's output schema is a JSON Schema object", name)))
		}
	}
	for i, t := range def.MockTools {
		if _, ok := def.ToolOutput[t]; !ok {
			out = append(out, FieldDetail(fmt.Sprintf("%s.mock_tools[%d]", field, i), "required", fmt.Sprintf("mock tool %s declares no output schema (tool_output.%s): it is what the model answers against", t, t)))
		}
	}
	return out
}
