package build

import (
	"fmt"
	"regexp"

	"github.com/loaapp/arbor/jsonschema"
)

// Lint rules for a tool's output schema (docs/2026-10-21-design-eval.md §5.6).

func toolRules() []LintRule {
	return []LintRule{
		{
			Name: "tools/bad-output", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A tool whose `output` schema is not of the supported JSON Schema subset (type, properties, required, " +
				"additionalProperties, items, enum, const, minimum, maximum, minLength, maxLength, pattern, minItems, " +
				"maxItems; annotations such as title and description are ignored). The node validates every result " +
				"against it; a keyword outside the subset is refused rather than silently not enforced.",
			check: lintToolBadOutput,
		},
		{
			Name: "agents/bad-reply", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "An agent whose typed reply (`.reply(schema)`) has a schema outside the supported JSON Schema subset " +
				"(the same subset as a tool's `output`). The loop and the host hold every final reply to it; a keyword " +
				"outside the subset is refused rather than silently not enforced.",
			check: lintBadReply,
		},
	}
}

func lintBadReply(f *lintFacts) []finding {
	if f.manifest == nil {
		return nil
	}
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		r := f.manifest.Agents[name].Reply
		if r == nil {
			continue
		}
		if err := jsonschema.Check(r.Schema); err != nil {
			x, ok := f.locateFirst(regexp.MustCompile(`\.reply\s*(?:<[^>]*>)?\s*\(`), false)
			if !ok {
				x = f.locateAgent(name)
			}
			x.Message = fmt.Sprintf("agent %q has a reply schema Arbor cannot enforce (%v); change the schema to use only the supported keywords", name, err)
			out = append(out, x)
		}
	}
	return out
}

func lintToolBadOutput(f *lintFacts) []finding {
	if f.manifest == nil {
		return nil
	}
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		outputs := f.manifest.Agents[name].ToolOutput
		for _, tool := range sortedKeys(outputs) {
			if err := jsonschema.Check(outputs[tool]); err != nil {
				x := f.locateToolName(tool, false, name)
				x.Message = fmt.Sprintf("tool %q on agent %q has an output schema Arbor cannot enforce (%v); change the schema to use only the supported keywords", tool, name, err)
				out = append(out, x)
			}
		}
	}
	return out
}
