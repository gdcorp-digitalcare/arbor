package catalog

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/loaapp/arbor/domain"
)

// AppRequirements is what an app's latest bundle asks of its settings
// (docs/tasks.md "App Settings UI": "the bundle declares what it needs;
// settings should show what is missing"), computed against the current
// AppSettings record. It drives the settings editor's "Needs" panel: every
// entry that is not satisfied is something the operator must add before a
// session can use the feature it names.
type AppRequirements struct {
	Vars   []VarRequirement   `json:"vars"`
	Inputs []InputRequirement `json:"inputs"`
	Roles  []RoleRequirement  `json:"roles"`
	// Capabilities is every module the bundle imports or uses, against
	// the node and the environment's capabilities setting.
	Capabilities []CapabilityRequirement `json:"capabilities"`
	Prompts      []PromptRequirement     `json:"prompts"`
	Models       []ModelRoleRequirement  `json:"models"`
	// HTTP is the outbound endpoints the bundle declares (arbor:http).
	HTTP []HTTPRequirement `json:"http"`
	// Schedules is the schedules the bundle declares, armed or not.
	Schedules []ScheduleRequirement `json:"schedules"`
	// Coding is what a bundle that uses the coding module needs: a
	// repository or the local clone (nil when it does not use it).
	Coding *CodingRequirement `json:"coding,omitempty"`
	// Connections is the connections the bundle declares
	// (uses.connections); how each one's recipe stands is filled where the
	// recipes are read (WithRecipes).
	Connections []ConnectionRequirement `json:"connections"`
}

// VarRequirement is one var the bundle declares (Manifest.Vars). Required
// is "no default" (LabelSpec.VarRequired); Satisfied is true when settings
// supply a value that passes the spec's Check, or supply none and the
// bundle has a default. Source is where a session's value would come from:
// "settings", "default", or "" when nothing supplies it.
type VarRequirement struct {
	Name        string  `json:"name"`
	Type        string  `json:"type"`
	Required    bool    `json:"required"`
	Default     *string `json:"default,omitempty"`
	Description string  `json:"description,omitempty"`
	Source      string  `json:"source,omitempty"`
	Satisfied   bool    `json:"satisfied"`
}

// ModelRoleRequirement is one model role the bundle declares
// (Manifest.Models). Mapped is whether settings.models maps it; an
// unmapped role is never a block: its agents run on FallsBackTo — the
// first role down its default chain settings map, else "settings.model"
// (the app's model), else "node" (the node's base). Agents is the agents
// that name it.
type ModelRoleRequirement struct {
	Role        string   `json:"role"`
	Description string   `json:"description,omitempty"`
	Default     string   `json:"default,omitempty"`
	Mapped      bool     `json:"mapped"`
	FallsBackTo string   `json:"falls_back_to,omitempty"`
	Agents      []string `json:"agents"`
}

// InputRequirement is one input the bundle declares (Manifest.Inputs): a
// caller supplies it at session creation, so settings have nothing to
// satisfy; it is listed for the operator's visibility only.
type InputRequirement struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Required bool   `json:"required"`
}

// RoleRequirement is one participant role the bundle declares
// (Manifest.Participants, or the implicit "user" role); Admitted is
// whether the role map (RoleAdmits) gives it at least one audience or
// attribute — someone can actually hold it.
type RoleRequirement struct {
	Role      string                 `json:"role"`
	Max       int                    `json:"max"`
	Principal bool                   `json:"principal"`
	Join      domain.ParticipantJoin `json:"join"`
	Admitted  bool                   `json:"admitted"`
}

