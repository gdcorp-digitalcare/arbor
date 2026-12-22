package build

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/script"
)

// The bundle linter: rules over what the build already knows, run inside
// the pipeline. Two sources of facts: the esbuild metafile (every import of
// every source file, what was bundled and how big it is) and, once the
// bundle has been evaluated, the manifest and the modules the SDK attached
// to each agent (script.DescribeAgents). A rule is one function with a name,
// a severity and a doc string; an error blocks the build, a warning does not.
// It does not repeat what domain.ParseManifest validates (roots,
// instructions vars, wiretap sources, specs) or what the SDK throws at
// definition time.

// Lint stages: source rules run after esbuild, before the bundle is
// evaluated (an unknown host module would fail the evaluation with a far
// worse message); declared rules run on the manifest the bundle emitted,
// before it validates, for cross-references domain.ParseManifest also
// refuses but cannot place in the source; manifest rules run after the
// manifest validates.
const (
	LintStageSource   = "source"
	LintStageDeclared = "declared"
	LintStageManifest = "manifest"
)

// LintRule is one rule of the bundle linter.
type LintRule struct {
	Name     string // "<area>/<what>", the prefix of every message it emits
	Severity string // SeverityError blocks the build; SeverityWarning does not
	Stage    string // LintStageSource or LintStageManifest
	Doc      string // one paragraph: what it catches and why
	check    func(*lintFacts) []finding
}

// finding is one rule hit; the rule supplies the severity.
type finding struct {
	File    string
	Line    int
	Col     int
	Message string
	Fix     string // the text to write at the position instead, when the rule knows it
}

