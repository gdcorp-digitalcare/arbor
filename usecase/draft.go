package usecase

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// The draft (docs/2026-10-05-design-rollout.md §3): an app's pending changes to its
// configuration, code release, labels and ingresses, staged from any tab
// of the console, reviewed in one place and published as one revision. The
// console's only write to the configuration, the labels and the ingresses
// is the draft; PutAppSettings, PublishRevision and the label moves stay
// for the CLI, seeds and `arbor run`. Only operators (the route table's)
// reach these.

// GetDraft reads an app's draft (not_found.draft when it has none), its
// configuration redacted as GetAppSettings redacts.
type GetDraft struct {
	Coord catalog.Store
}

// Do runs the query.
func (u GetDraft) Do(ctx context.Context, app string) (catalog.Draft, error) {
	if err := requireApp(app); err != nil {
		return catalog.Draft{}, err
	}
	d, err := u.Coord.GetDraft(ctx, app)
	if err != nil {
		return catalog.Draft{}, err
	}
	d.Settings = domain.RedactSettings(d.Settings)
	return d, nil
}

// StageDraftCmd is the draft as the console puts it, whole.
type StageDraftCmd struct {
	App          string
	BaseSettings int
	BaseRevision int
	Settings     domain.AppSettings
	Release      string
	Labels       map[string]int
	// Ingresses is each ingress the draft writes, by name; nil deletes it.
	Ingresses map[string]*catalog.Ingress
	Note      string
	// By is who the keys it stages are staged by (Draft.Staged); "": the
	// caller's subject. A promote from an experiment names the quality
	// service.
	By string
}

// StageDraft creates or replaces an app's draft. The configuration's shape
// is validated as PutAppSettings validates it (a credential sent back as
// domain.Redacted keeps the value the draft, or else the live record,
// holds); what it needs of a release is the review's, since the draft may
// change the release too. The base is the store's check: one the live
// configuration or the newest revision moved past is conflict.draft_stale,
// its details naming the bases and the configuration fields that moved.
type StageDraft struct {
	Coord catalog.Store
	Clock domain.Clock
	// Settings is the configuration's walk, the components' sections
	// composed in (nil: the kernel's alone).
	Settings *domain.SettingsWalk
	// ModelAPIs lists the model APIs the node has a provider for, as for
	// PutAppSettings. Nil: domain.BuiltinModelAPIs.
	ModelAPIs func() []string
}

// Do runs the command and returns the stored draft, redacted.
func (u StageDraft) Do(ctx context.Context, cmd StageDraftCmd) (catalog.Draft, error) {
	// a draft may come before the app's first release: it names the app
	if err := domain.CheckAppName(cmd.App); err != nil {
		return catalog.Draft{}, err
	}
	if cmd.Settings.App != "" && cmd.Settings.App != cmd.App {
		return catalog.Draft{}, domain.Invalid("invalid draft", domain.FieldDetail("settings.app", "mismatch",
			fmt.Sprintf("settings name app %q; the draft is %q's", cmd.Settings.App, cmd.App)))
	}
	cmd.Settings.App = cmd.App
	if details := draftShapeDetails(cmd); len(details) > 0 {
		return catalog.Draft{}, domain.Invalid("invalid draft", details...)
	}

	// a redacted credential keeps what the draft holds, else the live record
	var prev *domain.AppSettings
	var before catalog.Draft // what the keys staged are told from
	if d, err := u.Coord.GetDraft(ctx, cmd.App); err == nil {
		before = d
		prev = &before.Settings
	} else if !domain.HasCode(err, "not_found") {
		return catalog.Draft{}, err
	} else if live, err := u.Coord.GetAppSettings(ctx, cmd.App); err == nil {
		before.Settings = live
		prev = &before.Settings
	} else if !domain.HasCode(err, "not_found") {
		return catalog.Draft{}, err
	}
	settings, err := domain.ResolveRedactedSettings(cmd.Settings, prev)
	if err != nil {
		return catalog.Draft{}, err
	}
	if err := validateShape(u.Settings, settings, modelAPIs(u.ModelAPIs)); err != nil {
		return catalog.Draft{}, err
	}
	// an ingress's outbound target names only the variables the node lists
	var outbound []domain.Detail
	for _, name := range sortedKeys(cmd.Ingresses) {
		if in := cmd.Ingresses[name]; in != nil {
			outbound = append(outbound, u.Settings.OutboundEnvRefDetails("ingresses."+name+".outbound.", in.Outbound)...)
		}
	}
	if len(outbound) > 0 {
		return catalog.Draft{}, domain.Invalid("invalid draft", outbound...)
	}
	settings.Version, settings.UpdatedAt = 0, time.Time{} // the record's bookkeeping, set at publish

	next := catalog.Draft{App: cmd.App, BaseSettings: cmd.BaseSettings, BaseRevision: cmd.BaseRevision,
		Settings: settings, Release: cmd.Release, Labels: cmd.Labels, Ingresses: cmd.Ingresses, Note: cmd.Note,
		UpdatedBy: domain.IdentityFrom(ctx).Subject, UpdatedAt: u.Clock.Now()}
	// the keys whose value this put changes are stamped; the others keep
	// who staged them
	next.Staged = catalog.StampStaged(before.Staged, catalog.StagedKeys(before, next), stagedBy(ctx, cmd.By), next.UpdatedAt)
	stored, err := u.Coord.PutDraft(ctx, next)
	if err != nil {
		if domain.HasCode(err, catalog.CodeDraftStale) {
			return catalog.Draft{}, movedUnder(ctx, u.Coord, cmd.App, cmd.BaseSettings, err)
		}
		return catalog.Draft{}, err
	}
	stored.Settings = domain.RedactSettings(stored.Settings)
	return stored, nil
}

