package build

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// Resource module rules (docs/2026-10-04-design-resource.md §2): what a bundle's code
// reaches with ctx.use must be declared in bundle({ uses }), and what a role
// is granted should be an action of a module the bundle declares. Whether
// the node has the module, and accepts the declaration, is the publish's
// check (the build cannot know the node a bundle runs on).

func moduleRules() []LintRule {
	return append(connectionRules(), []LintRule{
		{
			Name: "modules/undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "Source calls `.use('<module>')` with a string literal and the bundle's `uses` does not declare " +
				"that module. The call would be refused at run time: a session reaches only the modules its app " +
				"declares (docs/2026-10-04-design-resource.md §2). A regex over the source: a name built at run time is not seen.",
			check: lintModuleUndeclared,
		},
		{
			Name: "modules/unknown-action", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A role's `may` names an action (or a `<module>.*` wildcard) of a module the bundle's `uses` does " +
				"not declare, or of the operator's module (evals: always on, never declared, its actions held only " +
				"by operators and the service audience). The grant does nothing: no route or method of that module " +
				"is reachable from this app's participants. Whether the action exists on a declared module is the node's to say.",
			check: lintModuleUnknownAction,
		},
	}...)
}

// operatorModule reports whether a module is the operator's rather than an
// app's (domain.ModuleNeedsOperator): compiled into every node, always on,
// never declared (the node refuses uses.<name>), with no participant, so a
// role's grant of its actions does nothing. The build cannot ask a node,
// but Arbor's own operator module is in every node: evals (module/quality).
// TestOperatorModuleIsTheModulesWhoseRoutesAreTheOperators holds this to
// the modules themselves.
func operatorModule(name string) bool { return name == "quality" }

// useCallRE is ctx.use('<module>') (any receiver) with a literal name.
var useCallRE = regexp.MustCompile(`\.use\(\s*['"` + "`" + `]([a-z][a-z0-9_]{0,31})['"` + "`" + `]\s*\)`)

func lintModuleUndeclared(f *lintFacts) []finding {
	var out []finding
	seen := map[string]bool{}
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range useCallRE.FindAllStringSubmatchIndex(s.code, -1) {
			name := s.code[m[2]:m[3]]
			if _, ok := f.manifest.Uses[name]; ok || seen[name] {
				continue
			}
			seen[name] = true
			line, col := position(s.raw, m[0])
			declared := "none"
			if len(f.manifest.Uses) > 0 {
				declared = strings.Join(f.manifest.UsedModules(), ", ")
			}
			out = append(out, finding{File: file, Line: line, Col: col,
				Message: fmt.Sprintf("ctx.use(%q) names a module the bundle does not declare (declared: %s); add it to bundle({ uses: { %s: … } })", name, declared, name)})
		}
	}
	return out
}

func lintModuleUnknownAction(f *lintFacts) []finding {
	var out []finding
	roles := make([]string, 0, len(f.manifest.Session.Roles))
	for r := range f.manifest.Session.Roles {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	for _, role := range roles {
		for _, g := range f.manifest.Session.Roles[role].May {
			mod, _, _ := strings.Cut(g, ".")
			_, declared := f.manifest.Uses[mod]
			operator := operatorModule(mod)
			if (declared && !operator) || domain.IsKernelGrant(g) {
				continue // a declared module's, or the kernel's own (ledger.read)
			}
			x, ok := f.locateFirst(regexp.MustCompile(`['"`+"`"+`]`+regexp.QuoteMeta(g)+`['"`+"`"+`]`), false)
			if !ok {
				x = f.locateKey(role, "")
			}
			if operator {
				x.Message = fmt.Sprintf("role %q may %q, but module %q is the operator's (always on, never declared, its actions held only by operators and the service audience), so the grant does nothing; remove the grant", role, g, mod)
			} else {
				x.Message = fmt.Sprintf("role %q may %q, but the bundle does not declare module %q in uses, so the grant reaches nothing; declare the module (bundle({ uses: { %s: {} } })) or remove the grant", role, g, mod, mod)
			}
			out = append(out, x)
		}
	}
	return out
}

// A connection's name in code (docs/2026-11-10-design-connections.md §6): the first
// argument of ctx.needConnection and of ctx.connections.status. An endpoint's
// auth: { connection } is part of the manifest, not of a receive's code, and
// domain.ParseManifest already refuses an undeclared name there.
var connectionCallRE = regexp.MustCompile(`(\bneedConnection|\bconnections\s*\??\.\s*status)\s*\(\s*(['"` + "`" + `])`)

func connectionRules() []LintRule {
	return []LintRule{{
		Name: "connections/undeclared", Severity: SeverityError, Stage: LintStageManifest,
		Doc: "Source calls `ctx.needConnection('<name>')` or `ctx.connections.status('<name>')` with a string literal " +
			"and the bundle's `uses.connections` does not declare that name. The node would refuse the call at run time " +
			"(`not_found.connection`). A regex over the source (comments and strings ignored): a name that is not a " +
			"literal is not seen and stays the call-time check's.",
		check: lintConnectionUndeclared,
	}}
}

func lintConnectionUndeclared(f *lintFacts) []finding {
	decls, _ := f.manifest.Connections()
	declared := make([]string, 0, len(decls))
	for n := range decls {
		declared = append(declared, n)
	}
	sort.Strings(declared)
	list := "none"
	if len(declared) > 0 {
		list = strings.Join(declared, ", ")
	}
	var out []finding
	for _, file := range f.files {
		s := f.sources[file]
		// The call is found in the skeleton (no comments, no string contents), the name read from the code.
		for _, m := range connectionCallRE.FindAllStringSubmatchIndex(s.skeleton, -1) {
			start := m[1]
			quote := s.code[m[4]:m[5]]
			end := strings.Index(s.code[start:], quote)
			if end < 0 {
				continue
			}
			name := s.code[start : start+end]
			if quote == "`" && strings.Contains(name, "${") {
				continue // not a literal
			}
			if _, ok := decls[name]; ok {
				continue
			}
			call := s.skeleton[m[2]:m[3]]
			line, col := position(s.raw, m[0])
			out = append(out, finding{File: file, Line: line, Col: col,
				Message: fmt.Sprintf("%s(%q) names a connection the bundle does not declare (declared: %s); add it to bundle({ uses: { connections: { %s: … } } }) or name a declared one", strings.Join(strings.Fields(call), ""), name, list, name)})
		}
	}
	return out
}