// LintRules lists every rule, in the order they run.
func LintRules() []LintRule {
	return append([]LintRule{
		{
			Name: "imports/unknown-host-module", Severity: SeverityError, Stage: LintStageSource,
			Doc: "An import from `arbor:<name>` where no such host module is registered on this node. " +
				"The sandbox would refuse it when the bundle loads. The import of a module that exists is its grant; " +
				"an environment that refuses it (the settings' capabilities) is named by the requirements check, not here.",
			check: lintUnknownHostModule,
		},
		{
			Name: "imports/bare-package", Severity: SeverityWarning, Stage: LintStageSource,
			Doc: "A bare package import (not relative, not `@arbor/sdk`, not `arbor:*`) that esbuild bundled. " +
				"Bundled dependencies are allowed; the warning names the package and what it adds to the bundle " +
				"so it is a choice, not an accident. The sandbox has no Node or browser globals, so a package " +
				"that expects them fails at run time.",
			check: lintBarePackage,
		},
		{
			Name: "hooks/state-in-parallel", Severity: SeverityWarning, Stage: LintStageSource,
			Doc: "A `.setState(` call inside the arguments of `Promise.all(` (or `allSettled`, `any`, `race`). " +
				"Each call replaces the state staged so far, so parallel branches that each set state race and " +
				"the last one wins. A source-text heuristic: it can flag a call that is safe (one branch sets " +
				"state) and misses state set through a helper defined elsewhere.",
			check: lintStateInParallel,
		},
		{
			Name: "actors/call-in-parallel", Severity: SeverityWarning, Stage: LintStageSource,
			Doc: "An actor's recorded call (`ctx.call(name, fn)`) inside the arguments of `Promise.all(` (or " +
				"`allSettled`, `any`, `race`). A resumed turn hands back recorded results by name in the order the " +
				"calls are made, and they are recorded in the order they finish: calls of one name made together can " +
				"come back swapped. Give each a distinct name, or make them one after the other. A source-text " +
				"heuristic, applied only to a bundle with an `actor()`; an agent has no `ctx.call` (its tools are its " +
				"recorded calls).",
			check: lintCallInParallel,
		},
		{
			Name: "vars/undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "Source reads `session.vars.NAME` (or `session.vars['NAME']`) and NAME is not in the bundle's " +
				"`vars`. Settings can only supply declared vars, so the read is always undefined. Instructions " +
				"naming a var (`fromVar`, `var:NAME`) are checked by the SDK and the manifest validation already. " +
				"Found by a regex over the source: a read through a destructured or aliased object is not seen.",
			check: lintUndeclaredVars,
		},
		{
			Name: "vars/default-type", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A var's `default` that its own spec refuses: not of the var's type (`'many'` for an integer), " +
				"outside its `enum`, not matching its `pattern`, or longer than its `max_length`. The default is " +
				"what every session runs on when settings set nothing, so it must be a value settings could set; " +
				"the manifest would be refused at publish (model.md §6 \"Defaults in the bundle\").",
			check: lintVarDefaultType,
		},
		{
			Name: "vars/unread", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A var the bundle declares that nothing reads: no agent's instructions (`fromVar('NAME')`) and no " +
				"`session.vars.NAME` in the source. An operator is asked to set it (or it carries a default) for " +
				"nothing. Found by the same regex as vars/undeclared: a read through a destructured or aliased " +
				"object is not seen.",
			check: lintVarUnread,
		},
		{
			Name: "inputs/undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "Source reads `session.inputs.NAME` (or `session.inputs['NAME']`) and NAME is not in the " +
				"bundle's `inputs`. A caller can only supply declared inputs. The same regex as vars/undeclared.",
			check: lintUndeclaredInputs,
		},
		{
			Name: "tools/duplicate-name", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "Two tools of one name on one agent across its modules (`.tool()`, `.use()`), or a script tool " +
				"named like one the runtime gives (`get_time`, or a reserved platform tool: spawn, send, join, close, " +
				"broadcast, set_label, set_status, note_*, recall, remember, tool_search/tool_load/tool_unload, supervisor.*). " +
				"The model would see two tools it cannot tell apart, and the runtime keeps its own platform tool " +
				"(the SDK refuses such a name at definition time; model.md §6).",
			check: lintDuplicateTool,
		},
		{
			Name: "tools/wire-name-collision", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "Two tools of one agent (the runtime's platform tools, or two of the bundle's own across " +
				"modules) whose names differ but encode to the same name on the wire (domain.WireToolName, " +
				"model.md §6: `.` becomes `__`, other characters are escaped). A provider could not tell the " +
				"calls apart; model.WireNamed already refuses such a request at call time, so this catches it " +
				"at build time instead.",
			check: lintWireNameCollision,
		},
		{
			Name: "tools/missing-description", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A module tool with an empty description. The description is what the model reads to decide " +
				"when to call it (`.tool()` already requires one; a `.use()` module does not).",
			check: lintToolDescription,
		},
		{
			Name: "wake/observer-with-instructions", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "An agent whose `wake.on` lists only `wiretap` (an observer) but that has instructions: every " +
				"batch of taps runs the model loop and spends a model call. Drop the instructions for a " +
				"script-only observer, or keep them if the observer is meant to think. An agent carrying the " +
				"`supervisor` marker (the SDK's `supervisor()`) is exempt: the supervisor is meant to think.",
			check: lintObserverWithInstructions,
		},
		{
			Name: "lifetime/in-bundle", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A module named `lifetime` or `http` on an agent. Those are settings (how long an agent lives, " +
				"how the outside reaches the entry); the host ignores them in a bundle.",
			check: lintSettingsModule,
		},
		{
			Name: "labels/looks-sensitive", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A declared label key matching (case-insensitive) email, phone, ssn, social, card, pan, cvv, " +
				"address, dob, birth, passport, license, iban or account. Labels are stored and queried in the " +
				"clear (session.labels, the forest view, settings); keep PII in payloads instead.",
			check: lintLabelsLooksSensitive,
		},
		{
			Name: "log/looks-sensitive", Severity: SeverityWarning, Stage: LintStageSource,
			Doc: "A `ctx.log(` call whose attrs object literal has a key matching the same list as " +
				"labels/looks-sensitive. Log attributes are exported to telemetry; keep PII out of them. " +
				"**Heuristic** over the source text: a quoted key or one built through a variable is not seen.",
			check: lintLogLooksSensitive,
		},
		{
			Name: "models/endpoint-in-bundle", Severity: SeverityWarning, Stage: LintStageDeclared,
			Doc: "An agent's model `defaults` naming `model`, `api` or `base_url`: a vendor model id or an endpoint " +
				"in the bundle. A bundle names a model role (`agent(name, { model: 'fast' })`, declared in " +
				"`bundle({ models })`) and settings map roles to models; `defaults` keeps generation knobs " +
				"(temperature, max tokens, reasoning). A `model` in defaults also overrides whatever settings map " +
				"the role to. (`base_url` is refused outright at publish.)",
			check: lintModelEndpointInBundle,
		},
		{
			Name: "prompts/missing-file", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A shipped prompt (`fromPrompt('id')`, `prompt:file:id`, or a `file:` declaration) with no " +
				"`prompts/<id>.md` in the app. The bundle ships every prompt's default text, so a session without " +
				"a settings override would have nothing to pin.",
			check: lintPromptMissingFile,
		},
		{
			Name: "prompts/ref-in-bundle", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A store prompt pinned at a ref by the bundle (`fromPrompt('id', { ref })`, `.prompts('store:id@stable')`, " +
				"`prompt:store:id@ref`). A bundle names no store version: declare the prompt with fromPrompt(id) and " +
				"give its value in the configuration (prompt.<id>: a store or file pointer, or {text}); the bundle " +
				"ships `prompts/<id>.md` as the default, so it never depends on anything outside itself " +
				"(docs/2026-10-23-design-overlay.md §3.3).",
			check: lintPromptRefInBundle,
		},
		{
			Name: "prompts/undeclared-ref", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "Instructions written as a literal `prompt:store:<id>` that no declaration names. The session " +
				"still pins it from the reference, and the store may have it; declare the prompt with fromPrompt(id) " +
				"and give its value in the configuration (prompt.<id>: a store or file pointer, or {text}), so the " +
				"prompt is listed and ships a default.",
			check: lintPromptUndeclaredRef,
		},
		{
			Name: "prompts/file-unused", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A `prompts/<id>.md` shipped with the app that nothing uses: no `fromPrompt('<id>')`, no " +
				"declaration, no `loadPrompt('<id>')` in the source. The build declares it anyway, so every session " +
				"pins text nobody reads.",
			check: lintPromptFileUnused,
		},
		{
			Name: "prompts/load-undeclared", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "A `loadPrompt('<id>')` (or `loadPrompt('<id>', { source: '<source>' })`) with the id (and source) " +
				"written literally, for a prompt the bundle does not declare (`fromPrompt('<id>')`, `.prompts('<id>')`, " +
				"or a shipped file). The session pins only declared prompts, so the call always throws. A call built " +
				"from variables is not seen.",
			check: lintPromptLoadUndeclared,
		},
		{
			Name: "participants/undeclared-role", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A root's `.participants([...])` (its gate) names a role the bundle's `session.roles` does not " +
				"declare (an app with no `session.roles` has the one implicit role, `user`). Nobody can hold that " +
				"role, so the root waits for a speaker who never comes; the manifest would be refused at publish " +
				"(model.md §4 \"Participants\").",
			check: lintUndeclaredRole,
		},
		{
			Name: "relay/undeclared-role", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A relay's kind whose audience names a role (`messages: { note: { for: { role: '<role>' } } }`, or a " +
				"member of a list: `for: [{ role: '<role>' }, ...]`) the bundle's `session.roles` does not declare, " +
				"or the relay's own `roles` do not list (docs/model.md §3 \"The relay\"). Nobody can hold that " +
				"role there, so the kind's entries for it reach no one.",
			check: lintRelayUndeclaredRole,
		},
		{
			Name: "participants/no-principal", Severity: SeverityError, Stage: LintStageManifest,
			Doc: "The bundle declares `session.roles` and no root admits the principal role (every root lists its " +
				"roles with `.participants()` and none names it). The principal is the participant turns derive " +
				"their identity from, typically the session's creator; with no root to talk to, what they post " +
				"reaches nobody.",
			check: lintNoPrincipalRoot,
		},
		{
			Name: "participants/role-unused", Severity: SeverityWarning, Stage: LintStageManifest,
			Doc: "A role in the bundle's `session.roles` that no root admits (`.participants([...])`; a root that " +
				"lists none admits the principal role). Someone may join in that role, but no agent hears them " +
				"or sees them in `ctx.participants`.",
			check: lintRoleUnused,
		},
		{
			Name: "session/none-exposed", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "The bundle has roots and exposes none (`bundle({ session: { exposed: [root, ...] } })`). The " +
				"exposed roots are the only ones the outside reaches (docs/2026-11-06-design-exposure.md D3): with none, no " +
				"caller has a way in, and the manifest would be refused at publish (domain's `required` on " +
				"`session.exposed`).",
			check: lintSessionNoneExposed,
		},
		{
			Name: "session/not-a-root", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "An entry of `session.exposed` that is not one of the bundle's roots. Only a root is exposed by " +
				"the declaration (a child is exposed by its parent's spawn); the manifest would be refused at " +
				"publish (domain's `not_root`).",
			check: lintExposedNotRoot,
		},
		{
			Name: "session/duplicate", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A root listed twice in `session.exposed`. Each exposed root is one entry, which carries its " +
				"signals; the manifest would be refused at publish (domain's `duplicate`).",
			check: lintExposedDuplicate,
		},
		{
			Name: "schedules/no-root", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A schedule (`bundle({ schedules: { <name>: { text, root } } })`) that names no root. A tick " +
				"posts to one root of the bundle, exposed or not (a schedule is Arbor's own); the manifest would " +
				"be refused at publish (domain's `required` on `schedules.<name>.root`).",
			check: lintScheduleNoRoot,
		},
		{
			Name: "schedules/unknown-root", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "A schedule whose `root` is not one of the bundle's roots. Its ticks would reach no one; the " +
				"manifest would be refused at publish (domain's `not_root`).",
			check: lintScheduleUnknownRoot,
		},
		{
			Name: "instance/not-a-root", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "An agent's `.instance(...)` other than `singleton` (or absent) on an agent that is not a root. " +
				"Only a root has instances, rows created on demand and keyed by participant, role, or label " +
				"(model.md §4 \"Route modes\"); the manifest would be refused at publish (domain's `not_root`).",
			check: lintInstanceNotRoot,
		},
		{
			Name: "instance/unknown-label", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "`.instance('label:<k>')` names a label the bundle's `labels` does not declare. The session has " +
				"no value to key the instance on, so the root could never be addressed; the manifest would be " +
				"refused at publish (domain's `unknown_label`).",
			check: lintInstanceUnknownLabel,
		},
		{
			Name: "principal/not-a-root", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "`.principal('opener')` on an agent that is not a root. A child acts for its parent's principal " +
				"unless its spawn's `for` says otherwise (docs/2026-11-10-design-connections.md §1); the manifest would be " +
				"refused at publish (domain's `not_root`).",
			check: lintPrincipalNotRoot,
		},
		{
			Name: "principal/shared-instance", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "`.principal('opener')` on a root instanced by role, label or key: a row everyone it admits " +
				"shares, which acts for no one person. Only a singleton root (its session's creator) or a " +
				"`participant`-mode root (the person whose instance it is) acts for its opener; the manifest " +
				"would be refused at publish (domain's `shared_instance`).",
			check: lintPrincipalSharedInstance,
		},
		{
			Name: "partition/unknown-input", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "`bundle({ session: { partition: '<input>' } })` names an input the bundle's `inputs` does not declare. The " +
				"partition is the value of a declared string input (model.md §2 \"The hierarchy\"); the manifest " +
				"would be refused at publish (domain's `unknown_input`).",
			check: lintPartitionUnknownInput,
		},
		{
			Name: "partition/not-string", Severity: SeverityError, Stage: LintStageDeclared,
			Doc: "`bundle({ session: { partition: '<input>' } })` names an input that is not a `string` input. A partition " +
				"value is a short string key; the manifest would be refused at publish (domain's `not_string`).",
			check: lintPartitionNotString,
		},
	}, append(append(append(append(append(append(skillRules(), artifactRules()...), clientToolRules()...), approvalRules()...), toolRules()...), moduleRules()...), memoryRules()...)...)
}

// lintFacts is what the rules read.
type lintFacts struct {
	entry   string
	imports []importFact
	// bytesInOutput per metafile input path: what each input added.
	bytesInOutput map[string]int
	sources       map[string]*sourceFile // the app's own files, by path relative to the app directory
	files         []string               // sorted keys of sources, entry first
	hostModules   []string

	// declared and manifest stages (declared: decoded, not yet validated)
	manifest *domain.Manifest
	agents   map[string][]script.ModuleInfo
	skills   map[string][]script.ToolInfo // the tools each skill carries (script.DescribeSkills)
	// implicitPromptFiles is the shipped prompt files the build declared
	// because the bundle did not (prompts.go).
	implicitPromptFiles map[string]bool
}

// importFact is one import statement of an app file, from the metafile.
type importFact struct {
	File     string // importer, relative to the app directory
	Spec     string // the specifier as written
	Path     string // what esbuild resolved it to (metafile path; the specifier for an external)
	External bool
}

// sourceFile is one app file: raw text, the text with comments blanked
// (strings kept), and with comments and string contents blanked; offsets
// agree across all three.
type sourceFile struct {
	raw, code, skeleton string
}

type metafile struct {
	Inputs map[string]struct {
		Imports []struct {
			Path     string `json:"path"`
			Kind     string `json:"kind"`
			External bool   `json:"external"`
			Original string `json:"original"`
		} `json:"imports"`
	} `json:"inputs"`
	Outputs map[string]struct {
		Inputs map[string]struct {
			BytesInOutput int `json:"bytesInOutput"`
		} `json:"inputs"`
	} `json:"outputs"`
}

// newLintFacts reads the metafile and the app's own source files under dir.
func newLintFacts(dir, entry, meta string, hostModules []string) (*lintFacts, error) {
	f := &lintFacts{entry: entry, bytesInOutput: map[string]int{}, sources: map[string]*sourceFile{}, hostModules: hostModules}
	var m metafile
	if meta != "" {
		if err := json.Unmarshal([]byte(meta), &m); err != nil {
			return nil, fmt.Errorf("build: read esbuild metafile: %w", err)
		}
	}
	for _, out := range m.Outputs {
		for p, in := range out.Inputs {
			f.bytesInOutput[p] += in.BytesInOutput
		}
	}
	for p, in := range m.Inputs {
		if !appFile(p) {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			continue
		}
		f.sources[p] = newSourceFile(string(raw))
		for _, imp := range in.Imports {
			spec := imp.Original
			if spec == "" {
				spec = imp.Path
			}
			f.imports = append(f.imports, importFact{File: p, Spec: spec, Path: imp.Path, External: imp.External})
		}
	}
	for p := range f.sources {
		f.files = append(f.files, p)
	}
	sort.Slice(f.files, func(i, j int) bool {
		if (f.files[i] == entry) != (f.files[j] == entry) {
			return f.files[i] == entry
		}
		return f.files[i] < f.files[j]
	})
	sort.SliceStable(f.imports, func(i, j int) bool { return f.imports[i].File < f.imports[j].File })
	return f, nil
}

// appFile reports whether a metafile input path is one of the app's own
// sources: inside the app directory, not under node_modules, not virtual.
func appFile(p string) bool {
	return !strings.HasPrefix(p, "../") && !strings.HasPrefix(p, "/") && !strings.Contains(p, ":") &&
		!strings.HasPrefix(p, "node_modules/") && !strings.Contains(p, "/node_modules/")
}

// lint runs the rules of one stage.
func lint(f *lintFacts, stage string) []Diagnostic {
	var out []Diagnostic
	for _, r := range LintRules() {
		if r.Stage != stage {
			continue
		}
		for _, x := range r.check(f) {
			out = append(out, Diagnostic{File: x.File, Line: x.Line, Col: x.Col, Severity: r.Severity, Rule: r.Name, Code: r.Name,
				Message: r.Name + ": " + x.Message, Fix: x.Fix})
		}
	}
	return out
}

// lintStage runs one stage into res: diagnostics, warnings as lines for the
// CLI, and a req.invalid error when any rule at error severity hit.
func lintStage(res *Result, f *lintFacts, stage string) error {
	var details []domain.Detail
	for _, d := range lint(f, stage) {
		res.Diagnostics = append(res.Diagnostics, d)
		if d.Severity == SeverityError {
			details = append(details, domain.FieldDetail("lint", d.Rule, d.Location()+": "+strings.TrimPrefix(d.Message, d.Rule+": ")))
		} else {
			res.Warnings = append(res.Warnings, d.Location()+": "+d.Message)
		}
	}
	if len(details) > 0 {
		return domain.Invalid("lint failed", details...)
	}
	return nil
}

// lintManifest is the manifest stage: the parsed manifest and the modules
// the SDK attached, read from the evaluated bundle. A bundle the describe
// step cannot read (not built with bundle()) lints on the manifest alone.
func lintManifest(ctx context.Context, l *script.Loader, res *Result, f *lintFacts, m domain.Manifest) error {
	f.manifest = &m
	agents, err := script.DescribeAgents(ctx, l, res.Bundle)
	if err == nil {
		f.agents = agents
	}
	if skills, err := script.DescribeSkills(ctx, l, res.Bundle); err == nil {
		f.skills = skills
	}
	return lintStage(res, f, LintStageManifest)
}

// Location renders "file:line:col" (or "file" with no position).
func (d Diagnostic) Location() string {
	if d.Line == 0 {
		return d.File
	}
	return fmt.Sprintf("%s:%d:%d", d.File, d.Line, d.Col)
}

// ---- rules -----------------------------------------------------------------

func lintUnknownHostModule(f *lintFacts) []finding {
	var out []finding
	for _, imp := range f.imports {
		if !strings.HasPrefix(imp.Spec, script.ModulePrefix) {
			continue
		}
		if contains(f.hostModules, imp.Spec) {
			continue
		}
		x := f.locateSpec(imp.File, imp.Spec)
		x.Message = fmt.Sprintf("%s is not a host module on this node: import from one that is (%s) or remove the import", imp.Spec, strings.Join(f.hostModules, ", "))
		out = append(out, x)
	}
	return out
}

func lintBarePackage(f *lintFacts) []finding {
	var out []finding
	seen := map[string]bool{}
	for _, imp := range f.imports {
		if imp.External || !isBare(imp.Spec) || appFile(imp.Path) {
			continue
		}
		pkg := packageName(imp.Spec)
		if pkg == "@arbor/sdk" || seen[imp.File+"\x00"+pkg] {
			continue
		}
		seen[imp.File+"\x00"+pkg] = true
		x := f.locateSpec(imp.File, imp.Spec)
		x.Message = fmt.Sprintf("package %q is bundled (%s in the bundle); keep it only if it needs no Node or browser globals (the sandbox has none), or remove the import", pkg, humanBytes(f.packageBytes(pkg, imp.Path)))
		out = append(out, x)
	}
	return out
}

var parallelCall = regexp.MustCompile(`\bPromise\s*\.\s*(all|allSettled|any|race)\s*\(`)
var setStateCall = regexp.MustCompile(`\.\s*setState\s*\(`)

// looksSensitiveName is the label/attribute key heuristic (§9 "Linter
// follow-ups from the data rules"): a case-insensitive substring match, so
// customer_email or billing_address still flags, by design.
var looksSensitiveName = regexp.MustCompile(`(?i)email|phone|ssn|social|card|pan|cvv|address|dob|birth|passport|license|iban|account`)

// ctxLogCall and objectKeyPattern are log/looks-sensitive's source-text
// heuristic: the attrs object literal of a ctx.log(level, msg, attrs) call.
var ctxLogCall = regexp.MustCompile(`\bctx\s*\.\s*log\s*\(`)
var objectKeyPattern = regexp.MustCompile(`\b([A-Za-z_$][A-Za-z0-9_$]*)\s*:`)

func lintStateInParallel(f *lintFacts) []finding {
	var out []finding
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range parallelCall.FindAllStringSubmatchIndex(s.skeleton, -1) {
			open := m[1] - 1
			end := matchParen(s.skeleton, open)
			for _, c := range setStateCall.FindAllStringIndex(s.skeleton[open:end], -1) {
				at := open + c[0] + strings.Index(s.skeleton[open+c[0]:], "setState")
				line, col := position(s.raw, at)
				out = append(out, finding{File: file, Line: line, Col: col,
					Message: fmt.Sprintf("setState inside Promise.%s(...): parallel branches each replace the staged state and the last one wins; set state once after the promises settle", s.skeleton[m[2]:m[3]])})
			}
		}
	}
	return out
}

// recordedCall is an actor's ctx.call: a .call( whose first argument is a
// string literal (`fn.call(this, ...)` takes no string first).
var recordedCall = regexp.MustCompile("\\.\\s*call\\s*\\(\\s*['\"`]")

func lintCallInParallel(f *lintFacts) []finding {
	if !f.hasActors() {
		return nil
	}
	var out []finding
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range parallelCall.FindAllStringSubmatchIndex(s.skeleton, -1) {
			open := m[1] - 1
			end := matchParen(s.skeleton, open)
			for _, c := range recordedCall.FindAllStringIndex(s.skeleton[open:end], -1) {
				at := open + c[0] + strings.Index(s.skeleton[open+c[0]:], "call")
				line, col := position(s.raw, at)
				out = append(out, finding{File: file, Line: line, Col: col,
					Message: fmt.Sprintf("ctx.call inside Promise.%s(...): a resumed turn returns recorded results by name in call order, and calls made together record in the order they finish; name each one distinctly", s.skeleton[m[2]:m[3]])})
			}
		}
	}
	return out
}

