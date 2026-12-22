package usecase

import (
	"context"
	"slices"
	"sort"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// ReadIngresses reads an app's ingresses for an operator
// (docs/2026-10-23-design-ingress.md §6, §7): each with its effective split per
// exposed root, and an ingress's log. The writes go through the draft only.
type ReadIngresses struct {
	Coord catalog.Store
}

// IngressRead is an ingress as an operator reads it: the ingress, and the
// effective split per exposed root (§3.4): for each root a revision its
// target yields now exposes, the revisions a session opened at that root
// is drawn among and their weights, renormalized over them to sum to 100.
// A root no target revision exposes is absent.
type IngressRead struct {
	catalog.Ingress
	Effective map[string][]EffectiveShare
}

// EffectiveShare is one revision of a root's effective split and its
// weight (1 to 100).
type EffectiveShare struct {
	Revision int `json:"revision"`
	Weight   int `json:"weight"`
}

// List is every ingress of app, latest first, then by name.
func (u ReadIngresses) List(ctx context.Context, app string) ([]IngressRead, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	all, err := u.Coord.ListIngresses(ctx, app)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(all, func(i, j int) bool {
		if (all[i].Name == catalog.IngressLatest) != (all[j].Name == catalog.IngressLatest) {
			return all[i].Name == catalog.IngressLatest
		}
		return all[i].Name < all[j].Name
	})
	w := u.world(ctx, app)
	out := make([]IngressRead, 0, len(all))
	for _, in := range all {
		eff, err := w.effective(in)
		if err != nil {
			return nil, err
		}
		out = append(out, IngressRead{Ingress: in, Effective: eff})
	}
	return out, nil
}

// Get is one ingress of app (not_found.ingress).
func (u ReadIngresses) Get(ctx context.Context, app, name string) (IngressRead, error) {
	if err := requireApp(app); err != nil {
		return IngressRead{}, err
	}
	in, err := u.Coord.GetIngress(ctx, app, name)
	if err != nil {
		return IngressRead{}, err
	}
	eff, err := u.world(ctx, app).effective(in)
	if err != nil {
		return IngressRead{}, err
	}
	return IngressRead{Ingress: in, Effective: eff}, nil
}

// Log is an ingress's moves, oldest first; an ingress that never existed
// is not_found.ingress (one deleted keeps its log).
func (u ReadIngresses) Log(ctx context.Context, app, name string) ([]catalog.IngressMove, error) {
	if err := requireApp(app); err != nil {
		return nil, err
	}
	moves, err := u.Coord.IngressLog(ctx, app, name)
	if err != nil {
		return nil, err
	}
	if len(moves) == 0 {
		return nil, catalog.IngressNotFound(app, name)
	}
	return moves, nil
}

// ingressReader resolves an ingress's target against the app's labels and
// revisions as they are, caching what it reads.
type ingressReader struct {
	ctx       context.Context
	coord     catalog.Store
	app       string
	labels    map[string]int
	labelsErr error
	exposed   map[int][]string // revision → the roots it exposes, by name
	manifests map[string]domain.Manifest
}

func (u ReadIngresses) world(ctx context.Context, app string) *ingressReader {
	return &ingressReader{ctx: ctx, coord: u.Coord, app: app, exposed: map[int][]string{}, manifests: map[string]domain.Manifest{}}
}

// revision is the roots revision n exposes; ok false when it does not
// exist.
func (r *ingressReader) revision(n int) ([]string, bool, error) {
	if g, ok := r.exposed[n]; ok {
		return g, true, nil
	}
	rev, err := r.coord.GetRevision(r.ctx, r.app, n)
	if domain.HasCode(err, "not_found") {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	m, ok := r.manifests[rev.ReleaseVersion]
	if !ok {
		if m, err = releaseManifest(r.ctx, r.coord, r.app, rev.ReleaseVersion); err != nil {
			return nil, false, err
		}
		r.manifests[rev.ReleaseVersion] = m
	}
	ids := m.ExposedRoots()
	r.exposed[n] = ids
	return ids, true, nil
}

// resolve is the revision ref names now; ok false for a label the app
// lacks or a revision that does not exist.
func (r *ingressReader) resolve(ref catalog.IngressRef) (int, bool, error) {
	n := ref.Revision
	if ref.Label != "" {
		if r.labels == nil && r.labelsErr == nil {
			all, err := r.coord.ListLabels(r.ctx, r.app)
			r.labels, r.labelsErr = map[string]int{}, err
			for _, l := range all {
				r.labels[l.Label] = l.Revision
			}
		}
		if r.labelsErr != nil {
			return 0, false, r.labelsErr
		}
		var ok bool
		if n, ok = r.labels[ref.Label]; !ok {
			return 0, false, nil
		}
	}
	_, ok, err := r.revision(n)
	return n, ok, err
}

// effective is in's split per exposed root (IngressRead.Effective): the
// roots a revision its target yields exposes, each with the shares whose
// revision exposes it, merged by revision, renormalized as
// catalog.Ingress.Pick draws them.
func (r *ingressReader) effective(in catalog.Ingress) (map[string][]EffectiveShare, error) {
	type share struct{ revision, weight int }
	var shares []share
	t := in.Normalized().Target
	if t.Kind == catalog.IngressSplit {
		for _, s := range t.Split {
			n, ok, err := r.resolve(catalog.IngressRef{Revision: s.Revision, Label: s.Label})
			if err != nil {
				return nil, err
			}
			if ok && s.Weight > 0 {
				shares = append(shares, share{n, s.Weight})
			}
		}
	} else if refs := in.Targets(); len(refs) > 0 {
		n, ok, err := r.resolve(refs[0])
		if err != nil {
			return nil, err
		}
		if ok {
			shares = append(shares, share{n, 100})
		}
	}
	var names []string
	for _, s := range shares {
		ids, _, _ := r.revision(s.revision)
		for _, id := range ids {
			if !slices.Contains(names, id) {
				names = append(names, id)
			}
		}
	}
	out := map[string][]EffectiveShare{}
	for _, gw := range names {
		var eligible []EffectiveShare
		total := 0
		for _, s := range shares {
			ids, _, _ := r.revision(s.revision)
			if !slices.Contains(ids, gw) {
				continue
			}
			total += s.weight
			if i := slices.IndexFunc(eligible, func(e EffectiveShare) bool { return e.Revision == s.revision }); i >= 0 {
				eligible[i].Weight += s.weight
				continue
			}
			eligible = append(eligible, EffectiveShare{Revision: s.revision, Weight: s.weight})
		}
		out[gw] = renormalized(eligible, total)
	}
	return out, nil
}

// renormalized is shares scaled so their weights sum to 100 (the largest
// remainders rounded up, ties to the earlier share).
func renormalized(shares []EffectiveShare, total int) []EffectiveShare {
	if total <= 0 || total == 100 {
		return shares
	}
	out := slices.Clone(shares)
	type rem struct{ i, r int }
	var rems []rem
	sum := 0
	for i, s := range out {
		out[i].Weight = s.Weight * 100 / total
		sum += out[i].Weight
		rems = append(rems, rem{i, s.Weight * 100 % total})
	}
	sort.SliceStable(rems, func(a, b int) bool { return rems[a].r > rems[b].r })
	for k := 0; sum < 100 && k < len(rems); k++ {
		out[rems[k].i].Weight++
		sum++
	}
	return out
}
