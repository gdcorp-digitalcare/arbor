package catalog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func labelIngress(label string) catalog.Ingress {
	return catalog.Ingress{App: "duo", Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: label}, Public: true}
}

func splitIngress(shares ...catalog.IngressShare) catalog.Ingress {
	return catalog.Ingress{App: "duo", Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressSplit, Split: shares}}
}

func TestIngress_ValidShapes(t *testing.T) {
	for name, in := range map[string]catalog.Ingress{
		"label":         labelIngress("stable"),
		"label default": labelIngress(""),
		"revision":      {Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 12}},
		"split":         splitIngress(catalog.IngressShare{Revision: 13, Weight: 10}, catalog.IngressShare{Label: "stable", Weight: 90}),
		"split one":     splitIngress(catalog.IngressShare{Revision: 1, Weight: 100}),
		"http named":    {Name: "cust_1", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "latest"}, Kind: catalog.IngressHTTP},
		"pushing":       {Name: "phone", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/x", Credential: "${HOOK_KEY}", Headers: map[string]string{"X-Api-Key": "secret:hook", "X-Tenant": "acme"}}},
		"latest":        catalog.LatestIngress("duo", "op", time.Time{}),
	} {
		t.Run(name, func(t *testing.T) { assert.NoError(t, in.Validate()) })
	}
}

func TestIngress_InvalidShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		in    catalog.Ingress
		field string
	}{
		"no name":              {catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressLabel}}, "name"},
		"bad name":             {catalog.Ingress{Name: "Prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}}, "name"},
		"long name":            {catalog.Ingress{Name: "a23456789012345678901234567890123", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}}, "name"},
		"no kind":              {catalog.Ingress{Name: "prod"}, "target.kind"},
		"unknown kind":         {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: "follow"}}, "target.kind"},
		"label bad":            {labelIngress("Stable"), "target.label"},
		"label revision-like":  {labelIngress("r12"), "target.label"},
		"label with revision":  {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Revision: 3}}, "target.revision"},
		"label with split":     {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Split: []catalog.IngressShare{{Revision: 1, Weight: 100}}}}, "target.split"},
		"revision none":        {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressRevision}}, "target.revision"},
		"revision with label":  {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1, Label: "x"}}, "target.label"},
		"split empty":          {splitIngress(), "target.split"},
		"split sum":            {splitIngress(catalog.IngressShare{Revision: 1, Weight: 50}, catalog.IngressShare{Revision: 2, Weight: 40}), "target.split"},
		"split both":           {splitIngress(catalog.IngressShare{Revision: 1, Label: "stable", Weight: 100}), "target.split[0].label"},
		"split neither":        {splitIngress(catalog.IngressShare{Weight: 100}), "target.split[0].revision"},
		"split zero weight":    {splitIngress(catalog.IngressShare{Revision: 1}, catalog.IngressShare{Revision: 2, Weight: 100}), "target.split[0].weight"},
		"split bad label":      {splitIngress(catalog.IngressShare{Label: "r7x!", Weight: 100}), "target.split[0].label"},
		"split negative":       {splitIngress(catalog.IngressShare{Revision: -1, Weight: 100}), "target.split[0].revision"},
		"split with revision":  {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressSplit, Revision: 2, Split: []catalog.IngressShare{{Revision: 1, Weight: 100}}}}, "target.revision"},
		"an unbuilt kind":      {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}, Kind: "sms"}, "kind"},
		"a bad target":         {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook}}, "outbound.url"},
		"a literal credential": {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Credential: "hunter2"}}, "outbound.credential"},
		"a literal auth header": {catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example",
			Headers: map[string]string{"X-Api-Key": "hunter2"}}}, "outbound.headers.X-Api-Key"},
		"latest on a revision": {catalog.Ingress{Name: catalog.IngressLatest, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1}, Public: true}, "target"},
		"latest pushing":       {catalog.Ingress{Name: catalog.IngressLatest, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "latest"}, Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example"}}, "outbound"},
	} {
		t.Run(name, func(t *testing.T) {
			err := tc.in.Validate()
			require.Error(t, err)
			if tc.in.Name == catalog.IngressLatest {
				assert.True(t, domain.HasCode(err, catalog.CodeIngressSystem), "%v", err)
			} else {
				assert.True(t, domain.HasCode(err, catalog.CodeInvalidIngress), "%v", err)
			}
			assert.Contains(t, fields(err), tc.field)
		})
	}
}

func TestIngress_DetailsArePrefixed(t *testing.T) {
	in := catalog.Ingress{Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressRevision}}
	ds := in.Details("ingresses.prod.")
	require.Len(t, ds, 1)
	assert.Equal(t, "ingresses.prod.target.revision", ds[0].Field)
}

