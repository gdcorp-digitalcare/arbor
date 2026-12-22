package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The capability sheet (docs/2026-10-07-design-drafter.md §2): one page per app and
// code release saying what the app is, what its actors do, who may use it,
// what a session takes, which prompts it reads, what it needs and what its
// configuration sets. Everything on it is generated from what the bundle
// declares and the configuration it runs on, so it cannot drift from the
// code. The console renders it; an agent reads its Markdown.

// The sheet's sections (SheetSection.Key), in the order the sheet has them.
const (
	SheetAbout         = "about"
	SheetActors        = "actors"
	SheetPeople        = "people"
	SheetSession       = "session"
	SheetPrompts       = "prompts"
	SheetNeeds         = "needs"
	SheetConfiguration = "configuration"
)

// Sheet is the capability sheet of one release of an app.
type Sheet struct {
	App     string
	Release string // the code release the sheet describes; "": the newest build of an app with no release yet
	// Revision is the revision whose configuration the sheet reads: the
	// app's newest; 0 when it reads the draft (SheetQuery.Draft) or the
	// app has no revision yet (the live record, else the defaults).
	Revision int
	Sections []SheetSection
	// Markdown is the whole sheet as Markdown (SheetMarkdown): what
	// `arbor release sheet` prints and an agent reads.
	Markdown string
}

// SheetSection is one part of the sheet: a title, prose (may be empty) and
// rows.
type SheetSection struct {
	Key, Title, Text string
	Rows             []SheetRow
}

// SheetRow is one line of a section: a label and its text, whether what it
// names is met (nil when the row is no check), and, where the row has
// parts, a small table of them (nil when none).
type SheetRow struct {
	Label, Text string
	OK          *bool
	Cells       map[string]string
}

// SheetQuery asks for the sheet of App: Release is the code release ("":
// the one the newest revision runs, else the draft's when Draft names
// one, else the newest release, else, for an app with builds and no
// release yet, its newest build, and the sheet's Release is ""); Draft
// reads the draft's configuration when the app has a draft.
type SheetQuery struct {
	App     string
	Release string
	Draft   bool
}

// SheetTool is one tool as the sheet lists it.
type SheetTool struct {
	Name, Description string
	Client            bool // runs on the client (clientTool())
}

// BundleTools is what a bundle's code offers that its manifest does not
// carry: per agent, the tools its own modules give (.tool(), clientTool()),
// and per skill, the tools it brings.
type BundleTools struct {
	Agents map[string][]SheetTool
	Skills map[string][]SheetTool
}

// SheetTools is what the node says of the tools an agent gets beyond its
// manifest: its bundle's tools, read from the release's code, and a
// resource module's tools as the module offers them to the agent under
// the declaration (module.Capability.Tools for that agent). The root wires
// it over the script host and the module registry.
type SheetTools interface {
	BundleTools(ctx context.Context, artifact []byte) (BundleTools, error)
	ModuleTools(ctx context.Context, app, module string, decl json.RawMessage, agent string, def domain.AgentDef) ([]SheetTool, error)
}

// CapabilitySheet is the sheet's one read (GET
// /v1/admin/apps/{app}/sheet, `arbor release sheet`). Operators only (the
// route's).
type CapabilitySheet struct {
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	Catalog  catalog.Store
	// Tools lists the tools beyond the manifest; nil: the sheet lists what
	// the manifest says (registry selectors, skills, modules) and no tool
	// descriptions.
	Tools SheetTools
	// Env probes this node's environment for the references an outbound
	// endpoint's settings name (EnvProbe); nil probes nothing.
	Env EnvProbe
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
}

// sheetFacts is what the sections are written from.
type sheetFacts struct {
	app      string
	release  catalog.Release
	build    catalog.Build
	m        domain.Manifest
	cfg      domain.AppSettings // redacted
	cfgFrom  string             // the configuration section's text
	cfgSet   bool               // false: no configuration, the app runs on the defaults
	reqs     catalog.AppRequirements
	versions map[string]int // a store prompt's version today, by declared id; 0 = the store cannot resolve it
	tools    BundleTools
}

