package scenarios_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// cobuild is a shared project: the partition is the project the caller's
// token names (the claim), one session per project; the root admits the
// project's owner (one) and its members. Both answer a post by saying what
// they heard.
const cobuildApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const table = actor('table').wake('voice').participants(['owner', 'member']).receive((ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'heard: ' + m.body.text });
  }
});

export default bundle({ app: 'cobuild', roots: [table],
  session: { roles: { owner: { max: 1, principal: true }, member: { max: 3 } }, partition: { by: 'project', mode: 'one', from: 'identity.partition' }, exposed: [table] },
  inputs: { project: 'string' } });
`

// The cobuild case (K-42.1): two people of one project post to its
// partition address. The first opens the project's session; the second,
// whom the root's open rule admits as a member, is joined on the way in and
// the answer says so; the root hears both posts. A caller the rule admits
// to no role is refused, and nobody is seated by the refusal.
func scnPartitionAddressJoins(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(cobuildApp)}})
	require.Equal(t, "cobuild", app)
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"owner":  {domain.AdmitAudience(domain.AudienceEmployee)},
		"member": {domain.AdmitAudience(domain.AudienceCustomer)},
	}})
	scopes := []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	ann := n.IdentityIn("proj-1", "ann", domain.AudienceEmployee, scopes...)
	bo := n.IdentityIn("proj-1", "bo", domain.AudienceCustomer, scopes...)
	eve := n.IdentityIn("proj-1", "eve", domain.Audience("stranger"), scopes...)

	post := func(as arbortest.Caller, text string) (int, map[string]any) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"payload": map[string]any{"text": text}})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPost, n.URL()+"/v1/apps/cobuild/ingress/latest/partitions/proj-1/roots/table/messages", bytes.NewReader(raw))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+as.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		var out map[string]any
		require.NoError(t, json.Unmarshal(body, &out), string(body))
		return res.StatusCode, out
	}

	code, first := post(ann, "let us build")
	require.Equal(t, http.StatusCreated, code, "%v", first)
	sid := first["session_id"].(string)
	assert.NotContains(t, first, "joined", "the open seats the opener, as it always did")

	code, out := post(eve, "let me in")
	require.Equal(t, http.StatusForbidden, code, "the rule admits her to no role: %v", out)
	assert.Equal(t, domain.CodeForbidden, out["code"])

	code, second := post(bo, "I have the design")
	require.Equal(t, http.StatusAccepted, code, "%v", second)
	assert.Equal(t, sid, second["session_id"], "the project's one session")
	assert.Equal(t, false, second["opened"])
	joined, _ := second["joined"].(map[string]any)
	require.NotNil(t, joined, "the answer says the post seated the caller: %v", second)
	assert.Equal(t, "member", joined["role"])
	assert.Equal(t, "bo", joined["subject"])
	assert.Equal(t, "customer", joined["audience"])

	code, third := post(bo, "and the tests")
	require.Equal(t, http.StatusAccepted, code, "%v", third)
	assert.NotContains(t, third, "joined", "already seated")

	agent := first["agent_id"].(string)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, agent)) >= 3 })
	assert.Equal(t, []string{"heard: let us build", "heard: I have the design", "heard: and the tests"}, arbortest.Replies(r, agent), "the root heard both people")

	s, err := n.App.Stores.Coord.GetSession(n.Ctx, sid)
	require.NoError(t, err)
	seats := map[string]string{}
	for _, p := range s.Participants {
		if p.Present() {
			seats[p.Subject] = p.Role
		}
	}
	assert.Equal(t, map[string]string{"ann": "owner", "bo": "member"}, seats, "eve was never seated")
}

// cobuildAssistantApp is the cobuild project with an assistant per
// participant beside its shared table: each assistant answers its own
// person's posts, and says whose it is.
const cobuildAssistantApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const table = actor('table').wake('voice').participants(['owner', 'member']).receive((ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'table heard: ' + m.body.text });
  }
});

const assistant = actor('assistant').wake('voice').participants(['owner', 'member']).receive((ctx, batch) => {
  for (const m of batch) {
    if (isMessage(m, 'user_msg')) ctx.emit('reply', { text: 'assistant heard: ' + m.body.text });
  }
}).instance('participant');

export default bundle({ app: 'cobuild2', roots: [table, assistant],
  session: { roles: { owner: { max: 1, principal: true }, member: { max: 3 } }, partition: { by: 'project', mode: 'one', from: 'identity.partition' }, exposed: [table, assistant] },
  inputs: { project: 'string' } });
`

// The cobuild case with a per-participant assistant (K-42.1's instance
// case): two people of one project post to the one partition address at
// the assistant root. Each reaches their own assistant, made on demand, and
// each one's post lands only in their own.
func scnPartitionAddressInstances(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(cobuildAssistantApp)}})
	require.Equal(t, "cobuild2", app)
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"owner":  {domain.AdmitAudience(domain.AudienceEmployee)},
		"member": {domain.AdmitAudience(domain.AudienceCustomer)},
	}})
	scopes := []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}
	ann := n.IdentityIn("proj-1", "ann", domain.AudienceEmployee, scopes...)
	bo := n.IdentityIn("proj-1", "bo", domain.AudienceCustomer, scopes...)

	post := func(as arbortest.Caller, text string) (int, map[string]any) {
		t.Helper()
		raw, err := json.Marshal(map[string]any{"payload": map[string]any{"text": text}})
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(n.Ctx, http.MethodPost, n.URL()+"/v1/apps/cobuild2/ingress/latest/partitions/proj-1/roots/assistant/messages", bytes.NewReader(raw))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+as.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := n.Server().Client().Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		var out map[string]any
		require.NoError(t, json.Unmarshal(body, &out), string(body))
		return res.StatusCode, out
	}
	instanceOf := func(out map[string]any) (string, bool) {
		t.Helper()
		inst, _ := out["instance"].(map[string]any)
		require.NotNil(t, inst, "an instanced root's answer names the instance: %v", out)
		return inst["key"].(string), inst["created"].(bool)
	}

	code, a1 := post(ann, "ann's first")
	require.Equal(t, http.StatusCreated, code, "%v", a1)
	sid := a1["session_id"].(string)
	annKey, created := instanceOf(a1)
	assert.True(t, created)

	code, b1 := post(bo, "bo's first")
	require.Equal(t, http.StatusAccepted, code, "%v", b1)
	assert.Equal(t, sid, b1["session_id"])
	assert.NotNil(t, b1["joined"])
	boKey, created := instanceOf(b1)
	assert.True(t, created)
	assert.NotEqual(t, annKey, boKey)
	assert.NotEqual(t, a1["agent_id"], b1["agent_id"], "each reaches their own assistant")

	code, a2 := post(ann, "ann's second")
	require.Equal(t, http.StatusAccepted, code, "%v", a2)
	assert.Equal(t, a1["agent_id"], a2["agent_id"])
	key, created := instanceOf(a2)
	assert.Equal(t, annKey, key)
	assert.False(t, created)

	annAgent, boAgent := a1["agent_id"].(string), b1["agent_id"].(string)
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, annAgent)) >= 2 && len(arbortest.Replies(r, boAgent)) >= 1
	})
	assert.Equal(t, []string{"assistant heard: ann's first", "assistant heard: ann's second"}, arbortest.Replies(r, annAgent))
	assert.Equal(t, []string{"assistant heard: bo's first"}, arbortest.Replies(r, boAgent))
}
