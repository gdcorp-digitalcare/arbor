package catalog_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

func TestDiffIngresses(t *testing.T) {
	stable := labelIngress("stable")
	fixed := catalog.Ingress{App: "duo", Name: "canary", Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 4}}
	current := map[string]catalog.Ingress{"prod": stable, "canary": fixed}

	same := stable
	same.App, same.Name, same.UpdatedBy = "", "", "someone" // the key and the stored one name it
	moved := stable
	moved.Target = catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 12}
	added := catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressLabel}}

	got := catalog.DiffIngresses(current, map[string]*catalog.Ingress{
		"prod": &same, "canary": nil, "gone": nil, "cust": &added,
	})
	assert.Equal(t, []catalog.DraftChange{
		{Kind: catalog.ChangeIngress, Path: "canary", From: fixed.Normalized(), To: nil},
		{Kind: catalog.ChangeIngress, Path: "cust", From: nil, To: catalog.Ingress{Name: "cust",
			Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Kind: catalog.IngressHTTP}},
	}, got, "an unchanged ingress and deleting an absent one are no change; the values normalized")

	got = catalog.DiffIngresses(current, map[string]*catalog.Ingress{"prod": &moved})
	require.Len(t, got, 1)
	assert.Equal(t, "prod", got[0].Path)
	assert.Equal(t, moved.Normalized(), got[0].To)
}

// planOf is a draft publish of app duo's draft d over r1 (latest on it)
// with the stored ingresses given.
func planOf(t *testing.T, d catalog.Draft, newest *catalog.Revision, stored map[string]catalog.Ingress) (catalog.DraftPlan, error) {
	t.Helper()
	d.App, d.Version = "duo", 1
	if newest != nil {
		d.BaseRevision = newest.Number
	}
	release := "1.0.0"
	return catalog.PlanDraftPublish(catalog.PublishDraftCmd{Draft: d, Release: release, CreatedAt: time.Unix(100, 0).UTC(), CreatedBy: "op-1"},
		catalog.PublishRead{Stored: &d, Newest: newest, HasRelease: true, Ingresses: stored,
			RevisionExists: func(n int) bool { return newest != nil && n <= newest.Number }})
}

func TestPlanDraftPublish_Ingresses(t *testing.T) {
	r1 := &catalog.Revision{App: "duo", Number: 1, ReleaseVersion: "1.0.0"}
	at := time.Unix(100, 0).UTC()
	latest := catalog.LatestIngress("duo", "op-0", time.Unix(1, 0).UTC())
	prod := labelIngress("stable")
	stored := map[string]catalog.Ingress{catalog.IngressLatest: latest, "prod": prod, "old": fixedIngress("old", 1)}

	same := prod
	private := latest
	private.Public = false
	cust := catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressLabel}}
	plan, err := planOf(t, catalog.Draft{Ingresses: map[string]*catalog.Ingress{
		"prod": &same, "old": nil, "absent": nil, catalog.IngressLatest: &private, "cust": &cust,
	}}, r1, stored)
	require.NoError(t, err)
	assert.False(t, plan.Mint, "ingress moves alone mint nothing")

	wantCust := catalog.Ingress{App: "duo", Name: "cust", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest},
		Kind: catalog.IngressHTTP, UpdatedBy: "op-1", UpdatedAt: at}
	wantLatest := private.Normalized()
	wantLatest.UpdatedBy, wantLatest.UpdatedAt = "op-1", at
	oldN := fixedIngress("old", 1).Normalized()
	latestN := latest.Normalized()
	assert.Equal(t, []catalog.IngressWrite{
		{After: &wantCust, Move: catalog.IngressMove{App: "duo", Name: "cust", After: &wantCust, By: "op-1", At: at}},
		{After: &wantLatest, Move: catalog.IngressMove{App: "duo", Name: catalog.IngressLatest, Before: &latestN, After: &wantLatest, By: "op-1", At: at}},
		{Move: catalog.IngressMove{App: "duo", Name: "old", Before: &oldN, By: "op-1", At: at}},
	}, plan.Ingresses, "by name: a creation, latest made private, a deletion; nothing for the unchanged one or the absent deletion")
}

func fixedIngress(name string, rev int) catalog.Ingress {
	return catalog.Ingress{App: "duo", Name: name, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: rev}}
}

func TestPlanDraftPublish_IngressBlocks(t *testing.T) {
	r1 := &catalog.Revision{App: "duo", Number: 1, ReleaseVersion: "1.0.0"}
	stored := map[string]catalog.Ingress{catalog.IngressLatest: catalog.LatestIngress("duo", "", time.Time{})}
	bad := catalog.Ingress{Target: catalog.IngressTarget{Kind: catalog.IngressSplit, Split: []catalog.IngressShare{{Revision: 1, Weight: 60}}}}
	moved := catalog.LatestIngress("duo", "", time.Time{})
	moved.Target = catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: 1}
	other := fixedIngress("x", 1)
	other.App = "care"
	named := fixedIngress("y", 1)
	for name, tc := range map[string]struct {
		ingresses map[string]*catalog.Ingress
		fields    []string
	}{
		"malformed":       {map[string]*catalog.Ingress{"prod": &bad}, []string{"ingresses.prod.target.split"}},
		"bad key":         {map[string]*catalog.Ingress{"Prod": {Target: catalog.IngressTarget{Kind: catalog.IngressLabel}}}, []string{"ingresses.Prod.name"}},
		"delete latest":   {map[string]*catalog.Ingress{catalog.IngressLatest: nil}, []string{"ingresses.latest"}},
		"latest retarget": {map[string]*catalog.Ingress{catalog.IngressLatest: &moved}, []string{"ingresses.latest.target"}},
		"another app":     {map[string]*catalog.Ingress{"x": &other}, []string{"ingresses.x.app"}},
		"another name":    {map[string]*catalog.Ingress{"z": &named}, []string{"ingresses.z.name"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := planOf(t, catalog.Draft{Ingresses: tc.ingresses}, r1, stored)
			require.Error(t, err)
			assert.True(t, domain.HasCode(err, catalog.CodeInvalidDraft), "%v", err)
			assert.Equal(t, tc.fields, fields(err))
		})
	}
}

// The first revision brings latest (the store writes it with the
// revision): a draft that mints it plans its own change to latest over
// the one the store writes.
func TestPlanDraftPublish_FirstRevisionBringsLatest(t *testing.T) {
	at := time.Unix(100, 0).UTC()
	plan, err := planOf(t, catalog.Draft{Settings: domain.AppSettings{App: "duo"}}, nil, nil)
	require.NoError(t, err)
	assert.True(t, plan.Mint)
	assert.Empty(t, plan.Ingresses, "the store writes latest with the revision; the plan does not")

	private := catalog.LatestIngress("duo", "", time.Time{})
	private.Public = false
	plan, err = planOf(t, catalog.Draft{Ingresses: map[string]*catalog.Ingress{catalog.IngressLatest: &private}}, nil, nil)
	require.NoError(t, err)
	require.Len(t, plan.Ingresses, 1)
	before := catalog.LatestIngress("duo", "op-1", at)
	assert.Equal(t, &before, plan.Ingresses[0].Move.Before, "planned over the latest the first revision brings")
	assert.False(t, plan.Ingresses[0].After.Public)

	same := catalog.LatestIngress("duo", "", time.Time{})
	plan, err = planOf(t, catalog.Draft{Ingresses: map[string]*catalog.Ingress{catalog.IngressLatest: &same}}, nil, nil)
	require.NoError(t, err)
	assert.Empty(t, plan.Ingresses, "staging latest as the system writes it is no change")
}