// Do runs the query.
func (u CapabilitySheet) Do(ctx context.Context, q SheetQuery) (Sheet, error) {
	if err := requireApp(q.App); err != nil {
		return Sheet{}, err
	}
	if q.Release != "" && !domain.IsValidVersion(q.Release) {
		return Sheet{}, domain.Invalid("invalid release", domain.FieldDetail("release", "format.semver", "a release is a semver version (1.2.0)"))
	}
	revs, err := u.Catalog.ListRevisions(ctx, q.App)
	if err != nil {
		return Sheet{}, err
	}
	var newest *catalog.Revision
	if len(revs) > 0 {
		newest = &revs[len(revs)-1]
	}
	var draft *catalog.Draft
	if q.Draft {
		d, err := u.Catalog.GetDraft(ctx, q.App)
		switch {
		case err == nil:
			draft = &d
		case !domain.HasCode(err, "not_found"):
			return Sheet{}, err
		}
	}
	version := q.Release
	if version == "" && draft != nil {
		version = draft.Release
	}
	if version == "" && newest != nil {
		version = newest.ReleaseVersion
	}
	var rel catalog.Release
	var build catalog.Build
	if version == "" {
		rels, err := u.Catalog.ListReleases(ctx, q.App)
		if err != nil {
			return Sheet{}, err
		}
		if len(rels) > 0 {
			version = rels[len(rels)-1].Version
		} else if build, err = newestBuild(ctx, u.Catalog, q.App); err != nil {
			// an app being written has builds before its first release: the
			// sheet of the newest one (Release "")
			return Sheet{}, err
		}
	}
	if version != "" {
		var err error
		if rel, build, err = releaseBuild(ctx, u.Catalog, q.App, version); err != nil {
			return Sheet{}, err
		}
	}
	m, err := domain.ParseManifest(build.Manifest)
	if err != nil {
		return Sheet{}, err
	}
	f := sheetFacts{app: q.App, release: rel, build: build, m: m, cfgSet: true}
	out := Sheet{App: q.App, Release: rel.Version}
	switch {
	case draft != nil:
		f.cfg, f.cfgFrom = draft.Settings, "From the draft."
	case newest != nil:
		out.Revision = newest.Number
		f.cfg, f.cfgFrom = newest.Settings, "From revision "+catalog.RevisionName(newest.Number)+"."
		if !newest.HasSettings() {
			f.cfg, f.cfgSet = catalog.DefaultSettings(q.App, m), false
			f.cfgFrom = "Revision " + catalog.RevisionName(newest.Number) + " has no configuration: the app runs on the defaults (employees in every role)."
		}
	default:
		live, err := u.Catalog.GetAppSettings(ctx, q.App)
		switch {
		case err == nil:
			f.cfg, f.cfgFrom = live, "From the live configuration (no revision yet)."
		case domain.HasCode(err, "not_found"):
			f.cfg, f.cfgSet = catalog.DefaultSettings(q.App, m), false
			f.cfgFrom = "The app has no configuration yet: it runs on the defaults (employees in every role)."
		default:
			return Sheet{}, err
		}
	}
	f.cfg = domain.RedactSettings(f.cfg)
	prompts, err := u.Catalog.ListPrompts(ctx, q.App)
	if err != nil {
		return Sheet{}, err
	}
	f.reqs = catalog.RequirementsOf(u.Settings, m, f.cfg, prompts, capabilitiesOf(u.Capabilities))
	probeHTTP(ctx, u.Env, q.App, f.cfg, f.reqs.HTTP)
	if f.versions, err = u.promptVersions(ctx, q.App, m, f.cfg.Prompts); err != nil {
		return Sheet{}, err
	}
	if u.Tools != nil && len(build.Artifact) > 0 {
		// a bundle the node cannot evaluate (one not built with bundle())
		// describes as nothing, as the build's linter treats it
		if t, err := u.Tools.BundleTools(ctx, build.Artifact); err == nil {
			f.tools = t
		}
	}
	actors, err := u.actors(ctx, f)
	if err != nil {
		return Sheet{}, err
	}
	out.Sections = []SheetSection{about(f), actors, people(f), session(f), promptsSection(f), needs(f), configuration(f)}
	out.Markdown = SheetMarkdown(out)
	return out, nil
}