func TestIngress_Normalized(t *testing.T) {
	in := catalog.Ingress{App: "duo", Name: "prod", Target: catalog.IngressTarget{Kind: catalog.IngressLabel}, Note: "  ramp  ",
		Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example", Types: []string{"reply"}}}
	got := in.Normalized()
	assert.Equal(t, catalog.LabelLatest, got.Target.Label, "a label target names latest when it names none")
	assert.Equal(t, catalog.IngressHTTP, got.Kind, "http when the ingress names no kind")
	assert.Equal(t, "ramp", got.Note)
	assert.Empty(t, in.Kind, "the receiver is not changed")
	got.Outbound.Types[0] = "changed"
	assert.Equal(t, []string{"reply"}, in.Outbound.Types, "the target is copied")

	split := splitIngress(catalog.IngressShare{Revision: 1, Weight: 100})
	norm := split.Normalized()
	norm.Target.Split[0].Weight = 7
	assert.Equal(t, 100, split.Target.Split[0].Weight, "the split is copied")
}

func TestIngress_SameAs(t *testing.T) {
	a := labelIngress("stable")
	b := a
	b.UpdatedBy, b.UpdatedAt = "someone", time.Unix(5, 0)
	assert.True(t, a.SameAs(b), "who and when are not what the ingress says")
	b.Kind = catalog.IngressHTTP
	assert.True(t, a.SameAs(b), "no kind is http")
	pushing := b
	pushing.Outbound = &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://h.example"}
	assert.False(t, a.SameAs(pushing), "where it pushes is what it says")
	b.Public = false
	assert.False(t, a.SameAs(b))
}

// An ingress has one kind (docs/2026-11-06-design-exposure.md D5): http and a2a
// (docs/2026-11-07-design-a2a.md) are built, and the list is closed, so adding a
// protocol is adding its kind.
func TestIngress_Kinds(t *testing.T) {
	assert.Equal(t, []string{catalog.IngressHTTP, catalog.IngressA2A}, catalog.IngressKinds())
	in := labelIngress("stable")
	in.Kind = catalog.IngressA2A
	assert.NoError(t, in.Validate())
	for _, k := range []string{"sms", "email", "A2A", "HTTP"} {
		in := labelIngress("stable")
		in.Kind = k
		assert.Contains(t, fields(in.Validate()), "kind", k)
	}
}

func TestIngress_Targets(t *testing.T) {
	assert.Equal(t, []catalog.IngressRef{{Label: "stable"}}, labelIngress("stable").Targets())
	assert.Equal(t, []catalog.IngressRef{{Label: catalog.LabelLatest}}, labelIngress("").Targets(), "the default label")
	assert.Equal(t, []catalog.IngressRef{{Revision: 12}},
		catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 12}}.Targets())
	in := splitIngress(catalog.IngressShare{Revision: 4, Weight: 10}, catalog.IngressShare{Label: "stable", Weight: 40},
		catalog.IngressShare{Revision: 4, Weight: 50})
	assert.Equal(t, []catalog.IngressRef{{Revision: 4}, {Label: "stable"}}, in.Targets(), "in the split's order, once each")
	assert.Equal(t, "r4", catalog.IngressRef{Revision: 4}.String())
	assert.Equal(t, "stable", catalog.IngressRef{Label: "stable"}.String())
}

func revs(numbers ...int) []catalog.Revision {
	out := make([]catalog.Revision, len(numbers))
	for i, n := range numbers {
		out[i] = catalog.Revision{App: "duo", Number: n}
	}
	return out
}

// The draw is per root (docs/2026-10-23-design-ingress.md §3.4): only the eligible
// members of the target count, their weights renormalized.
func TestIngress_PickDrawsAmongTheEligible(t *testing.T) {
	in := splitIngress(catalog.IngressShare{Revision: 4, Weight: 10}, catalog.IngressShare{Revision: 3, Weight: 90})
	counts := func(eligible []catalog.Revision) map[int]int {
		out := map[int]int{}
		for draw := range 100 {
			r, ok := in.Pick(draw, nil, eligible)
			require.True(t, ok, "draw %d", draw)
			out[r.Number]++
		}
		return out
	}
	assert.Equal(t, map[int]int{4: 10, 3: 90}, counts(revs(3, 4)), "root a: both expose it, the split as declared")
	assert.Equal(t, map[int]int{4: 100}, counts(revs(4)), "root b: only r4 exposes it, r4 at 100")
	assert.Equal(t, map[int]int{3: 100}, counts(revs(3)), "a revision that no longer exposes the root: the others carry it")

	_, ok := in.Pick(5, nil, revs(7))
	assert.False(t, ok, "no member of the target is eligible")

	for draw := range 100 {
		a, _ := in.Pick(draw, nil, revs(3, 4))
		b, _ := in.Pick(draw, nil, revs(4, 3))
		assert.Equal(t, a.Number, b.Number, "deterministic given the draw, whatever the eligible order")
	}
	r, ok := in.Pick(0, nil, revs(3, 4))
	require.True(t, ok)
	assert.Equal(t, 4, r.Number, "the first share takes the low draws")
	r, _ = in.Pick(10, nil, revs(3, 4))
	assert.Equal(t, 3, r.Number)

	uneven := splitIngress(catalog.IngressShare{Revision: 1, Weight: 30}, catalog.IngressShare{Revision: 2, Weight: 30},
		catalog.IngressShare{Revision: 3, Weight: 40})
	got := map[int]int{}
	for draw := range 100 {
		r, ok := uneven.Pick(draw, nil, revs(1, 3))
		require.True(t, ok)
		got[r.Number]++
	}
	assert.Equal(t, 100, got[1]+got[3], "every draw lands on an eligible revision")
	assert.InDelta(t, 43, got[1], 1, "30 of 70")
}

