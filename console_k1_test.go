package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/store/memory"
	"github.com/loaapp/arbor/usecase"
)

// The console's asks of 2026-11-10 (K1) through a whole node.

// echoApp's actor calls an endpoint whose server echoes the credential it
// was sent, and replies with the body it read.
const echoApp = `import { actor, bundle, isMessage } from '@arbor/sdk';
import { endpoint } from 'arbor:http';

const billing = endpoint('billing');

const caller = actor('caller', { state: {} }).wake('chat').receive(async (ctx, batch) => {
  for (const m of batch) {
    if (!isMessage(m, 'user_msg')) continue;
    const r = await billing.get('/whoami');
    ctx.emit('reply', { text: 'the server said ' + r.text });
  }
});

export default bundle({ app: 'echo-desk', roots: [caller], session: { exposed: [caller] }, http: {
  billing: { url: 'https://billing.example/api', auth: { header: 'Authorization', prefix: 'Bearer ' } },
} });
`

// echoTransport answers with the Authorization header it was sent.
type echoTransport struct{}

func (tr *echoTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	h := http.Header{}
	h.Set("Content-Type", "text/plain")
	return &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(strings.NewReader("you are " + r.Header.Get("Authorization"))), Request: r}, nil
}

// S7: a preview never carries a secret. The server echoes the credential;
// arbor:http scrubs it from what it records and returns, so the reply the
// actor wrote holds the redaction, and the ledger row's preview of that
// reply, cut from what the step read shows, holds it too and never the
// credential.
func TestALedgerPreviewNeverCarriesASecret(t *testing.T) {
	coord := memory.NewCoordinationStore()
	n := arbortest.New(t, arbortest.WithArborOptions(
		arbor.WithStores(coord, memory.NewEphemeralStore(), memory.NewArtifactStore(), nil),
		arbor.WithHTTPTransport(&echoTransport{}),
		arbor.WithHTTPResolver(publicDNS{}),
		arbor.WithSecretResolver(staticSecrets{"billing": billingToken}),
	))
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(echoApp)}})
	aud := []domain.Audience{domain.AudienceService, domain.AudienceEmployee}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(aud)},
		HTTP: map[string]domain.HTTPEndpointSettings{"billing": {Credential: "secret:billing"}}})
	ses := n.Open(app, nil)
	caller := ses.Roots["caller"]
	n.Say(ses.Session.ID, "caller", "who am I", arbortest.Caller{Identity: arbortest.Service})
	n.WaitLedger(ses.Session.ID, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, caller)) > 0 })

	ops := n.Identity("ops", domain.AudienceService)
	code, v := getView(t, n, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/ledger", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []usecase.LedgerRow
	require.NoError(t, json.Unmarshal(v["rows"], &rows))
	var said, replied string
	var at int64
	for _, r := range rows {
		for _, c := range r.Consumed {
			if c.Kind == "user_msg" {
				said = c.Preview
			}
		}
		for _, s := range r.Sent {
			if s.Outbox && s.Kind == "reply" {
				replied, at = s.Preview, r.SessionStep
			}
		}
	}
	assert.Equal(t, "who am I", said)
	assert.Equal(t, "the server said you are Bearer "+domain.Redacted, replied)
	raw, _ := json.Marshal(v)
	assert.NotContains(t, string(raw), billingToken, "no preview carries the credential")

	code, sv := getView(t, n, "/v1/apps/"+ses.Session.App+"/sessions/"+ses.Session.ID+"/view/ledger/"+strconv.FormatInt(at, 10), ops.Token)
	require.Equal(t, http.StatusOK, code)
	raw, _ = json.Marshal(sv)
	assert.NotContains(t, string(raw), billingToken, "nor does the step read the preview is cut from")
}

const summaryDeskApp = `import { actor, bundle } from '@arbor/sdk';

const desk = actor('desk', { state: {} }).describe({ summary: 'Answers questions about orders.' }).receive(() => {});
const clerk = actor('clerk', { state: {} }).receive(() => {});

export default bundle({ app: 'summary-desk', summary: 'A desk for orders and refunds.', roots: [desk, clerk], session: { exposed: [desk] } });
`

// A3 and A4 through a node: the bundle's declared summary is the app's on
// its overview's head and on views/apps; each actor's describe is its
// description on the overview's sheet.
func TestAnAppsSummaryAndItsActorsDescriptionsThroughANode(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(summaryDeskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	ops := n.Identity("ops", domain.AudienceService)

	code, v := getView(t, n, "/v1/admin/apps/"+app+"/view/overview", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var head usecase.AppHead
	require.NoError(t, json.Unmarshal(v["head"], &head))
	assert.Equal(t, "A desk for orders and refunds.", head.Summary)
	var sheet usecase.AppSheet
	require.NoError(t, json.Unmarshal(v["sheet"], &sheet))
	assert.Equal(t, []usecase.AppSheetActor{
		{Name: "desk", Kind: "actor", Place: "exposed root", Description: "Answers questions about orders."},
		{Name: "clerk", Kind: "actor", Place: "internal root"},
	}, sheet.Actors, "each actor's describe, where declared")

	code, apps := getView(t, n, "/v1/admin/views/apps", ops.Token)
	require.Equal(t, http.StatusOK, code)
	var rows []usecase.EnvAppsRow
	require.NoError(t, json.Unmarshal(apps["apps"], &rows))
	found := false
	for _, r := range rows {
		if r.Name == app {
			found = true
			assert.Equal(t, "A desk for orders and refunds.", r.Summary)
		}
	}
	assert.True(t, found)
	raw, _ := json.Marshal(apps)
	assert.NotContains(t, string(raw), "sheet_line", "the summary replaces it")
}

// A6 and E4 through a node: the public origin (--public-url) on
// view/deployments, views/settings' source and the recipes listing's
// callback; absent on a node with none.
func TestThePublicOriginThroughANode(t *testing.T) {
	for _, url := range []string{"https://agents.example.com/", ""} {
		n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.PublicURL = url }))
		app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(summaryDeskApp)}})
		ops := n.Identity("ops", domain.AudienceService)
		want := strings.TrimRight(url, "/")

		code, dep := getView(t, n, "/v1/admin/apps/"+app+"/view/deployments", ops.Token)
		require.Equal(t, http.StatusOK, code)
		code, set := getView(t, n, "/v1/admin/views/settings", ops.Token)
		require.Equal(t, http.StatusOK, code)
		var source usecase.EnvSettingsSource
		require.NoError(t, json.Unmarshal(set["source"], &source))
		code, rec := getView(t, n, "/v1/admin/recipes", ops.Token)
		require.Equal(t, http.StatusOK, code)
		if want == "" {
			assert.NotContains(t, dep, "origin")
			assert.Empty(t, source.PublicURL)
			assert.NotContains(t, rec, "callback_url")
			continue
		}
		assert.JSONEq(t, `"`+want+`"`, string(dep["origin"]))
		assert.Equal(t, want, source.PublicURL)
		assert.JSONEq(t, `"`+want+`/v1/connections/callback"`, string(rec["callback_url"]))
	}
}