// PatchDraftCmd merges keys into an app's draft (docs/2026-10-23-design-overlay.md
// §3.2, §6: PATCH …/draft {overlay, note?}): Overlay is the keys of the
// configuration's document, flat (domain.Flatten's), each with its value
// (RFC 7386: null removes the key, so the bundle's default holds); Note is
// appended to the draft's note.
type PatchDraftCmd struct {
	App     string
	Overlay domain.Overlay
	Note    string
	// By is as for StageDraftCmd.
	By string
}

// stagedBy is who a draft's keys are staged by: by, else the caller's
// subject (its audience when it has none).
func stagedBy(ctx context.Context, by string) string {
	if by != "" {
		return by
	}
	id := domain.IdentityFrom(ctx)
	if id.Subject != "" {
		return id.Subject
	}
	return string(id.Audience)
}

// PatchDraft merges keys into an app's draft, creating one over the live
// configuration and the newest revision when it has none, and answers the
// draft (redacted, as GetDraft answers). Any key of the document may be
// patched (an operator's draft, not a variant: app., role., schedule. and
// the rest too), never a record field (name, version, updated_at). The
// keys are checked against the release the draft runs with (§3.4): a key
// naming nothing in it is the review's warning unused, as for any draft; a
// key of the wrong kind (an agent's key on a plain actor, a tool key on a
// platform tool or a tool the bundle lacks, two tools shown by one name)
// and a prompt pointer that does not resolve are req.invalid.settings,
// one detail per key, when the patch brings them (what the draft held
// before is the review's to block). A malformed key or a value of the
// wrong shape is req.invalid.params. The merge is the store's PutDraft,
// so a draft staged meanwhile is overwritten as StageDraft overwrites one.
type PatchDraft struct {
	Coord catalog.Store
	Clock domain.Clock
	// Settings is as for StageDraft.
	Settings *domain.SettingsWalk
	// ModelAPIs is as for StageDraft.
	ModelAPIs func() []string
	// Capabilities is as for ReviewDraft.
	Capabilities func() []string
	// Efforts is what the node knows of the reasoning levels a model
	// accepts (the price sheet's efforts): an agent whose reasoning its
	// model lacks is warned of (catalog.ReasoningWarnings). Nil: unknown,
	// no warning.
	Efforts catalog.EffortsFunc
}

// Do runs the command and returns the stored draft, redacted.
func (u PatchDraft) Do(ctx context.Context, cmd PatchDraftCmd) (catalog.Draft, error) {
	d, _, err := u.Patch(ctx, cmd)
	return d, err
}

