package arbor

import (
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/httpapi/a2a"
)

// ingressKindAdmits is each ingress kind's admission over a revision's
// manifest (catalog.IngressKindAdmits, docs/2026-11-07-design-a2a.md §2.3), handed to
// the use cases that publish and review: an a2a ingress routes only to a
// revision with an A2A agent (the a2a builder's composition, a2a.Admits);
// the http kind admits every app. The protocols are the edge's, so the
// root hands the catalog's checks the function.
func ingressKindAdmits() catalog.IngressKindAdmits {
	return func(kind string, m domain.Manifest, field string) []domain.Detail {
		switch kind {
		case catalog.IngressA2A:
			return a2a.Admits(m, field)
		}
		return nil
	}
}

// a2aRoots is the roots of a manifest's A2A compositions, each agent's
// context root and task root (a2a.Agents): what the apps' listing calls
// kind a2a (usecase.ListApps.A2ARoots).
func a2aRoots(m domain.Manifest) []string {
	var out []string
	for _, ag := range a2a.Agents(m) {
		out = append(out, ag.Context, ag.Task)
	}
	return out
}
