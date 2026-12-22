package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"
)

// AppSettings stays in domain (docs/2026-10-04-design-catalog.md 5d) though the kernel
// reads none of it (it reads the session's pinned definition): the
// artifacts module reads an app's limits from it outside a session, and a
// module may import only domain; domain's manifest, guardrails, imports,
// model-role, prompt and redaction rules take it. The catalog stores it.
//
// AppSettings is the per-environment, data-only layer above a bundle: the
// configuration (docs/2026-10-23-design-overlay.md §3.1), one document whose leaves
// are addressed by flat keys (Flatten): a key is the dotted path to a
// leaf, a container keyed by name puts the name in the path
// (actor.support.model.model, role.customer, prompt.style), and the JSON
// tags below are the keys' first segments. The containers are singular:
// role, model, actor, prompt, tool, var, schedule, capability, http (a
// component's section, coding, is the module's: Sections); the app-wide fields
// live under app (AppWideSettings). App (the name), Version and
// UpdatedAt are the record's, never the document's (RecordKeys). Settings
// change without a bundle release; sessions pin a snapshot at creation.
type AppSettings struct {
	// App is the app's name, the record's (JSON "name"): no document
	// carries it.
	App string `json:"name" arbor:"required"`
	// AppWideSettings is the app-wide fields, the document's app object
	// (app.budget.session_micros, app.steps.cap, ...); its fields are
	// promoted, so s.Budget reads app.budget.
	AppWideSettings `json:"app,omitzero" arbor:""`
	// Roles is the role map (docs/2026-10-23-design-ingress.md §3.1), role.{role}:
	// for each participant role the bundle declares, the identities that
	// hold it, as a list of admits (OR across the list, AND within one;
	// Admit). It decides who may open a session (a caller the map puts in
	// a role an exposed root admits, taking that role: RoleOf), who may
	// self-join a role, who an exposed root admits (ExposureAdmits), and
	// whether the app admits anonymous callers (AdmitsAnonymous). Data,
	// not an expression; it says nothing about roots.
	Roles map[string][]Admit `json:"role" arbor:"required"`
	// Models maps the bundle's model roles (Manifest.Models) to concrete
	// configs, model.{role}, over the app-wide model (app.model) for the
	// agents on that role (model.md §6 "Model roles"); an unmapped role
	// falls back down its declared default chain, then to app.model.
	Models map[string]ModelConfig `json:"model,omitempty" arbor:"scope=env"`
	// Actors tunes one actor by its declared name, actor.{name}
	// (ActorTuning); its model and tools keys are an agent's only.
	Actors map[string]ActorTuning `json:"actor,omitempty" arbor:"scope=app|actor"`
	// Prompts gives a prompt the bundle declares, by declared id
	// (prompt.{id}): a pointer ("store:style@stable",
	// "file:prompts/style.md") or an inline text ({"text": ...})
	// (PromptValue), wherever the prompt is used. The bundle ships the
	// default; the value lives here only, so a bundle never depends on
	// anything outside itself (model.md §6 "Prompts"). Only the shape is
	// validated here; a pointer that does not resolve blocks a revision
	// publish and fails session creation (not_found.prompt).
	Prompts map[string]PromptValue `json:"prompt,omitempty" arbor:""`
	// Tools gives one of the bundle's own tools, by its declared name
	// (tool.{name}), what the model is shown of it (ToolTuning), for
	// every agent that loads it. Never a platform tool's.
	Tools map[string]ToolTuning `json:"tool,omitempty" arbor:""`
	// Vars is the values for the vars the bundle declares, var.{name}.
	Vars map[string]string `json:"var,omitempty" arbor:""`
	// Schedules arms the schedules the bundle declares (Manifest.Schedules),
	// by name (schedule.{name}): the spec, the partition when the
	// declaration leaves it, the overlap rule, paused
	// (docs/2026-10-04-design-resource.md §6). Environment-only
	// (catalog.SettingsSchema) and read live, never from a revision's
	// snapshot: a pause takes effect at once. A kernel section, not the
	// schedules module's (docs/configuration-model.md §10, C2): the node's
	// own use cases join it to the bundle's declarations (SchedulesOf: the
	// listing, the pause, the firing's source, the requirements).
	Schedules map[string]ScheduleSettings `json:"schedule,omitempty" arbor:"scope=env,live"`
	// Capabilities narrows what the node offers the app's bundles, by
	// module name (capability.{module}, CapabilityPolicy): false refuses a
	// host or resource module, {"hosts": [...]} allows arbor:http only to
	// those hosts. A bundle's imports and uses are its grant; this is the
	// environment's refusal (docs/2026-10-10-design-application.md §5), and it may
	// live only in the environment document.
	Capabilities map[string]CapabilityPolicy `json:"capability,omitempty" arbor:"scope=env"`
	// HTTP is the environment's values for the endpoints the bundle
	// declares (Manifest.HTTP), by name (http.{endpoint}): the URL, the
	// credential (a literal or a reference, redacted on every read),
	// headers, a timeout. A kernel section, not arbor:http's: session
	// creation pins it with the bundle's declarations (PinHTTP,
	// SessionParams.HTTP) and the requirements read it, and neither may
	// import a host module (docs/configuration-model.md §10, C2).
	HTTP      map[string]HTTPEndpointSettings `json:"http,omitempty" arbor:""`
	Version   int                             `json:"version" arbor:""`             // optimistic concurrency; bumps on every put
	UpdatedAt time.Time                       `json:"updated_at,omitzero" arbor:""` // stamped by the use case from its clock
	// Sections is the components' sections by name (docs/configuration-model.md
	// §6: a resource module's own configuration, SettingsSection), each as
	// its JSON: in the document's JSON form a member beside the kernel's
	// (MarshalJSON), checked by the walk that composed it
	// (SettingsWalk.SectionDetails) and decoded by its module
	// (module.SettingsOf). Shared by a copy: change it with WithSection.
	Sections map[string]json.RawMessage `json:"-"`
}