// hasActors says the bundle declares an actor(). The source stage runs
// before the bundle is evaluated, so it reads the source: an import of
// actor from the SDK.
func (f *lintFacts) hasActors() bool {
	for _, file := range f.files {
		if actorImport.MatchString(f.sources[file].code) {
			return true
		}
	}
	return false
}

var actorImport = regexp.MustCompile(`\bactor\s*\(`)

func lintUndeclaredVars(f *lintFacts) []finding {
	return f.undeclaredSessionField("vars", f.manifest.Vars, "var", "settings can only supply declared vars")
}

func lintUndeclaredInputs(f *lintFacts) []finding {
	return f.undeclaredSessionField("inputs", f.manifest.Inputs, "input", "a caller can only supply declared inputs")
}

func lintVarDefaultType(f *lintFacts) []finding {
	var out []finding
	for _, k := range sortedKeys(f.manifest.Vars) {
		spec := f.manifest.Vars[k]
		if spec.Default == nil {
			continue
		}
		if ok, _, msg := spec.Check(*spec.Default); !ok {
			x := f.locateKey(k, "")
			x.Message = fmt.Sprintf("var %s: default %q %s; change the default to a value settings could set, or drop it", k, *spec.Default, msg)
			out = append(out, x)
		}
	}
	return out
}