// Patch is Do, and whether the patch created the draft (the app had none:
// PATCH …/draft's 201) or merged into one (200).
func (u PatchDraft) Patch(ctx context.Context, cmd PatchDraftCmd) (catalog.Draft, bool, error) {
	// a draft may come before the app's first release: it names the app
	if err := domain.CheckAppName(cmd.App); err != nil {
		return catalog.Draft{}, false, err
	}
	if details := patchKeyDetails(u.Settings, cmd.Overlay); len(details) > 0 {
		return catalog.Draft{}, false, domain.Invalid("invalid draft patch", details...)
	}
	created := false
	d, err := u.Coord.GetDraft(ctx, cmd.App)
	switch {
	case domain.HasCode(err, "not_found"):
		if d, err = u.fresh(ctx, cmd.App); err != nil {
			return catalog.Draft{}, false, err
		}
		created = true
	case err != nil:
		return catalog.Draft{}, false, err
	}
	before := d.Settings
	merged, err := cmd.Overlay.Effective(d.Settings)
	if err != nil {
		return catalog.Draft{}, false, domain.Invalid("invalid draft patch", domain.As(err).Details...)
	}
	merged.App = cmd.App
	if err := validateShape(u.Settings, merged, modelAPIs(u.ModelAPIs)); err != nil {
		return catalog.Draft{}, false, err
	}
	if blocks, err := u.blocks(ctx, d, before, merged, cmd.Overlay); err != nil {
		return catalog.Draft{}, false, err
	} else if len(blocks) > 0 {
		return catalog.Draft{}, false, domain.New(domain.CodeInvalidSettings, "the patch does not fit the release the draft runs with").
			WithDetails(blocks...).WithRetryable(false)
	}
	merged.Version, merged.UpdatedAt = 0, time.Time{}
	d.Settings = merged
	if note := strings.TrimSpace(cmd.Note); note != "" {
		if d.Note == "" {
			d.Note = note
		} else {
			d.Note += "\n" + note
		}
	}
	d.UpdatedBy, d.UpdatedAt = domain.IdentityFrom(ctx).Subject, u.Clock.Now()
	// the keys the patch touches are stamped, a removal (null) among them
	keys := make([]string, 0, len(cmd.Overlay))
	for k := range cmd.Overlay {
		keys = append(keys, k)
	}
	d.Staged = catalog.StampStaged(d.Staged, keys, stagedBy(ctx, cmd.By), d.UpdatedAt)
	stored, err := u.Coord.PutDraft(ctx, d)
	if err != nil {
		if domain.HasCode(err, catalog.CodeDraftStale) {
			return catalog.Draft{}, false, movedUnder(ctx, u.Coord, cmd.App, d.BaseSettings, err)
		}
		return catalog.Draft{}, false, err
	}
	stored.Settings = domain.RedactSettings(stored.Settings)
	return stored, created, nil
}

// fresh is a new draft of app: the live configuration over the newest
// revision, the release the newest runs.
func (u PatchDraft) fresh(ctx context.Context, app string) (catalog.Draft, error) {
	live, err := currentSettings(ctx, u.Coord, app)
	if err != nil {
		return catalog.Draft{}, err
	}
	revs, err := u.Coord.ListRevisions(ctx, app)
	if err != nil {
		return catalog.Draft{}, err
	}
	newest := 0
	for _, r := range revs {
		newest = max(newest, r.Number)
	}
	return catalog.Draft{App: app, BaseSettings: live.Version, BaseRevision: newest, Settings: live}, nil
}

