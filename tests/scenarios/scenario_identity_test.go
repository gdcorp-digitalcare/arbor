package scenarios_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// usersNode is a node whose auth chain reads the directory first
// (managed identities) and then the node's own tokens.
func usersNode(t *testing.T, boot booter) *arbortest.Node {
	return boot(t, arbortest.WithConfig(func(c *arbor.Config) { c.Auth = "users,jwt" }))
}

// Managed identities (§4.4, §5.5) on a real node: an operator invites a
// customer; the code is redeemed by exactly one of many concurrent
// redeemers; the token works (who am I, a session opened and spoken in);
// a second redeem of the same code is refused; revoking the identity
// refuses its token at once, on every route.
func scnInvites(t *testing.T, boot booter) {
	n := usersNode(t, boot)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(deskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceService)}}})
	ops := n.Identity("ops", domain.AudienceService)

	code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/identities/invites", ops.Token, map[string]any{"audience": "customer", "name": "Sam"})
	require.Equal(t, http.StatusCreated, code, "%s", raw)
	inv := arbortest.JSONMap(t, raw)["invite"].(map[string]any)
	invite := inv["code"].(string)
	require.NotEmpty(t, invite)

	// the directory under concurrent redeem: one wins, the rest are refused
	const racers = 8
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		wins   []map[string]any
		others []int
	)
	for range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			code, raw := arbortest.HTTP(t, n, http.MethodPost, "/v1/auth/redeem", "", map[string]any{"code": invite, "name": "Sam"})
			mu.Lock()
			defer mu.Unlock()
			if code == http.StatusOK {
				var body map[string]any
				_ = json.Unmarshal(raw, &body)
				wins = append(wins, body)
				return
			}
			others = append(others, code)
		}()
	}
	wg.Wait()
	require.Len(t, wins, 1, "exactly one redeem wins (others: %v)", others)
	for _, c := range others {
		assert.Equal(t, http.StatusConflict, c, "a lost race is a conflict, not an error")
	}
	tok := wins[0]["token"].(string)
	subject := wins[0]["identity"].(map[string]any)["subject"].(string)
	assert.Equal(t, "customer", wins[0]["identity"].(map[string]any)["audience"])

	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/auth/redeem", "", map[string]any{"code": invite})
	assert.Equal(t, http.StatusConflict, code, "one time: %s", raw)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/auth/redeem", "", map[string]any{"code": "not-a-code-not-a-code-not-a-code"})
	assert.True(t, code == http.StatusNotFound || code == http.StatusConflict || code == http.StatusBadRequest, "an unknown code is refused: %d %s", code, raw)

	// the token works: who am I, and a session of the app
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/me", tok, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	assert.Equal(t, subject, arbortest.JSONMap(t, raw)["subject"])
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/ingress/latest/sessions", tok, map[string]any{})
	require.Equal(t, http.StatusCreated, code, "%s", raw)
	created := arbortest.JSONMap(t, raw)
	sid := created["session_id"].(string)
	front := created["roots"].(map[string]any)["front"].(string)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+front+"/messages", tok, map[string]any{"payload": map[string]string{"text": "hello"}})
	require.Equal(t, http.StatusAccepted, code, "%s", raw)
	n.Kick()
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 1 })
	var subjects []string
	for _, p := range r.Session.Participants {
		subjects = append(subjects, p.Subject)
	}
	assert.Contains(t, subjects, subject, "the managed identity is the session's participant")

	// revoked: the same token is refused everywhere, at once
	code, raw = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/identities/"+subject+"/revoke", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	for _, path := range []string{"/v1/me", "/v1/apps/" + app + "/sessions/" + sid, "/v1/apps/" + app + "/sessions/" + sid + "/outbox"} {
		code, raw = arbortest.HTTP(t, n, http.MethodGet, path, tok, nil)
		assert.Equal(t, http.StatusUnauthorized, code, "%s after the revoke: %s", path, raw)
	}
	code, _ = arbortest.HTTP(t, n, http.MethodPost, "/v1/apps/"+app+"/sessions/"+sid+"/agents/"+front+"/messages", tok, map[string]any{"payload": map[string]string{"text": "still here?"}})
	assert.Equal(t, http.StatusUnauthorized, code, "a revoked identity posts nothing")
	code, raw = arbortest.HTTP(t, n, http.MethodGet, "/v1/admin/identities", ops.Token, nil)
	require.Equal(t, http.StatusOK, code, "%s", raw)
	assert.Contains(t, string(raw), subject, "the row stays, revoked")
}