func lintVarUnread(f *lintFacts) []finding {
	read := map[string]bool{}
	for _, def := range f.manifest.Agents {
		if kind, ref := domain.InstructionRef(def.Instructions); kind == domain.InstructionVar {
			read[ref] = true
		}
	}
	re := sessionFieldRe("vars")
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range re.FindAllStringSubmatch(s.code, -1) {
			read[m[1]+m[2]] = true
		}
	}
	var out []finding
	for _, k := range sortedKeys(f.manifest.Vars) {
		if read[k] {
			continue
		}
		x := f.locateKey(k, "")
		x.Message = fmt.Sprintf("var %s is declared but nothing reads it (no fromVar('%s'), no session.vars.%s); drop it or read it", k, k, k)
		out = append(out, x)
	}
	return out
}

// sessionFieldRe matches session.<field>.NAME and session.<field>['NAME'].
func sessionFieldRe(field string) *regexp.Regexp {
	return regexp.MustCompile(`\bsession\s*\??\.\s*` + field + `\s*(?:\??\.\s*([A-Za-z_$][\w$]*)|(?:\?\.)?\[\s*['"]([^'"]+)['"]\s*\])`)
}

func (f *lintFacts) undeclaredSessionField(field string, declared map[string]domain.LabelSpec, noun, why string) []finding {
	re := sessionFieldRe(field)
	var out []finding
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range re.FindAllStringSubmatchIndex(s.code, -1) {
			nameAt, name := m[2], ""
			if nameAt >= 0 {
				name = s.code[m[2]:m[3]]
			} else {
				nameAt, name = m[4], s.code[m[4]:m[5]]
			}
			if _, ok := declared[name]; ok {
				continue
			}
			line, col := position(s.raw, nameAt)
			out = append(out, finding{File: file, Line: line, Col: col,
				Message: fmt.Sprintf("session.%s.%s reads an undeclared %s; declare it in bundle({ %s }) (%s)", field, name, noun, field, why)})
		}
	}
	return out
}

// runtimeTools are the harmless built-ins the runtime gives every agent; the
// platform's capability tools are domain.ReservedToolName.
var runtimeTools = []string{"get_time"}

func lintDuplicateTool(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.agents) {
		owner := map[string]string{}
		for _, t := range runtimeTools {
			owner[t] = "the runtime"
		}
		for _, mod := range f.agents[name] {
			for _, t := range mod.Tools {
				prior, dup := owner[t.Name]
				if !dup && domain.ReservedToolName(t.Name) {
					prior, dup = "the runtime (a platform tool)", true
				}
				if !dup {
					owner[t.Name] = "module " + mod.Name
					continue
				}
				x := f.locateToolName(t.Name, !strings.HasPrefix(prior, "the runtime"), name)
				x.Message = fmt.Sprintf("tool %q on agent %q (module %s) is also offered by %s; rename this one", t.Name, name, mod.Name, prior)
				out = append(out, x)
			}
		}
	}
	return out
}