// RecordKeys is the record's own members of an AppSettings in its JSON
// form, which no settings document carries: the name, the version, the
// time of the last put.
func RecordKeys() []string { return []string{"name", "version", "updated_at"} }

// AppWideSettings is the configuration's app object (app.*): admission
// and limits that hold for the whole app.
type AppWideSettings struct {
	Lifetime *LifetimeConfig `json:"lifetime,omitempty" arbor:"scope=app|actor"` // app-wide override of the platform default
	Budget   *BudgetConfig   `json:"budget,omitempty" arbor:""`                  // the default pool for a new session and the mode thresholds (§10)
	// Caps are caps beyond the budget's (docs/2026-10-04-design-kernel.md §7): a
	// session-scope cap is pinned on every new session, an actor or
	// subtree cap on every root it makes (a child's come with its spawn).
	Caps []Cap `json:"caps,omitempty" arbor:"scope=app|actor|session"`
	// Steps is the steps cap every new session pins (StepsConfig: the
	// cap and its grace); an open's own replaces the cap. nil: none.
	Steps *StepsConfig `json:"steps,omitempty" arbor:""`
	// Guardrails is the app-wide tool policy (model.md §6 "Tool
	// guardrails"); actor.{name}.guardrails replaces it for one agent.
	Guardrails *GuardrailsConfig `json:"guardrails,omitempty" arbor:"scope=app|actor"`
	// Supervisor is what the app's supervisor (a definition carrying the supervisor
	// module, §7.8) may do: observe (the default) or heal.
	Supervisor *SupervisorConfig `json:"supervisor,omitempty" arbor:""`
	// Loop is how the agent loop treats a model's output (LoopSettings).
	Loop *LoopSettings `json:"loop,omitempty" arbor:""`
	// ToolPolicy is how the environment treats the bundle's tools
	// (ToolSettings, app.tools): whether a mock tool (one with an output
	// schema and no handler) is answered by the model or its revision
	// refused.
	ToolPolicy *ToolSettings `json:"tools,omitempty" arbor:"scope=env"`
	// Retention is how long the app keeps what has ended
	// (RetentionSettings); nil archives closed sessions after
	// DefaultArchiveAfter and keeps archives for good.
	Retention *RetentionSettings `json:"retention,omitempty" arbor:"live"`
	// Artifacts caps the bundle's named-artifact kinds, by kind (model.md
	// §9 "Artifacts"): the bytes of one version and the live names of the
	// kind in one scope; unset, the defaults (256 KB structured, 2 MB
	// text, 1000 names).
	Artifacts map[string]ArtifactLimits `json:"artifacts,omitempty" arbor:""`
	Model     *ModelConfig              `json:"model,omitempty" arbor:"scope=env|actor"` // app-wide model config; over the node's base, under the bundle's defaults
}

// RetentionSettings is how long an app keeps what has ended
// (docs/2026-10-04-design-archive.md §4). It is read live, not pinned: the node's
// sweeper archives the app's sessions closed longer ago than ArchiveAfter
// (their rows leave the kernel's tables for an archive file) and purges
// those archived longer ago than PurgeAfter (usecase.ApplyRetention,
// through usecase.ArchiveSession and usecase.PurgeSession). Absent (or "")
// ArchiveAfter is DefaultArchiveAfter; absent PurgeAfter keeps archives for
// good; "never" keeps for good in either.
type RetentionSettings struct {
	ArchiveAfter Retain `json:"archive_after,omitempty" arbor:""`
	PurgeAfter   Retain `json:"purge_after,omitempty" arbor:""`
}

// Retain is a retention setting: a positive duration, or RetainNever. Its
// zero value is "not set" (the default). In JSON it is a duration string
// ("336h") or "never"; "" is not set, and a bare 0 or a negative duration
// is refused, since 0 would not say whether it means never or at once.
type Retain time.Duration

// RetainNever keeps for good: the setting "never".
const RetainNever Retain = -1

// DefaultArchiveAfter is how long a closed session stays in the kernel's
// tables when the app sets no retention.archive_after: 14 days.
func DefaultArchiveAfter() time.Duration { return 14 * 24 * time.Hour }

func (r *Retain) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf(`a retention is a duration like "336h" or "never" (a bare number is refused)`)
	}
	switch s {
	case "":
		*r = 0
	case "never":
		*r = RetainNever
	default:
		d, err := time.ParseDuration(s)
		if err != nil {
			return fmt.Errorf(`a retention is a duration like "336h" or "never": %w`, err)
		}
		if d <= 0 {
			return fmt.Errorf(`a retention of %q is not a duration of time: use "never" to keep for good`, s)
		}
		*r = Retain(d)
	}
	return nil
}

func (r Retain) MarshalJSON() ([]byte, error) {
	if r == RetainNever {
		return json.Marshal("never")
	}
	return json.Marshal(time.Duration(r).String())
}

// ArchiveAfterFor is how long the settings keep a closed session in the
// kernel's tables before archiving it (DefaultArchiveAfter when unset); ok
// is false when they never archive it ("never").
func (s AppSettings) ArchiveAfterFor() (time.Duration, bool) {
	switch {
	case s.Retention == nil || s.Retention.ArchiveAfter == 0:
		return DefaultArchiveAfter(), true
	case s.Retention.ArchiveAfter < 0:
		return 0, false
	}
	return time.Duration(s.Retention.ArchiveAfter), true
}

