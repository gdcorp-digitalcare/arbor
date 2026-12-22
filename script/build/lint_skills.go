package build

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/textindex"
)

// Lint rules for skills and reference files (model.md §6 "Skills",
// "Reference files and search").

func skillRules() []LintRule {
	return []LintRule{
		{
			Name: "skills/unknown-tool", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A skill names a tool the bundle does not define: neither one the skill carries (`skill(name, { tools })`) " +
				"nor a tool of an agent that lists the skill. A loaded skill would offer nothing under that name. Skills " +
				"carry script tools; a registry tool is selected with `.tools()` instead.",
			check: lintSkillUnknownTool,
		},
		{
			Name: "skills/missing-prompt", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A skill whose prompt is a shipped file (`fromPrompt('<id>')`) with no `prompts/<id>.md` in the app. " +
				"A skill's prompt is its rules: a session pins it at creation, and without the file there is nothing to " +
				"pin (`prompts/missing-file` for a skill's prompt).",
			check: lintSkillMissingPrompt,
		},
		{
			Name: "skills/unused", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A skill the bundle declares (`bundle({ skills })`) that no agent lists with `.skills([...])`. Nobody " +
				"can load it, but every session still pins its prompt.",
			check: lintSkillUnused,
		},
		{
			Name: "skills/tool-in-base", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A skill's tool that the agent listing the skill also has as a base tool (`.tool()`, `.use()`). The base " +
				"tool is offered on every call, so loading the skill adds nothing for it and unloading does not remove " +
				"it; keep the tool in one place.",
			check: lintSkillToolInBase,
		},
		{
			Name: "docs/too-large", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "The reference files under `docs/` (`.md`, `.txt`) are more than 2 MB in all (domain.MaxDocFilesBytes). " +
				"They ship in the manifest with every release and are indexed in memory per release; split the reference " +
				"or ship less of it. The manifest would be refused at publish (`doc_files` `range.size`).",
			check: lintDocsTooLarge,
		},
		{
			Name: "docs/no-files", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "An agent opts into reference search (`.docs({ search: true })`) but the app ships no files under " +
				"`docs/` (or none its `paths` match). `search` would find nothing there (with no files at all the runtime does " +
				"not offer the reference files as a source).",
			check: lintDocsNoFiles,
		},
	}
}

// locateSkill finds skill('name' in the sources.
func (f *lintFacts) locateSkill(name string) finding {
	if x, ok := f.locateFirst(regexp.MustCompile(`\bskill\s*\(\s*['"`+"`"+`]`+regexp.QuoteMeta(name)+`['"`+"`"+`]`), false); ok {
		return x
	}
	return f.atEntry()
}

// agentTools is the tool names an agent's modules give (DescribeAgents).
func (f *lintFacts) agentTools(agent string) map[string]bool {
	out := map[string]bool{}
	for _, m := range f.agents[agent] {
		for _, t := range m.Tools {
			out[t.Name] = true
		}
	}
	return out
}

// listers is the agents that list skill, sorted.
func (f *lintFacts) listers(skill string) []string {
	var out []string
	for _, n := range sortedKeys(f.manifest.Agents) {
		for _, s := range f.manifest.Agents[n].Skills {
			if s.Name == skill {
				out = append(out, n)
			}
		}
	}
	return out
}

func lintSkillUnknownTool(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Skills) {
		carried := map[string]bool{}
		for _, t := range f.skills[name] {
			carried[t.Name] = true
		}
		for _, tool := range f.manifest.Skills[name].Tools {
			if carried[tool] {
				continue
			}
			known := false
			for _, a := range f.listers(name) {
				known = known || f.agentTools(a)[tool]
			}
			if known {
				continue
			}
			x := f.locateSkill(name)
			x.Message = fmt.Sprintf("skill %q names tool %q, which the bundle does not define: put the tool definition in skill(%q, { tools: [...] })", name, tool, name)
			out = append(out, x)
		}
	}
	return out
}