// lintWireNameCollision warns when two tools of one agent (the runtime's
// platform tools, or two of the bundle's own) have different Arbor names
// that encode to the same name on the wire (domain.WireToolName). Unlike
// tools/duplicate-name, it is a different-names-same-wire check: the model
// would offer two names it cannot tell apart once a provider sees them.
func lintWireNameCollision(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.agents) {
		type owned struct{ name, owner string }
		wire := map[string]owned{}
		for _, t := range runtimeTools {
			wire[domain.WireToolName(t)] = owned{t, "the runtime"}
		}
		for _, r := range domain.ReservedToolNames() {
			if strings.HasSuffix(r, "*") {
				continue // the supervisor's prefix, not a literal name
			}
			wire[domain.WireToolName(r)] = owned{r, "the runtime (a platform tool)"}
		}
		for _, mod := range f.agents[name] {
			for _, t := range mod.Tools {
				w := domain.WireToolName(t.Name)
				if prior, dup := wire[w]; dup && prior.name != t.Name {
					x := f.locateToolName(t.Name, !strings.HasPrefix(prior.owner, "the runtime"), name)
					x.Message = fmt.Sprintf("tool %q on agent %q (module %s) collides on the wire (%q) with %q (%s); rename this one", t.Name, name, mod.Name, w, prior.name, prior.owner)
					out = append(out, x)
					continue
				}
				wire[w] = owned{t.Name, "module " + mod.Name}
			}
		}
	}
	return out
}

func lintToolDescription(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.agents) {
		for _, mod := range f.agents[name] {
			for _, t := range mod.Tools {
				if strings.TrimSpace(t.Description) != "" {
					continue
				}
				x := f.locateToolName(t.Name, false, name)
				x.Message = fmt.Sprintf("tool %q on agent %q (module %s) has no description; add one: the model reads it to decide when to call the tool", t.Name, name, mod.Name)
				out = append(out, x)
			}
		}
	}
	return out
}

// alwaysWakes are the kinds that wake every agent whatever wake.on says.
var alwaysWakes = []string{"wiretap", "boot", "terminate", "wake"}

func lintObserverWithInstructions(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		def := f.manifest.Agents[name]
		raw, ok := def.Modules["wake"]
		if !ok || def.Instructions == "" || def.IsActor() {
			continue
		}
		if _, supervisor := def.Modules["supervisor"]; supervisor {
			continue // the supervisor wakes only on taps and is meant to think
		}
		var w struct {
			On []string `json:"on"`
		}
		if json.Unmarshal(raw, &w) != nil || !contains(w.On, "wiretap") {
			continue
		}
		observer := true
		for _, k := range w.On {
			if !contains(alwaysWakes, k) {
				observer = false
			}
		}
		if !observer {
			continue
		}
		x := f.locateAgent(name)
		x.Message = fmt.Sprintf("agent %q wakes only on wiretap but has instructions: every batch of taps runs the model; drop the instructions for a script-only observer", name)
		out = append(out, x)
	}
	return out
}

func lintSettingsModule(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		for _, mod := range []string{"lifetime", "http"} {
			if _, ok := f.manifest.Agents[name].Modules[mod]; !ok {
				continue
			}
			x, ok := f.locateFirst(regexp.MustCompile(`\bname\s*:\s*['"]`+mod+`['"]`), true)
			if !ok {
				x = f.locateAgent(name)
			}
			x.Message = fmt.Sprintf("agent %q carries a %s module, which the host ignores in a bundle; remove it and set %s in the app's settings", name, mod, mod)
			out = append(out, x)
		}
	}
	return out
}

// labelsKeys is the labels module's config, read generically so lint does
// not need the host's unexported labelsConfig (script/effects.go).
type labelsKeys struct {
	Keys map[string]domain.LabelSpec `json:"keys"`
}

func lintLabelsLooksSensitive(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		cfg, ok, err := domain.ModuleConfig[labelsKeys](f.manifest.Agents[name].Modules, "labels")
		if err != nil || !ok {
			continue
		}
		for _, key := range sortedKeys(cfg.Keys) {
			if !looksSensitiveName.MatchString(key) {
				continue
			}
			x := f.locateKey(key, name)
			x.Message = fmt.Sprintf("label %q on agent %q looks sensitive: labels are stored and queried in the clear; keep PII in payloads", key, name)
			out = append(out, x)
		}
	}
	return out
}

func lintLogLooksSensitive(f *lintFacts) []finding {
	var out []finding
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range ctxLogCall.FindAllStringSubmatchIndex(s.skeleton, -1) {
			open := m[1] - 1
			end := matchParen(s.skeleton, open)
			call := s.skeleton[open:end]
			for _, km := range objectKeyPattern.FindAllStringSubmatchIndex(call, -1) {
				key := call[km[2]:km[3]]
				if !looksSensitiveName.MatchString(key) {
					continue
				}
				line, col := position(s.raw, open+km[2])
				out = append(out, finding{File: file, Line: line, Col: col,
					Message: fmt.Sprintf("ctx.log attrs key %q looks sensitive: logs are exported to telemetry; keep PII out of ctx.log attrs", key)})
			}
		}
	}
	return out
}

// loadPromptCall is loadPrompt('<id>') or loadPrompt('<id>', { ... source:
// '<source>' ... }) with the id (and the source) literal, over the
// comment-free source.
var loadPromptCall = regexp.MustCompile(`\bloadPrompt\s*\(\s*['"]([a-z][a-z0-9_-]*)['"]\s*(?:,\s*\{[^}]*\bsource\s*:\s*['"](\w+)['"])?`)

// promptLoads is every literal loadPrompt call: key ("<source>:<id>", or
// the bare id of a call without a source) -> its first position.
func (f *lintFacts) promptLoads() (keys []string, at map[string]finding) {
	at = map[string]finding{}
	for _, file := range f.files {
		s := f.sources[file]
		for _, m := range loadPromptCall.FindAllStringSubmatchIndex(s.code, -1) {
			key := s.code[m[2]:m[3]]
			if m[4] >= 0 {
				key = domain.PromptKey(s.code[m[4]:m[5]], key)
			}
			if _, seen := at[key]; seen {
				continue
			}
			line, col := position(s.raw, m[0])
			at[key] = finding{File: file, Line: line, Col: col}
			keys = append(keys, key)
		}
	}
	return keys, at
}

// instructionPrompts is every agent's parsed prompt reference, by agent.
func (f *lintFacts) instructionPrompts() map[string]domain.PromptDecl {
	out := map[string]domain.PromptDecl{}
	for name, def := range f.manifest.Agents {
		if kind, target := domain.InstructionRef(def.Instructions); kind == domain.InstructionPrompt {
			if d, ok := domain.ParsePromptReference(target); ok {
				out[name] = d
			}
		}
	}
	return out
}

// locatePrompt finds where a prompt reference is written: the SDK helper
// call, the wire string, or a "source:id" declaration; else the agent (when
// given) or the entry.
func (f *lintFacts) locatePrompt(d domain.PromptDecl, agent string) finding {
	q := regexp.QuoteMeta(d.ID)
	helper := map[string]string{domain.PromptFromStore: "fromPrompt", domain.PromptFromFile: "(?:fromPromptFile|fromPrompt)"}[d.Source]
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`\b` + helper + `\s*\(\s*['"]` + q + `['"]`),
		regexp.MustCompile(`['"]prompt:` + regexp.QuoteMeta(d.Key()) + `[@'"]`),
		regexp.MustCompile(`['"]` + regexp.QuoteMeta(d.Key()) + `[@'"]`),
	} {
		if x, ok := f.locateFirst(re, false); ok {
			return x
		}
	}
	if agent != "" {
		return f.locateAgent(agent)
	}
	return f.atEntry()
}

