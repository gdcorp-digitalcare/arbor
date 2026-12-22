package floors_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
)

// An open through an ingress runs the ingress's target revision, so the
// anonymous admission at that route is the target's settings', not the
// latest label's (docs/model.md §4.1): an ingress pinned on a revision that
// admits anonymous callers opens for one while latest has stopped
// admitting them, and the other way round an ingress on a revision that
// does not refuses one 401 while latest admits them.
func TestAnAnonymousOpenThroughAnIngressIsAdmittedByItsTarget(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(floorsAppTS)}})
	roles := func(aud ...domain.Audience) domain.AppSettings {
		var admits []domain.Admit
		for _, a := range aud {
			admits = append(admits, domain.AdmitAudience(a))
		}
		return domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"gm": {domain.AdmitAudience(domain.AudienceService)}, "player": admits}}
	}
	latestRevision := func() int {
		t.Helper()
		l, err := n.App.Stores.Catalog.GetLabel(n.Ctx, app, catalog.LabelLatest)
		require.NoError(t, err)
		return l.Revision
	}
	open := func(ingress string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, n.URL()+"/v1/apps/"+app+"/ingress/"+ingress+"/sessions", bytes.NewReader([]byte(`{}`)))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	n.PutSettings(roles("player", domain.AudienceAnonymous))
	n.PutIngress(app, catalog.Ingress{Name: "early", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: latestRevision()}})
	n.PutSettings(roles("player"))
	code, body := open("latest")
	require.Equal(t, http.StatusUnauthorized, code, "latest admits no anonymous caller: %s", body)
	code, body = open("early")
	assert.Equal(t, http.StatusCreated, code, "the ingress's target admits anonymous callers: %s", body)

	n.PutIngress(app, catalog.Ingress{Name: "closed", Public: true, Target: catalog.IngressTarget{Kind: catalog.IngressRevision, Revision: latestRevision()}})
	n.PutSettings(roles("player", domain.AudienceAnonymous))
	code, body = open("latest")
	require.Equal(t, http.StatusCreated, code, "latest admits anonymous callers again: %s", body)
	code, body = open("closed")
	assert.Equal(t, http.StatusUnauthorized, code, "the ingress's target does not: %s", body)
}