// blocks is what the patch brings that the release the draft runs with
// refuses: what domain.ValidateSettings refuses (keys of the wrong kind, a
// var's value against its spec, a role the bundle does not declare) and prompt pointers that do not resolve (catalog.CheckRevision's
// blocking on prompt.<id>), each once, and only when it is new (not in
// before's) and under a patched key. No
// release to check against (an app with no revision and no draft release)
// checks nothing: the review blocks the publish.
func (u PatchDraft) blocks(ctx context.Context, d catalog.Draft, before, merged domain.AppSettings, o domain.Overlay) ([]domain.Detail, error) {
	release := d.Release
	if release == "" {
		v, ok, err := latestRelease(ctx, u.Coord, d.App)
		if err != nil || !ok {
			return nil, err
		}
		release = v
	}
	manifest, err := releaseManifest(ctx, u.Coord, d.App, release)
	if domain.HasCode(err, "not_found") {
		return nil, nil // the review's block
	}
	if err != nil {
		return nil, err
	}
	touched := func(field string) bool {
		for k := range o {
			if field == k || strings.HasPrefix(field, k+".") || strings.HasPrefix(k, field+".") {
				return true
			}
		}
		return false
	}
	refused := func(s domain.AppSettings) []domain.Detail {
		if err := validateSettings(u.Settings, s, manifest, modelAPIs(u.ModelAPIs)); err != nil {
			return detailsOf(err, "settings")
		}
		return nil
	}
	seen := map[string]bool{}
	for _, dt := range refused(before) {
		seen[dt.Field+"/"+dt.Code] = true
	}
	var out []domain.Detail
	add := func(dt domain.Detail) {
		if !seen[dt.Field+"/"+dt.Code] && touched(dt.Field) {
			seen[dt.Field+"/"+dt.Code] = true
			out = append(out, dt)
		}
	}
	for _, dt := range refused(merged) {
		add(dt)
	}
	prompts, err := appPrompts(ctx, u.Coord, d.App)
	if err != nil {
		return nil, err
	}
	check, err := checkRevision(ctx, u.Coord, u.Settings, manifest, merged, prompts, capabilitiesOf(u.Capabilities), u.Efforts)
	if err != nil {
		return nil, err
	}
	for _, dt := range check.Blocking {
		if strings.HasPrefix(dt.Field, domain.KeyPrefixPrompt+".") {
			add(dt)
		}
	}
	return out, nil
}

// patchKeyDetails is what is wrong with a patch's keys as keys: none
// (required), a malformed one or a record field (format), a key outside
// the document (unknown), each detail's field the key.
func patchKeyDetails(w *domain.SettingsWalk, o domain.Overlay) []domain.Detail {
	if o.Empty() {
		return []domain.Detail{domain.FieldDetail("overlay", "required", "a patch names one key or more")}
	}
	var out []domain.Detail
	keys := make([]string, 0, len(o))
	for k := range o {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		path, err := domain.SplitKey(k)
		switch {
		case err != nil:
			out = append(out, domain.FieldDetail(k, "format", err.Error()))
		case slices.Contains(domain.RecordKeys(), path[0]):
			out = append(out, domain.FieldDetail(k, "format", "the record's own field, never the document's"))
		default:
			// the draft publishes the overrides document: a key it may not
			// carry (scopes with neither env nor app) is refused here
			if pol, ok := w.KeyPolicy(k); !ok {
				// a key the walk does not know (the decode below cannot say:
				// a component's section is any member); a removal of one is
				// harmless
				if string(bytes.TrimSpace(o[k])) != "null" {
					out = append(out, domain.FieldDetail(k, "unknown", fmt.Sprintf("the configuration has no key %s", k)))
				}
			} else if !pol.Scopes.Allows(domain.LevelApp) && !pol.Scopes.Allows(domain.LevelEnv) {
				out = append(out, domain.Detail{Field: k, Code: catalog.CodeScope, Value: pol.Scopes.String(),
					Message: fmt.Sprintf("%s may be set at %s, never in a published configuration", k, pol.Scopes)})
			}
		}
	}
	if len(out) > 0 {
		return out
	}
	doc, err := domain.Unflatten(o)
	if err != nil {
		return []domain.Detail{domain.FieldDetail("overlay", "format", err.Error())}
	}
	dec := json.NewDecoder(bytes.NewReader(nullsAsEmpty(doc)))
	dec.DisallowUnknownFields()
	var s domain.AppSettings
	if err := dec.Decode(&s); err != nil {
		return []domain.Detail{domain.FieldDetail("overlay", "unknown", "the keys do not make a configuration: "+err.Error())}
	}
	return nil
}

// nullsAsEmpty is doc with every null member dropped (a patch's null
// removes a key; its shape is checked without it).
func nullsAsEmpty(doc json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(doc, &v) != nil {
		return doc
	}
	var strip func(any) any
	strip = func(x any) any {
		m, ok := x.(map[string]any)
		if !ok {
			return x
		}
		for k, val := range m {
			if val == nil {
				delete(m, k)
				continue
			}
			m[k] = strip(val)
		}
		return m
	}
	out, err := json.Marshal(strip(v))
	if err != nil {
		return doc
	}
	return out
}

// DiscardDraft deletes an app's draft; discarding none is no error.
type DiscardDraft struct {
	Coord catalog.Store
}