// promptVersions is the store version each declared prompt resolves to
// today under the overrides, by declared id (0: the store does not have
// it); prompts not read from the store are absent.
func (u CapabilitySheet) promptVersions(ctx context.Context, app string, m domain.Manifest, values map[string]domain.PromptValue) (map[string]int, error) {
	out := map[string]int{}
	for _, d := range m.PromptDecls() {
		choice := domain.ChoosePrompt(d, values)
		target := choice.Target
		if choice.Inline || target.Source != domain.PromptFromStore {
			continue
		}
		ref := target.Ref
		if ref == "" {
			ref = domain.PromptTagLatest
		}
		p, err := u.Catalog.ResolvePrompt(ctx, app, target.ID, ref)
		switch {
		case err == nil:
			out[d.ID] = p.Version
		case domain.HasCode(err, "not_found"):
			out[d.ID] = 0
		default:
			return nil, err
		}
	}
	return out, nil
}

// ---- about ----------------------------------------------------------------------------------

// readmeOf is the README.md shipped with the release: at the sources' root
// (where the console's README card reads it), else among the docs.
func readmeOf(b catalog.Build, m domain.Manifest) string {
	if b.Source != nil {
		if r, ok := b.Source.Files["README.md"]; ok {
			return r
		}
	}
	for _, p := range []string{"README.md", "docs/README.md"} {
		if r, ok := m.DocFiles[p]; ok {
			return r
		}
	}
	return ""
}

// newestBuild is the app's newest build, for the sheet of an app with no
// release yet; not_found.release when it has no build either.
func newestBuild(ctx context.Context, cat catalog.Store, app string) (catalog.Build, error) {
	rows, err := cat.ListBuilds(ctx, app)
	if err != nil {
		return catalog.Build{}, err
	}
	if len(rows) == 0 {
		return catalog.Build{}, domain.NotFound("release", app)
	}
	return cat.GetBuild(ctx, app, rows[len(rows)-1].Digest)
}

func about(f sheetFacts) SheetSection {
	rel := f.release.Version
	if f.release.Version == "" {
		rel = "no release yet: the newest build (" + f.build.Digest + ")"
	}
	if note := strings.TrimSpace(f.release.Note); note != "" {
		rel += ": " + note
	}
	return SheetSection{Key: SheetAbout, Title: "About", Text: readmeOf(f.build, f.m), Rows: []SheetRow{{Label: "release", Text: rel}}}
}

// ---- actors ---------------------------------------------------------------------------------