// PurgeAfterFor is how long the settings keep an archived session before
// purging it; ok is false when they keep it for good (unset or "never").
func (s AppSettings) PurgeAfterFor() (time.Duration, bool) {
	if s.Retention == nil || s.Retention.PurgeAfter <= 0 {
		return 0, false
	}
	return time.Duration(s.Retention.PurgeAfter), true
}

// LifetimeFor is the settings' lifetime keys for an agent name, as a
// session pins them, resolved key by key (K-41): each key of
// agents.<name>.lifetime, else the app-wide lifetime's; ok is false when
// neither is set. The keys left unset are left to the bundle's lifetime
// module, over which the session stamps these (StampLifetimeModule). The
// app-wide idle is the roots' (how long a conversation may sit untouched);
// a name that is not a root does not take it, so a child template idles
// only as long as its own agents.<name>.lifetime.idle says, else
// DefaultChildIdle (ChildLifetime).
func (s AppSettings) LifetimeFor(name string, root bool) (LifetimeConfig, bool) {
	var app LifetimeConfig
	if s.Lifetime != nil {
		app = *s.Lifetime
		if !root {
			app.Idle = 0
		}
	}
	tuning, own := s.Actors[name]
	own = own && tuning.Lifetime != nil
	if !own && s.Lifetime == nil {
		return LifetimeConfig{}, false
	}
	if !own {
		return app, true
	}
	return tuning.Lifetime.Over(app), true
}

// ActorTuning is what the configuration may change of one actor without a
// release (actor.{name}). Model and Tools are an agent's only: an actor
// that is not an agent calls no model and loads no tool (ValidateSettings).
type ActorTuning struct {
	Lifetime *LifetimeConfig `json:"lifetime,omitempty" arbor:""`
	Model    *ModelConfig    `json:"model,omitempty" arbor:"scope=env|actor"` // per-agent override, wins over the bundle's defaults
	// Guardrails resolves over the app-wide tool policy for this agent, key
	// by key (GuardrailsConfig.Over: rules as one key, replaced whole).
	Guardrails *GuardrailsConfig `json:"guardrails,omitempty" arbor:""`
	// Caps are actor and subtree caps on every actor of this definition (a
	// session cap belongs to app.caps): a root takes them at creation,
	// after the app-wide caps, and a child at its spawn, from the session's
	// pinned SessionParams.AgentCaps (docs/2026-10-04-design-kernel.md §7).
	Caps []Cap `json:"caps,omitempty" arbor:""`
	// Tools says, by tool name (actor.{name}.tools.{tool}), whether the
	// agent may load the tool (true) or not (false).
	Tools map[string]bool `json:"tools,omitempty" arbor:""`
	// Sections is this actor's overrides of the components' sections by
	// section name (actor.{name}.{section}.*): only the keys the section
	// tags actor (SettingsWalk.SectionDetails), each as its JSON, a member
	// beside the kernel's in the JSON form (MarshalJSON).
	Sections map[string]json.RawMessage `json:"-"`
}

// IngressNamePattern bounds an ingress's name: it is a path segment on the
// wire and a session label's value (LabelIngress).
const IngressNamePattern = `^[a-z0-9_-]{1,32}$`

var ingressNamePattern = regexp.MustCompile(IngressNamePattern)

// LabelIngress is the session label Arbor stamps with the name of the
// ingress a session was opened through (docs/2026-10-23-design-ingress.md §3.3); a
// session opened on an explicit revision (a replay, a test harness) has
// none. A caller never gives it.
const LabelIngress = "arbor.ingress"

// HarnessLabelPrefix is the prefix of the labels the node's own harness
// marks a replay with (the quality module's quality.run, quality.case,
// quality.variant): admitted on a replay without the app declaring them
// (HarnessLabel), never on a live session.
const HarnessLabelPrefix = "quality."

// HarnessLabel says key is one of the harness's marks on a replay.
func HarnessLabel(key string) bool {
	return len(key) > len(HarnessLabelPrefix) && key[:len(HarnessLabelPrefix)] == HarnessLabelPrefix
}

// settingsShapeDetails checks what needs no manifest: the app is named,
// the role map maps at least one role and every admit is well formed (the
// audience set is open, ValidAudience). A detail's field is the key it is
// about (role.customer, app.budget.soft_pct, actor.support.model.api).
func settingsShapeDetails(s AppSettings, apis []string) []Detail {
	var details []Detail
	if s.App == "" {
		details = append(details, FieldDetail("name", "required", "app name is required"))
	}
	if len(s.Roles) == 0 {
		details = append(details, FieldDetail("role", "required", "the role map admits someone to at least one role"))
	}
	for _, role := range sortedKeys(s.Roles) {
		if !ValidRoleName(role) {
			details = append(details, FieldDetail("role."+role, "format.role", "a role is lower-case letters, digits and _, starting with a letter, at most 32 bytes"))
		}
		if len(s.Roles[role]) == 0 {
			details = append(details, FieldDetail("role."+role, "required", "a role admits at least one audience or attribute"))
		}
		for k, a := range s.Roles[role] {
			details = append(details, admitDetails(fmt.Sprintf("role.%s[%d]", role, k), a)...)
		}
	}
	details = append(details, capabilityDetails(s.Capabilities, apis)...)
	details = append(details, ServerToolDetails(Manifest{}, s)...)
	details = append(details, httpSettingsDetails(s.HTTP)...)
	details = append(details, scheduleSettingsDetails(s.Schedules)...)
	details = append(details, settingsCredentialPlaceDetails(s)...)
	details = append(details, appWideDetails(s.AppWideSettings, apis)...)
	details = append(details, promptSettingsDetails(s.Prompts)...)
	details = append(details, toolSettingsDetails(s.Tools)...)
	details = append(details, modelRoleSettingsDetails(s.Models, apis)...)
	details = append(details, settingsNodeSecretDetails(s)...)
	for _, name := range sortedKeys(s.Actors) {
		tuning, f := s.Actors[name], "actor."+name
		if tuning.Model != nil {
			details = append(details, modelConfigDetails(f+".model", *tuning.Model, apis)...)
		}
		if tuning.Guardrails != nil {
			details = append(details, guardrailsDetails(f+".guardrails", *tuning.Guardrails)...)
		}
		if tuning.Lifetime != nil {
			details = append(details, tuning.Lifetime.details(f+".lifetime")...)
		}
		if err := ValidateCaps(tuning.Caps, false, f+".caps"); err != nil {
			details = append(details, As(err).Details...)
		}
		for _, tool := range sortedKeys(tuning.Tools) {
			if !toolNameRE.MatchString(tool) {
				details = append(details, FieldDetail(f+".tools."+tool, "format.tool_name", fmt.Sprintf("%q is not a tool name (1-64 of letters, digits, '_', '-')", tool)))
			}
		}
	}
	return details
}