// Do runs the command and reports whether there was a draft.
func (u DiscardDraft) Do(ctx context.Context, app string) (bool, error) {
	if err := requireApp(app); err != nil {
		return false, err
	}
	return u.Coord.DeleteDraft(ctx, app)
}

// DraftReview is what publishing an app's draft would do: the changes by
// kind against the base, what blocks the publish, what it would record as
// warnings, and the code release move with its declaration diff.
type DraftReview struct {
	App      string
	Changes  []catalog.DraftChange
	Blocks   []domain.Detail
	Warnings []domain.Detail
	// Release is the code release move; nil when the release does not
	// change.
	Release *ReleaseMove
	// Staged is who staged each change and when, by the change's staged
	// key (catalog.StagedKey: a configuration change's path, @release,
	// @label.<name>, @ingress.<name>), for the changes the draft says it
	// of.
	Staged map[string]catalog.Staged

	draft           catalog.Draft // as stored, unredacted
	release         string        // the release the publish takes; "": none could be chosen
	settingsVersion int           // the live record's version read
	stale           error         // CheckDraftBase's refusal, nil when the base is current
}

// ReleaseMove is a draft's change of code release: from the release the
// newest revision runs ("": there is none) to the chosen one, and what the
// two declare differently (catalog.DiffDeclarations).
type ReleaseMove struct {
	From string
	To   string
	Diff catalog.DeclarationDiff
}

// ReviewDraft reviews an app's draft. Read-only.
//
//   - Changes: the configuration's fields by JSON path against the live
//     record (redacted as GetAppSettings redacts), the code release, the
//     labels against the app's labels, the ingresses against the stored
//     ones (each with its defaults written in).
//   - Blocks: a base that moved (base_settings, base_revision: stale); a
//     release that cannot be chosen or does not exist; a module the release
//     declares that the node refuses; the configuration against the
//     release (domain.ValidateSettings, then catalog.CheckRevision's
//     blocking: a required var, an absent or refused capability, a prompt override that
//     does not resolve); latest moved by hand; a label naming a revision
//     that does not exist (the revision this publish mints counts); the
//     ingresses of docs/2026-10-23-design-ingress.md §5 (ingressShapeDetails,
//     ingressWorld.ingressBlocks: a malformed one, deleting latest, a
//     target naming a revision that does not exist or a label the app will
//     not have, what a label move leaves an ingress following it with); an
//     armed schedule whose ingress does not exist or reaches no revision
//     with its root (ingressWorld.scheduleBlocks).
//   - Warnings: catalog.CheckRevision's (not admitted, unmapped, unused),
//     which the revision records, and the ingresses' (an outbound target
//     on a private or loopback address: ingressWorld.ingressWarnings).
type ReviewDraft struct {
	Coord catalog.Store
	// Settings is as for StageDraft.
	Settings *domain.SettingsWalk
	// Modules is the node's resource modules, as for PublishRevision.
	Modules domain.ModuleCatalog
	// ModelAPIs is as for StageDraft.
	ModelAPIs func() []string
	// Capabilities lists the node's host modules and resource modules by
	// name (the requirements check's absent capabilities); nil: unknown,
	// none absent.
	Capabilities func() []string
	// Efforts is what the node knows of the reasoning levels a model
	// accepts (the price sheet's efforts): an agent whose reasoning its
	// model lacks is warned of (catalog.ReasoningWarnings). Nil: unknown,
	// no warning.
	Efforts catalog.EffortsFunc
	// Admits is each ingress kind's admission (catalog.IngressKindAdmits),
	// the root's; nil admits every app.
	Admits catalog.IngressKindAdmits
}

