package arbor_test

import (
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/check"
	"github.com/loaapp/arbor/usecase"
)

// A fresh case's replay is the quality host's explicit open as the service,
// so it runs on an app whose role map admits only its own users, not the
// service (walkthrough 2026-10-25 §1 item 1: every fresh cell failed
// auth.forbidden on the scaffolded app); a live open by the service
// at the same root is still judged by the role map.
func TestAFreshReplayRunsOnAnAppThatAdmitsNoService(t *testing.T) {
	n := arbortest.New(t, arbortest.WithResponder(qualityModel))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(variantsApp)}, "prompts/style.md": {Data: []byte("Be warm.")}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceEmployee})}})
	ops := n.Identity("ops", domain.AudienceEmployee)

	putEval(t, n, app, ops, "says", map[string]any{"slot": "sent", "kind": "reply", "match": "ships"})
	qualityCase(t, n, app, ops, map[string]any{"name": "fresh", "origin": map[string]any{},
		"feed":  map[string]any{"kind": "given", "items": []any{"where is my order?"}},
		"until": map[string]any{"kind": "reply"}})
	_, results := benchRun(t, n, app, ops, nil)
	require.Len(t, results, 1)
	res := results[0]
	require.False(t, res.Failed, "the fresh replay opened: %s", res.EndReason)
	g := gradeIn(t, res, "says")
	require.Len(t, g.Checks, 1)
	assert.Equal(t, check.Pass, g.Checks[0].Status, "%+v", g.Checks)

	// a live session is the role map's still, through the ingress or on an
	// explicit revision: the service is admitted to no role front's gate
	// takes
	svc := arbortest.Caller{Identity: arbortest.Service}.Context(n.Ctx)
	_, err := n.App.CreateSession.Do(svc, usecase.CreateSessionCmd{App: app, Root: "front"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
	latest, err := n.App.Stores.Catalog.GetLabel(n.Ctx, app, catalog.LabelLatest)
	require.NoError(t, err)
	_, err = n.App.CreateSession.Do(svc, usecase.CreateSessionCmd{App: app, Revision: latest.Revision, Root: "front"})
	assert.True(t, domain.HasCode(err, domain.CodeForbidden), "%v", err)
}