// Delegation by header (§4.4) on a real node: a service posts with
// X-Arbor-On-Behalf-Of naming a participant's subject; the kernel records
// the participant as the speaker and the service as posted_by (the audit
// trail), the agent answers, and the participant reads the answer on its
// outbox. A participant naming another, and a service naming a subject who
// is neither a participant nor a managed identity, are refused.
func scnDelegationByHeader(t *testing.T, boot booter) {
	n := boot(t)
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(deskApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": {domain.AdmitAudience(domain.AudienceCustomer), domain.AdmitAudience(domain.AudienceService)}}})
	house := n.Identity("house", domain.AudienceService)
	cust, other := n.Identity("cust-1", domain.AudienceCustomer), n.Identity("cust-2", domain.AudienceCustomer)
	sid := n.OpenAs(cust, app, nil).Session.ID
	n.Say(sid, "front", "hi", cust)
	front := ""
	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		for _, a := range r.Agents {
			if a.ParentID == "" {
				front = a.ID
			}
		}
		return front != "" && len(arbortest.Replies(r, front)) == 1
	})

	path := "/v1/apps/" + app + "/sessions/" + sid + "/agents/" + front + "/messages"
	code, raw := arbortest.HTTP(t, n, http.MethodPost, path, house.Token, map[string]any{"payload": map[string]string{"text": "on her behalf"}}, "X-Arbor-On-Behalf-Of", "cust-1")
	require.Equal(t, http.StatusAccepted, code, "%s", raw)
	n.Kick()
	r = n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, front)) == 2 })
	var posted map[string]any
	var speaker *domain.Speaker
	for _, e := range r.Entries {
		if e.Entry == "message" && e.Kind == "user_msg" && bytes.Contains(e.Payload, []byte("on her behalf")) {
			require.NoError(t, json.Unmarshal(e.Payload, &posted))
			speaker = e.Speaker
		}
	}
	require.NotNil(t, posted, arbortest.Dump(r))
	assert.Equal(t, "house", posted["posted_by"], "the audit trail names who really called")
	assert.NotContains(t, posted, "speaker", "the payload keeps no copy (defect pass P5)")
	require.NotNil(t, speaker, "the speaker is the message's field")
	p, ok := domain.FindParticipant(r.Session, speaker.Participant)
	require.True(t, ok, "the speaker is a participant: %v", speaker)
	assert.Equal(t, "cust-1", p.Subject, "the kernel stamps the person as the speaker")

	// she reads the answer on her outbox; it says nothing of the delegation
	code, body := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/outbox", cust.Token)
	require.Equal(t, http.StatusOK, code, body)
	assert.Contains(t, body, "ok")

	// refused: a customer delegating; a service naming a stranger
	code, raw = arbortest.HTTP(t, n, http.MethodPost, path, other.Token, map[string]any{"payload": map[string]string{"text": "as her"}}, "X-Arbor-On-Behalf-Of", "cust-1")
	assert.Equal(t, http.StatusForbidden, code, "only a service delegates: %s", raw)
	code, raw = arbortest.HTTP(t, n, http.MethodPost, path, house.Token, map[string]any{"payload": map[string]string{"text": "as nobody"}}, "X-Arbor-On-Behalf-Of", "nobody-at-all")
	assert.Equal(t, http.StatusBadRequest, code, "a subject nobody knows: %s", raw)
	assert.Equal(t, "X-Arbor-On-Behalf-Of", arbortest.JSONMap(t, raw)["details"].([]any)[0].(map[string]any)["field"], "named on the header")
	r = n.Ledger(sid)
	for _, e := range r.Entries {
		assert.NotContains(t, string(e.Payload), "as her", "a refused delegation posts nothing")
		assert.NotContains(t, string(e.Payload), "as nobody", "a refused delegation posts nothing")
	}
}