// appWideDetails checks the app object (app.*); each detail's field is
// under app.
func appWideDetails(s AppWideSettings, apis []string) []Detail {
	var details []Detail
	if s.Lifetime != nil {
		details = append(details, s.Lifetime.details("lifetime")...)
	}
	if s.Model != nil {
		details = append(details, modelConfigDetails("model", *s.Model, apis)...)
	}
	if s.Guardrails != nil {
		details = append(details, guardrailsDetails("guardrails", *s.Guardrails)...)
	}
	if s.Budget != nil {
		if err := s.Budget.Validate(); err != nil {
			details = append(details, As(err).Details...)
		}
	}
	for i, c := range s.Caps {
		details = append(details, c.Validate(fmt.Sprintf("caps[%d]", i))...)
	}
	if s.Steps != nil {
		if err := s.Steps.Validate(); err != nil {
			details = append(details, As(err).Details...)
		}
	}
	if s.Supervisor != nil {
		if err := s.Supervisor.Validate(); err != nil {
			details = append(details, As(err).Details...)
		}
	}
	if s.Loop != nil {
		details = append(details, s.Loop.details("loop")...)
	}
	if s.ToolPolicy != nil {
		details = append(details, s.ToolPolicy.details("tools")...)
	}
	for _, kind := range sortedKeys(s.Artifacts) {
		l := s.Artifacts[kind]
		if l.MaxBytes < 0 {
			details = append(details, FieldDetail("artifacts."+kind+".max_bytes", "range", "max_bytes is 0 (the default) or more"))
		}
		if l.MaxCount < 0 {
			details = append(details, FieldDetail("artifacts."+kind+".max_count", "range", "max_count is 0 (the default) or more"))
		}
	}
	if s.Retention != nil && s.Retention.ArchiveAfter < 0 && s.Retention.ArchiveAfter != RetainNever {
		details = append(details, FieldDetail("retention.archive_after", "range", `a positive duration, or "never"`))
	}
	if s.Retention != nil && s.Retention.PurgeAfter < 0 && s.Retention.PurgeAfter != RetainNever {
		details = append(details, FieldDetail("retention.purge_after", "range", `a positive duration, or "never"`))
	}
	for i := range details {
		details[i].Field = "app." + details[i].Field
	}
	return details
}

// toolSettingsDetails checks the tool keys as a shape: each a tool name
// (never a platform tool's), a name the model is shown that is a tool
// name, parameters named. Whether the bundle declares the tool and the
// parameter is ValidateSettings'.
func toolSettingsDetails(tools map[string]ToolTuning) []Detail {
	var details []Detail
	for _, name := range sortedKeys(tools) {
		t, f := tools[name], "tool."+name
		switch {
		case !toolNameRE.MatchString(name):
			details = append(details, FieldDetail(f, "format.tool_name", fmt.Sprintf("%q is not a tool name (1-64 of letters, digits, '_', '-')", name)))
			continue
		case ReservedToolName(name):
			details = append(details, FieldDetail(f, "reserved", fmt.Sprintf("%s is a platform tool: a tool key names the bundle's own tools", name)))
			continue
		}
		if t.Name != "" && (!toolNameRE.MatchString(t.Name) || ReservedToolName(t.Name)) {
			details = append(details, FieldDetail(f+".name", "format.tool_name", fmt.Sprintf("%q is not a name the model may be shown (1-64 of letters, digits, '_', '-'; no platform tool's)", t.Name)))
		}
		for _, p := range sortedKeys(t.Params) {
			if p == "" {
				details = append(details, FieldDetail(f+".params", "format", "a parameter is named"))
			}
		}
	}
	return details
}

// modelConfigDetails is ModelConfig.Validate as a detail list.
func modelConfigDetails(field string, c ModelConfig, apis []string) []Detail {
	if err := c.Validate(field, apis...); err != nil {
		return As(err).Details
	}
	return nil
}

// ValidateSettingsShape checks settings without a manifest: what
// PutAppSettings can verify before the app has a bundle. apis are the
// model APIs the node serves (ModelConfig.Validate); none: the built-ins.
func ValidateSettingsShape(s AppSettings, apis ...string) error {
	details := settingsShapeDetails(s, apis)
	if len(details) > 0 {
		return Invalid("invalid app settings", details...)
	}
	return nil
}