// agentOrder is the roots in their declared order, then every other
// definition by name.
func agentOrder(m domain.Manifest) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, r := range m.Roots {
		if _, ok := m.Agents[r]; ok && !seen[r] {
			out, seen[r] = append(out, r), true
		}
	}
	var rest []string
	for n := range m.Agents {
		if !seen[n] {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func (u CapabilitySheet) actors(ctx context.Context, f sheetFacts) (SheetSection, error) {
	sec := SheetSection{Key: SheetActors, Title: "Actors", Rows: []SheetRow{}}
	m := f.m
	roots := map[string]bool{}
	for _, r := range m.Roots {
		roots[r] = true
	}
	spawners := map[string][]string{} // template -> who spawns it
	for _, n := range agentOrder(m) {
		cfg, _, _ := domain.ModuleConfig[domain.SubagentsConfig](m.Agents[n].Modules, domain.ModuleSubagents)
		for _, t := range cfg.Templates {
			spawners[t.Template] = append(spawners[t.Template], n)
		}
	}
	used := m.UsedModules()
	sort.Strings(used)
	for _, name := range agentOrder(m) {
		def := m.Agents[name]
		cells := map[string]string{"kind": def.DefinitionKind()}
		var summary []string
		summary = append(summary, def.DefinitionKind())
		// what it is for, as the definition says of itself (describe)
		if d := def.Describe; d != nil {
			if text := strings.TrimSpace(d.Summary); text != "" {
				cells["description"] = clip(strings.Join(strings.Fields(text), " "), 240)
			} else if text := firstSentence(d.Description); text != "" {
				cells["description"] = text
			}
		}
		switch {
		case roots[name] && m.IsExposedRoot(name):
			cells["place"] = "exposed root"
		case roots[name]:
			cells["place"] = "internal root"
		case len(spawners[name]) > 0:
			cells["place"] = "template, spawned by " + strings.Join(spawners[name], ", ")
		default:
			cells["place"] = "template"
		}
		summary = append(summary, cells["place"])
		// the bundle's peer edges from this root (model.md §2.1)
		if peers := m.PeersOf(name); len(peers) > 0 {
			cells["peers"] = "may send to " + strings.Join(peers, ", ")
			summary = append(summary, cells["peers"])
		}
		if !def.IsActor() {
			if def.Model != "" {
				cells["model"] = "role " + def.Model
				if r, ok := m.Models[def.Model]; ok && r.Description != "" {
					cells["model"] += " (" + r.Description + ")"
				}
				summary = append(summary, "model role "+def.Model)
			} else {
				cells["model"] = "the app's model"
			}
			if instr := instructionsOf(def.Instructions, m); instr != "" {
				cells["instructions"] = instr
			}
		}
		if len(def.Participants) > 0 {
			cells["participants"] = strings.Join(def.Participants, ", ")
		}
		if def.Instance != "" && def.Instance != "singleton" {
			cells["instance"] = def.Instance
		}
		if def.EndsSession {
			// a root that may end its own session (model.md §7.5)
			cells["ends session"] = "yes: ctx.endSession, and the model's end_session tool for an agent"
			summary = append(summary, "ends its session")
		}
		if mods := modulesOf(def, used); mods != "" {
			cells["modules"] = mods
		}
		if sub, ok, _ := domain.ModuleConfig[domain.SubagentsConfig](def.Modules, domain.ModuleSubagents); ok && len(sub.Templates) > 0 {
			var parts []string
			for _, t := range sub.Templates {
				p := t.Template
				if t.When != "" {
					p += " (" + t.When + ")"
				}
				parts = append(parts, p)
			}
			cells["spawns"] = strings.Join(parts, "; ")
		}
		if tap, ok, _ := domain.ModuleConfig[domain.WiretapConfig](def.Modules, domain.ModuleWiretap); ok && tap.Source != "" {
			src := tap.Source
			if src == "*" {
				src = "every other root"
			}
			if tap.Descendants {
				src += " and its descendants"
			}
			cells["wiretaps"] = src
		}
		if ce, ok, _ := domain.ModuleConfig[domain.ClientEventsConfig](def.Modules, domain.ModuleClientEvents); ok && len(ce.Subtypes) > 0 {
			cells["client events"] = strings.Join(ce.Subtypes, ", ")
		}
		if docs, ok, _ := domain.ModuleConfig[domain.DocsConfig](def.Modules, domain.ModuleDocs); ok {
			d := "the bundle's docs"
			if len(docs.Paths) > 0 {
				d = strings.Join(docs.Paths, ", ")
			}
			if docs.Search {
				d += ", searchable"
			}
			cells["docs"] = d
		}
		if tc, ok, _ := domain.ModuleConfig[domain.ToolsConfig](def.Modules, domain.ModuleTools); ok && len(tc.Select) > 0 {
			cells["registry tools"] = strings.Join(tc.Select, ", ")
		}
		if len(def.Skills) > 0 {
			var parts []string
			for _, s := range def.Skills {
				p := s.Name
				if d := m.Skills[s.Name].Description; d != "" {
					p += " (" + d + ")"
				}
				if s.Loaded {
					p += ", loaded at start"
				}
				parts = append(parts, p)
			}
			cells["skills"] = strings.Join(parts, "; ")
		}
		if !def.IsActor() {
			if err := u.toolCells(ctx, f, name, def, used, cells); err != nil {
				return SheetSection{}, err
			}
		}
		if instr, ok := cells["instructions"]; ok {
			summary = append(summary, "instructions: "+instr)
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: name, Text: strings.Join(summary, " · "), Cells: cells})
	}
	return sec, nil
}

// toolCells adds a "tool <name>" cell per tool the agent's model is
// offered: its bundle's (.tool(), clientTool()), its skills', its
// modules'.
func (u CapabilitySheet) toolCells(ctx context.Context, f sheetFacts, name string, def domain.AgentDef, used []string, cells map[string]string) error {
	add := func(t SheetTool, from string) {
		d := firstSentence(t.Description)
		if d == "" {
			cells["tool "+t.Name] = "(" + from + ")"
			return
		}
		cells["tool "+t.Name] = d + " (" + from + ")"
	}
	for _, t := range f.tools.Agents[name] {
		if t.Client {
			add(t, "client")
		} else {
			add(t, "bundle")
		}
	}
	for _, s := range def.Skills {
		for _, t := range f.tools.Skills[s.Name] {
			add(t, "skill "+s.Name)
		}
	}
	if u.Tools == nil {
		return nil
	}
	for _, mod := range used {
		tools, err := u.Tools.ModuleTools(ctx, f.app, mod, f.m.Uses[mod], name, def)
		if err != nil {
			return err
		}
		for _, t := range tools {
			add(t, "module "+mod)
		}
	}
	return nil
}

// modulesOf is the resource modules the agent reaches (every one the app
// uses, for an agent; none for an actor, which reaches a module from its
// code through ctx.use and is listed by the app's uses).
func modulesOf(def domain.AgentDef, used []string) string {
	if def.IsActor() {
		return ""
	}
	return strings.Join(used, ", ")
}

// instructionsOf says what an agent's instructions are: the first line of
// a literal, the var it reads, or the prompt it reads with the first line
// of a shipped one.
func instructionsOf(instr string, m domain.Manifest) string {
	kind, ref := domain.InstructionRef(instr)
	switch kind {
	case domain.InstructionVar:
		return "the var " + ref
	case domain.InstructionPrompt:
		d, ok := domain.ParsePromptReference(ref)
		if !ok {
			return "prompt " + ref
		}
		switch d.Source {
		case domain.PromptFromFile:
			out := "prompt " + d.ID + " (shipped)"
			if text, ok := m.PromptFiles[d.ID]; ok {
				if first := firstLine(text); first != "" {
					out += ": " + first
				}
			}
			return out
		case domain.PromptFromStore:
			r := d.Ref
			if r == "" {
				r = domain.PromptTagLatest
			}
			return "prompt " + d.ID + " from the store at " + r
		default:
			out := "prompt " + d.ID + " from a service"
			if d.Ref != "" {
				out += " at " + d.Ref
			}
			return out
		}
	}
	return firstLine(instr)
}

// firstLine is a text's first non-empty line, at most 200 bytes.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return clip(line, 200)
		}
	}
	return ""
}

