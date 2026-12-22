package catalog

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"sort"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Draft is an app's pending changes (docs/2026-10-05-design-rollout.md §3): the
// configuration as proposed, the code release to publish, label moves and
// ingress moves, not yet published. One per app. It is a whole proposed
// configuration, not a list of operations: the review diffs it against the
// base, so two edits to one field are one change, and discarding is
// deleting the row. PublishDraft turns it into a revision.
type Draft struct {
	App string
	// Version is the draft row's own counter, assigned by the store: one on
	// the first put, bumped on every put. A publish names the version it
	// reviewed, so a stage between the review and the publish is never
	// published unreviewed.
	Version int
	// BaseSettings is the configuration version (the settings record's
	// Version) the draft was started from; 0 when the app had none.
	BaseSettings int
	// BaseRevision is the app's newest revision when the draft was started
	// (0 if none).
	BaseRevision int
	// Settings is the configuration as proposed (whole, not a patch); its
	// Version and UpdatedAt are not read.
	Settings domain.AppSettings
	// Release is the code release to publish (a version); "" is the release the newest
	// revision runs.
	Release string
	// Labels moves labels: label → the revision to put it on, or
	// LabelRemove to remove it.
	Labels map[string]int
	// Ingresses is each ingress the draft writes, by name: the ingress as
	// proposed (whole; its App and Name are the draft's and the key's), or
	// nil to delete it. Publishing writes them after the label moves, one
	// log row per ingress it changes.
	Ingresses map[string]*Ingress
	Note      string
	UpdatedBy string
	UpdatedAt time.Time
	// Staged is who staged each key of the draft and when, by its staged
	// key (StagedKey): a configuration's flat key, @release, @label.<name>,
	// @ingress.<name>. The use cases stamp it (StampStaged); the stores keep
	// it as given.
	Staged map[string]Staged
}

// Staged is who staged one key of a draft and when.
type Staged struct {
	By string    `json:"by"`
	At time.Time `json:"at"`
}

// The staged keys of what a draft holds beside its configuration (whose
// keys are its flat keys, domain.Flatten).
const (
	StagedRelease       = "@release"
	stagedLabelPrefix   = "@label."
	stagedIngressPrefix = "@ingress."
)

// StagedKey is the staged key of one of a review's changes: its path for
// a configuration change, @release, @label.<name>, @ingress.<name>.
func StagedKey(ch DraftChange) string {
	switch ch.Kind {
	case ChangeRelease:
		return StagedRelease
	case ChangeLabel:
		return stagedLabelPrefix + ch.Path
	case ChangeIngress:
		return stagedIngressPrefix + ch.Path
	}
	return ch.Path
}

// StagedKeys is the staged keys whose value differs between two drafts:
// the configuration's flat keys, the release, each label, each ingress;
// sorted.
func StagedKeys(before, after Draft) []string {
	var out []string
	for _, ch := range DiffConfiguration(nil, before.Settings, after.Settings) {
		out = append(out, ch.Path)
	}
	if before.Release != after.Release {
		out = append(out, StagedRelease)
	}
	for name := range unionKeys(before.Labels, after.Labels) {
		b, okb := before.Labels[name]
		a, oka := after.Labels[name]
		if okb != oka || a != b {
			out = append(out, stagedLabelPrefix+name)
		}
	}
	for name := range unionKeys(before.Ingresses, after.Ingresses) {
		b, okb := before.Ingresses[name]
		a, oka := after.Ingresses[name]
		if okb != oka || !reflect.DeepEqual(a, b) {
			out = append(out, stagedIngressPrefix+name)
		}
	}
	sort.Strings(out)
	return out
}

