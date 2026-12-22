package usecase_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// stubAdmits is a kind admission (catalog.IngressKindAdmits) that admits a
// revision whose manifest has a root named "front" for every kind but
// http: what the root hands the use cases, without the edge's protocol.
func stubAdmits(kind string, m domain.Manifest, field string) []domain.Detail {
	if m.IsExposedRoot("one") {
		return nil
	}
	return []domain.Detail{domain.FieldDetail(field, "no_front", kind+" needs a front")}
}

// An ingress of a kind is admitted only over revisions its kind admits
// (docs/2026-11-07-design-a2a.md §2.3): the draft that writes one is blocked, under
// "ingresses.<name>.kind", over a revision without; and a publish that
// moves a label such an ingress follows onto a revision its kind does not
// admit is refused (req.invalid.ingress), the one-shot build's and a
// revision's alike. The http kind admits every app.
func TestIngressKindAdmission(t *testing.T) {
	e := newEnv(t)
	s := careSettings()
	_, err := e.putSettings.Do(as(service), envDoc(s))
	require.NoError(t, err)
	e.publishManifest(t, manifestV2JSON) // r1: has front
	review := usecase.ReviewDraft{Coord: e.cat, Admits: stubAdmits}
	stage, publish := usecase.StageDraft{Coord: e.cat, Clock: e.clock}, usecase.PublishDraft{Review: review, Clock: e.clock}
	ctx := as(employee)
	latest := catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}
	_, err = stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 1, Settings: s,
		Ingresses: map[string]*catalog.Ingress{"agents": {Public: true, Kind: catalog.IngressA2A, Target: latest}, "web": {Public: true, Target: latest}}})
	require.NoError(t, err)
	r, err := review.Do(ctx, "care")
	require.NoError(t, err)
	assert.NotContains(t, detailCodes(r.Blocks), "ingresses.agents.kind", "r1 has one")
	_, err = publish.Do(ctx, usecase.PublishDraftCmd{App: "care"})
	require.NoError(t, err)

	// a release without one: the one-shot publish moving latest is refused
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(manifestV2JSON), &m))
	m["session"].(map[string]any)["exposed"] = []any{"two"}
	raw, _ := json.Marshal(m)
	b := usecase.Build{Builder: &fakeBuilder{out: usecase.BuilderOutput{Manifest: raw, Bundle: []byte("bundle-js 2")}}, Coord: e.cat, Clock: e.clock, TempDir: t.TempDir(), Admits: stubAdmits}
	res, err := b.Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 2;"}, Publish: true, Dev: true})
	require.Error(t, err, "%+v", res.Diagnostics)
	assert.True(t, domain.HasCode(err, catalog.CodeInvalidIngress), "%v %v", err, res)
	assert.Equal(t, []domain.Detail{domain.FieldDetail("ingresses.agents.kind", "no_front", "a2a needs a front")}, domain.As(err).Details, "the http ingress following latest says nothing")

	// published without a label, then a revision moving latest onto it
	res, err = (usecase.Build{Builder: b.Builder, Coord: e.cat, Clock: e.clock, TempDir: t.TempDir()}).Do(as(service), usecase.BuildCmd{Entry: "app.ts", Files: map[string]string{"app.ts": "export default 2;"}, Publish: true, Dev: true, Label: "dark"})
	require.NoError(t, err)
	require.NotNil(t, res.Published, "%v", res.Diagnostics)
	_, err = usecase.PublishRevision{Coord: e.cat, Clock: e.clock, Admits: stubAdmits}.Do(as(service), usecase.PublishRevisionCmd{App: "care", Release: res.Published.Version})
	assert.True(t, domain.HasCode(err, catalog.CodeInvalidIngress), "%v", err)
	in, err := e.cat.GetIngress(context.Background(), "care", "agents")
	require.NoError(t, err)
	assert.Equal(t, catalog.IngressA2A, in.Kind)

	// and a draft that points the a2a ingress at it is blocked
	_, err = stage.Do(ctx, usecase.StageDraftCmd{App: "care", BaseSettings: 1, BaseRevision: 2, Settings: s,
		Ingresses: map[string]*catalog.Ingress{"agents": {Public: true, Kind: catalog.IngressA2A, Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: "dark"}}}})
	require.NoError(t, err)
	r, err = review.Do(ctx, "care")
	require.NoError(t, err)
	assert.Equal(t, "no_front", detailCodes(r.Blocks)["ingresses.agents.kind"])
}
