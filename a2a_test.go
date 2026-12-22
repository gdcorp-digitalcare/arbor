package arbor_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/catalog"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// shopAppTS is the Agent2Agent tests' app: an A2A agent the a2a builder
// wires, the order desk (the context agent, which says what it is and
// takes customers) and the order (the task actor, one per task: it asks
// for the address, then completes with a confirmation it stores as an
// artifact; it rejects a request for something it does not sell), beside
// a plain root of its own.
const shopAppTS = `import { a2a, actor, bundle } from '@arbor/sdk';

const front = actor('front', { state: {} })
  .describe({ summary: 'The order desk', description: 'Takes and tracks orders.', tags: ['orders'], examples: ['I want to order a lamp'] })
  .participants(['customer'])
  .receive(() => {});
const order = actor('order', { state: { item: '' } })
  .artifacts(['receipt'], { write: ['receipt'] })
  .a2aTask()
  .receive(async (ctx, batch) => {
    for (const m of batch) {
      if (m.type !== 'user_msg' || ctx.task.state !== 'working') continue;
      const text = (m.body as { text?: string }).text ?? '';
      const data = (m.body as { data?: { address?: string } }).data;
      if (ctx.state.item === '') {
        if (text.includes('dragon')) return ctx.task.reject('we do not sell dragons');
        ctx.state.item = text;
        ctx.task.needInput('Where should we ship it?');
        continue;
      }
      if (text.includes('hold')) { ctx.task.needInput('Holding: say when.'); continue; }
      await ctx.task.complete([{ kind: 'receipt', name: 'receipt-' + ctx.self.split('.').pop(), content: 'Shipped ' + ctx.state.item + ' to ' + (data?.address ?? text) }]);
    }
  });
const back = actor('back', { state: {} }).participants(['customer']).receive(() => {});
const shop = a2a({ context: front, task: order });

export default bundle({
  app: 'shop',
  roots: [...shop.roots, back],
  session: { roles: { customer: { max: 1, principal: true, may: ['artifacts.read'] } }, exposed: [...shop.exposed] },
  uses: { artifacts: { kinds: { receipt: { mime: 'text/plain' } } } },
});
`

// a2aNode boots a node with the shop app published, its customers mapped
// from the customer audience, and an ingress agents of kind a2a.
func a2aNode(t *testing.T, responder scripted.Responder, opts ...arbortest.Option) (*arbortest.Node, string) {
	t.Helper()
	n := arbortest.New(t, append([]arbortest.Option{arbortest.WithResponder(responder)}, opts...)...)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(shopAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	n.PutIngress(app, catalog.Ingress{Name: "agents", Target: catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}, Kind: catalog.IngressA2A, Public: true})
	return n, app
}

func a2aRequest(t *testing.T, n *arbortest.Node, method, path, token, body string, header map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, strings.NewReader(body))
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := n.Server().Client().Do(req)
	require.NoError(t, err)
	defer res.Body.Close()
	var b strings.Builder
	buf := make([]byte, 32<<10)
	for {
		k, err := res.Body.Read(buf)
		b.Write(buf[:k])
		if err != nil {
			break
		}
	}
	return res.StatusCode, b.String()
}

// An exposed root through an a2a ingress has a card, derived from its
// declaration: named and described by its describe, its interface under
// the root's path on the node's base URL (--public-url when given),
// streaming and pushes, a bearer token. No credential is needed to read
// it.
func TestA2ACardOfAnExposedRoot(t *testing.T) {
	n, app := a2aNode(t, nil, arbortest.WithConfig(func(c *arbor.Config) { c.PublicURL = "https://agents.example.test/" }))
	code, body := a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/agents/roots/front/agent-card.json", "", "", nil)
	require.Equal(t, http.StatusOK, code, body)
	var card map[string]any
	require.NoError(t, json.Unmarshal([]byte(body), &card))
	assert.Equal(t, "The order desk", card["name"])
	assert.Equal(t, "Takes and tracks orders.", card["description"])
	assert.Equal(t, "0.1.0-dev.1", card["version"], "the release the ingress routes the root to")
	assert.Equal(t, []any{map[string]any{"url": "https://agents.example.test/v1/apps/shop/ingress/agents/roots/front/a2a", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}}, card["supportedInterfaces"])
	assert.Equal(t, map[string]any{"streaming": true, "pushNotifications": true}, card["capabilities"])
	assert.Equal(t, []any{"text/plain"}, card["defaultOutputModes"], "the receipt kind's text/plain")
	skills, _ := card["skills"].([]any)
	require.Len(t, skills, 1)
	assert.Equal(t, "front", skills[0].(map[string]any)["id"], "nothing below it is described: the context's skill")

	// the task root is no agent of its own
	code, body = a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/agents/roots/order/agent-card.json", "", "", nil)
	assert.Equal(t, http.StatusNotFound, code, body)
	assert.Contains(t, body, "not_a2a_agent")

	// a root the app does not expose, an ingress it does not have
	code, body = a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/agents/roots/back/agent-card.json", "", "", nil)
	assert.Equal(t, http.StatusNotFound, code, body)
	code, body = a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/nope/roots/front/agent-card.json", "", "", nil)
	assert.Equal(t, http.StatusNotFound, code, body)
}