// ValidateSettingsDocShape checks one settings document (a partial
// AppSettings: the defaults, the environment or the overrides,
// docs/2026-10-10-design-application.md §5) as a shape: everything
// ValidateSettingsShape checks but completeness (an app, a role map),
// which only the merged settings must have.
func ValidateSettingsDocShape(s AppSettings, apis ...string) error {
	var details []Detail
	for _, d := range settingsShapeDetails(s, apis) {
		if (d.Field == "name" || d.Field == "role") && d.Code == "required" {
			continue
		}
		details = append(details, d)
	}
	if len(details) > 0 {
		return Invalid("invalid app settings", details...)
	}
	return nil
}

// ValidateSettings checks settings against a manifest: everything
// ValidateSettingsShape checks, plus the role map names declared roles,
// a key of the wrong kind is refused (an agent's key, actor.<n>.model or
// actor.<n>.tools, on an actor that is not an agent; a tool key on a tool
// the bundle does not declare, tool.<t>.params.<p> on a parameter it does
// not have), and a var value settings DO supply must satisfy its spec. A
// name the release does not use (an actor, a prompt) is a warning at
// publish (catalog.CheckRevision: unused), not a refusal: a draft may
// precede the release that adds it. A var the bundle requires but
// settings do not supply at all, and a capability the bundle uses that the
// environment refuses, are not shape errors here: an operator mid-edit, or
// settings put before the release that needs them, may still fix either.
// catalog.RequirementsOf is the single source for those gaps, surfaced as
// session creation's refusals and as PutAppSettings' warnings. apis are
// the model APIs the node serves, as for ValidateSettingsShape.
func ValidateSettings(s AppSettings, m Manifest, apis ...string) error {
	details := settingsShapeDetails(s, apis)
	roles := m.ParticipantRoles()
	for _, role := range sortedKeys(s.Roles) {
		if _, ok := roles[role]; !ok && ValidRoleName(role) {
			details = append(details, FieldDetail("role."+role, "unknown_role", fmt.Sprintf("role %q is not declared by the bundle (session.roles)", role)))
		}
	}
	details = append(details, scheduleManifestDetails(s, m)...)
	kinds := KindDetails(s, m)
	details = append(details, kinds...)
	// A var the bundle requires but settings leave entirely unset is
	// CheckCrashRisk's refusal and RequirementWarnings' warning, not a
	// shape error here; a var settings DO supply with a value that fails
	// its spec is a mistake in what was typed, which this still refuses.
	for _, k := range sortedKeys(m.Vars) {
		spec := m.Vars[k]
		v, ok := s.Vars[k]
		if !ok {
			continue
		}
		if ok, code, msg := spec.Check(v); !ok {
			details = append(details, FieldDetail("var."+k, code, msg))
		}
	}
	switch {
	case len(kinds) > 0:
		// a key of the wrong kind is the configuration's mistake against
		// this release: req.invalid.settings, with every detail
		return New(CodeInvalidSettings, "the configuration has keys of the wrong kind for the release").WithDetails(details...).WithRetryable(false)
	case len(details) > 0:
		return Invalid("invalid app settings", details...)
	}
	return nil
}

// KindDetails is the configuration's keys of the wrong kind for the
// release m (docs/2026-10-23-design-overlay.md §3.4), each a block naming the key:
// an agent's key (actor.<n>.model, actor.<n>.tools) on an actor that is
// not an agent (not_an_agent); a tool key on a platform tool (reserved)
// or on a tool the bundle does not declare (unknown_tool,
// Manifest.BundleTools); tool.<t>.params.<p> where p is not one of the
// tool's parameters (unknown_param); two of the bundle's tools shown to
// the model by one name (duplicate_name, DuplicateToolNames). A name the
// release does not use at
// all (an actor it does not define) is not a kind error: it is the
// warning unused (catalog.CheckRevision).
func KindDetails(s AppSettings, m Manifest) []Detail {
	var details []Detail
	for _, name := range sortedKeys(s.Actors) {
		def, ok := m.Agents[name]
		if !ok || !def.IsActor() {
			continue
		}
		tuning := s.Actors[name]
		if tuning.Model != nil {
			details = append(details, FieldDetail("actor."+name+".model", "not_an_agent", fmt.Sprintf("%q is an actor that is not an agent: it calls no model", name)))
		}
		if len(tuning.Tools) > 0 {
			details = append(details, FieldDetail("actor."+name+".tools", "not_an_agent", fmt.Sprintf("%q is an actor that is not an agent: it loads no tool", name)))
		}
	}
	bundle := m.BundleTools()
	for _, name := range sortedKeys(s.Tools) {
		f := "tool." + name
		if ReservedToolName(name) {
			continue // toolSettingsDetails' reserved
		}
		params, ok := bundle[name]
		if !ok {
			details = append(details, FieldDetail(f, "unknown_tool", fmt.Sprintf("the bundle declares no tool %q", name)))
			continue
		}
		for _, p := range sortedKeys(s.Tools[name].Params) {
			if !slices.Contains(params, p) {
				details = append(details, FieldDetail(f+".params."+p, "unknown_param", fmt.Sprintf("tool %s has no parameter %q", name, p)))
			}
		}
	}
	return append(details, DuplicateToolNames(bundle, s.Tools)...)
}