// Do runs the query.
func (u ReviewDraft) Do(ctx context.Context, app string) (DraftReview, error) {
	if err := requireApp(app); err != nil {
		return DraftReview{}, err
	}
	d, err := u.Coord.GetDraft(ctx, app)
	if err != nil {
		return DraftReview{}, err
	}
	live, err := currentSettings(ctx, u.Coord, app)
	if err != nil {
		return DraftReview{}, err
	}
	revs, err := u.Coord.ListRevisions(ctx, app)
	if err != nil {
		return DraftReview{}, err
	}
	exists := map[int]bool{}
	var newest *catalog.Revision
	for i := range revs {
		exists[revs[i].Number] = true
		newest = &revs[i]
	}
	newestNumber, newestRelease := 0, ""
	if newest != nil {
		newestNumber, newestRelease = newest.Number, newest.ReleaseVersion
	}
	out := DraftReview{App: app, Changes: []catalog.DraftChange{}, Blocks: []domain.Detail{}, Warnings: []domain.Detail{},
		draft: d, settingsVersion: live.Version}
	if err := catalog.CheckDraftBase(d, live.Version, newestNumber); err != nil {
		out.stale = movedUnder(ctx, u.Coord, app, d.BaseSettings, err)
		out.Blocks = append(out.Blocks, domain.As(out.stale).Details...)
	}

	// the release: the draft's, or the newest revision's
	out.release = d.Release
	if out.release == "" {
		out.release = newestRelease
	}
	if out.release == "" {
		if v, ok, err := latestRelease(ctx, u.Coord, app); err != nil {
			return DraftReview{}, err
		} else if ok {
			out.release = v
		}
	}

	// the changes
	config := catalog.DiffConfiguration(u.Settings, live, d.Settings)
	out.Changes = append(out.Changes, config...)
	if out.release != "" && out.release != newestRelease {
		var from any
		if newestRelease != "" {
			from = newestRelease
		}
		out.Changes = append(out.Changes, catalog.DraftChange{Kind: catalog.ChangeRelease, Path: "release", From: from, To: out.release})
	}
	labels, err := u.labels(ctx, app)
	if err != nil {
		return DraftReview{}, err
	}
	out.Changes = append(out.Changes, catalog.DiffLabels(labels, d.Labels)...)
	stored, err := u.Coord.ListIngresses(ctx, app)
	if err != nil {
		return DraftReview{}, err
	}
	ingresses := make(map[string]catalog.Ingress, len(stored))
	for _, in := range stored {
		ingresses[in.Name] = in
	}
	out.Changes = append(out.Changes, catalog.DiffIngresses(ingresses, d.Ingresses)...)
	// who staged each change, as the draft says, by its staged key
	out.Staged = map[string]catalog.Staged{}
	for _, ch := range out.Changes {
		if st, ok := d.Staged[catalog.StagedKey(ch)]; ok {
			out.Staged[catalog.StagedKey(ch)] = st
		}
	}

	// the release and the configuration against it
	if out.release == "" {
		out.Blocks = append(out.Blocks, domain.FieldDetail("release", "required", "the app has no revision yet: choose the code release to publish"))
	} else if err := u.checkRelease(ctx, &out, newestRelease); err != nil {
		return DraftReview{}, err
	}

	// what the labels and the ingresses name
	minted := 0
	if len(config) > 0 || newest == nil || out.release != newestRelease || newest.SettingsVersion != live.Version {
		minted = newestNumber + 1
	}
	revisionOK := func(n int) bool { return n > 0 && (exists[n] || n == minted) }
	for _, label := range sortedKeys(d.Labels) {
		n := d.Labels[label]
		switch {
		case label == catalog.LabelLatest:
			out.Blocks = append(out.Blocks, catalog.LatestReservedDetail())
		case n != catalog.LabelRemove && !revisionOK(n):
			out.Blocks = append(out.Blocks, catalog.LabelTargetMissingDetail(label, n))
		}
	}
	// the ingresses as the publish leaves them, against the revisions
	// their targets yield (docs/2026-10-23-design-ingress.md §5); the minted revision
	// runs the draft's release
	for _, name := range sortedKeys(d.Ingresses) {
		out.Blocks = append(out.Blocks, ingressShapeDetails(app, name, d.Ingresses[name])...)
		// the target's references name only the variables the node lists
		if in := d.Ingresses[name]; in != nil {
			out.Blocks = append(out.Blocks, u.Settings.OutboundEnvRefDetails("ingresses."+name+".outbound.", in.Outbound)...)
		}
	}
	var manifest *domain.Manifest
	if out.release != "" {
		m, err := releaseManifest(ctx, u.Coord, app, out.release)
		switch {
		case err == nil:
			manifest = &m
		case !domain.HasCode(err, "not_found"): // a missing release is blocked above
			return DraftReview{}, err
		}
	}
	world, err := u.ingressWorldOf(ctx, &out, revs, labels, minted, manifest)
	if err != nil {
		return DraftReview{}, err
	}
	out.Blocks = append(out.Blocks, world.ingressBlocks()...)
	out.Blocks = append(out.Blocks, world.kindBlocks(u.Admits)...)
	if manifest != nil {
		out.Blocks = append(out.Blocks, world.scheduleBlocks(*manifest, d.Settings)...)
	}
	out.Warnings = append(out.Warnings, world.ingressWarnings()...)
	return out, nil
}