func unionKeys[V any](a, b map[string]V) map[string]bool {
	out := map[string]bool{}
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

// StampStaged is staged (a draft's, nil for none) with keys stamped by by
// at at; the other keys keep their stamps.
func StampStaged(staged map[string]Staged, keys []string, by string, at time.Time) map[string]Staged {
	out := maps.Clone(staged)
	if out == nil {
		out = map[string]Staged{}
	}
	for _, k := range keys {
		out[k] = Staged{By: by, At: at}
	}
	return out
}

// LabelRemove in Draft.Labels removes the label.
const LabelRemove = -1

// The draft's error codes.
const (
	// CodeDraftStale: the draft's base moved under it (the configuration or
	// the newest revision was published since it was started), or the draft
	// changed or was published since the publish reviewed it. Not
	// retryable as is: the caller reloads the draft onto the new base.
	CodeDraftStale = "conflict.draft_stale"
	// CodeInvalidDraft: a publish the review blocks, one detail per block.
	CodeInvalidDraft = "req.invalid.draft"
)

// The kinds of a draft's changes (DraftChange.Kind).
const (
	ChangeConfiguration = "configuration"
	ChangeRelease       = "release"
	ChangeLabel         = "label"
	ChangeIngress       = "ingress"
)

// The internal writes PublishDraft makes, besides StageRevision and
// StageLabel: the settings record, the ingresses and the
// draft's removal.
const (
	StageSettings = "settings"
	StageIngress  = "ingress"
	StageDraft    = "draft"
)

// Drafts are the apps' drafts, one per app.
type Drafts interface {
	// GetDraft is not_found.draft when the app has none.
	GetDraft(ctx context.Context, app string) (Draft, error)
	// PutDraft creates or replaces the app's draft and returns it as
	// stored (Version assigned). It refuses (conflict.draft_stale, not
	// retryable) a draft whose BaseSettings is not the live settings
	// record's version (0: none) or whose BaseRevision is not the app's
	// newest revision (0: none), writing nothing. UpdatedAt and UpdatedBy
	// are stored as given.
	PutDraft(ctx context.Context, d Draft) (Draft, error)
	// DeleteDraft removes the app's draft and reports whether there was one.
	DeleteDraft(ctx context.Context, app string) (bool, error)
}

// PublishDraftCmd is what Publishing.PublishDraft takes: the draft as the
// use case reviewed it and what it decided.
type PublishDraftCmd struct {
	// Draft is the draft the use case reviewed: the stored draft must still
	// be this one (its Version), else conflict.draft_stale.
	Draft Draft
	// Release is the release to publish (the draft's, or the one the
	// newest revision runs when the draft's is ""); it must exist.
	Release string
	// SettingsVersion is the live settings record's version the use case
	// read (0: none); the record must still be at it
	// (conflict.settings_moved, retryable).
	SettingsVersion int
	// Requirements is what a minted revision records.
	Requirements []domain.Detail
	// Note is a minted revision's note (a reused revision keeps its own).
	Note      string
	CreatedAt time.Time
	CreatedBy string
	// Key is the publish's idempotency key ("" none): a minted revision
	// records it (Revision.PublishKey), in the transaction that mints it.
	// A key a revision of the app already holds is refused
	// conflict.idempotency_key. A publish that mints nothing keeps none.
	Key string
}

// DraftNotFound is the error for an app with no draft: not_found.draft,
// its reason saying that nothing is staged and what stages a change.
func DraftNotFound(app string) error {
	return domain.New("not_found.draft", fmt.Sprintf("%s has no draft: nothing is staged (arbor settings set stages a change, or the console's settings; arbor draft get shows a draft when there is one)", app))
}

// CheckDraftBase is the stale-base check of d against the live settings
// record's version (0: none) and the app's newest revision (0: none):
// conflict.draft_stale, not retryable, with one detail per base that
// moved.
func CheckDraftBase(d Draft, settingsVersion, newestRevision int) error {
	var details []domain.Detail
	if d.BaseSettings != settingsVersion {
		details = append(details, domain.FieldDetail("base_settings", "stale",
			fmt.Sprintf("the draft was started from configuration #%d; the live configuration is #%d", d.BaseSettings, settingsVersion)))
	}
	if d.BaseRevision != newestRevision {
		details = append(details, domain.FieldDetail("base_revision", "stale",
			fmt.Sprintf("the draft was started at %s; the newest revision is %s", revisionOrNone(d.BaseRevision), revisionOrNone(newestRevision))))
	}
	if len(details) == 0 {
		return nil
	}
	return domain.Conflict(CodeDraftStale, fmt.Sprintf("the draft of %q is stale: what it was started from was published over; reload it onto the new base", d.App)).
		WithDetails(details...).WithRetryable(false)
}

func revisionOrNone(n int) string {
	if n == 0 {
		return "no revision"
	}
	return RevisionName(n)
}

// draftChanged is the refusal of a publish whose reviewed draft is gone or
// was replaced.
func draftChanged(app string) error {
	return domain.Conflict(CodeDraftStale, fmt.Sprintf("the draft of %q changed or was published since it was reviewed; review it again", app)).
		WithDetails(domain.FieldDetail("draft", "stale", "the draft is not the one reviewed")).WithRetryable(false)
}

// DraftPlan is what PublishDraft writes, decided by PlanDraftPublish on
// what the operation read.
type DraftPlan struct {
	// WriteSettings: the configuration differs from the live settings, so
	// the overrides document is written (Overrides: the patch over the
	// defaults and the environment, its version one past the stored
	// one's), and the effective version grows by one.
	WriteSettings bool
	Overrides     SettingsDoc
	// Settings is what the revision snapshots: the effective settings after
	// the write, or the live ones (the zero value with App set when there
	// are none).
	Settings domain.AppSettings
	// Mint: a new revision (Number) on Release. Else Number is the newest
	// revision, reused: nothing about it changed.
	Mint   bool
	Number int
	// Moves are the labels put on a revision (latest on a minted one, then
	// the draft's, by label); Removes the labels removed.
	Moves   []Label
	Removes []string
	// Ingresses are the draft's ingress writes that change something, by
	// name, each with its log row (Seq assigned by the store). The latest
	// ingress a first revision brings is not among them: the store writes
	// it with the revision (Ingresses), and a draft's change to it is
	// planned over it.
	Ingresses []IngressWrite
}

// PublishRead is what a PublishDraft operation read inside itself.
type PublishRead struct {
	Stored *Draft             // the app's draft; nil when none
	Live   domain.AppSettings // the effective settings; Version 0 when none
	// Base is the defaults and the environment documents merged
	// (MergeSettingsDocs; {} or nil when the app has neither), what the
	// overrides are a patch over; OverridesVersion the stored overrides
	// document's version (0: none).
	Base             json.RawMessage
	OverridesVersion int
	Newest           *Revision // the app's newest revision; nil when none
	HasRelease       bool      // cmd.Release exists
	// RevisionExists reports whether the app has revision n.
	RevisionExists func(n int) bool
	// Ingresses is the app's stored ingresses, by name.
	Ingresses map[string]Ingress
}

// PlanDraftPublish decides a PublishDraft, the same in every store: the
// reviewed draft must still be the stored one (conflict.draft_stale), the
// live record at the version the use case read (conflict.settings_moved,
// retryable), the draft's bases current (conflict.draft_stale), the
// release present (not_found.release), and every label a revision that
// exists or the one this publish mints, never latest (req.invalid.draft).
// The configuration is written only when it differs from the live record;
// a revision is minted when the configuration or the release differs from
// the newest revision's (or there is none: a configuration put directly
// since the newest revision counts), and latest moves to it; a draft of
// label moves alone mints nothing. Its ingresses are written
// after the label moves, each that changes something with a log row: a
// malformed one, one whose App or Name is not the draft's and the key's,
// one breaking latest's rules, and deleting latest are refused
// (req.invalid.draft, details under ingresses.<name>.); what the targets
// name is the use case's to check against the revisions.
func PlanDraftPublish(cmd PublishDraftCmd, read PublishRead) (DraftPlan, error) {
	app := cmd.Draft.App
	if read.Stored == nil || read.Stored.Version != cmd.Draft.Version {
		return DraftPlan{}, draftChanged(app)
	}
	d := *read.Stored
	if err := CheckSettingsVersion(app, cmd.SettingsVersion, read.Live.Version); err != nil {
		return DraftPlan{}, err
	}
	newest := 0
	if read.Newest != nil {
		newest = read.Newest.Number
	}
	if err := CheckDraftBase(d, read.Live.Version, newest); err != nil {
		return DraftPlan{}, err
	}
	if !read.HasRelease {
		return DraftPlan{}, domain.NotFound("release", app+"/"+cmd.Release)
	}
	var plan DraftPlan
	live := read.Live
	if live.Version == 0 {
		live = domain.AppSettings{App: app}
	}
	plan.Settings = live
	if !SameConfiguration(live, d.Settings) {
		patch, err := SettingsPatch(read.Base, d.Settings)
		if err != nil {
			return DraftPlan{}, err
		}
		plan.WriteSettings = true
		plan.Overrides = SettingsDoc{App: app, Kind: SettingsOverrides, Doc: patch, Version: read.OverridesVersion + 1,
			UpdatedAt: cmd.CreatedAt, UpdatedBy: cmd.CreatedBy}
		merged, err := MergeSettingsDocs(read.Base, patch)
		if err != nil {
			return DraftPlan{}, err
		}
		plan.Settings = domain.AppSettings{}
		if err := json.Unmarshal(merged, &plan.Settings); err != nil {
			return DraftPlan{}, domain.Internal("decode the published settings", err)
		}
		plan.Settings.App, plan.Settings.Version, plan.Settings.UpdatedAt = app, read.Live.Version+1, cmd.CreatedAt
	}
	plan.Mint = plan.WriteSettings || read.Newest == nil || read.Newest.ReleaseVersion != cmd.Release ||
		read.Newest.SettingsVersion != read.Live.Version // a configuration put since the newest revision
	plan.Number = newest
	if plan.Mint {
		plan.Number = newest + 1
		plan.Moves = append(plan.Moves, Label{App: app, Label: LabelLatest, Revision: plan.Number, UpdatedAt: cmd.CreatedAt, By: cmd.CreatedBy})
	}
	var details []domain.Detail
	for _, label := range sortedKeys(d.Labels) {
		n := d.Labels[label]
		switch {
		case label == LabelLatest:
			details = append(details, LatestReservedDetail())
		case n == LabelRemove:
			plan.Removes = append(plan.Removes, label)
		case n == plan.Number && plan.Mint, n > 0 && read.RevisionExists(n):
			plan.Moves = append(plan.Moves, Label{App: app, Label: label, Revision: n, UpdatedAt: cmd.CreatedAt, By: cmd.CreatedBy})
		default:
			details = append(details, LabelTargetMissingDetail(label, n))
		}
	}
	current := read.Ingresses
	if _, ok := current[IngressLatest]; !ok && plan.Mint {
		current = maps.Clone(current)
		if current == nil {
			current = map[string]Ingress{}
		}
		current[IngressLatest] = LatestIngress(app, cmd.CreatedBy, cmd.CreatedAt) // the store writes it with the revision
	}
	writes, blocks := planDraftIngresses(app, d.Ingresses, current, cmd.CreatedBy, cmd.CreatedAt)
	plan.Ingresses, details = writes, append(details, blocks...)
	if len(details) > 0 {
		return DraftPlan{}, domain.New(CodeInvalidDraft, "the draft cannot be published as it stands").WithDetails(details...).WithRetryable(false)
	}
	return plan, nil
}

// planDraftIngresses is the writes of a draft's ingresses over the stored
// ones (by name), and the blocks of the ones it cannot write.
func planDraftIngresses(app string, proposed map[string]*Ingress, current map[string]Ingress, by string, at time.Time) ([]IngressWrite, []domain.Detail) {
	var writes []IngressWrite
	var details []domain.Detail
	for _, name := range sortedKeys(proposed) {
		p := proposed[name]
		prefix := "ingresses." + name + "."
		cur, exists := current[name]
		if p == nil {
			if name == IngressLatest {
				details = append(details, LatestIngressReservedDetail())
				continue
			}
			if exists {
				writes = append(writes, PlanIngressDelete(cur, by, at))
			}
			continue
		}
		in := *p
		if in.App != "" && in.App != app {
			details = append(details, domain.FieldDetail(prefix+"app", "mismatch", fmt.Sprintf("the ingress names app %q; the draft is %q's", in.App, app)))
		}
		if in.Name != "" && in.Name != name {
			details = append(details, domain.FieldDetail(prefix+"name", "mismatch", fmt.Sprintf("the ingress is named %q under the key %q", in.Name, name)))
		}
		in.App, in.Name, in.UpdatedBy, in.UpdatedAt = app, name, by, at
		if ds := append(in.Details(prefix), in.SystemDetails(prefix)...); len(ds) > 0 {
			details = append(details, ds...)
			continue
		}
		var stored *Ingress
		if exists {
			stored = &cur
		}
		if w, ok := PlanIngressPut(stored, in); ok {
			writes = append(writes, w)
		}
	}
	return writes, details
}

// LatestIngressReservedDetail is the block of a draft that deletes the
// system's ingress.
func LatestIngressReservedDetail() domain.Detail {
	return domain.FieldDetail("ingresses."+IngressLatest, "reserved", "latest is the system's ingress and cannot be deleted; make it private instead")
}

// LatestReservedDetail is the block of a draft that moves latest, which
// the system keeps on the newest revision.
func LatestReservedDetail() domain.Detail {
	return domain.FieldDetail("labels."+LabelLatest, "reserved", "latest is kept on the newest revision by publishing; it cannot be moved by hand")
}

// LabelTargetMissingDetail is the block of a label move to a revision that
// does not exist.
func LabelTargetMissingDetail(label string, n int) domain.Detail {
	return domain.FieldDetail("labels."+label, "not_found", fmt.Sprintf("label %q names %s, which does not exist", label, RevisionName(n)))
}

// DraftChange is one change a draft makes against its base: the kind, a
// path within it (a configuration key, "prompt.style",
// "actor.front.model.model": docs/2026-10-23-design-overlay.md §3.1, domain.Flatten;
// the label; the ingress; "release"), and the old and new values (null
// when absent). Configuration values are redacted as GetAppSettings
// redacts.
type DraftChange struct {
	Kind string `json:"kind"`
	Path string `json:"path"`
	From any    `json:"from"`
	To   any    `json:"to"`
	// Scopes and Live are a configuration change's key's policy
	// (SettingsWalk.KeyPolicy): the levels it may be set at and whether a session
	// reads it live; absent on the other kinds and on a key with no field.
	Scopes []string `json:"scopes,omitempty"`
	Live   bool     `json:"live,omitempty"`
}

// SameConfiguration reports whether two settings records say the same
// thing: App, Version and UpdatedAt aside, and an empty list or map the
// same as none.
func SameConfiguration(a, b domain.AppSettings) bool {
	return len(diffTrees(settingsTree(a), settingsTree(b))) == 0
}

// DiffConfiguration is what proposed changes against base, one change per
// differing flat key (domain.Flatten: objects by key; a list, a scalar and
// a prompt's value, prompt.<id>, are one leaf each), sorted by key. Keys
// are compared on the raw records, so a changed credential shows; the
// values shown are the redacted ones; each change's scopes and live are
// what the walk (nil: the kernel's) says of its key.
func DiffConfiguration(w *domain.SettingsWalk, base, proposed domain.AppSettings) []DraftChange {
	rawBase, rawProposed := settingsTree(base), settingsTree(proposed)
	paths := diffTrees(rawBase, rawProposed)
	redBase, redProposed := settingsTree(domain.RedactSettings(base)), settingsTree(domain.RedactSettings(proposed))
	shown := func(p jsonPath, raw, red any) any {
		if v := p.at(red); v != nil || p.at(raw) == nil {
			return v
		}
		return domain.Redacted // a credential redaction clears
	}
	out := make([]DraftChange, 0, len(paths))
	for _, p := range paths {
		ch := DraftChange{Kind: ChangeConfiguration, Path: p.String(), From: shown(p, rawBase, redBase), To: shown(p, rawProposed, redProposed)}
		if pol, ok := w.KeyPolicy(ch.Path); ok {
			ch.Scopes, ch.Live = pol.Scopes.Strings(), pol.Live
		}
		out = append(out, ch)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// DiffLabels is the label moves of proposed against current (label →
// revision), by label: a move to where the label already is, or the
// removal of a label that is not set, is no change.
func DiffLabels(current, proposed map[string]int) []DraftChange {
	out := []DraftChange{}
	for _, label := range sortedKeys(proposed) {
		var from, to any
		if n, ok := current[label]; ok {
			from = n
		}
		if n := proposed[label]; n != LabelRemove {
			to = n
		}
		if from != to {
			out = append(out, DraftChange{Kind: ChangeLabel, Path: label, From: from, To: to})
		}
	}
	return out
}

// DiffIngresses is the proposed ingresses against the stored ones, by
// name, each compared as SameAs compares (its App and Name the stored
// one's and the key): a put of what is stored, or the deletion of what is
// not, is no change. The values shown are normalized.
func DiffIngresses(current map[string]Ingress, proposed map[string]*Ingress) []DraftChange {
	out := []DraftChange{}
	for _, name := range sortedKeys(proposed) {
		cur, exists := current[name]
		var from, to any
		if exists {
			from = cur.Normalized()
		}
		if p := proposed[name]; p != nil {
			in := *p
			in.Name = name
			if exists {
				in.App = cur.App
			}
			if exists && cur.SameAs(in) {
				continue
			}
			to = in.Normalized()
		} else if !exists {
			continue
		}
		out = append(out, DraftChange{Kind: ChangeIngress, Path: name, From: from, To: to})
	}
	return out
}

// ---- the JSON-path diff -------------------------------------------------------

// settingsTree is s as generic JSON without the record's bookkeeping
// (domain.RecordKeys) and without empty values.
func settingsTree(s domain.AppSettings) any {
	raw, err := json.Marshal(s)
	if err != nil {
		panic(fmt.Sprintf("catalog: encode app settings: %v", err)) // plain data
	}
	var tree map[string]any
	if err := json.Unmarshal(raw, &tree); err != nil {
		panic(fmt.Sprintf("catalog: decode app settings: %v", err))
	}
	for _, k := range domain.RecordKeys() {
		delete(tree, k)
	}
	return prune(tree)
}

// prune drops nulls, empty lists and empty objects from objects, so absent
// and empty compare equal; it returns nil for a value that is all empty.
func prune(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			if p := prune(e); p == nil {
				delete(x, k)
			} else {
				x[k] = p
			}
		}
		if len(x) == 0 {
			return nil
		}
		return x
	case []any:
		if len(x) == 0 {
			return nil
		}
		for i, e := range x {
			x[i] = prune(e)
		}
		return x
	default:
		return v
	}
}

// jsonPath is a path into a JSON tree, by object keys.
type jsonPath []string

// String is the path as a flat key (domain.JoinKey).
func (p jsonPath) String() string { return domain.JoinKey(p...) }

func (p jsonPath) with(key string) jsonPath {
	return append(append(jsonPath(nil), p...), key)
}

// at is the value at p in tree; nil when absent.
func (p jsonPath) at(tree any) any {
	v := tree
	for _, k := range p {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// diffTrees is the flat keys where a and b differ: objects are walked by
// key, and anything else (a list, a scalar, a prompt's value) is one leaf.
func diffTrees(a, b any) []jsonPath {
	var out []jsonPath
	var walk func(p jsonPath, a, b any)
	walk = func(p jsonPath, a, b any) {
		am, aok := a.(map[string]any)
		bm, bok := b.(map[string]any)
		leaf := len(p) == 2 && p[0] == domain.KeyPrefixPrompt
		// an object against nothing is its keys against nothing, so an
		// added value is "prompt.style", not all of "prompt"
		if !leaf && (aok || a == nil) && (bok || b == nil) && (aok || bok) {
			keys := map[string]bool{}
			for k := range am {
				keys[k] = true
			}
			for k := range bm {
				keys[k] = true
			}
			for _, k := range sortedKeys(keys) {
				walk(p.with(k), am[k], bm[k])
			}
			return
		}
		if !reflect.DeepEqual(a, b) {
			out = append(out, p)
		}
	}
	walk(nil, a, b)
	return out
}

// ReadSettingsForPublish fills read's settings from the app's stored
// documents, as a PublishDraft operation reads them: Live the effective
// settings (left zero when there are none), Base the defaults and the
// environment merged, OverridesVersion the overrides document's version.
func ReadSettingsForPublish(read PublishRead, app string, docs []SettingsDoc) (PublishRead, error) {
	var below []json.RawMessage
	read.Live, read.Base, read.OverridesVersion = domain.AppSettings{}, nil, 0
	for _, k := range []SettingsKind{SettingsDefaults, SettingsEnvironment} {
		for _, d := range docs {
			if d.Kind == k {
				below = append(below, d.Doc)
			}
		}
	}
	for _, d := range docs {
		if d.Kind == SettingsOverrides {
			read.OverridesVersion = d.Version
		}
	}
	base, err := MergeSettingsDocs(below...)
	if err != nil {
		return read, err
	}
	read.Base = base
	if len(docs) > 0 {
		live, err := EffectiveSettings(app, docs)
		if err != nil {
			return read, err
		}
		read.Live = live
	}
	return read, nil
}
