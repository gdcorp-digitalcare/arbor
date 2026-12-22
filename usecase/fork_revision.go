package usecase

import (
	"context"
	"fmt"
	"slices"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// CodeForkIncompatible refuses a fork onto a revision whose manifest no
// longer has a definition an actor the fork copies runs (a root removed, a
// definition gone): the detail names each one.
const CodeForkIncompatible = "conflict.fork_incompatible"

// ForkPin is the definition a fork onto a revision runs: the revision's
// release and settings snapshot, pinned as CreateSession pins a session's
// (the params the settings decide, with the origin's inputs and pool), and
// the revision's number.
type ForkPin struct {
	Definition domain.Definition
	Revision   int
}

// ForkPinCmd is what a fork or an import onto a revision pins: the
// revision (or the label naming it now), the new session's id, the
// overlay put over the revision's document and the prompt pointers
// resolved already (CreateSessionCmd.Resolutions).
type ForkPinCmd struct {
	Revision    int
	Label       string
	ForkID      string
	Overlay     domain.Overlay
	Resolutions domain.PromptResolutions
	// Sources is what the origin's plan read beyond its revision's
	// document, set when the fork overlays the origin's own revision
	// (pinFork): the plan reads these, the tools keep the origin's pinned
	// schemas, and the revision here must snapshot the document the origin
	// ran (its digest); nil: a new plan from the live fleet and node.
	Sources *domain.PlanSources
	Tools   map[string]string
}

// ForkPinner resolves a revision or a label of an app into the definition a
// fork of origin runs (CreateSession implements it: the catalog is read
// here, in a use case, and never by the engine, which runs the fork's
// pinned definition).
type ForkPinner interface {
	PinFork(ctx context.Context, origin domain.Session, cmd ForkPinCmd) (ForkPin, error)
}

var _ ForkPinner = CreateSession{}

// PinFork resolves the named revision (or the revision the label names
// now) of origin's app and pins it for a fork through the one resolution
// path a new session takes (docs/2026-10-23-design-overlay.md §3.7): the revision's
// release and build, and params planned from its settings snapshot with
// cmd.Overlay over it, the origin's inputs, partition and budget pool
// (model.md §2.12 "Fork onto a revision"), the prompts resolved through
// cmd.Resolutions first. What would refuse a new session on that revision
// (a capability the node lacks, a crash risk, settings that do not satisfy
// the bundle, an overlay that does not fit it) refuses the fork.
func (u CreateSession) PinFork(ctx context.Context, origin domain.Session, cmd ForkPinCmd) (ForkPin, error) {
	rev, err := revisionOrLabel(ctx, u.Catalog, origin.App, cmd.Revision, cmd.Label)
	if err != nil {
		return ForkPin{}, err
	}
	pin, err := u.load(ctx, origin.App, rev)
	if err != nil {
		return ForkPin{}, err
	}
	manifest, settings := pin.manifest, settingsOf(origin.App, rev, pin.manifest)
	if src := cmd.Sources; src != nil && src.Settings != "" && src.Settings != domain.SettingsDigest(settings) {
		return ForkPin{}, domain.Invalid(fmt.Sprintf("an overlay goes over the document the origin ran, and revision r%d of %q here snapshots other settings: name a revision", rev.Number, origin.App),
			domain.FieldDetail("revision", "settings_differ", "the origin's revision is not this node's"))
	}
	if err := catalog.CheckCapabilities(u.Settings, manifest, settings, capabilitiesOf(u.Capabilities)); err != nil {
		return ForkPin{}, err
	}
	if err := catalog.CheckCrashRisk(manifest, settings); err != nil {
		return ForkPin{}, err
	}
	pinned := domain.ParamsOf(origin)
	entry, err := u.entryRootOf(ctx, origin)
	if err != nil {
		return ForkPin{}, err
	}
	if !slices.Contains(manifest.Roots, entry) {
		entry = "" // the revision renamed it: the fork talks to its first exposed root
	}
	plan, effective, err := u.plan(ctx, manifest, settings, cmd.Overlay, pinned.Settings, sessionRoot(manifest, entry), pinned.Inputs, cmd.Sources)
	if err != nil {
		return ForkPin{}, err
	}
	version := pin.release.Version
	if plan.params, err = u.pinSignatures(ctx, manifest, origin.App, version, cmd.ForkID, plan.params, cmd.Tools); err != nil {
		return ForkPin{}, err
	}
	if plan.params, err = u.pinPrompts(ctx, manifest, origin.App, effective.Prompts, cmd.Resolutions, plan.params); err != nil {
		return ForkPin{}, err
	}
	if plan.params, err = pinUses(u.Modules, manifest, plan.params); err != nil {
		return ForkPin{}, err
	}
	var pool int64
	if pinned.Budget != nil {
		pool = pinned.Budget.Pool()
	}
	if plan.params, err = pinPool(plan.params, pool); err != nil {
		return ForkPin{}, err
	}
	return ForkPin{Revision: rev.Number, Definition: domain.Definition{App: origin.App, Release: version, Revision: rev.Number,
		Partition: origin.Partition, Build: pin.build.Digest, Manifest: pin.build.Manifest, Params: plan.params}}, nil
}

// forkCompatible admits a fork onto target when every actor the fork
// copies still has its definition there: the declaration diff
// (catalog.DiffDeclarations) removes none of the copied roots, and the
// target manifest defines every copied actor's definition. Otherwise
// conflict.fork_incompatible, with one detail per removed root or missing
// definition and the declaration diff's roots.
func forkCompatible(origin domain.Session, target domain.Definition, agents []domain.Agent, copied map[string]bool) error {
	from, err := domain.ManifestOf(origin)
	if err != nil {
		return err
	}
	to, err := domain.ParseManifest(target.Manifest)
	if err != nil {
		return err
	}
	diff := catalog.DiffDeclarations(from, to)
	removedRoot := map[string]bool{}
	for _, r := range diff.Roots.Removed {
		removedRoot[r.Name] = true
	}
	var details []domain.Detail
	seen := map[string]bool{}
	for _, a := range agents {
		if !copied[a.ID] {
			continue
		}
		name := domain.DefinitionName(a)
		if seen[name] {
			continue
		}
		seen[name] = true
		switch {
		case a.ParentID == "" && removedRoot[name]:
			details = append(details, domain.Detail{Field: "roots", Code: "removed", Message: fmt.Sprintf("root %q is not a root of revision r%d", name, target.Revision), Value: name})
		case !hasAgentDef(to, name):
			details = append(details, domain.Detail{Field: "definitions", Code: "removed", Message: fmt.Sprintf("definition %q is not in revision r%d", name, target.Revision), Value: name})
		}
	}
	if len(details) == 0 {
		return nil
	}
	sort.SliceStable(details, func(i, j int) bool { return details[i].Value < details[j].Value })
	for _, r := range diff.Roots.Removed {
		details = append(details, domain.Detail{Field: "diff.roots.removed", Code: "removed", Message: r.Desc, Value: r.Name})
	}
	for _, r := range diff.Roots.Added {
		details = append(details, domain.Detail{Field: "diff.roots.added", Code: "added", Message: r.Desc, Value: r.Name})
	}
	return domain.Conflict(CodeForkIncompatible, fmt.Sprintf("revision r%d no longer runs every actor the fork copies", target.Revision)).
		WithDetails(details...).WithRetryable(false)
}

func hasAgentDef(m domain.Manifest, name string) bool {
	_, ok := m.Agents[name]
	return ok
}

// pinFork is pins.PinFork for a fork or an import of origin onto the
// revision cmd names; naming none (an overlay over the origin's own
// definition), onto the origin's own revision, whose document the origin
// was pinned from: the origin's pinned prompts are resolutions over cmd's
// own (a pointer the overlay leaves keeps the text the origin ran,
// whatever its tag names now), and the overlay the origin itself ran with
// (params.overlay, or its fork's or import's mark) is under cmd's, so the
// fork runs what the origin ran with cmd's keys over it: planned from the
// sources the origin's plan read (domain.PlanSources: the providers and the
// base model, the document's digest checked against the revision here) and
// the tools' schemas it pinned, never the live ones.
func pinFork(ctx context.Context, pins ForkPinner, origin domain.Session, cmd ForkPinCmd) (ForkPin, error) {
	if cmd.Revision == 0 && cmd.Label == "" {
		if origin.Revision <= 0 {
			return ForkPin{}, domain.Invalid("an overlay goes over a revision's document, and the origin names none: name a revision",
				domain.FieldDetail("revision", "required", "the origin's pin names no revision"))
		}
		cmd.Revision = origin.Revision
		p := domain.ParamsOf(origin)
		cmd.Resolutions = cmd.Resolutions.Over(domain.ResolutionsOf(p.Prompts))
		cmd.Overlay = originOverlay(origin).With(cmd.Overlay)
		cmd.Sources, cmd.Tools = p.Sources, p.Tools
	}
	return pins.PinFork(ctx, origin, cmd)
}

// originOverlay is the overlay a session was pinned with: its own
// (params.overlay), else its fork's or its import's mark's.
func originOverlay(s domain.Session) domain.Overlay {
	if o := domain.ParamsOf(s).Overlay; !o.Empty() {
		return o
	}
	if mark, ok := domain.ForkOf(s.Params); ok && !mark.Overlay.Empty() {
		return mark.Overlay
	}
	if mark, ok := domain.ImportOf(s.Params); ok && !mark.Overlay.Empty() {
		return mark.Overlay
	}
	return nil
}

// ResolvePrompts is what each prompt pointer of a revision's document (the
// revision named, else the one the label names now, else latest's) with
// overlay over it resolves to now, by declared prompt id: the one
// resolution path a session takes (pinPrompts over CreateSession.plan's
// document), without opening one. An evals run resolves its variants'
// pointers once, at its start, and hands each replay the answer
// (CreateSessionCmd.Resolutions). An inline text resolves nothing and is
// left out; of two declarations of one id the first by key answers; a
// pointer that does not resolve is its error (not_found.prompt,
// not_found.prompt_tag); an overlay that does not fit the release is
// req.invalid.overlay.
func (u CreateSession) ResolvePrompts(ctx context.Context, app string, revision int, label string, overlay domain.Overlay) (map[string]domain.PinnedPrompt, error) {
	if revision == 0 && label == "" {
		label = catalog.LabelLatest
	}
	rev, err := revisionOrLabel(ctx, u.Catalog, app, revision, label)
	if err != nil {
		return nil, err
	}
	pin, err := u.load(ctx, app, rev)
	if err != nil {
		return nil, err
	}
	if err := overlay.Check(pin.manifest, u.Settings); err != nil {
		return nil, err
	}
	effective, err := overlay.Effective(settingsOf(app, rev, pin.manifest))
	if err != nil {
		return nil, err
	}
	var out map[string]domain.PinnedPrompt
	for _, d := range pin.manifest.PromptDecls() {
		choice := domain.ChoosePrompt(d, effective.Prompts)
		if choice.Inline {
			continue
		}
		if _, done := out[d.ID]; done {
			continue
		}
		p, err := u.resolvePrompt(ctx, app, choice.Target, pin.manifest.PromptFiles)
		if err != nil {
			return nil, err
		}
		p.From = choice.From
		if out == nil {
			out = map[string]domain.PinnedPrompt{}
		}
		out[d.ID] = p
	}
	return out, nil
}