func lintModelEndpointInBundle(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		raw := f.manifest.Agents[name].Defaults
		if len(raw) == 0 {
			continue
		}
		var d map[string]json.RawMessage
		if json.Unmarshal(raw, &d) != nil {
			continue
		}
		var named []string
		for _, k := range []string{"model", "api", "base_url"} {
			if _, ok := d[k]; ok {
				named = append(named, k)
			}
		}
		if len(named) == 0 {
			continue
		}
		x, ok := f.locateFirst(regexp.MustCompile(`\bdefaults\s*:\s*\{[^}]*\b(?:model|api|baseUrl|base_url)\s*:`), false)
		if !ok {
			x = f.locateAgent(name)
		}
		x.Message = fmt.Sprintf("agent %q names %s in its model defaults; remove it and name a model role instead (agent('%s', { model: 'fast' }) with bundle({ models })), which settings map to a model", name, strings.Join(named, ", "), name)
		out = append(out, x)
	}
	return out
}

func lintPromptRefInBundle(f *lintFacts) []finding {
	var out []finding
	for _, d := range f.manifest.PromptDecls() {
		if d.Source != domain.PromptFromStore || d.Ref == "" {
			continue
		}
		x := f.locatePrompt(d, "")
		x.Message = fmt.Sprintf("prompt %s is pinned at %q by the bundle; a bundle names no store version: declare the prompt with fromPrompt('%s') and give its value in the configuration (prompt.%s: a store or file pointer, or {text}), here prompt.%s: store:%s@%s, shipping prompts/%s.md as its default", d.Key(), d.Ref, d.ID, d.ID, d.ID, d.ID, d.Ref, d.ID)
		x.Fix = fmt.Sprintf("fromPrompt('%s')", d.ID)
		out = append(out, x)
	}
	return out
}

func lintPromptMissingFile(f *lintFacts) []finding {
	var out []finding
	skill := map[string]bool{} // a skill's prompt is skills/missing-prompt's
	for _, id := range f.manifest.SkillPromptIDs() {
		skill[id] = true
	}
	for _, d := range f.manifest.PromptDecls() {
		if d.Source != domain.PromptFromFile || skill[d.ID] {
			continue
		}
		if _, ok := f.manifest.PromptFiles[d.ID]; ok {
			continue
		}
		x := f.locatePrompt(d, "")
		x.Message = fmt.Sprintf("%s/%s.md is missing: add the file with the prompt's text, or change fromPrompt('%s') to name a prompt the app ships", PromptsDir, d.ID, d.ID)
		out = append(out, x)
	}
	return out
}

func lintPromptUndeclaredRef(f *lintFacts) []finding {
	declared := map[string]bool{}
	for _, d := range f.manifest.Prompts {
		declared[d.Key()] = true
	}
	refs := f.instructionPrompts()
	var out []finding
	for _, name := range sortedKeys(refs) {
		d := refs[name]
		if d.Source == domain.PromptFromFile || declared[d.Key()] {
			continue
		}
		x := f.locatePrompt(d, name)
		x.Message = fmt.Sprintf("agent %q references prompt %s, which the bundle does not declare; declare the prompt with fromPrompt('%s') and give its value in the configuration (prompt.%s: a store or file pointer, or {text}), shipping prompts/%s.md as its default", name, d.Key(), d.ID, d.ID, d.ID)
		out = append(out, x)
	}
	return out
}

func lintPromptFileUnused(f *lintFacts) []finding {
	used := map[string]bool{}
	for _, d := range f.instructionPrompts() {
		used[d.Key()] = true
	}
	loads, _ := f.promptLoads()
	for _, k := range loads {
		used[k] = true
	}
	for _, id := range f.manifest.SkillPromptIDs() {
		used[id] = true // a skill's rules
	}
	var out []finding
	for _, id := range sortedKeys(f.implicitPromptFiles) {
		if used[domain.PromptKey(domain.PromptFromFile, id)] || used[id] {
			continue
		}
		out = append(out, finding{File: PromptsDir + "/" + id + ".md",
			Message: fmt.Sprintf("%s/%s.md is shipped but nothing uses it: reference it with fromPrompt('%s') or loadPrompt('%s'), or delete it", PromptsDir, id, id, id)})
	}
	return out
}

func lintPromptLoadUndeclared(f *lintFacts) []finding {
	declared := map[string]bool{}
	for _, d := range f.manifest.PromptDecls() {
		declared[d.Key()] = true
		declared[d.ID] = true
	}
	keys, at := f.promptLoads()
	var out []finding
	for _, k := range keys {
		if declared[k] {
			continue
		}
		x := at[k]
		decl := k
		if !strings.Contains(k, ":") {
			decl = "prompt " + k
		}
		x.Message = fmt.Sprintf("loadPrompt reads %s, which the bundle does not declare: the session never pins it, so the call always throws; declare it with .prompts('%s')", decl, k)
		out = append(out, x)
	}
	return out
}

// lintDeclared is the declared stage: the manifest as the bundle emitted it,
// decoded but not validated. A manifest that does not decode lints nothing
// here; ParseManifest reports it.
func lintDeclared(res *Result, f *lintFacts, raw json.RawMessage) error {
	var m domain.Manifest
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	f.manifest = &m
	defer func() { f.manifest = nil }()
	return lintStage(res, f, LintStageDeclared)
}

func lintUndeclaredRole(f *lintFacts) []finding {
	var out []finding
	roles := f.manifest.ParticipantRoles()
	for _, name := range sortedKeys(f.manifest.Agents) {
		for _, role := range f.manifest.Agents[name].Participants {
			if _, ok := roles[role]; ok {
				continue
			}
			x, ok := f.locateFirst(regexp.MustCompile(`\.participants\s*\(\s*\[[^\]]*['"`+"`"+`]`+regexp.QuoteMeta(role)+`['"`+"`"+`]`), false)
			if !ok {
				x = f.locateAgent(name)
			}
			if len(f.manifest.Session.Roles) == 0 {
				x.Message = fmt.Sprintf("agent %q admits role %q, but the bundle declares no roles (its one role is %q); declare the roles in bundle({ session: { roles } })", name, role, domain.ImplicitParticipantRole)
			} else {
				x.Message = fmt.Sprintf("agent %q admits role %q, which session.roles does not declare (declared: %s); declare it in bundle({ session: { roles } }) or name a declared role", name, role, strings.Join(sortedKeys(roles), ", "))
			}
			out = append(out, x)
		}
	}
	return out
}

func lintRelayUndeclaredRole(f *lintFacts) []finding {
	var out []finding
	roles := f.manifest.ParticipantRoles()
	for _, name := range sortedKeys(f.manifest.Agents) {
		def := f.manifest.Agents[name]
		if !def.Relay {
			continue
		}
		for _, kind := range sortedKeys(def.RelayKinds) {
			for _, to := range def.RelayKinds[kind].For {
				if to.Role == "" {
					continue
				}
				_, inSession := roles[to.Role]
				inRelay := len(def.Participants) == 0 || slices.Contains(def.Participants, to.Role)
				if inSession && inRelay {
					continue
				}
				x, ok := f.locateFirst(regexp.MustCompile(`role\s*:\s*['"`+"`"+`]`+regexp.QuoteMeta(to.Role)+`['"`+"`"+`]`), false)
				if !ok {
					x = f.locateAgent(name)
				}
				if !inSession {
					x.Message = fmt.Sprintf("relay %q sends its %q messages to role %q, which session.roles does not declare (declared: %s); declare it or name a declared role", name, kind, to.Role, strings.Join(sortedKeys(roles), ", "))
				} else {
					x.Message = fmt.Sprintf("relay %q sends its %q messages to role %q, which is not one of its roles (%s); add it to the relay's roles or name one of them", name, kind, to.Role, strings.Join(def.Participants, ", "))
				}
				out = append(out, x)
			}
		}
	}
	return out
}

