package build

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Memory rules (docs/2026-10-04-design-resource.md §3): the memory module's
// declaration, uses.memory, as far as the build can check it without the
// node: a note across the partition needs a partition; ctx.memory needs the
// module declared. (The SDK refuses a group listing a definition the bundle
// lacks at bundle(); the node's module checks the rest when the bundle is
// published.)

func memoryRules() []LintRule {
	return []LintRule{
		{
			Name: "memory/partition-undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "`uses.memory` declares a note `across: 'partition'` (or allows a `partition/...` scope) in a bundle " +
				"that declares no `partition`. There is no partition to share it across: every write would be " +
				"refused at run time (`req.invalid.partition`). Declare `bundle({ inputs: { <k>: 'string' }, " +
				"session: { partition: { by: '<k>' } } })`, or share the note across the session or the app.",
			check: lintMemoryPartitionUndeclared,
		},
		{
			Name: "memory/undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "Source calls `ctx.memory.<op>(…)` and the bundle's `uses` does not declare the memory module. " +
				"The call would be refused at run time (`req.invalid.module`). Declare `bundle({ uses: { memory: {} } })`.",
			check: lintMemoryUndeclared,
		},
	}
}

// memoryDecl is the part of uses.memory the rules read.
type memoryDecl struct {
	Notes map[string]struct {
		Across string `json:"across"`
	} `json:"notes"`
	Scopes []string `json:"scopes"`
}

func (f *lintFacts) memoryDecl() (memoryDecl, bool) {
	raw, ok := f.manifest.Uses["memory"]
	if !ok {
		return memoryDecl{}, false
	}
	var d memoryDecl
	_ = json.Unmarshal(raw, &d)
	return d, true
}

func lintMemoryPartitionUndeclared(f *lintFacts) []finding {
	d, ok := f.memoryDecl()
	if !ok || f.manifest.PartitionInput() != "" {
		return nil
	}
	var out []finding
	for _, key := range sortedKeys(d.Notes) {
		if d.Notes[key].Across != "partition" {
			continue
		}
		x := f.locateKey(key, "")
		x.Message = fmt.Sprintf("uses.memory shares note %q across the partition, but the bundle declares no partition; declare one (bundle({ inputs: { <k>: 'string' }, session: { partition: { by: '<k>' } } })) or share the note across the session or the app", key)
		out = append(out, x)
	}
	for _, s := range d.Scopes {
		if !strings.HasPrefix(s, "partition/") {
			continue
		}
		x, ok := f.locateFirst(regexp.MustCompile(`['"`+"`"+`]`+regexp.QuoteMeta(s)+`['"`+"`"+`]`), false)
		if !ok {
			x = finding{File: f.entry, Line: 1, Col: 1}
		}
		x.Message = fmt.Sprintf("uses.memory.scopes allows %q, but the bundle declares no partition; declare one (bundle({ inputs: { <k>: 'string' }, session: { partition: { by: '<k>' } } })) or remove the scope", s)
		out = append(out, x)
	}
	return out
}

// memoryCallRE is ctx.memory.<op>( (any receiver).
var memoryCallRE = regexp.MustCompile(`\.memory\.(read|text|write|list|delete)\(`)

func lintMemoryUndeclared(f *lintFacts) []finding {
	if _, ok := f.manifest.Uses["memory"]; ok {
		return nil
	}
	for _, file := range f.files {
		s := f.sources[file]
		if m := memoryCallRE.FindStringIndex(s.code); m != nil {
			line, col := position(s.raw, m[0])
			return []finding{{File: file, Line: line, Col: col,
				Message: "ctx.memory is the memory module's, and the bundle does not declare it; add bundle({ uses: { memory: {} } })"}}
		}
	}
	return nil
}