// firstSentence is a description's first sentence (to the first full stop
// followed by a space or the end), at most 240 bytes: what a tool is for,
// without the rules of its use the model reads.
func firstSentence(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if i := strings.Index(s, ". "); i >= 0 {
		s = s[:i+1]
	}
	return clip(s, 240)
}

// clip cuts s to at most n bytes on a rune boundary, marking the cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// ---- people ---------------------------------------------------------------------------------

func people(f sheetFacts) SheetSection {
	sec := SheetSection{Key: SheetPeople, Title: "People", Rows: []SheetRow{}}
	admits := f.cfg.RoleAdmits(f.m)
	roles := f.m.ParticipantRoles()
	for _, r := range f.reqs.Roles {
		role := roles[r.Role]
		var parts []string
		if r.Principal {
			parts = append(parts, "principal")
		}
		if role.Max > 0 {
			parts = append(parts, "at most "+strconv.Itoa(role.Max))
		}
		parts = append(parts, string(r.Join)+" join")
		if len(role.May) > 0 {
			parts = append(parts, "may "+strings.Join(role.May, ", "))
		}
		if as := admits[r.Role]; len(as) > 0 {
			names := make([]string, 0, len(as))
			for _, a := range as {
				names = append(names, a.String())
			}
			parts = append(parts, "admits "+strings.Join(names, ", "))
		} else {
			parts = append(parts, "no one is admitted to it")
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: r.Role, Text: strings.Join(parts, " · "), OK: boolRef(r.Admitted)})
	}
	for _, e := range f.m.Session.Exposed {
		sec.Rows = append(sec.Rows, SheetRow{Label: "exposed " + e.Root, Text: exposedSentence(f.cfg, f.m, e)})
	}
	return sec
}