func lintNoPrincipalRoot(f *lintFacts) []finding {
	if len(f.manifest.Session.Roles) == 0 {
		return nil
	}
	principal := f.manifest.PrincipalRole()
	if principal == "" || len(f.manifest.RootsAdmitting(principal)) > 0 {
		return nil
	}
	x := f.locateKey("roles", "")
	x.Message = fmt.Sprintf("no root admits the principal role %q; add it to an exposed root's .participants([...])", principal)
	return []finding{x}
}

func lintRoleUnused(f *lintFacts) []finding {
	var out []finding
	principal := f.manifest.PrincipalRole()
	for _, role := range sortedKeys(f.manifest.Session.Roles) {
		if role == principal || len(f.manifest.RootsAdmitting(role)) > 0 {
			continue // an unheard principal is participants/no-principal
		}
		x := f.locateKey(role, "")
		x.Message = fmt.Sprintf("role %q is declared but no root admits it; list it in a root's .participants([...]) or drop it", role)
		out = append(out, x)
	}
	return out
}

// locateInstance finds .instance('<mode>') written literally in the sources;
// the agent's declaration otherwise.
func (f *lintFacts) locateInstance(agent, mode string) finding {
	re := regexp.MustCompile(`\.instance\s*\(\s*['"` + "`" + `]` + regexp.QuoteMeta(mode) + `['"` + "`" + `]`)
	if x, ok := f.locateFirst(re, false); ok {
		return x
	}
	return f.locateAgent(agent)
}

func lintSessionNoneExposed(f *lintFacts) []finding {
	if len(f.manifest.Roots) == 0 || len(f.manifest.Session.Exposed) > 0 {
		return nil
	}
	x, ok := f.locateFirst(regexp.MustCompile(`\bsession\s*:`), false)
	if !ok {
		x = f.locateKey("roots", "")
	}
	x.Message = fmt.Sprintf("the bundle exposes no root, so nobody outside can reach it; add session: { exposed: [%s] } to bundle({...}) with the roots the outside talks to", strings.Join(f.manifest.Roots, ", "))
	return []finding{x}
}

// rootNames is the bundle's roots, for a message.
func rootNames(m domain.Manifest) string {
	if len(m.Roots) == 0 {
		return "none"
	}
	return strings.Join(m.Roots, ", ")
}

// locateSchedule is the line of the declaration of schedule name, else the
// bundle's schedules key.
func (f *lintFacts) locateSchedule(name string) finding {
	re := regexp.MustCompile(`(^|[\s{,'"` + "`" + `])` + regexp.QuoteMeta(name) + `['"` + "`" + `]?\s*:\s*\{`)
	if x, ok := f.locateFirst(re, false); ok {
		return x
	}
	return f.locateKey("schedules", "")
}

func lintScheduleNoRoot(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Schedules) {
		if f.manifest.Schedules[name].Root != "" {
			continue
		}
		x := f.locateSchedule(name)
		x.Message = fmt.Sprintf("schedule %s names no root; a schedule posts to a root of the bundle; name one of %s as its root", name, rootNames(*f.manifest))
		out = append(out, x)
	}
	return out
}

func lintScheduleUnknownRoot(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Schedules) {
		root := f.manifest.Schedules[name].Root
		if root == "" || contains(f.manifest.Roots, root) {
			continue
		}
		x := f.locateSchedule(name)
		x.Message = fmt.Sprintf("schedule %s posts to %q, which is not a root of the bundle; name one of %s as its root", name, root, rootNames(*f.manifest))
		out = append(out, x)
	}
	return out
}

func lintExposedNotRoot(f *lintFacts) []finding {
	var out []finding
	for _, e := range f.manifest.Session.Exposed {
		if e.Root == "" || contains(f.manifest.Roots, e.Root) {
			continue
		}
		x := f.locateExposed(e.Root)
		x.Message = fmt.Sprintf("%q is exposed, but it is not a root; expose one of the bundle's roots (%s), or add it to bundle roots", e.Root, rootNames(*f.manifest))
		out = append(out, x)
	}
	return out
}

func lintExposedDuplicate(f *lintFacts) []finding {
	var out []finding
	seen := map[string]bool{}
	for _, e := range f.manifest.Session.Exposed {
		if e.Root == "" {
			continue
		}
		if seen[e.Root] {
			x := f.locateExposed(e.Root)
			x.Message = fmt.Sprintf("%q is exposed twice; list each root once (one entry carries its events)", e.Root)
			out = append(out, x)
		}
		seen[e.Root] = true
	}
	return out
}

// locateExposed is the session declaration's exposed key, else the entry.
func (f *lintFacts) locateExposed(root string) finding {
	if x, ok := f.locateFirst(regexp.MustCompile(`\bexposed\s*:`), false); ok {
		return x
	}
	return f.locateKey("session", "")
}

func lintInstanceNotRoot(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		def := f.manifest.Agents[name]
		if def.Instance == "" {
			continue
		}
		mode := domain.InstanceMode(def.Instance)
		if !mode.Valid() || !mode.Instanced() {
			continue // malformed is domain's own enum check
		}
		if contains(f.manifest.Roots, name) {
			continue
		}
		x := f.locateInstance(name, def.Instance)
		x.Message = fmt.Sprintf("agent %q declares .instance(%q), but only a root has instances; drop it or add %q to bundle roots", name, def.Instance, name)
		out = append(out, x)
	}
	return out
}

// locatePrincipal is agent's .principal('opener') call, or the agent.
func (f *lintFacts) locatePrincipal(agent string) finding {
	re := regexp.MustCompile(`\.principal\s*\(\s*['"` + "`" + `]opener['"` + "`" + `]`)
	if x, ok := f.locateFirst(re, false); ok {
		return x
	}
	return f.locateAgent(agent)
}

func lintPrincipalNotRoot(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		if f.manifest.Agents[name].Principal != domain.PrincipalOpener || contains(f.manifest.Roots, name) {
			continue
		}
		x := f.locatePrincipal(name)
		x.Message = fmt.Sprintf("agent %q declares .principal('opener'), but it is not a root: a child acts for its parent's principal, or for whom its spawn's for names; drop it or add %q to bundle roots", name, name)
		out = append(out, x)
	}
	return out
}

func lintPrincipalSharedInstance(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		def := f.manifest.Agents[name]
		if def.Principal != domain.PrincipalOpener || !contains(f.manifest.Roots, name) {
			continue
		}
		mode := def.InstanceMode()
		if !mode.Valid() || mode == domain.InstanceSingleton || mode == domain.InstanceParticipant {
			continue
		}
		x := f.locatePrincipal(name)
		x.Message = fmt.Sprintf("agent %q acts for its opener, but its rows are instanced by %s and shared by everyone they admit; use .instance('participant') for a row per person, or drop .principal('opener')", name, mode)
		out = append(out, x)
	}
	return out
}

func lintInstanceUnknownLabel(f *lintFacts) []finding {
	var out []finding
	for _, name := range sortedKeys(f.manifest.Agents) {
		def := f.manifest.Agents[name]
		label := domain.InstanceMode(def.Instance).Label()
		if label == "" {
			continue
		}
		if _, ok := f.manifest.Labels[label]; ok {
			continue
		}
		x := f.locateInstance(name, def.Instance)
		x.Message = fmt.Sprintf("agent %q is keyed by label %q, which the bundle does not declare; declare it in bundle({ labels: { %s: 'string' } })", name, label, label)
		out = append(out, x)
	}
	return out
}

func lintPartitionUnknownInput(f *lintFacts) []finding {
	p := f.manifest.PartitionInput()
	if p == "" {
		return nil
	}
	if _, ok := f.manifest.Inputs[p]; ok {
		return nil
	}
	x := f.locatePartition(p)
	x.Message = fmt.Sprintf("partition %q is not a declared input; declare it in bundle({ inputs: { %s: 'string' } })", p, p)
	return []finding{x}
}