// PromptRequirement is one prompt the bundle declares, by source and id.
// Default is whether the bundle ships the text (a file declaration's
// prompts/<id>.md); Override is the configuration's prompt.{id} value for
// the id as a pin records it, when one applies (ChoosePrompt: the pointer,
// or "text" for an inline text). Present is whether what a session would
// pin resolves: the configuration's pointer has it (a store id with that
// version or tag, the bundle's file) or gives the text inline, else the
// declaration's own (the shipped file, the store id). Satisfied is
// Present.
type PromptRequirement struct {
	ID        string `json:"id"`
	Source    string `json:"source"`
	Ref       string `json:"ref,omitempty"`
	Default   bool   `json:"default"`
	Override  string `json:"override,omitempty"`
	Present   bool   `json:"present"`
	Satisfied bool   `json:"satisfied"`
}

// RequirementsOf computes what m's latest bundle needs against the current
// settings s (the zero value for an app with no settings record yet), the
// app's stored prompts (ListPrompts; nil or empty for an app with none)
// and the node's capabilities (the host modules and resource modules it
// has, by name; nil when unknown, which finds nothing absent). Every
// "Satisfied"/"Admitted" flag and an "ok" status answer "is there nothing
// left for the operator to do here". w is the configuration's walk (nil:
// the kernel's): what says which of a component's keys a capability's
// hosts narrow.
func RequirementsOf(w *domain.SettingsWalk, m domain.Manifest, s domain.AppSettings, prompts []PromptSummary, caps []string) AppRequirements {
	return AppRequirements{
		Vars:         varRequirements(m, s),
		Inputs:       inputRequirements(m),
		Roles:        roleRequirements(m, s),
		Capabilities: capabilityRequirements(w, m, s, caps),
		Prompts:      promptRequirements(m, s, prompts),
		Models:       modelRoleRequirements(m, s),
		HTTP:         httpRequirements(m, s),
		Schedules:    scheduleRequirements(m, s, caps),
		Coding:       codingRequirement(m, s),
		Connections:  connectionRequirements(m),
	}
}

func varRequirements(m domain.Manifest, s domain.AppSettings) []VarRequirement {
	out := make([]VarRequirement, 0, len(m.Vars))
	for _, k := range sortedKeys(m.Vars) {
		spec := m.Vars[k]
		r := VarRequirement{Name: k, Type: spec.Type, Required: spec.VarRequired(), Default: spec.Default, Description: spec.Description}
		if v, ok := s.Vars[k]; ok {
			ok, _, _ := spec.Check(v)
			r.Satisfied, r.Source = ok, domain.VarFromSettings
		} else if spec.Default != nil {
			r.Satisfied, r.Source = true, domain.VarFromDefault
		}
		out = append(out, r)
	}
	return out
}

func inputRequirements(m domain.Manifest) []InputRequirement {
	out := make([]InputRequirement, 0, len(m.Inputs))
	for _, k := range sortedKeys(m.Inputs) {
		spec := m.Inputs[k]
		out = append(out, InputRequirement{Name: k, Type: spec.Type, Required: spec.Required})
	}
	return out
}

func roleRequirements(m domain.Manifest, s domain.AppSettings) []RoleRequirement {
	roles := m.ParticipantRoles()
	admitted := s.RoleAdmits(m)
	out := make([]RoleRequirement, 0, len(roles))
	for _, name := range sortedKeys(roles) {
		r := roles[name]
		out = append(out, RoleRequirement{
			Role: name, Max: r.Max, Principal: r.Principal, Join: r.JoinMode(),
			Admitted: len(admitted[name]) > 0,
		})
	}
	return out
}

