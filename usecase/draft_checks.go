package usecase

import (
	"context"
	"fmt"
	"slices"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// draftShapeDetails is what a staged draft gets wrong on its own, before
// any read: negative numbers, a label that is not a label or is latest, a
// label move that is neither a revision nor a removal, and an ingress
// catalog.Ingress.Details refuses (under "ingresses.<name>.").
func draftShapeDetails(cmd StageDraftCmd) []domain.Detail {
	var out []domain.Detail
	for field, n := range map[string]int{"base_settings": cmd.BaseSettings, "base_revision": cmd.BaseRevision} {
		if n < 0 {
			out = append(out, domain.FieldDetail(field, "range", field+" is 0 or a positive integer"))
		}
	}
	if cmd.Release != "" && !domain.IsValidVersion(cmd.Release) {
		out = append(out, domain.FieldDetail("release", "format.semver", "release is a release version, or empty for the newest revision's"))
	}
	for _, label := range sortedKeys(cmd.Labels) {
		n := cmd.Labels[label]
		switch {
		case label == catalog.LabelLatest:
			out = append(out, catalog.LatestReservedDetail())
		case catalog.LabelDetail("labels."+label, label) != nil:
			out = append(out, *catalog.LabelDetail("labels."+label, label))
		case n != catalog.LabelRemove && n <= 0:
			out = append(out, domain.FieldDetail("labels."+label, "range", "a label moves to a revision number, or -1 removes it"))
		}
	}
	for _, name := range sortedKeys(cmd.Ingresses) {
		out = append(out, ingressShapeDetails(cmd.App, name, cmd.Ingresses[name])...)
	}
	return out
}

// ingressShapeDetails checks one proposed ingress as the publish will
// (catalog.PlanDraftPublish): deleting latest; an app or a name that is not
// the draft's and the key's; catalog.Ingress.Details and SystemDetails,
// under "ingresses.<name>.".
func ingressShapeDetails(app, name string, p *catalog.Ingress) []domain.Detail {
	prefix := "ingresses." + name + "."
	if p == nil {
		if name == catalog.IngressLatest {
			return []domain.Detail{catalog.LatestIngressReservedDetail()}
		}
		return nil
	}
	var out []domain.Detail
	in := *p
	if in.App != "" && in.App != app {
		out = append(out, domain.FieldDetail(prefix+"app", "mismatch", fmt.Sprintf("the ingress names app %q; the draft is %q's", in.App, app)))
	}
	if in.Name != "" && in.Name != name {
		out = append(out, domain.FieldDetail(prefix+"name", "mismatch", fmt.Sprintf("the ingress is named %q under the key %q", in.Name, name)))
	}
	in.App, in.Name = app, name
	return append(append(out, in.Details(prefix)...), in.SystemDetails(prefix)...)
}

// revisionShape is what one revision has for the ingress checks: its
// roots, in declared order.
type revisionShape struct {
	roots    []string
	manifest domain.Manifest
}

func (r revisionShape) has(root string) bool { return slices.Contains(r.roots, root) }

// ingressWorld is the app as the draft's publish would leave it, for the
// ingress checks (docs/2026-10-23-design-ingress.md §5): the revisions by number (the
// one the publish mints included), the labels once the draft's moves apply,
// and the ingresses once the draft's writes apply.
type ingressWorld struct {
	app       string
	revisions map[int]revisionShape
	labels    map[string]int
	moved     map[string]bool // labels the publish moves (latest when it mints)
	ingresses map[string]catalog.Ingress
	proposed  map[string]bool // the ingresses the draft writes
	malformed map[string]bool // proposed ones whose shape blocks: what they name is not judged
}

// ingressWorldOf reads the world: every revision's roots (one read of
// the release's build per revision), the minted revision's from the draft's
// release (m) and configuration.
func (u ReviewDraft) ingressWorldOf(ctx context.Context, out *DraftReview, revs []catalog.Revision, labels map[string]int, minted int, m *domain.Manifest) (ingressWorld, error) {
	app, d := out.App, out.draft
	w := ingressWorld{app: app, revisions: map[int]revisionShape{}, labels: map[string]int{}, moved: map[string]bool{},
		ingresses: map[string]catalog.Ingress{}, proposed: map[string]bool{}, malformed: map[string]bool{}}
	manifests := map[string]domain.Manifest{}
	for _, r := range revs {
		rm, ok := manifests[r.ReleaseVersion]
		if !ok {
			var err error
			if rm, err = releaseManifest(ctx, u.Coord, app, r.ReleaseVersion); err != nil {
				return ingressWorld{}, err
			}
			manifests[r.ReleaseVersion] = rm
		}
		w.revisions[r.Number] = shapeOf(rm)
	}
	if minted > 0 && m != nil {
		w.revisions[minted] = shapeOf(*m)
	}
	for label, n := range labels {
		w.labels[label] = n
	}
	if minted > 0 {
		w.labels[catalog.LabelLatest], w.moved[catalog.LabelLatest] = minted, true
	}
	for label, n := range d.Labels {
		if label == catalog.LabelLatest {
			continue
		}
		if n == catalog.LabelRemove {
			delete(w.labels, label)
		} else {
			w.labels[label] = n
		}
		w.moved[label] = true
	}
	stored, err := u.Coord.ListIngresses(ctx, app)
	if err != nil {
		return ingressWorld{}, err
	}
	for _, in := range stored {
		w.ingresses[in.Name] = in
	}
	if _, ok := w.ingresses[catalog.IngressLatest]; !ok && minted > 0 {
		w.ingresses[catalog.IngressLatest] = catalog.LatestIngress(app, "", d.UpdatedAt) // the store writes it with the first revision
	}
	for name, p := range d.Ingresses {
		w.proposed[name] = true
		w.malformed[name] = len(ingressShapeDetails(app, name, p)) > 0
		if p == nil {
			if name != catalog.IngressLatest {
				delete(w.ingresses, name)
			}
			continue
		}
		in := *p
		in.App, in.Name = app, name
		w.ingresses[name] = in.Normalized()
	}
	return w, nil
}

// shapeOf is the roots of the revision of m.
func shapeOf(m domain.Manifest) revisionShape {
	return revisionShape{roots: slices.Clone(m.Roots), manifest: m}
}

// targets is the revisions in's target yields once the draft applies, by
// ref: ok false for a ref naming a revision that does not exist or a label
// the app will not have.
func (w ingressWorld) target(ref catalog.IngressRef) (int, bool) {
	n := ref.Revision
	if ref.Label != "" {
		var ok bool
		if n, ok = w.labels[ref.Label]; !ok {
			return 0, false
		}
	}
	_, ok := w.revisions[n]
	return n, ok
}

// ingressBlocks is what blocks the publish in the ingresses as the draft
// leaves them (docs/2026-10-23-design-ingress.md §5), each under "ingresses.<name>.":
// a proposed ingress whose target names a revision that does not exist or
// a label the app will not have, which is also what a label move leaves
// an ingress following the label with. An ingress the draft does not write
// is judged only when a label its target follows moves: the others were
// judged when they were published.
func (w ingressWorld) ingressBlocks() []domain.Detail {
	var out []domain.Detail
	for _, name := range sortedKeys(w.ingresses) {
		in := w.ingresses[name]
		at := "ingresses." + name + "."
		refs := in.Targets()
		follows := slices.ContainsFunc(refs, func(r catalog.IngressRef) bool { return r.Label != "" && w.moved[r.Label] })
		if (!w.proposed[name] && !follows) || w.malformed[name] {
			continue
		}
		for i, ref := range refs {
			if _, ok := w.target(ref); ok {
				continue
			}
			if !w.proposed[name] {
				continue
			}
			field := at + "target"
			if in.Target.Kind == catalog.IngressSplit {
				field = fmt.Sprintf("%starget.split[%d]", at, i)
			}
			if ref.Label != "" {
				out = append(out, domain.FieldDetail(field+".label", "not_found", fmt.Sprintf("label %q does not exist once the draft applies", ref.Label)))
			} else {
				out = append(out, domain.FieldDetail(field+".revision", "not_found", fmt.Sprintf("%s does not exist", catalog.RevisionName(ref.Revision))))
			}
		}
	}
	return out
}

// kindBlocks is what blocks the publish in the ingresses' kinds
// (docs/2026-11-07-design-a2a.md §2.3): an ingress the draft writes, or one following
// a label the publish moves, whose kind does not admit a revision its
// target yields (catalog.IngressKindAdmits), under "ingresses.<name>.kind",
// once per ingress.
func (w ingressWorld) kindBlocks(admits catalog.IngressKindAdmits) []domain.Detail {
	var out []domain.Detail
	for _, name := range sortedKeys(w.ingresses) {
		in := w.ingresses[name]
		refs := in.Targets()
		follows := slices.ContainsFunc(refs, func(r catalog.IngressRef) bool { return r.Label != "" && w.moved[r.Label] })
		if (!w.proposed[name] && !follows) || w.malformed[name] {
			continue
		}
		for _, ref := range refs {
			n, ok := w.target(ref)
			if !ok {
				continue
			}
			if d := admits.Admission(in, w.revisions[n].manifest, "ingresses."+name+".kind"); len(d) > 0 {
				out = append(out, d...)
				break
			}
		}
	}
	return out
}

// kindRefusal is the refusal of a publish that moves label onto a revision
// of manifest m (catalog.Publishing's one-shot publish and a revision's):
// an ingress of app following the label whose kind does not admit m is
// req.invalid.ingress, the kind's details under "ingresses.<name>.kind"
// (docs/2026-11-07-design-a2a.md §2.3). Nil when every one admits it.
func kindRefusal(ctx context.Context, c catalog.Ingresses, admits catalog.IngressKindAdmits, app, label string, m domain.Manifest) error {
	if admits == nil || label == "" {
		return nil
	}
	all, err := c.ListIngresses(ctx, app)
	if err != nil {
		return err
	}
	var details []domain.Detail
	for _, in := range all {
		if !slices.ContainsFunc(in.Targets(), func(r catalog.IngressRef) bool { return r.Label == label }) {
			continue
		}
		details = append(details, admits.Admission(in, m, "ingresses."+in.Name+".kind")...)
	}
	if len(details) == 0 {
		return nil
	}
	return domain.New(catalog.CodeInvalidIngress, fmt.Sprintf("the publish moves %s onto a revision an ingress of %s does not admit", label, app)).
		WithDetails(details...).WithRetryable(false)
}

// ingressWarnings is what the publish records and does not refuse: what an
// ingress the draft writes pushes to that the node would refuse or cannot
// deliver (catalog.IngressWarnings: a private or loopback webhook, a kind
// not built).
func (w ingressWorld) ingressWarnings() []domain.Detail {
	var out []domain.Detail
	for _, name := range sortedKeys(w.ingresses) {
		if !w.proposed[name] || w.malformed[name] {
			continue
		}
		out = append(out, catalog.IngressWarnings("ingresses."+name+".", w.ingresses[name])...)
	}
	return out
}

// scheduleBlocks is what blocks the publish in the configuration's armed
// schedules (docs/2026-10-23-design-ingress.md §3.7): the ingress one fires through
// (schedule.<name>.ingress, latest when unset) must exist once the draft
// applies and yield a revision with the root the schedule posts to (its
// declaration's, which is required).
func (w ingressWorld) scheduleBlocks(m domain.Manifest, s domain.AppSettings) []domain.Detail {
	var out []domain.Detail
	for _, sc := range domain.SchedulesOf(m, s) {
		if sc.Spec == "" {
			continue
		}
		field := "schedule." + sc.Name + ".ingress"
		in, ok := w.ingresses[sc.Ingress]
		if !ok {
			out = append(out, domain.FieldDetail(field, "not_found", fmt.Sprintf("schedule %s fires through ingress %q, which the app does not have", sc.Name, sc.Ingress)))
			continue
		}
		root := sc.Root
		if root == "" {
			continue // the manifest refuses a schedule naming no root (schedules.<name>.root, required)
		}
		reached := false
		for _, ref := range in.Targets() {
			if n, ok := w.target(ref); ok && w.revisions[n].has(root) {
				reached = true
				break
			}
		}
		if !reached {
			out = append(out, domain.FieldDetail(field, "not_reached", fmt.Sprintf("schedule %s posts to root %q, which ingress %q reaches on no revision", sc.Name, root, sc.Ingress)))
		}
	}
	return out
}