// labels is the app's labels: label → revision.
func (u ReviewDraft) labels(ctx context.Context, app string) (map[string]int, error) {
	ls, err := u.Coord.ListLabels(ctx, app)
	if err != nil {
		return nil, err
	}
	out := make(map[string]int, len(ls))
	for _, l := range ls {
		out[l.Label] = l.Revision
	}
	return out, nil
}

// checkRelease adds what the chosen release blocks and warns, and its move
// from the newest revision's.
func (u ReviewDraft) checkRelease(ctx context.Context, out *DraftReview, newestRelease string) error {
	app, d := out.App, out.draft
	_, bundle, err := releaseBuild(ctx, u.Coord, app, out.release)
	if domain.HasCode(err, "not_found") {
		out.Blocks = append(out.Blocks, domain.FieldDetail("release", "not_found", fmt.Sprintf("%s has no code release %s", app, out.release)))
		return nil
	}
	if err != nil {
		return err
	}
	manifest, err := decodeManifest(bundle.Manifest)
	if err != nil {
		return err
	}
	if out.release != newestRelease {
		var fromM domain.Manifest
		if newestRelease != "" {
			if fromM, err = releaseManifest(ctx, u.Coord, app, newestRelease); err != nil {
				return err
			}
		}
		out.Release = &ReleaseMove{From: newestRelease, To: out.release, Diff: catalog.DiffDeclarations(fromM, manifest)}
	}
	if _, err := acceptUses(u.Modules, manifest); err != nil {
		out.Blocks = append(out.Blocks, detailsOf(err, "uses")...)
	}
	if err := validateSettings(u.Settings, d.Settings, manifest, modelAPIs(u.ModelAPIs)); err != nil {
		out.Blocks = append(out.Blocks, detailsOf(err, "settings")...)
	}
	prompts, err := appPrompts(ctx, u.Coord, app)
	if err != nil {
		return err
	}
	check, err := checkRevision(ctx, u.Coord, u.Settings, manifest, d.Settings, prompts, capabilitiesOf(u.Capabilities), u.Efforts)
	if err != nil {
		return err
	}
	out.Blocks = append(out.Blocks, check.Blocking...)
	out.Warnings = append(out.Warnings, check.Warnings...)
	return nil
}

// detailsOf is a refusal's details, or one detail on field carrying its
// reason when it has none.
func detailsOf(err error, field string) []domain.Detail {
	if e := domain.As(err); e != nil && len(e.Details) > 0 {
		return e.Details
	}
	return []domain.Detail{domain.FieldDetail(field, "invalid", err.Error())}
}

// PublishDraftCmd publishes an app's draft.
type PublishDraftCmd struct {
	App string
	// Note is the publisher's note (the wire's {note}), which a minted
	// revision records; empty, the draft's own note is recorded.
	Note string
	// Key is the publish's Idempotency-Key ("" none): the revision a
	// publish mints records it, and a repeat under the key by the same
	// subject (and the same note, when one is given) answers that revision
	// instead of reviewing a draft that is gone; any other use of the key
	// is conflict.idempotency_key. A publish that mints no revision (only
	// labels and ingresses moved) keeps no key, and its retry is
	// not_found.draft.
	Key string
}

// PublishDraft publishes an app's draft as one revision
// (catalog.Publishing.PublishDraft): it reviews the draft first and
// refuses a stale base (conflict.draft_stale) and anything the review
// blocks (req.invalid.draft, one detail per block); the store operation
// then writes the configuration, mints the revision on the chosen release
// with the review's warnings as its requirements and the note, moves latest
// and the draft's labels, writes the draft's ingresses (one log row each
// that changed), and deletes the draft, re-checking at write time that
// the draft is the one reviewed and the configuration did not move (a
// moved one is read again, up to publishAttempts times). A draft that
// changes neither the configuration nor the release mints nothing: its
// labels move, its ingresses are written, and the newest revision is returned
// (with its own note).
type PublishDraft struct {
	Review ReviewDraft
	Clock  domain.Clock
}

