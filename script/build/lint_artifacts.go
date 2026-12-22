package build

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/loaapp/arbor/jsonschema"
)

// Artifact rules (docs/2026-10-04-design-resource.md §4): the artifacts module's
// declaration, uses.artifacts.kinds, as far as the build can check it
// without the node, and what the bundle's definitions list of it
// (`.artifacts([...])`). The node's module checks the declaration again
// when the bundle is published.

func artifactRules() []LintRule {
	return []LintRule{
		{
			Name: "artifacts/unknown-kind", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A definition lists an artifact kind (`.artifacts(['<kind>'])`) that `uses.artifacts.kinds` does not " +
				"declare (or the bundle does not declare the artifacts module at all). The agent would be offered a " +
				"kind no call can reach. Declare it: `bundle({ uses: { artifacts: { kinds: { <kind>: {} } } } })`.",
			check: lintArtifactsUnknownKind,
		},
		{
			Name: "artifacts/docs-undeclared", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A definition opts into reference search (`.docs({ search: true })`) in a bundle that does not declare " +
				"the artifacts module: search and read are its tools, so the agent would get neither. Declare it: " +
				"`bundle({ uses: { artifacts: {} } })` (no kinds needed for the reference files).",
			check: lintArtifactsDocsUndeclared,
		},
		{
			Name: "artifacts/unknown-agent", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "An artifact kind's `agents` lists a definition name the bundle does not have. The list is the " +
				"definitions whose agents see the kind (what a bundle group was); a name that is none of them reaches " +
				"nobody.",
			check: lintArtifactsUnknownAgent,
		},
		{
			Name: "artifacts/bad-schema", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A structured artifact kind whose `schema` is not of the supported JSON Schema subset (type, properties, " +
				"required, additionalProperties, items, enum, const, minimum, maximum, minLength, maxLength, pattern, " +
				"minItems, maxItems; annotations such as title and description are ignored). A keyword outside it is " +
				"refused rather than silently not enforced; the declaration would be refused at publish.",
			check: lintArtifactsBadSchema,
		},
		{
			Name: "artifacts/partition-undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "An artifact kind declared `across: 'partition'` in a bundle that declares no `partition`. There is " +
				"no partition to keep it in: every write would be refused at run time (`req.invalid.partition`). " +
				"Declare `bundle({ inputs: { <k>: 'string' }, session: { partition: { by: '<k>' } } })`, or keep the kind across the " +
				"session or the app.",
			check: lintArtifactsPartitionUndeclared,
		},
		{
			Name: "artifacts/hybrid-is-lexical", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "An artifact kind declared `search: 'hybrid'`. Hybrid search (embeddings with rank fusion) is stage ii; " +
				"until then the kind is searched lexically (BM25), as `search: 'lexical'` is.",
			check: lintArtifactsHybrid,
		},
	}
}

// artifactKindDecl is the part of a kind the rules read.
type artifactKindDecl struct {
	Schema json.RawMessage `json:"schema"`
	Across string          `json:"across"`
	Agents json.RawMessage `json:"agents"`
	Search string          `json:"search"`
}

// artifactKinds is uses.artifacts.kinds; ok is false when the bundle does
// not declare the module.
func (f *lintFacts) artifactKinds() (map[string]artifactKindDecl, bool) {
	raw, ok := f.manifest.Uses["artifacts"]
	if !ok {
		return nil, false
	}
	var d struct {
		Kinds map[string]artifactKindDecl `json:"kinds"`
	}
	_ = json.Unmarshal(raw, &d)
	if d.Kinds == nil {
		d.Kinds = map[string]artifactKindDecl{}
	}
	return d.Kinds, true
}

// locateKind finds the kind's declaration (`<kind>: {`), or the entry.
func (f *lintFacts) locateKind(kind string) finding {
	if x, ok := f.locateFirst(regexp.MustCompile(`\b`+regexp.QuoteMeta(kind)+`\s*:\s*\{`), false); ok {
		return x
	}
	return f.atEntry()
}

func lintArtifactsUnknownKind(f *lintFacts) []finding {
	kinds, _ := f.artifactKinds()
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		raw, ok := f.manifest.Agents[name].Modules["artifacts"]
		if !ok {
			continue
		}
		var cfg struct {
			Kinds []string `json:"kinds"`
		}
		_ = json.Unmarshal(raw, &cfg)
		for _, k := range cfg.Kinds {
			if _, ok := kinds[k]; ok {
				continue
			}
			x := f.locateAgent(name)
			x.Message = fmt.Sprintf("agent %q lists artifact kind %q, which uses.artifacts.kinds does not declare; declare it (bundle({ uses: { artifacts: { kinds: { %s: {} } } } })) or remove it from the agent's .artifacts([...])", name, k, k)
			out = append(out, x)
		}
	}
	return out
}