func admitList(as []domain.Admit) string {
	if len(as) == 0 {
		return "no one"
	}
	names := make([]string, 0, len(as))
	for _, a := range as {
		names = append(names, a.String())
	}
	return strings.Join(names, ", ")
}

// exposedSentence says what an exposed root takes posts from (its gate's
// roles and who the role map admits to them, cfg's) and which signals its
// clients are shown when the entry sets any.
func exposedSentence(cfg domain.AppSettings, m domain.Manifest, e domain.ExposedRoot) string {
	s := "takes posts from " + strings.Join(m.AdmittedRoles(e.Root), ", ") + " (admitting " + admitList(cfg.ExposureAdmits(m, e.Root)) + ")"
	if e.Events != nil {
		var shown []string
		for _, sig := range []struct {
			name string
			on   *bool
		}{{"fallback", e.Events.Fallback}, {"retract", e.Events.Retract}, {"tool progress", e.Events.ToolProgress}} {
			if sig.on != nil {
				state := "hidden"
				if *sig.on {
					state = "shown"
				}
				shown = append(shown, sig.name+" "+state)
			}
		}
		s += "; " + strings.Join(shown, ", ")
	}
	return s
}

// ---- a session ------------------------------------------------------------------------------

func session(f sheetFacts) SheetSection {
	sec := SheetSection{Key: SheetSession, Title: "A session", Rows: []SheetRow{}}
	for _, k := range sortedSpecKeys(f.m.Inputs) {
		spec := f.m.Inputs[k]
		required := spec.Required || k == f.m.PartitionInput()
		sec.Rows = append(sec.Rows, SheetRow{Label: "input " + k, Text: specText(spec, required)})
	}
	for _, k := range sortedSpecKeys(f.m.Labels) {
		spec := f.m.Labels[k]
		text := specText(spec, spec.Required)
		if spec.Mutable {
			text += ", mutable"
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: "label " + k, Text: text})
	}
	part := "none: the app is not partitioned"
	if f.m.PartitionInput() != "" {
		from := f.m.PartitionFrom().OrDefault()
		if from == domain.PartitionFromInput {
			from = "the input"
		}
		part = "by the input " + f.m.PartitionInput() + ", its value from " + from
	}
	sec.Rows = append(sec.Rows, SheetRow{Label: "partition", Text: part})
	return sec
}

func sortedSpecKeys(m map[string]domain.LabelSpec) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// specText is a declaration in words: its type, whether it is required,
// what it may be, what it is for.
func specText(spec domain.LabelSpec, required bool) string {
	parts := []string{spec.Type}
	if required {
		parts = append(parts, "required")
	}
	if len(spec.Enum) > 0 {
		parts = append(parts, "one of "+strings.Join(spec.Enum, ", "))
	}
	if spec.Pattern != "" {
		parts = append(parts, "matching "+spec.Pattern)
	}
	if spec.MaxLength > 0 {
		parts = append(parts, "at most "+strconv.Itoa(spec.MaxLength)+" bytes")
	}
	if spec.Description != "" {
		parts = append(parts, spec.Description)
	}
	return strings.Join(parts, ", ")
}

// ---- prompts --------------------------------------------------------------------------------

