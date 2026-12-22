package arbor_test

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
)

// The partition claim end to end (docs/2026-10-04-design-access.md §6): a BFF mints a
// token bound to a partition once, the session declaration takes the partition from it
// (identity.partition), and the node refuses that token across the
// partition line everywhere (an open, a post, a session, a join, the
// listings, the partition's state, memory and artifacts at partition
// scope), operator or not, and admits it inside.

const claimApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'desk: ' + m.body.text });
    }
  });

export default bundle({
  app: 'tenantdesk',
  roots: [desk], session: { partition: { by: 'tenant', from: 'identity.partition' }, exposed: [desk] },
  inputs: { tenant: 'string' },
  uses: { memory: {}, artifacts: { kinds: { lore: { across: 'partition' } } } },
});
`

func TestThePartitionClaimHoldsAtTheEdge(t *testing.T) {
	n := arbortest.New(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(claimApp)}})
	everyone := []domain.Audience{domain.AudienceCustomer, domain.AudienceEmployee, domain.AudienceService}
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf(everyone)}})

	acme := n.IdentityIn("acme", "cust-1", domain.AudienceCustomer)
	globex := n.IdentityIn("globex", "cust-2", domain.AudienceCustomer)
	free := n.Identity("cust-3", domain.AudienceCustomer)
	opAcme := n.IdentityIn("acme", "ops-1", domain.AudienceEmployee)
	op := n.Identity("ops-2", domain.AudienceEmployee)

	call := func(method, path, token string, body any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			require.NoError(t, err)
			rd = strings.NewReader(string(b))
		}
		req, err := http.NewRequestWithContext(n.Ctx, method, n.URL()+path, rd)
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		out := map[string]any{}
		_ = json.Unmarshal(raw, &out)
		return res.StatusCode, out
	}
	refused := func(method, path, token string, body any, why string) {
		t.Helper()
		code, out := call(method, path, token, body)
		assert.Equal(t, http.StatusForbidden, code, "%s: %s %s: %v", why, method, path, out)
		assert.Equal(t, domain.CodeForbidden, out["code"], why)
	}
	admitted := func(method, path, token string, body any, why string) map[string]any {
		t.Helper()
		code, out := call(method, path, token, body)
		assert.Less(t, code, 300, "%s: %s %s: %v", why, method, path, out)
		return out
	}

	// who the caller is
	me := admitted(http.MethodGet, "/v1/me", acme.Token, nil, "me")
	assert.Equal(t, "acme", me["partition"])
	assert.NotContains(t, admitted(http.MethodGet, "/v1/me", free.Token, nil, "me"), "partition")

	// an open takes the partition from the claim
	mine := admitted(http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", acme.Token, map[string]any{}, "open in the claim")
	assert.Equal(t, "acme", mine["partition"])
	theirs := admitted(http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", globex.Token, map[string]any{}, "open in the claim")
	assert.Equal(t, "globex", theirs["partition"])
	refused(http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", free.Token, map[string]any{}, "no claim, the source is the claim")
	code, out := call(http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", acme.Token, map[string]any{"params": map[string]any{"tenant": "globex"}})
	assert.Equal(t, http.StatusBadRequest, code, "an input naming another partition: %v", out)
	mineID, theirsID := mine["session_id"].(string), theirs["session_id"].(string)

	// the partition address
	refused(http.MethodPost, "/v1/apps/"+app+"/ingress/latest/partitions/globex/roots/desk/messages", acme.Token, map[string]any{"payload": map[string]any{"text": "x"}}, "another partition's address")
	admitted(http.MethodPost, "/v1/apps/"+app+"/ingress/latest/partitions/acme/roots/desk/messages", acme.Token, map[string]any{"payload": map[string]any{"text": "hi"}}, "its own")
	refused(http.MethodGet, "/v1/apps/"+app+"/partitions/globex", acme.Token, nil, "another partition's state")
	admitted(http.MethodGet, "/v1/apps/"+app+"/partitions/acme", acme.Token, nil, "its own state")

	// a session in another partition, before the finer checks: read, join,
	// post; an operator's claim binds it too
	for _, tok := range []string{acme.Token, opAcme.Token} {
		refused(http.MethodGet, "/v1/apps/"+app+"/sessions/"+theirsID, tok, nil, "reading another partition's session")
		refused(http.MethodPost, "/v1/apps/"+app+"/sessions/"+theirsID+"/participants", tok, map[string]any{}, "joining one")
		refused(http.MethodGet, "/v1/apps/"+app+"/sessions/"+theirsID+"/outbox", tok, nil, "its outbox")
	}
	admitted(http.MethodGet, "/v1/apps/"+app+"/sessions/"+mineID, acme.Token, nil, "its own session")
	admitted(http.MethodGet, "/v1/apps/"+app+"/sessions/"+theirsID, op.Token, nil, "an operator without a claim, as before")

	// the listings
	refused(http.MethodGet, "/v1/sessions?app="+app+"&partition=globex", opAcme.Token, nil, "listing another partition")
	list := admitted(http.MethodGet, "/v1/sessions?app="+app, opAcme.Token, nil, "the listing, narrowed")
	for _, s := range list["sessions"].([]any) {
		assert.Equal(t, "acme", s.(map[string]any)["partition"], "an operator bound to acme lists acme alone")
	}
	all := admitted(http.MethodGet, "/v1/sessions?app="+app, op.Token, nil, "no claim")
	assert.Len(t, all["sessions"], 3, "both partitions: the open, the post's (many opens one), theirs")
	parts := admitted(http.MethodGet, "/v1/admin/apps/"+app+"/partitions", opAcme.Token, nil, "the partitions, narrowed")
	for _, p := range parts["partitions"].([]any) {
		assert.Equal(t, "acme", p.(map[string]any)["partition"])
	}

	// the operator-wide reads: refused to a bound token but where they
	// narrow to its partition (traces by a session in it)
	for _, path := range []string{"/v1/admin/stats", "/v1/admin/apps/" + app + "/stats", "/v1/admin/metrics", "/v1/admin/apps", "/v1/admin/apps/" + app + "/releases", "/v1/admin/traces?trace_id=x"} {
		refused(http.MethodGet, path, opAcme.Token, nil, "an operator-wide read")
		admitted(http.MethodGet, path, op.Token, nil, "no claim, as before")
	}
	refused(http.MethodGet, "/v1/admin/traces?session_id="+theirsID, opAcme.Token, nil, "another partition's traces")
	admitted(http.MethodGet, "/v1/admin/traces?session_id="+mineID, opAcme.Token, nil, "its own session's traces")

	// memory and artifacts at partition scope, and the app scope's places
	m := "/v1/apps/" + app + "/m/"
	refused(http.MethodGet, m+"memory/partition/notes?partition=globex", opAcme.Token, nil, "another partition's notes")
	admitted(http.MethodGet, m+"memory/partition/notes?partition=acme", opAcme.Token, nil, "its own")
	refused(http.MethodGet, m+"memory/notes?partition=globex", opAcme.Token, nil, "the app scope naming another partition")
	refused(http.MethodGet, m+"memory/notes?session="+theirsID, opAcme.Token, nil, "the app scope naming another partition's session")
	refused(http.MethodGet, m+"memory/notes", opAcme.Token, nil, "the app scope naming no place")
	admitted(http.MethodGet, m+"memory/notes?partition=acme", opAcme.Token, nil, "the app scope naming its own")
	admitted(http.MethodGet, m+"memory/notes", op.Token, nil, "no claim, as before")
	refused(http.MethodGet, m+"artifacts/items?partition=globex", opAcme.Token, nil, "another partition's artifacts")
	refused(http.MethodGet, m+"artifacts/items?session="+theirsID, opAcme.Token, nil, "another partition's session's artifacts")
	admitted(http.MethodGet, m+"artifacts/items?partition=acme", opAcme.Token, nil, "its own")
	admitted(http.MethodGet, m+"artifacts/items?partition=globex", op.Token, nil, "no claim, as before")
}