func lintSkillMissingPrompt(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Skills) {
		d, ok := f.manifest.Skills[name].PromptDecl()
		if !ok || d.Source != domain.PromptFromFile {
			continue
		}
		if _, shipped := f.manifest.PromptFiles[d.ID]; shipped {
			continue
		}
		x := f.locatePrompt(d, "")
		if x.Line == 0 {
			x = f.locateSkill(name)
		}
		x.Message = fmt.Sprintf("%s/%s.md is missing: add the file with skill %q's rules (it reads prompt %s)", PromptsDir, d.ID, name, d.Key())
		out = append(out, x)
	}
	return out
}

func lintSkillUnused(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Skills) {
		if len(f.listers(name)) > 0 {
			continue
		}
		x := f.locateSkill(name)
		x.Message = fmt.Sprintf("skill %q is declared but no agent lists it, so nobody can load it; list it in an agent's .skills([...]) or drop it", name)
		out = append(out, x)
	}
	return out
}

func lintSkillToolInBase(f *lintFacts) []finding {
	var out []finding
	for _, agent := range sortedKeys(f.manifest.Agents) {
		base := f.agentTools(agent)
		for _, s := range f.manifest.Agents[agent].Skills {
			for _, tool := range f.manifest.Skills[s.Name].Tools {
				if !base[tool] {
					continue
				}
				x := f.locateSkill(s.Name)
				x.Message = fmt.Sprintf("tool %q of skill %q is also a base tool of agent %q, so it is offered whether the skill is loaded or not; remove it from the agent's .tool() list or from the skill", tool, s.Name, agent)
				out = append(out, x)
			}
		}
	}
	return out
}

func lintDocsTooLarge(f *lintFacts) []finding {
	total := 0
	type file struct {
		path string
		size int
	}
	var files []file
	for p, text := range f.manifest.DocFiles {
		total += len(text)
		files = append(files, file{p, len(text)})
	}
	if total <= domain.MaxDocFilesBytes {
		return nil
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].size != files[j].size {
			return files[i].size > files[j].size
		}
		return files[i].path < files[j].path
	})
	var biggest []string
	for _, x := range files[:min(3, len(files))] {
		biggest = append(biggest, fmt.Sprintf("%s (%d bytes)", x.path, x.size))
	}
	return []finding{{File: domain.DocsDir, Message: fmt.Sprintf("the reference files under %s/ are %d bytes, over the %d allowed; shrink or remove the largest (%s)",
		domain.DocsDir, total, domain.MaxDocFilesBytes, strings.Join(biggest, ", "))}}
}

func lintDocsNoFiles(f *lintFacts) []finding {
	var out []finding
	for _, agent := range sortedKeys(f.manifest.Agents) {
		cfg, ok, err := domain.ModuleConfig[domain.DocsConfig](f.manifest.Agents[agent].Modules, domain.ModuleDocs)
		if err != nil || !ok || !cfg.Search {
			continue
		}
		lib := textindex.Library{Paths: cfg.Paths}
		matched := false
		for p := range f.manifest.DocFiles {
			matched = matched || lib.Allows(p)
		}
		if matched {
			continue
		}
		x, found := f.locateFirst(regexp.MustCompile(`\.docs\s*\(`), false)
		if !found {
			x = f.locateAgent(agent)
		}
		if len(f.manifest.DocFiles) == 0 {
			x.Message = fmt.Sprintf("agent %q searches the reference files, but the app ships none; add files under %s/ or turn search off (.docs({ search: false }))", agent, domain.DocsDir)
		} else {
			x.Message = fmt.Sprintf("agent %q searches the reference files matching %s, and none does; add a matching file under %s/ or change the paths", agent, strings.Join(cfg.Paths, ", "), domain.DocsDir)
		}
		out = append(out, x)
	}
	return out
}
