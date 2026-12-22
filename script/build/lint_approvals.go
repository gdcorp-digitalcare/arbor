package build

import (
	"fmt"
	"regexp"
	"strings"
)

// Lint rules for approvals (model.md §7.3c "Who answers an approval").

func approvalRules() []LintRule {
	return []LintRule{
		{
			Name: "approvals/undeclared-role", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "An approval addressed to a role (`needsApproval: { to: { role: '<name>' } }` on a tool, or " +
				"`ctx.needsApproval(reason, { to: { role: '<name>' } })` from a handler) that the bundle does not " +
				"declare (an app with no `session: { roles }` has the one implicit role, `user`, and the roles an actor's " +
				"`.participants` takes are declared there). Nobody can hold that role, so the call waits until it times out. The handler's " +
				"form is found in the source when the role is written literally; a role built from variables is not seen.",
			check: lintApprovalUndeclaredRole,
		},
	}
}

var (
	needsApprovalCall = regexp.MustCompile(`\bneedsApproval\s*\(`)
	approvalToRole    = regexp.MustCompile(`\bto\s*:\s*\{\s*role\s*:\s*['"` + "`" + `]([^'"` + "`" + `]+)['"` + "`" + `]`)
)

func lintApprovalUndeclaredRole(f *lintFacts) []finding {
	if f.manifest == nil {
		return nil
	}
	roles := f.manifest.ParticipantRoles()
	declared := strings.Join(sortedKeys(roles), ", ")
	message := func(role, where string) string {
		return fmt.Sprintf("%s is addressed to role %q, which the bundle does not declare (declared: %s); declare it in bundle({ participants }) or name a declared role", where, role, declared)
	}
	var out []finding
	for _, name := range sortedKeys(f.agents) {
		for _, mod := range f.agents[name] {
			for _, t := range mod.Tools {
				if t.ApprovalRole == "" {
					continue
				}
				if _, ok := roles[t.ApprovalRole]; ok {
					continue
				}
				x := f.locateToolName(t.Name, false, name)
				x.Message = message(t.ApprovalRole, fmt.Sprintf("the approval of tool %q on agent %q", t.Name, name))
				out = append(out, x)
			}
		}
	}
	for _, file := range f.files {
		s := f.sources[file]
		for _, loc := range needsApprovalCall.FindAllStringIndex(s.skeleton, -1) {
			open := loc[1] - 1
			end := matchParen(s.skeleton, open)
			m := approvalToRole.FindStringSubmatchIndex(s.code[open:end])
			if m == nil {
				continue
			}
			role := s.code[open+m[2] : open+m[3]]
			if _, ok := roles[role]; ok {
				continue
			}
			line, col := position(s.raw, open+m[0])
			out = append(out, finding{File: file, Line: line, Col: col, Message: message(role, "ctx.needsApproval")})
		}
	}
	return out
}
