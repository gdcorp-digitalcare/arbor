package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ticketsAppTS has a root instanced by a key (instance: 'key'): an actor
// per ticket, which answers each post with its own key and how many it
// has taken, beside the front desk. Customers reach both.
const ticketsAppTS = `import { actor, bundle } from '@arbor/sdk';

const front = actor('front', { state: {} }).participants(['customer']).receive(() => {});
const ticket = actor('ticket', { state: { n: 0 } })
  .participants(['customer'])
  .instance('key')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (m.type !== 'user_msg') continue;
      ctx.state.n += 1;
      ctx.emit('reply', { text: '#' + ctx.state.n });
    }
  });

export default bundle({
  app: 'tickets',
  roots: [front, ticket],
  session: { roles: { customer: { max: 2, principal: true } }, exposed: [front, ticket] },
});
`

// An actor per key, end to end (model.md §4 "Route modes", instance:
// key): the instances route opens one row per key chosen at the open (or
// minted), the same key the same row, each reached by a post to its id;
// the gate applies (a caller who is no party to the session is refused)
// and the root's name opens nothing.
func TestAnActorPerKey(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(ticketsAppTS)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"customer": {domain.AdmitAudience("customer")}}})
	ana := n.Identity("ana", "customer")
	sid := n.OpenAs(ana, app, nil).Session.ID

	open := func(as arbortest.Caller, body string) (int, map[string]any) {
		code, raw := a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/roots/ticket/instances", as.Token, body, nil)
		var out map[string]any
		_ = json.Unmarshal([]byte(raw), &out)
		return code, out
	}
	code, a := open(ana, `{"session":"`+sid+`","key":"order-17"}`)
	require.Equal(t, http.StatusCreated, code, a)
	assert.Equal(t, "order-17", a["key"])
	assert.Equal(t, true, a["created"])
	code, again := open(ana, `{"session":"`+sid+`","key":"order-17"}`)
	require.Equal(t, http.StatusOK, code, again)
	assert.Equal(t, a["agent_id"], again["agent_id"], "the same key, the same actor")
	code, b := open(ana, `{"session":"`+sid+`"}`)
	require.Equal(t, http.StatusCreated, code, b)
	assert.NotEmpty(t, b["key"], "a minted key")
	assert.NotEqual(t, a["agent_id"], b["agent_id"])

	for _, id := range []any{a["agent_id"], a["agent_id"], b["agent_id"]} {
		code, body := a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+id.(string)+"/messages", ana.Token, `{"payload":{"text":"hi"}}`, nil)
		require.Equal(t, http.StatusAccepted, code, body)
	}
	n.Kick()
	replies := func(r usecase.ReadLedgerResult) []string {
		var out []string
		for _, e := range r.Entries {
			if e.Kind == "reply" {
				var p struct{ Text string }
				_ = json.Unmarshal(e.Payload, &p)
				out = append(out, e.FromAgent+" "+p.Text)
			}
		}
		return out
	}
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(replies(r)) == 3 })
	ida, idb := a["agent_id"].(string), b["agent_id"].(string)
	assert.ElementsMatch(t, []string{ida + " #1", ida + " #2", idb + " #1"}, replies(r), "each key's actor keeps its own state")
	for _, ag := range r.Agents {
		if ag.ID == ida {
			assert.Equal(t, "ticket[order-17]", ag.Name)
		}
	}

	// the gate: a stranger is no party to the session
	code, _ = open(n.Identity("bob", "customer"), `{"session":"`+sid+`","key":"order-18"}`)
	assert.Equal(t, http.StatusForbidden, code)
	// a root that is not instanced by a key, and the keyed root by its name
	code, out := open(ana, `{"session":"`+sid+`"}`)
	require.Equal(t, http.StatusCreated, code, out)
	code, body := a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/roots/front/instances", ana.Token, `{"session":"`+sid+`"}`, nil)
	assert.Equal(t, http.StatusBadRequest, code, body)
	code, body = a2aRequest(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/roots/ticket/messages", ana.Token, `{"payload":{"text":"hi"}}`, nil)
	assert.Equal(t, http.StatusBadRequest, code, body)
	assert.Contains(t, body, domain.CodeInstanceKey)
}