// Do runs the command and returns the revision.
func (u PublishDraft) Do(ctx context.Context, cmd PublishDraftCmd) (catalog.Revision, error) {
	if cmd.Key != "" {
		if rev, found, err := u.keyed(ctx, cmd); found || err != nil {
			return rev, err
		}
	}
	for attempt := 1; ; attempt++ {
		rev, err := u.attempt(ctx, cmd)
		if readsMoved(err) && attempt < publishAttempts {
			continue
		}
		if cmd.Key != "" && (domain.HasCode(err, "not_found.draft") || domain.HasCode(err, "conflict.draft_stale") || domain.HasCode(err, domain.CodeIdempotencyKey)) {
			// the first attempt may have published under this key, and its
			// draft is gone: look again before telling the caller there was
			// nothing to publish
			if prior, found, kerr := u.keyed(ctx, cmd); found || kerr != nil {
				return prior, kerr
			}
		}
		return rev, err
	}
}

// keyed looks for the app's revision a publish under cmd.Key minted. A
// repeat (the same subject, the same note when one is given) answers it,
// found; any other use of the key is conflict.idempotency_key.
func (u PublishDraft) keyed(ctx context.Context, cmd PublishDraftCmd) (catalog.Revision, bool, error) {
	revs, err := u.Review.Coord.ListRevisions(ctx, cmd.App)
	if err != nil {
		return catalog.Revision{}, false, err
	}
	for _, r := range revs {
		if r.PublishKey != cmd.Key {
			continue
		}
		if r.CreatedBy != domain.IdentityFrom(ctx).Subject || (cmd.Note != "" && cmd.Note != r.Note) {
			return catalog.Revision{}, false, domain.ErrIdempotencyKey()
		}
		return r, true, nil
	}
	return catalog.Revision{}, false, nil
}

func (u PublishDraft) attempt(ctx context.Context, cmd PublishDraftCmd) (catalog.Revision, error) {
	r, err := u.Review.Do(ctx, cmd.App)
	if err != nil {
		return catalog.Revision{}, err
	}
	if r.stale != nil {
		return catalog.Revision{}, r.stale
	}
	if len(r.Blocks) > 0 {
		return catalog.Revision{}, domain.New(catalog.CodeInvalidDraft, "the draft cannot be published as it stands; fix what blocks it").
			WithDetails(r.Blocks...).WithRetryable(false)
	}
	var reqs []domain.Detail
	if len(r.Warnings) > 0 {
		reqs = r.Warnings
	}
	note := cmd.Note
	if note == "" {
		note = r.draft.Note
	}
	return u.Review.Coord.PublishDraft(ctx, catalog.PublishDraftCmd{Draft: r.draft, Release: r.release, SettingsVersion: r.settingsVersion,
		Requirements: reqs, Note: note, CreatedAt: u.Clock.Now(), CreatedBy: domain.IdentityFrom(ctx).Subject, Key: cmd.Key})
}

// movedUnder adds to a draft_stale refusal the configuration fields that
// moved under the draft: the live record against the snapshot of the base
// version a revision kept (none when no revision kept it). The refusal is
// returned as is when that cannot be read.
func movedUnder(ctx context.Context, coord catalog.Store, app string, base int, stale error) error {
	e := domain.As(stale)
	if e == nil {
		return stale
	}
	live, err := currentSettings(ctx, coord, app)
	if err != nil || live.Version == base {
		return stale
	}
	from := domain.AppSettings{App: app}
	if base > 0 {
		revs, err := coord.ListRevisions(ctx, app)
		if err != nil {
			return stale
		}
		found := false
		for _, r := range revs {
			if r.SettingsVersion == base {
				from, found = r.Settings, true
			}
		}
		if !found {
			return stale
		}
	}
	var details []domain.Detail
	for _, c := range catalog.DiffConfiguration(nil, from, live) {
		details = append(details, domain.FieldDetail("settings."+c.Path, "moved",
			fmt.Sprintf("%s changed in configuration #%d since the draft's base #%d", c.Path, live.Version, base)))
	}
	return e.WithDetails(details...)
}
