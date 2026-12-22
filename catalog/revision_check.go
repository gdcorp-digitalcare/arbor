package catalog

import (
	"fmt"

	"github.com/loaapp/arbor/domain"
)

// RevisionCheck is what publishing a revision of a release with a settings
// record finds (model.md §6 "Builds, releases, revisions", "Publish-time
// validation"): Blocking is what the release needs that the settings do not
// give — a session would break on it — and Warnings is what an operator
// should look at but may deliberately keep. Missing is breakage, unused is
// hygiene: only Blocking refuses a publish.
type RevisionCheck struct {
	// Blocking, one detail per item: a var with no default settings do
	// not set (vars.<k> "required") or a var set to a value its spec
	// refuses (vars.<k>, the spec's code), a module the release imports or
	// uses that the node lacks or the environment refuses
	// (capability.<m> "absent" or "refused"), a prompt a session could not pin (prompt.<id>
	// "not_found": an override that does not resolve, a store prompt the
	// store lacks), and an outbound endpoint with no URL or without the
	// credential its auth needs (http.<name>.url, http.<name>.credential
	// "required").
	Blocking []domain.Detail `json:"blocking"`
	// Warnings: an audience or role the release declares that settings do
	// not admit ("not_admitted": a policy the operator may choose), a model
	// role whose agents run on no mapped role ("unmapped"), and every unused
	// setting (code "unused"): a var no declaration reads, a prompt
	// override no declaration takes, a model role the release does not
	// declare, a role mapped that the release does not declare, an agent
	// tuning naming an agent the release lacks, settings for an endpoint
	// the release does not declare
	// (http.<name>); and an endpoint URL on a private or loopback address
	// (http.<name>.url "private_host").
	Warnings []domain.Detail `json:"warnings"`
}

// CodeUnused is the detail code of an unused setting in a RevisionCheck's
// warnings.
const CodeUnused = "unused"

// CheckRevision is the publish-time validation of (m, s): RequirementsOf
// and CrashRiskDetails for what is missing, and the settings walked against
// m's declarations for what is unused. prompts is the app's stored prompts
// (ListPrompts), caps the node's capabilities (RequirementsOf).
func CheckRevision(w *domain.SettingsWalk, m domain.Manifest, s domain.AppSettings, prompts []PromptSummary, caps []string) RevisionCheck {
	reqs := RequirementsOf(w, m, s, prompts, caps)
	out := RevisionCheck{Blocking: []domain.Detail{}, Warnings: []domain.Detail{}}

	// missing: what a session cannot run without
	missing := map[string]bool{}
	for _, d := range CrashRiskDetails(m, s) {
		out.Blocking = append(out.Blocking, d)
		missing[d.Field] = true
	}
	for _, k := range sortedKeys(m.Vars) {
		v, ok := s.Vars[k]
		if !ok || missing["var."+k] {
			continue
		}
		if ok, code, msg := m.Vars[k].Check(v); !ok {
			out.Blocking = append(out.Blocking, domain.FieldDetail("var."+k, code, fmt.Sprintf("var %q: %s", k, msg)))
		}
	}
	for _, p := range reqs.Prompts {
		if !p.Satisfied {
			out.Blocking = append(out.Blocking, PromptMissingDetail(p))
		}
	}
	out.Blocking = append(out.Blocking, CapabilityDetails(reqs.Capabilities)...)
	// the bundle's own defaults and endpoint URLs name only the variables the node lists
	out.Blocking = append(out.Blocking, w.ManifestEnvRefDetails(m)...)

	// not admitted: the operator's policy, shown
	for _, r := range reqs.Roles {
		if !r.Admitted {
			out.Warnings = append(out.Warnings, domain.FieldDetail("role."+r.Role, "not_admitted", fmt.Sprintf("role %q admits no audience or attribute; nobody could join as it", r.Role)))
		}
	}

	// unused: hygiene, never a block
	for _, k := range sortedKeys(s.Vars) {
		if _, ok := m.Vars[k]; !ok {
			out.Warnings = append(out.Warnings, domain.FieldDetail("var."+k, CodeUnused, fmt.Sprintf("var %q is set but the release declares no such var", k)))
		}
	}
	out.Warnings = append(out.Warnings, httpWarnings(m, s)...)
	out.Warnings = append(out.Warnings, scheduleWarnings(m, s, reqs.Schedules)...)
	out.Warnings = append(out.Warnings, codingWarnings(reqs.Coding)...)
	for _, r := range reqs.Models {
		if d := UnmappedRoleWarning(r); d != nil {
			out.Warnings = append(out.Warnings, *d)
		}
	}
	for _, role := range sortedKeys(s.Models) {
		if _, ok := m.Models[role]; !ok {
			out.Warnings = append(out.Warnings, domain.FieldDetail("model."+role, CodeUnused, fmt.Sprintf("model role %q is mapped but the release declares no such role", role)))
		}
	}
	applied := map[string]bool{}
	for _, p := range reqs.Prompts {
		if p.Override != "" {
			applied[p.ID] = true
		}
	}
	for _, id := range sortedKeys(s.Prompts) {
		if !applied[id] {
			out.Warnings = append(out.Warnings, domain.FieldDetail("prompt."+id, CodeUnused, fmt.Sprintf("prompt %q: the release declares no prompt by that id it could apply to", id)))
		}
	}
	roles := m.ParticipantRoles()
	for _, r := range sortedKeys(s.Roles) {
		if _, ok := roles[r]; !ok {
			out.Warnings = append(out.Warnings, domain.FieldDetail("role."+r, CodeUnused, fmt.Sprintf("role %q is mapped but the release declares no such role", r)))
		}
	}
	for _, name := range sortedKeys(s.Actors) {
		if _, ok := m.Agents[name]; !ok {
			out.Warnings = append(out.Warnings, domain.FieldDetail("actor."+name, CodeUnused, fmt.Sprintf("actor %q is not defined by the release", name)))
		}
	}
	return out
}

// Err is the refusal of a publish the check blocks: CodeInvalidSettings
// with one detail per missing item, nil when nothing blocks.
func (c RevisionCheck) Err() error {
	if len(c.Blocking) == 0 {
		return nil
	}
	return domain.New(domain.CodeInvalidSettings, "the app settings do not satisfy what the release needs; fix them, then publish the revision").
		WithDetails(c.Blocking...).WithRetryable(false)
}