// SessionParams is the snapshot a session pins at creation: the var values
// (the settings' value, else the bundle's default: ResolveVars), the
// caller's inputs, the resolved model config per agent
// name (so the model never changes mid-conversation), and the settings'
// lifetime per agent name (so a spawned child lives by the settings, not
// only the roots), the host modules the bundle imports, the tool policy
// per agent name, and, when a policy pins signatures, the parameter-schema
// hash of every registry tool those agents resolved.
type SessionParams struct {
	Vars      map[string]string         `json:"vars"`
	Inputs    json.RawMessage           `json:"inputs,omitempty"`
	Models    map[string]ModelConfig    `json:"models,omitempty"`
	Lifetimes map[string]LifetimeConfig `json:"lifetimes,omitempty"`
	// Imports is the host modules the bundle imports (Manifest.Imports),
	// pinned at creation: the declaration is the grant, and a session of a
	// bundle whose import the environment refuses is never created. The
	// sandbox resolves only a module listed here.
	Imports []string `json:"imports,omitempty"`
	// Guardrails is the tool policy per agent name (settings.guardrails,
	// or agents.<name>.guardrails); an agent with none is unguarded.
	Guardrails map[string]GuardrailsConfig `json:"guardrails,omitempty"`
	// Tools is name → SchemaHash of the registry tools resolved at
	// creation for the agents whose policy pins signatures.
	Tools map[string]string `json:"tools,omitempty"`
	// Budget is the settings' budget policy (§10): the mode thresholds, the
	// overage allowance, onExhausted and the conserve share, pinned so a
	// running session's policy never changes (domain.BudgetOf).
	Budget *BudgetConfig `json:"budget,omitempty"`
	// Supervisor is the settings' supervisor policy (§7.8), pinned like the
	// budget (domain.SupervisorOf); nil = observe.
	Supervisor *SupervisorConfig `json:"supervisor,omitempty"`
	// Loop is the settings' loop policy, pinned like the budget; nil =
	// the defaults (LoopSettings).
	Loop *LoopSettings `json:"loop,omitempty"`
	// Prompts is every prompt the bundle declares, by "<source>:<id>",
	// resolved once at creation through its own source and pinned with its
	// text: a session never reads a prompt again (model.md §6 "Prompts").
	Prompts map[string]PinnedPrompt `json:"prompts,omitempty"`
	// ToolDefs is the bundle's tools the session's document tunes
	// (tool.{name}, the revision's configuration with a replay's overlay
	// over it), by declared name: the host puts each over the bundle tool
	// of that name (ToolTuning.Over), never over a registry or platform
	// tool, and shows it to the model by its Name when it has one (the loop
	// routes a call to that name back to the declared tool).
	ToolDefs map[string]ToolTuning `json:"tool_defs,omitempty"`
	// ActorTools is actor.{name}.tools by definition name: a tool an
	// agent's entry sets false is not offered to it, nor may it be called;
	// true leaves the agent's tools as its definition declares them.
	ActorTools map[string]map[string]bool `json:"actor_tools,omitempty"`
	// Overlay and Until are what a fresh session was opened with (model.md
	// §2.12 "An overlay", "An until"), recorded so its view says what ran;
	// a fork records its own in ForkParams. What runs is the pins above
	// (prompts, models, tool_defs, vars) and the session's caps.
	Overlay Overlay `json:"overlay,omitempty"`
	Until   *Until  `json:"until,omitempty"`
	// Intercepts is the session's table of intercepts (model.md §2.12
	// "Intercepts"): who answers its model calls, its tools, its module
	// methods and its http calls, a fork's and a fresh replay's alike; Seed
	// seeds its randomness (SeededFor) and Scenario steers its generated
	// answers. A fork writes its own, never its origin's.
	Intercepts Intercepts `json:"intercepts,omitempty"`
	Seed       *int64     `json:"seed,omitempty"`
	Scenario   string     `json:"scenario,omitempty"`
	// Roles is who may self-join which participant role, by audience or
	// attribute (AppSettings.RoleAdmits), pinned like the budget. A
	// session pinned before attribute admission reads the same: an
	// audience entry is a bare string either way.
	Roles map[string][]Admit `json:"roles,omitempty"`
	// Uses is the resource modules the app declared, each with the
	// declaration its module accepted (ModuleCatalog.Accept), pinned so a
	// running session keeps what it was created with
	// (docs/2026-10-04-design-resource.md §2 "The pinned definition records what the
	// app uses"). Absent: the app uses none.
	Uses map[string]json.RawMessage `json:"uses,omitempty"`
	// Sources is what the session's plan read beyond its revision's
	// document (PlanSources), pinned with the definition: an overlay over
	// the session's own revision (a fork's, an import's) plans from these,
	// never from the live fleet and node.
	Sources *PlanSources `json:"sources,omitempty"`
	// May is what each participant role may do across the modules
	// (Manifest.ModuleGrants), pinned with Uses.
	May map[string][]string `json:"may,omitempty"`
	// Artifacts is the settings' caps on the bundle's named-artifact kinds
	// (AppSettings.Artifacts), pinned so the artifacts module reads the
	// session's, never the catalog.
	Artifacts map[string]ArtifactLimits `json:"artifacts,omitempty"`
	// Exposure is the http module each exposed instanced root's instances
	// carry (AppSettings.ExposureOf), by the root's name, and RootCaps the
	// settings' actor and subtree caps a root takes (AppSettings.Caps),
	// pinned when the bundle has instanced roots: a root instance opened
	// later is made as the session's first roots were (a singleton's are
	// stamped on its row at creation). An internal instanced root has no
	// entry: its instances carry none.
	Exposure map[string]HTTPConfig `json:"exposure,omitempty"`
	RootCaps []Cap                 `json:"root_caps,omitempty"`
	// AgentCaps is the settings' caps by definition name
	// (agents.<name>.caps), pinned so an actor of that definition takes
	// them whenever it is made: a root at creation or when its instance
	// opens, a child at its spawn (CapsFor). The engine reads them here,
	// never from the catalog.
	AgentCaps map[string][]Cap `json:"agent_caps,omitempty"`
	// Anonymous is whether the settings it was opened under admitted the
	// anonymous audience: the session keeps that admission whatever the app
	// publishes later (settings are frozen by app version), and an anonymous
	// caller of the session is refused 401 or 403 by it (Identity.Refusal).
	Anonymous bool `json:"anonymous,omitempty"`
	// HTTP is the bundle's endpoints merged with the settings' values
	// (PinHTTP), references kept: a running session never sees a changed
	// URL or credential reference.
	HTTP map[string]HTTPEndpointPin `json:"http,omitempty"`
	// Settings is the session level of the configuration
	// (docs/configuration-model.md §5): the values the open gave for keys
	// tagged session (CheckSessionSettings), by flat key, read through
	// Resolve over the revision's. Absent: none.
	Settings SessionSettings `json:"settings,omitempty"`
	// Node is arbor:node's policy (capabilities["arbor:node"]), pinned when
	// the bundle imports the module: the module acts with these scopes on
	// these apps for the session's life and never reads the catalog for
	// them (docs/2026-10-11-design-node.md §1). Nil when the bundle does not import it.
	Node *NodePolicy `json:"node,omitempty"`
}