func lintArtifactsDocsUndeclared(f *lintFacts) []finding {
	if _, ok := f.artifactKinds(); ok {
		return nil
	}
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		raw, ok := f.manifest.Agents[name].Modules["docs"]
		if !ok {
			continue
		}
		var cfg struct {
			Search bool `json:"search"`
		}
		if json.Unmarshal(raw, &cfg) != nil || !cfg.Search {
			continue
		}
		x := f.locateAgent(name)
		x.Message = fmt.Sprintf("agent %q searches the reference files, but the bundle does not declare the artifacts module; add bundle({ uses: { artifacts: {} } })", name)
		out = append(out, x)
	}
	return out
}

func lintArtifactsUnknownAgent(f *lintFacts) []finding {
	kinds, _ := f.artifactKinds()
	var out []finding
	for _, kind := range sortedKeys(kinds) {
		var defs []string
		if json.Unmarshal(kinds[kind].Agents, &defs) != nil {
			continue // a word (self, subtree, all), or nothing
		}
		for _, d := range defs {
			if _, ok := f.manifest.Agents[d]; ok {
				continue
			}
			x := f.locateKind(kind)
			x.Message = fmt.Sprintf("artifact kind %q is seen by definition %q, which the bundle does not have; name one it has (%s) or remove it from the kind's agents", kind, d, strings.Join(sortedKeys(f.manifest.Agents), ", "))
			out = append(out, x)
		}
	}
	return out
}

func lintArtifactsBadSchema(f *lintFacts) []finding {
	kinds, _ := f.artifactKinds()
	var out []finding
	for _, kind := range sortedKeys(kinds) {
		s := kinds[kind].Schema
		if len(s) == 0 || string(s) == "null" {
			continue
		}
		if err := jsonschema.Check(s); err != nil {
			x := f.locateKind(kind)
			x.Message = fmt.Sprintf("artifact kind %q has a schema Arbor cannot enforce (%v); change the schema to use only the supported keywords", kind, err)
			out = append(out, x)
		}
	}
	return out
}

func lintArtifactsPartitionUndeclared(f *lintFacts) []finding {
	if f.manifest.PartitionInput() != "" {
		return nil
	}
	kinds, _ := f.artifactKinds()
	var out []finding
	for _, kind := range sortedKeys(kinds) {
		if kinds[kind].Across != "partition" {
			continue
		}
		x := f.locateKind(kind)
		x.Message = fmt.Sprintf("artifact kind %q is kept across the partition, but the bundle declares no partition; declare one (bundle({ inputs: { <k>: 'string' }, session: { partition: { by: '<k>' } } })) or keep the kind across the session or the app", kind)
		out = append(out, x)
	}
	return out
}

func lintArtifactsHybrid(f *lintFacts) []finding {
	kinds, _ := f.artifactKinds()
	var out []finding
	for _, kind := range sortedKeys(kinds) {
		if kinds[kind].Search != "hybrid" {
			continue
		}
		x := f.locateKind(kind)
		x.Message = fmt.Sprintf("artifact kind %q asks for hybrid search, which this node does not have yet: it is searched lexically; set search: 'lexical' to say so", kind)
		out = append(out, x)
	}
	return out
}