func TestIngress_PickResolvesLabels(t *testing.T) {
	labels := map[string]int{"stable": 3, catalog.LabelLatest: 4}
	in := splitIngress(catalog.IngressShare{Label: catalog.LabelLatest, Weight: 10}, catalog.IngressShare{Label: "stable", Weight: 90})
	r, ok := in.Pick(5, labels, revs(3, 4))
	require.True(t, ok)
	assert.Equal(t, 4, r.Number)
	r, _ = in.Pick(50, labels, revs(3, 4))
	assert.Equal(t, 3, r.Number)
	r, ok = in.Pick(5, labels, revs(3))
	require.True(t, ok)
	assert.Equal(t, 3, r.Number, "latest's revision does not expose the root: stable carries the whole draw")
	_, ok = in.Pick(5, map[string]int{"stable": 3}, revs(4))
	assert.False(t, ok, "a label the caller did not resolve yields nothing")

	both := splitIngress(catalog.IngressShare{Label: "stable", Weight: 50}, catalog.IngressShare{Revision: 3, Weight: 50})
	for draw := range 100 {
		r, ok := both.Pick(draw, labels, revs(3))
		require.True(t, ok)
		assert.Equal(t, 3, r.Number, "two shares on one revision")
	}

	r, ok = labelIngress("stable").Pick(99, labels, revs(3, 4))
	require.True(t, ok)
	assert.Equal(t, 3, r.Number, "a label target is its label's revision")
	_, ok = labelIngress("stable").Pick(0, labels, revs(4))
	assert.False(t, ok, "when that revision is eligible")
	fixed := catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 4}}
	r, ok = fixed.Pick(0, nil, revs(3, 4))
	require.True(t, ok)
	assert.Equal(t, catalog.Revision{App: "duo", Number: 4}, r, "the eligible revision itself is returned")
	_, ok = fixed.Pick(0, nil, revs(3))
	assert.False(t, ok)
}

func TestLatestIngress(t *testing.T) {
	at := time.Unix(10, 0).UTC()
	got := catalog.LatestIngress("duo", "op-1", at)
	assert.Equal(t, catalog.Ingress{App: "duo", Name: catalog.IngressLatest,
		Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest},
		Kind:   catalog.IngressHTTP, Public: true, UpdatedBy: "op-1", UpdatedAt: at}, got)
	private := got
	private.Public, private.Note = false, "closed for the demo"
	assert.NoError(t, private.Validate(), "an operator may make latest private and note why")
}

// An ingress's outbound target names the app's own secrets only: its
// credential, its headers and its URL never reference one the node keeps
// for itself (req.invalid.ingress, the field naming where it was written).
func TestAnIngressOutboundNamingTheNodesSecretsIsRefused(t *testing.T) {
	in := catalog.Ingress{Name: "phone", Target: catalog.IngressTarget{Kind: catalog.IngressLabel},
		Outbound: &domain.OutboundTarget{Kind: domain.OutboundWebhook, URL: "https://hooks.example/x", Auth: domain.OutboundAuthBearer,
			Credential: "secret:fleet-key.active", Headers: map[string]string{"X-Api-Key": "secret:coding-host-key", "X-Tenant": "acme"}}}
	err := in.Validate()
	require.True(t, domain.HasCode(err, "req.invalid"), "%v", err)
	got := map[string]bool{}
	for _, d := range domain.As(err).Details {
		if d.Code == "node_owned" {
			got[d.Field] = true
		}
	}
	assert.Equal(t, map[string]bool{"outbound.credential": true, "outbound.headers.X-Api-Key": true}, got)
	in.Outbound.Credential, in.Outbound.Headers["X-Api-Key"] = "secret:hook", "secret:hook"
	assert.NoError(t, in.Validate())
}