// ParamsOf decodes a session's pinned params; a session without any (or
// with params that do not decode) reads as the zero params.
func ParamsOf(s Session) SessionParams {
	var p SessionParams
	if len(s.Params) > 0 {
		_ = json.Unmarshal(s.Params, &p)
	}
	return p
}

// StampLifetime puts the lifetime keys pinned for the named agent into its
// modules' lifetime host module, key by key over what the bundle declared
// (StampLifetimeModule); with nothing pinned for that name the modules are
// left alone.
func (p SessionParams) StampLifetime(name string, modules map[string]json.RawMessage) error {
	cfg, ok := p.Lifetimes[name]
	if !ok {
		return nil
	}
	return StampLifetimeModule(modules, cfg)
}

// CapsFor is a copy of the caps the session pinned for actors of the named
// definition (agents.<name>.caps); nil when none.
func (p SessionParams) CapsFor(name string) []Cap {
	return CloneCaps(p.AgentCaps[name])
}

// Instruction reference kinds. An AgentDef's Instructions is a literal
// unless it starts with one of these prefixes.
const (
	InstructionLiteral = ""
	InstructionVar     = "var"    // "var:NAME": the pinned var's value
	InstructionPrompt  = "prompt" // "prompt:SOURCE:ID[@REF]": the prompt pinned at creation (SessionParams.Prompts)
)

// InstructionRef classifies an instructions string: the reference kind and
// its target, or InstructionLiteral with the string itself.
func InstructionRef(instr string) (kind, ref string) {
	if rest, ok := strings.CutPrefix(instr, InstructionVar+":"); ok {
		return InstructionVar, rest
	}
	if rest, ok := strings.CutPrefix(instr, InstructionPrompt+":"); ok {
		return InstructionPrompt, rest
	}
	return InstructionLiteral, instr
}

// ResolveInstructions turns an instructions string into the text the model
// sees: a var reference reads the session's pinned vars (not_found.var when
// absent), a prompt reference reads the session's pinned prompts
// (not_found.prompt when absent; a target that is no prompt id, like the
// legacy "prompt:care/x", is returned unchanged), and anything else is a
// literal.
func ResolveInstructions(instr string, params SessionParams) (string, error) {
	kind, ref := InstructionRef(instr)
	switch kind {
	case InstructionVar:
		v, ok := params.Vars[ref]
		if !ok {
			return "", NotFound("var", ref)
		}
		return v, nil
	case InstructionPrompt:
		if _, ok := ParsePromptReference(ref); !ok {
			return instr, nil
		}
		return params.PromptText(ref)
	default:
		return instr, nil
	}
}

// sortedKeys is a map's keys in order.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// RoleAdmits is the role map as a session pins it (SessionParams.Roles):
// for each role the bundle declares (ParticipantRoles), the admits that
// hold it, which decide who may self-join it (model.md §4
// "Participants"). A role the map leaves out admits nobody; a role the
// bundle does not declare is not carried (ValidateSettings refuses it).
func (s AppSettings) RoleAdmits(m Manifest) map[string][]Admit {
	out := map[string][]Admit{}
	declared := m.ParticipantRoles()
	for _, role := range sortedKeys(s.Roles) {
		if _, ok := declared[role]; !ok {
			continue
		}
		for _, a := range s.Roles[role] {
			if !slices.ContainsFunc(out[role], a.Equal) {
				out[role] = append(out[role], a)
			}
		}
	}
	return out
}

// ServedRoles is the roles a caller may open a session in: every role an
// exposed root's gate admits (Manifest.AdmittedRoles), in the exposed
// list's order and each gate's.
func (s AppSettings) ServedRoles(m Manifest) []string {
	var out []string
	for _, root := range m.ExposedRoots() {
		for _, r := range m.AdmittedRoles(root) {
			if !slices.Contains(out, r) {
				out = append(out, r)
			}
		}
	}
	return out
}

// AdmitsAnonymous is whether the app admits callers with no credentials:
// the role map admits the anonymous audience to a role an exposed root
// admits (ServedRoles). It is the anonymous rule of Identity.Refusal at the app's
// door (401 where it does not, 403 where it does) and what a session pins
// (SessionParams.Anonymous).
func (s AppSettings) AdmitsAnonymous(m Manifest) bool {
	for _, r := range s.ServedRoles(m) {
		if AdmitsAnonymousIn(s.Roles[r]) {
			return true
		}
	}
	return false
}

