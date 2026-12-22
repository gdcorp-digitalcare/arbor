package build

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// Lint rules for client tools (model.md §7.3c).

func clientToolRules() []LintRule {
	return []LintRule{
		{
			Name: "clienttool/unknown-arg", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A client tool addressed per call (`to: { arg: '<name>' }`) whose `params` declares no property " +
				"of that name. The argument carries who answers the call (a participant id or display name); " +
				"the model is never shown it, so every call would fail with \"no participant named\".",
			check: lintClientToolUnknownArg,
		},
	}
}

func lintClientToolUnknownArg(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.agents) {
		for _, mod := range f.agents[name] {
			for _, t := range mod.Tools {
				if t.RunsOn != "client" || len(t.To) == 0 {
					continue
				}
				var to struct {
					Arg string `json:"arg"`
				}
				if json.Unmarshal(t.To, &to) != nil || to.Arg == "" || slices.Contains(t.Params, to.Arg) {
					continue
				}
				x := f.locateToolName(t.Name, false, name)
				declared := "none"
				if len(t.Params) > 0 {
					declared = strings.Join(t.Params, ", ")
				}
				x.Message = fmt.Sprintf("client tool %q on agent %q is addressed by its argument %q, which its params do not declare (declared: %s); add %q to the tool's params or address it by a declared one", t.Name, name, to.Arg, declared, to.Arg)
				out = append(out, x)
			}
		}
	}
	return out
}