// One entrance speaks one protocol: the http ingress has no card, and the
// http kind's open and partition post refuse an a2a ingress
// (conflict.ingress_kind).
func TestA2AIngressKindsRefuseEachOther(t *testing.T) {
	n, app := a2aNode(t, nil)
	ana := n.Identity("ana", "customer")
	code, body := a2aRequest(t, n, http.MethodGet, "/v1/apps/"+app+"/ingress/latest/roots/front/agent-card.json", "", "", nil)
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, catalog.CodeIngressKind)

	code, body = a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/agents/sessions", ana.Token, `{}`, nil)
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, catalog.CodeIngressKind)
	code, body = a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/agents/partitions/p1/roots/front/messages", ana.Token, `{"payload":{"text":"hi"}}`, nil)
	assert.Equal(t, http.StatusConflict, code, body)
	assert.Contains(t, body, catalog.CodeIngressKind)

	// the http ingress still opens
	code, body = a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", ana.Token, `{}`, nil)
	assert.Equal(t, http.StatusCreated, code, body)
}

// The a2a kind admits only an app with an A2A agent (docs/2026-11-07-design-a2a.md
// §2.3): a draft that gives an app without the composition an a2a ingress
// cannot be published, told why; the same app's http ingress can.
func TestA2AIngressRefusesAnAppWithoutAgents(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(ticketsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ctx := domain.WithIdentity(n.Ctx, arbortest.Service)
	latest := catalog.IngressTarget{Kind: catalog.IngressLabel, Label: catalog.LabelLatest}
	settings, err := n.App.GetAppSettings.Do(ctx, app)
	require.NoError(t, err)
	labels, err := n.App.ListLabels.Do(ctx, app)
	require.NoError(t, err)
	base := 0
	for _, l := range labels {
		if l.Label == catalog.LabelLatest {
			base = l.Revision
		}
	}
	_, err = n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: app, BaseSettings: settings.Version, BaseRevision: base, Settings: settings,
		Ingresses: map[string]*catalog.Ingress{"agents": {Public: true, Kind: catalog.IngressA2A, Target: latest}}})
	require.NoError(t, err)
	_, err = n.App.PublishDraft.Do(ctx, usecase.PublishDraftCmd{App: app})
	require.Error(t, err)
	assert.Contains(t, domain.As(err).Details, domain.FieldDetail("ingresses.agents.kind", "no_a2a_agents", "no A2A agents in this app: declare one with the a2a builder"))

	_, err = n.App.StageDraft.Do(ctx, usecase.StageDraftCmd{App: app, BaseSettings: settings.Version, BaseRevision: base, Settings: settings,
		Ingresses: map[string]*catalog.Ingress{"web": {Public: true, Target: latest}}})
	require.NoError(t, err)
	_, err = n.App.PublishDraft.Do(ctx, usecase.PublishDraftCmd{App: app})
	require.NoError(t, err, "the http kind admits every app")
}

// views/apps names the A2A composition's roots of kind a2a, read over the
// manifest as the edge reads it (a2a.Agents): front, the context root.
func TestA2ARootsAreOfKindA2AOnTheAppsView(t *testing.T) {
	n, app := a2aNode(t, nil)
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminRead)
	code, v := getView(t, n, "/v1/admin/views/apps?app="+app, ops.Token)
	require.Equal(t, http.StatusOK, code)
	var apps []usecase.EnvAppsRow
	require.NoError(t, json.Unmarshal(v["apps"], &apps))
	require.Len(t, apps, 1)
	kinds := map[string]string{}
	for _, r := range apps[0].Roots {
		kinds[r.Name] = r.Kind
	}
	assert.Equal(t, map[string]string{"front": "a2a", "order": "a2a"}, kinds, "the context root and its task root")
}