// gateRoles is the roles an open at root may take: the root's gate
// (Manifest.AdmittedRoles), or every role an exposed root admits
// (ServedRoles) when the open names no root.
func (s AppSettings) gateRoles(m Manifest, root string) []string {
	if root == "" {
		return s.ServedRoles(m)
	}
	return m.AdmittedRoles(root)
}

// RoleOf is the role a caller takes opening a session at root (the root
// it talks to): the first of the roles the root's gate admits that the
// role map admits id to (docs/2026-11-06-design-exposure.md D1: the gate is the
// actor's, the role map says who holds which role). ok is false when it
// admits id to none of them.
func (s AppSettings) RoleOf(m Manifest, root string, id Identity) (string, bool) {
	for _, r := range s.gateRoles(m, root) {
		if AdmitsIdentity(s.Roles[r], id) {
			return r, true
		}
	}
	return "", false
}

// OpenRole is the open rule (docs/2026-11-06-design-exposure.md D1): a caller may open
// a session at root when the role map puts them in a role the root's gate
// admits, and they take that role (RoleOf). A refusal is
// Identity.Refusal's, with the role as its detail: an anonymous caller is
// auth.unauthenticated at an app that admits no anonymous caller
// (AdmitsAnonymous); anyone else is auth.forbidden.
func (s AppSettings) OpenRole(m Manifest, root string, id Identity) (string, error) {
	if role, ok := s.RoleOf(m, root, id); ok {
		return role, nil
	}
	gate := s.gateRoles(m, root)
	why := fmt.Sprintf("the role map admits audience %q to no role root %q admits (%s)", id.Audience, root, strings.Join(gate, ", "))
	return "", As(id.Refusal(s.AdmitsAnonymous(m), why)).
		WithDetails(Detail{Field: "role", Code: "not_admitted", Message: "the role map puts the caller in no role the root's gate admits", Value: strings.Join(gate, ",")})
}

// CreatorRole is the role the session creator joins as at root: the role
// the open rule gives them (OpenRole), else, for an open the rule did not
// judge (a schedule's firing, a replay), the principal role.
func (s AppSettings) CreatorRole(m Manifest, root string, creator Identity) string {
	if role, ok := s.RoleOf(m, root, creator); ok {
		return role
	}
	return m.PrincipalRole()
}

// ArtifactLimits is one artifact kind's caps as settings set them
// (AppSettings.Artifacts; the artifacts module applies them): the bytes of
// one version and the live names of the kind in one scope. Zero fields
// take the module's defaults.
type ArtifactLimits struct {
	MaxBytes int `json:"max_bytes,omitempty" arbor:""`
	MaxCount int `json:"max_count,omitempty" arbor:""`
}

// LoopSettings is how the agent loop treats a model's output
// (settings.loop, pinned on the session).
type LoopSettings struct {
	// InterimText is what becomes of the text a model writes in a response
	// that also calls tools: InterimReply (the default) delivers it as a
	// `reply` outbox entry marked interim, before the tools run;
	// InterimDrop keeps it in the journal only, as before 2026-10-04.
	InterimText string `json:"interim_text,omitempty" arbor:""`
}

// The interim-text policies (LoopSettings.InterimText).
const (
	InterimReply = "reply"
	InterimDrop  = "drop"
)

// InterimTextOrDefault is the interim-text policy; a nil or empty setting
// is InterimReply.
func (s *LoopSettings) InterimTextOrDefault() string {
	if s == nil || s.InterimText == "" {
		return InterimReply
	}
	return s.InterimText
}

func (s LoopSettings) details(field string) []Detail {
	switch s.InterimText {
	case "", InterimReply, InterimDrop:
		return nil
	}
	return []Detail{FieldDetail(field+".interim_text", "enum", fmt.Sprintf("interim_text is %q or %q, not %q", InterimReply, InterimDrop, s.InterimText))}
}

// PlanSources is what a session's plan read beyond its revision's document
// (model.md §2.12 "An overlay"): the digest of that document
// (SettingsDigest), the node's base model the settings layered over, and
// each fleet provider the settings named, as the plan resolved them. A
// fork or an import that overlays the session's own revision plans from
// these, so it runs what the origin ran with the overlay's keys over it
// whatever the fleet and the node have become; the tools' schemas it
// carries are the origin's pins (SessionParams.Tools). The model APIs a
// node serves are not a source: they are what the node running the fork
// can call, checked there as its capabilities are.
type PlanSources struct {
	Settings  string                    `json:"settings,omitempty"`
	Base      *ModelConfig              `json:"base,omitempty"`
	Providers map[string]PinnedProvider `json:"providers,omitempty"`
}

// PinnedProvider is a fleet provider as a plan read it: its endpoint (a
// model config: API, base URL, credentials as written) and what it says
// of each model it lists that a configuration naming the model takes.
type PinnedProvider struct {
	Endpoint ModelConfig           `json:"endpoint"`
	Models   []PinnedProviderModel `json:"models,omitempty"`
}

// PinnedProviderModel is a listed model's defaults a configuration naming
// it takes (catalog.Provider.Resolve).
type PinnedProviderModel struct {
	ID            string                                `json:"id"`
	Reasoning     string                                `json:"reasoning,omitempty"`
	ContextWindow int                                   `json:"context_window,omitempty"`
	Options       map[string]map[string]json.RawMessage `json:"options,omitempty"`
}

// SettingsDigest is the SHA-256 (hex) of a settings document: s without
// its record's members (RecordKeys), in its JSON form. Two revisions that
// snapshot the same document have the same digest, whatever their number,
// node or time.
func SettingsDigest(s AppSettings) string {
	s.App, s.Version, s.UpdatedAt = "", 0, time.Time{}
	b, err := json.Marshal(s)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