func lintPartitionNotString(f *lintFacts) []finding {
	p := f.manifest.PartitionInput()
	spec, ok := f.manifest.Inputs[p]
	if p == "" || !ok || spec.Type == domain.LabelString {
		return nil
	}
	x := f.locatePartition(p)
	x.Message = fmt.Sprintf("partition %q is a %s input, and a partition is a string input; make %s a string input or partition on another one", p, spec.Type, p)
	return []finding{x}
}

// locatePartition is bundle({ partition: '<p>' }), or the entry.
func (f *lintFacts) locatePartition(p string) finding {
	if x, ok := f.locateFirst(regexp.MustCompile(`\bpartition\s*:\s*['"`+"`"+`]`+regexp.QuoteMeta(p)+`['"`+"`"+`]`), false); ok {
		return x
	}
	return finding{File: f.entry, Line: 1, Col: 1}
}

// ---- locating ----------------------------------------------------------------

// atEntry is the fallback position: the entry, no line.
func (f *lintFacts) atEntry() finding { return finding{File: f.entry} }

// locateSpec finds the quoted specifier in the importer.
func (f *lintFacts) locateSpec(file, spec string) finding {
	s, ok := f.sources[file]
	if !ok {
		return f.atEntry()
	}
	for _, q := range []string{"'", `"`, "`"} {
		if i := strings.Index(s.raw, q+spec+q); i >= 0 {
			line, col := position(s.raw, i)
			return finding{File: file, Line: line, Col: col}
		}
	}
	return finding{File: file}
}

// locateAgent finds agent('name' (or extend(..., { name: 'name' })).
func (f *lintFacts) locateAgent(name string) finding {
	q := regexp.QuoteMeta(name)
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`\bagent\s*(?:<[^>]*>)?\s*\(\s*['"` + "`" + `]` + q + `['"` + "`" + `]`),
		regexp.MustCompile(`\bname\s*:\s*['"]` + q + `['"]`),
	} {
		if x, ok := f.locateFirst(re, false); ok {
			return x
		}
	}
	return f.atEntry()
}

// locateToolName finds name: 'tool' in the sources: the last occurrence
// when last (the second definition of a duplicate), else the first; the
// agent's declaration when the name is not written literally.
func (f *lintFacts) locateToolName(tool string, last bool, agent string) finding {
	if x, ok := f.locateFirst(regexp.MustCompile(`\bname\s*:\s*['"]`+regexp.QuoteMeta(tool)+`['"]`), last); ok {
		return x
	}
	return f.locateAgent(agent)
}

// locateKey finds an object-literal key written as key: (bare identifier)
// or 'key':/"key": (quoted); the agent's declaration when it is not written
// literally (built through a variable).
func (f *lintFacts) locateKey(key, agent string) finding {
	if x, ok := f.locateFirst(regexp.MustCompile(`['"]?\b`+regexp.QuoteMeta(key)+`\b['"]?\s*:`), false); ok {
		return x
	}
	return f.locateAgent(agent)
}

// locateFirst finds re over the comment-free sources, entry first; with
// last, the final match of the last file that has one.
func (f *lintFacts) locateFirst(re *regexp.Regexp, last bool) (finding, bool) {
	var hit finding
	found := false
	for _, file := range f.files {
		s := f.sources[file]
		locs := re.FindAllStringIndex(s.code, -1)
		if len(locs) == 0 {
			continue
		}
		at := locs[0][0]
		if last {
			at = locs[len(locs)-1][0]
		}
		line, col := position(s.raw, at)
		hit, found = finding{File: file, Line: line, Col: col}, true
		if !last {
			break
		}
	}
	return hit, found
}

// position is the 1-based line and column (in characters) of a byte offset.
func position(src string, off int) (int, int) {
	line := 1 + strings.Count(src[:off], "\n")
	start := strings.LastIndex(src[:off], "\n") + 1
	return line, 1 + utf8.RuneCountInString(src[start:off])
}

// matchParen returns the offset just past the parenthesis closing the one
// at open in a skeleton (no comments or string contents), or len(s).
func matchParen(s string, open int) int {
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return len(s)
}

// newSourceFile blanks comments (code) and also string contents (skeleton)
// with spaces, keeping newlines and every offset. Template literals keep
// their ${...} code. Regex literals are not recognized: good enough for
// heuristics over app code.
func newSourceFile(raw string) *sourceFile {
	code, skel := []byte(raw), []byte(raw)
	blank := func(b []byte, i int) {
		if b[i] != '\n' {
			b[i] = ' '
		}
	}
	// stack of open template literals: brace depth inside each ${ }
	var tmpl []int
	n := len(raw)
	for i := 0; i < n; i++ {
		c := raw[i]
		inTmplText := len(tmpl) > 0 && tmpl[len(tmpl)-1] < 0
		if inTmplText {
			switch {
			case c == '\\' && i+1 < n:
				blank(skel, i)
				blank(skel, i+1)
				i++
			case c == '`':
				tmpl = tmpl[:len(tmpl)-1]
			case c == '$' && i+1 < n && raw[i+1] == '{':
				tmpl[len(tmpl)-1] = 0
				i++
			default:
				blank(skel, i)
			}
			continue
		}
		switch {
		case c == '/' && i+1 < n && raw[i+1] == '/':
			for ; i < n && raw[i] != '\n'; i++ {
				blank(code, i)
				blank(skel, i)
			}
		case c == '/' && i+1 < n && raw[i+1] == '*':
			end := strings.Index(raw[i+2:], "*/")
			stop := n
			if end >= 0 {
				stop = i + 2 + end + 2
			}
			for ; i < stop; i++ {
				blank(code, i)
				blank(skel, i)
			}
			i--
		case c == '\'' || c == '"':
			for i++; i < n && raw[i] != c && raw[i] != '\n'; i++ {
				if raw[i] == '\\' && i+1 < n {
					blank(skel, i)
					i++
				}
				blank(skel, i)
			}
		case c == '`':
			tmpl = append(tmpl, -1)
		case c == '{' && len(tmpl) > 0:
			tmpl[len(tmpl)-1]++
		case c == '}' && len(tmpl) > 0:
			if tmpl[len(tmpl)-1] == 0 {
				tmpl[len(tmpl)-1] = -1
			} else {
				tmpl[len(tmpl)-1]--
			}
		}
	}
	return &sourceFile{raw: raw, code: string(code), skeleton: string(skel)}
}

// ---- helpers ---------------------------------------------------------------

// isBare reports whether a specifier names a package: not relative, not
// absolute, not a host module.
func isBare(spec string) bool {
	return spec != "" && !strings.HasPrefix(spec, ".") && !strings.HasPrefix(spec, "/") && !strings.HasPrefix(spec, script.ModulePrefix)
}

// packageName is the package of a bare specifier: "a" of "a/b", "@s/a" of "@s/a/b".
func packageName(spec string) string {
	parts := strings.SplitN(spec, "/", 3)
	if strings.HasPrefix(spec, "@") && len(parts) >= 2 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

// packageBytes is what a package added to the bundle: every input under its
// node_modules directory, or the one resolved file when it lives elsewhere.
func (f *lintFacts) packageBytes(pkg, resolved string) int {
	marker := "node_modules/" + pkg + "/"
	i := strings.LastIndex(resolved, marker)
	if i < 0 {
		return f.bytesInOutput[resolved]
	}
	prefix := resolved[:i+len(marker)]
	total := 0
	for p, b := range f.bytesInOutput {
		if strings.HasPrefix(path.Clean(p)+"/", prefix) || strings.HasPrefix(p, prefix) {
			total += b
		}
	}
	return total
}

func humanBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