func promptRequirements(m domain.Manifest, s domain.AppSettings, prompts []PromptSummary) []PromptRequirement {
	stored := map[string]PromptSummary{}
	for _, p := range prompts {
		stored[p.ID] = p
	}
	decls := m.PromptDecls()
	out := make([]PromptRequirement, 0, len(decls))
	for _, d := range decls {
		choice := domain.ChoosePrompt(d, s.Prompts)
		_, shipped := m.PromptFiles[d.ID]
		present := choice.Inline || promptResolvable(choice.Target, m, stored)
		var override string
		if choice.Configured {
			override = choice.From
		}
		out = append(out, PromptRequirement{
			ID: d.ID, Source: d.Source, Ref: d.Ref,
			Default:  d.Source == domain.PromptFromFile && shipped,
			Override: override, Present: present, Satisfied: present,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Source < out[j].Source
	})
	return out
}

// promptResolvable is whether a session could pin d, as far as the app can
// see: the shipped file, a stored id with that version or tag.
func promptResolvable(d domain.PromptDecl, m domain.Manifest, stored map[string]PromptSummary) bool {
	switch d.Source {
	case domain.PromptFromFile:
		_, ok := m.PromptFiles[d.ID]
		return ok
	case domain.PromptFromStore:
		p, ok := stored[d.ID]
		if !ok {
			return false
		}
		switch ref := d.Ref; {
		case ref == "" || ref == domain.PromptTagLatest:
			return true
		default:
			if n, ok := domain.PromptRefVersion(ref); ok {
				return n >= 1 && n <= p.Latest
			}
			_, ok := p.Tags[ref]
			return ok
		}
	}
	return true
}

func modelRoleRequirements(m domain.Manifest, s domain.AppSettings) []ModelRoleRequirement {
	out := make([]ModelRoleRequirement, 0, len(m.Models))
	for _, role := range sortedKeys(m.Models) {
		r := ModelRoleRequirement{Role: role, Description: m.Models[role].Description, Default: m.Models[role].Default, Agents: m.AgentsOnRole(role)}
		if r.Agents == nil {
			r.Agents = []string{}
		}
		_, r.Mapped = s.Models[role]
		if !r.Mapped {
			if _, via, ok := s.ModelForRole(m, role); ok {
				r.FallsBackTo = via
			} else if s.Model != nil {
				r.FallsBackTo = domain.ModelFallbackApp
			} else {
				r.FallsBackTo = domain.ModelFallbackNode
			}
		}
		out = append(out, r)
	}
	return out
}

// UnmappedRoleWarning is the warning for a role whose agents run on no
// mapped role (FallsBackTo is the app's or the node's model); nil when the
// role, or a role down its default chain, is mapped. Never a block.
func UnmappedRoleWarning(r ModelRoleRequirement) *domain.Detail {
	if r.Mapped || (r.FallsBackTo != domain.ModelFallbackApp && r.FallsBackTo != domain.ModelFallbackNode) {
		return nil
	}
	where := "the node's base model"
	if r.FallsBackTo == domain.ModelFallbackApp {
		where = "the app's model (app.model)"
	}
	d := domain.FieldDetail("model."+r.Role, "unmapped", fmt.Sprintf("model role %q is not mapped in the configuration (model.%s); its agents run on %s", r.Role, r.Role, where))
	return &d
}

// EffortsFunc is what the node knows of the reasoning levels a model
// accepts (the price sheet's efforts, by model name): ok is false when it
// does not know. The root supplies it; a nil func knows nothing.
type EffortsFunc func(model string) (efforts []string, ok bool)

// CodeUnsupportedEffort is the code of a reasoning level warning.
const CodeUnsupportedEffort = "unsupported_effort"

// ReasoningWarnings are the warnings, one per agent, for an agent whose
// reasoning its model does not accept: the agent's configuration resolved
// as a session would pin it (the app's model, its role's mapping, the
// bundle's agent defaults, the actor's tuning; the node's base model and
// the providers' records are not known here, so an agent whose model comes
// only from them is not checked), its model's profile asked of efforts, and
// the level named it will be sent at (domain.NearestEffort), which is what
// the chat provider does at call time. Never a block: the call is made, at
// the nearest level, and says so (Response.Adjusted).
func ReasoningWarnings(m domain.Manifest, s domain.AppSettings, efforts EffortsFunc) []domain.Detail {
	if efforts == nil {
		return nil
	}
	var out []domain.Detail
	for _, name := range sortedKeys(m.Agents) {
		defaults, err := m.Agents[name].ModelDefaults()
		if err != nil {
			continue // a malformed default is the manifest's own refusal
		}
		var cfg domain.ModelConfig
		if s.Model != nil {
			cfg = *s.Model
		}
		if role := m.Agents[name].Model; role != "" {
			if rc, _, ok := s.ModelForRole(m, role); ok {
				cfg = cfg.Merge(rc)
			}
		}
		cfg = cfg.Merge(defaults)
		if tuning, ok := s.Actors[name]; ok && tuning.Model != nil {
			cfg = cfg.Merge(*tuning.Model)
		}
		if cfg.Model == "" || cfg.Reasoning == "" {
			continue
		}
		accepted, ok := efforts(cfg.Model)
		if !ok || slices.Contains(accepted, cfg.Reasoning) {
			continue
		}
		sent, ok := domain.NearestEffort(cfg.Reasoning, accepted)
		if !ok {
			continue
		}
		out = append(out, domain.FieldDetail("actor."+name+".model.reasoning", CodeUnsupportedEffort,
			fmt.Sprintf("agent %q reasons at %q: %s accepts %s; it will be sent as %q", name, cfg.Reasoning, cfg.Model, strings.Join(accepted, ", "), sent)))
	}
	return out
}

// AgentsReadingVar lists, sorted, every agent whose instructions read
// var:<name> (InstructionRef); empty when none does. It is what names the
// reader in CrashRiskDetails' message: a declared var nothing reads would
// not crash a turn if it stayed unset, but ParseManifest already refuses
// an instructions reference to a var the bundle does not declare, so this
// is always a subset of a var with a reader somewhere.
func AgentsReadingVar(m domain.Manifest, name string) []string {
	var out []string
	for _, n := range sortedKeys(m.Agents) {
		if kind, ref := domain.InstructionRef(m.Agents[n].Instructions); kind == domain.InstructionVar && ref == name {
			out = append(out, n)
		}
	}
	return out
}

// CrashRiskDetails is the subset of a bundle's requirements that a running
// turn cannot recover from: a required var settings do not supply at all
// (ResolveInstructions would answer not_found.var the moment an agent's
// instructions read it) and an outbound endpoint with no URL or without the
// credential its auth needs. (A capability absent or refused is
// CapabilityDetails: it refuses a session with codes of its own.) A var settings
// DO supply with a value that fails its spec is a different mistake
// (something was typed wrong, not left undone) and is ValidateSettings'
// job, not this one's; roles and prompts either fail earlier
// (the audience gate) or elsewhere (not_found.prompt at creation), so they
// are not here either. m names, for a missing var, which agent(s) read it.
func CrashRiskDetails(m domain.Manifest, s domain.AppSettings) []domain.Detail {
	var details []domain.Detail
	for _, k := range sortedKeys(m.Vars) {
		spec := m.Vars[k]
		if !spec.VarRequired() {
			continue
		}
		if _, ok := s.Vars[k]; ok {
			continue
		}
		msg := fmt.Sprintf("bundle requires var %q", k)
		if readers := AgentsReadingVar(m, k); len(readers) > 0 {
			msg = fmt.Sprintf("%s, read by agent(s) %s", msg, strings.Join(readers, ", "))
		}
		details = append(details, domain.FieldDetail("var."+k, "required", msg))
	}
	details = append(details, httpMissingDetails(m, s)...)
	// a workspace with nothing to open (docs/2026-11-09-design-coding-tools.md §1)
	details = append(details, codingMissingDetails(m, s)...)
	// a mock tool where the environment does not let the model answer it
	// (docs/2026-10-21-design-eval.md §5.6): refused as a missing capability is
	details = append(details, domain.MockToolDetails(m, s)...)
	// a provider's own tool the environment refuses (capability.<api>.server_tools)
	details = append(details, domain.ServerToolDetails(m, s)...)
	return details
}

// CheckCrashRisk refuses settings s against bundle m when CrashRiskDetails
// finds anything, with code CodeInvalidSettings: the operator's settings
// are bad input (a request error), not a state conflict, so this is not
// retryable and not CodeAppSettingsConflict. CreateSession calls it before
// any row is written.
func CheckCrashRisk(m domain.Manifest, s domain.AppSettings) error {
	details := CrashRiskDetails(m, s)
	if len(details) == 0 {
		return nil
	}
	return domain.New(domain.CodeInvalidSettings, "app settings do not satisfy what the bundle reads at runtime").
		WithDetails(details...).WithRetryable(false)
}

// RequirementWarnings turns reqs into the operator-facing list PutAppSettings
// returns as warnings: every Vars/Audiences/Roles/Capabilities/Prompts entry
// RequirementsOf found unsatisfied or not admitted, in that order. Unlike
// CheckCrashRisk's refusal, a put is never blocked for these alone — the
// operator may be mid-edit, or putting settings before the bundle that
// needs them — so they come back as detail-shaped warnings instead.
func RequirementWarnings(reqs AppRequirements) []domain.Detail {
	var out []domain.Detail
	for _, v := range reqs.Vars {
		if !v.Satisfied {
			out = append(out, domain.FieldDetail("var."+v.Name, "required", fmt.Sprintf("bundle requires var %q", v.Name)))
		}
	}
	for _, r := range reqs.Roles {
		if !r.Admitted {
			out = append(out, domain.FieldDetail("role."+r.Role, "not_admitted", fmt.Sprintf("role %q admits no audience; nobody could join as it", r.Role)))
		}
	}
	out = append(out, CapabilityDetails(reqs.Capabilities)...)
	for _, p := range reqs.Prompts {
		if !p.Satisfied {
			out = append(out, PromptMissingDetail(p))
		}
	}
	for _, h := range reqs.HTTP {
		if h.URL == "" {
			out = append(out, domain.FieldDetail("http."+h.Endpoint+".url", "required", fmt.Sprintf("endpoint %s has no URL; set http.%s.url", h.Endpoint, h.Endpoint)))
		}
		if h.NeedsCredential && h.Credential == "" {
			out = append(out, domain.FieldDetail("http."+h.Endpoint+".credential", "required", fmt.Sprintf("endpoint %s needs a credential; set http.%s.credential", h.Endpoint, h.Endpoint)))
		}
	}
	for _, r := range reqs.Models {
		if d := UnmappedRoleWarning(r); d != nil {
			out = append(out, *d)
		}
	}
	out = append(out, scheduleMissingDetails(reqs.Schedules)...)
	if reqs.Coding != nil && !reqs.Coding.Satisfied {
		out = append(out, domain.FieldDetail("coding.repo", "required", "the bundle uses the coding module, and the environment names no repository: set coding.repo.<alias>.url (or coding.workspace.local on a dev node)"))
	}
	out = append(out, codingWarnings(reqs.Coding)...)
	return out
}

// PromptMissingDetail is prompt.<id> not_found for a prompt a session
// could not pin: the override that does not resolve, the store prompt that
// is absent, or the shipped file the release lacks.
func PromptMissingDetail(p PromptRequirement) domain.Detail {
	var msg string
	switch {
	case p.Override != "":
		msg = fmt.Sprintf("prompt %q is overridden by %s, which does not resolve; sessions would fail to open", p.ID, p.Override)
	case p.Source == domain.PromptFromFile:
		msg = fmt.Sprintf("prompt %q: the release ships no prompts/%s.md", p.ID, p.ID)
	default:
		msg = fmt.Sprintf("prompt %s:%s is not in the store; sessions would fail to open", p.Source, p.ID)
	}
	return domain.FieldDetail("prompt."+p.ID, "not_found", msg)
}