func promptsSection(f sheetFacts) SheetSection {
	sec := SheetSection{Key: SheetPrompts, Title: "Prompts", Rows: []SheetRow{}}
	for _, p := range f.reqs.Prompts {
		cells := map[string]string{"source": p.Source}
		if p.Ref != "" {
			cells["ref"] = p.Ref
		}
		var text string
		if p.Override != "" {
			cells["override"] = p.Override
			text = "overridden: " + p.Override
		} else {
			switch p.Source {
			case domain.PromptFromFile:
				text = "shipped with the bundle (prompts/" + p.ID + ".md)"
				if !p.Default {
					text = "a shipped prompt the bundle does not carry (prompts/" + p.ID + ".md)"
				}
			case domain.PromptFromStore:
				ref := p.Ref
				if ref == "" {
					ref = domain.PromptTagLatest
				}
				text = "from the store at " + ref
			default:
				text = "from a service"
				if p.Ref != "" {
					text += " at " + p.Ref
				}
			}
		}
		if v, ok := f.versions[p.ID]; ok {
			if v > 0 {
				cells["version"] = strconv.Itoa(v)
				text += ", today v" + strconv.Itoa(v)
			} else {
				text += ", which the store does not have"
			}
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: p.ID, Text: text, OK: boolRef(p.Present), Cells: cells})
	}
	if len(sec.Rows) == 0 {
		sec.Text = "The bundle declares no prompts."
	}
	return sec
}

// ---- needs ----------------------------------------------------------------------------------

func needs(f sheetFacts) SheetSection {
	sec := SheetSection{Key: SheetNeeds, Title: "Needs", Rows: []SheetRow{}}
	for _, v := range f.reqs.Vars {
		var parts []string
		if v.Required {
			parts = append(parts, "required "+v.Type)
		} else {
			parts = append(parts, "optional "+v.Type)
			if v.Default != nil {
				parts = append(parts, fmt.Sprintf("default %q", *v.Default))
			}
		}
		if v.Description != "" {
			parts = append(parts, v.Description)
		}
		switch {
		case v.Source == domain.VarFromSettings && v.Satisfied:
			parts = append(parts, "set")
		case v.Source == domain.VarFromSettings:
			parts = append(parts, "set to a value its declaration refuses")
		case v.Satisfied:
			parts = append(parts, "the default applies")
		default:
			parts = append(parts, "not set: set vars."+v.Name)
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: "var " + v.Name, Text: strings.Join(parts, "; "), OK: boolRef(v.Satisfied)})
	}
	for _, r := range f.reqs.Models {
		var text string
		switch {
		case r.Mapped:
			text = "mapped"
		case r.FallsBackTo == domain.ModelFallbackApp:
			text = "not mapped; its agents run on the app's model"
		case r.FallsBackTo == domain.ModelFallbackNode:
			text = "not mapped; its agents run on the node's model"
		default:
			text = "not mapped; falls back to the " + r.FallsBackTo + " role"
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: "model role " + r.Role, Text: text, OK: boolRef(catalog.UnmappedRoleWarning(r) == nil)})
	}
	for _, c := range f.reqs.Capabilities {
		if c.Status == catalog.CapabilityOK {
			continue // the import is the grant: nothing to provide
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: "capability " + c.Name, Text: c.Status + ": " + c.Detail, OK: boolRef(false)})
	}
	for _, h := range f.reqs.HTTP {
		sec.Rows = append(sec.Rows, SheetRow{Label: "endpoint " + h.Endpoint, Text: httpNeedText(h), OK: boolRef(h.Satisfied)})
	}
	for _, p := range f.reqs.Prompts {
		if p.Override == "" && p.Source == domain.PromptFromFile && p.Present {
			continue // shipped and read as shipped: nothing to provide
		}
		text := "resolves"
		if !p.Present {
			text = "does not resolve"
		}
		what := p.Source + ":" + p.ID
		if p.Ref != "" {
			what += "@" + p.Ref
		}
		if p.Override != "" {
			what = p.Override
		}
		sec.Rows = append(sec.Rows, SheetRow{Label: "prompt " + p.ID, Text: what + " " + text, OK: boolRef(p.Present)})
	}
	unmet := 0
	for _, r := range sec.Rows {
		if r.OK != nil && !*r.OK {
			unmet++
		}
	}
	switch {
	case len(sec.Rows) == 0:
		sec.Text = "Nothing to provide: the bundle declares no vars, model roles, imports needing a grant or prompts from a store or a service."
	case unmet == 0:
		sec.Text = "Everything is met."
	default:
		sec.Text = fmt.Sprintf("%d of %d not met.", unmet, len(sec.Rows))
	}
	return sec
}

func boolRef(b bool) *bool { return &b }
