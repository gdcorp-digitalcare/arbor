package usecase_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An operator reads each ingress with its effective split per exposed
// root (docs/2026-10-23-design-ingress.md §3.4, §7): the brief's table, an ingress
// splitting r4 at 10 and r3 at 90, is r4 10 and r3 90 at a, r4 100 at b
// (only r4 exposes b); latest is listed first.
func TestReadIngressesShowsTheEffectiveSplitPerExposedRoot(t *testing.T) {
	e := newDuo(t, false)
	e.duoIngress(t, "prod", catalog.IngressTarget{Kind: catalog.IngressSplit,
		Split: []catalog.IngressShare{{Revision: 4, Weight: 10}, {Revision: 3, Weight: 90}}})
	e.duoIngress(t, "front", fixedOn(3))
	u := usecase.ReadIngresses{Coord: e.cat}
	ctx := context.Background()

	prod, err := u.Get(ctx, "duo", "prod")
	require.NoError(t, err)
	assert.Equal(t, map[string][]usecase.EffectiveShare{
		"a": {{Revision: 4, Weight: 10}, {Revision: 3, Weight: 90}},
		"b": {{Revision: 4, Weight: 100}},
	}, prod.Effective)

	all, err := u.List(ctx, "duo")
	require.NoError(t, err)
	var names []string
	for _, in := range all {
		names = append(names, in.Name)
	}
	assert.Equal(t, []string{"latest", "front", "prod"}, names, "latest first, then by name")
	assert.Equal(t, map[string][]usecase.EffectiveShare{"a": {{Revision: 4, Weight: 100}}, "b": {{Revision: 4, Weight: 100}}}, all[0].Effective,
		"latest follows the label latest (r4), which exposes both")
	assert.Equal(t, map[string][]usecase.EffectiveShare{"a": {{Revision: 3, Weight: 100}}}, all[1].Effective,
		"an ingress on r3, which exposes a alone, shows a alone")

	_, err = u.Get(ctx, "duo", "nope")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)
	log, err := u.Log(ctx, "duo", "prod")
	require.NoError(t, err)
	require.NotEmpty(t, log)
	assert.Nil(t, log[0].Before, "the first move created it")
	_, err = u.Log(ctx, "duo", "nope")
	assert.True(t, domain.HasCode(err, "not_found.ingress"), "%v", err)
}

// A split's shares are renormalized over the revisions exposing the root
// (catalog.Ingress.Pick's draw): r2 at 30, r3 at 30 and latest (r4) at 40
// is the three as declared at a, r4 at 100 at b.
// Shares naming one revision twice are merged; weights left by the
// rounding go to the largest remainders.
func TestReadIngressesRenormalizesASplitOverTheRootsRevisions(t *testing.T) {
	e := newDuo(t, false)
	e.duoIngress(t, "ramp", catalog.IngressTarget{Kind: catalog.IngressSplit,
		Split: []catalog.IngressShare{{Revision: 2, Weight: 30}, {Revision: 3, Weight: 30}, {Label: catalog.LabelLatest, Weight: 40}}})
	e.duoIngress(t, "thirds", catalog.IngressTarget{Kind: catalog.IngressSplit,
		Split: []catalog.IngressShare{{Revision: 4, Weight: 20}, {Revision: 3, Weight: 40}, {Revision: 2, Weight: 20}, {Label: catalog.LabelLatest, Weight: 20}}})
	u := usecase.ReadIngresses{Coord: e.cat}
	got, err := u.Get(context.Background(), "duo", "ramp")
	require.NoError(t, err)
	assert.Equal(t, []usecase.EffectiveShare{{Revision: 2, Weight: 30}, {Revision: 3, Weight: 30}, {Revision: 4, Weight: 40}}, got.Effective["a"])
	assert.Equal(t, []usecase.EffectiveShare{{Revision: 4, Weight: 100}}, got.Effective["b"])

	got, err = u.Get(context.Background(), "duo", "thirds")
	require.NoError(t, err)
	assert.Equal(t, []usecase.EffectiveShare{{Revision: 4, Weight: 40}, {Revision: 3, Weight: 40}, {Revision: 2, Weight: 20}}, got.Effective["a"],
		"r4 named twice is one share of 40")
	assert.Equal(t, []usecase.EffectiveShare{{Revision: 4, Weight: 100}}, got.Effective["b"])
}
