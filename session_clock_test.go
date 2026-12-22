package arbor_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// followUpApp's desk, told something, promises a follow-up a day later
// (a message to itself 24 hours out) and sends it when it comes.
const followUpApp = `import { actor, bundle, isMessage } from '@arbor/sdk';

const desk = actor('desk', { state: {} })
  .wake('chat')
  .receive((ctx, batch) => {
    for (const m of batch) {
      if (isMessage(m, 'user_msg')) {
        ctx.send(ctx.self, 'followup', {}, { in: '24h' });
        ctx.emit('reply', { text: 'I will check in tomorrow' });
      } else if (m.type === 'followup') {
        ctx.emit('reply', { text: 'checking in, as promised' });
      }
    }
  });

export default bundle({ app: 'followup', roots: [desk], session: { exposed: [desk] } });
`

// openFollowUp is a session of followUpApp told something, its promise
// made: the session and its desk.
func openFollowUp(t *testing.T, n *arbortest.Node) (string, string, string) {
	t.Helper()
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(followUpApp)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{"user": arbortest.AdmitsOf([]domain.Audience{domain.AudienceService, domain.AudienceEmployee})}})
	sid := n.Open(app, nil).Session.ID
	desk := n.Say(sid, "desk", "my order is late", arbortest.ServiceCaller)
	n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 1 })
	return app, sid, desk
}

// On a node in development mode an app author advances a session's
// clock (POST /v1/admin/sessions/{id}/clock/advance): the app's 24-hour
// follow-up fires after one advance, the node's clock unmoved, and the
// session read and its overview carry the offset.
func TestADevNodeAdvancesASessionsClockAndItsFollowUpFires(t *testing.T) {
	n := arbortest.New(t, arbortest.WithConfig(func(c *arbor.Config) { c.Dev = true }))
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite, domain.ScopeAdminRead, domain.ScopeSessionsReadAll, domain.ScopeSessionsRead)
	app, sid, desk := openFollowUp(t, n)
	before := n.Clock.Now()

	code, body := arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/clock/advance", ops.Token, map[string]any{"by": "24h"})
	require.Equal(t, http.StatusOK, code, "%s", body)
	var adv struct {
		SessionID     string `json:"session_id"`
		ClockOffsetMS int64  `json:"clock_offset_ms"`
		Due           int    `json:"due"`
	}
	require.NoError(t, json.Unmarshal(body, &adv))
	assert.Equal(t, sid, adv.SessionID)
	assert.Equal(t, (24 * time.Hour).Milliseconds(), adv.ClockOffsetMS)
	assert.Equal(t, 1, adv.Due, "the follow-up")

	r := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool { return len(arbortest.Replies(r, desk)) == 2 })
	assert.Equal(t, "checking in, as promised", arbortest.Replies(r, desk)[1])
	assert.True(t, n.Clock.Now().Equal(before), "the node's clock not moved")

	code, read := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid, ops.Token)
	require.Equal(t, http.StatusOK, code, read)
	var got struct {
		Session struct {
			ClockOffsetMS int64 `json:"clock_offset_ms"`
		} `json:"session"`
	}
	require.NoError(t, json.Unmarshal([]byte(read), &got))
	assert.Equal(t, (24 * time.Hour).Milliseconds(), got.Session.ClockOffsetMS)
	code, view := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid+"/view/overview", ops.Token)
	require.Equal(t, http.StatusOK, code, view)
	var ov struct {
		Head struct {
			ClockOffsetMS int64 `json:"clock_offset_ms"`
		} `json:"head"`
	}
	require.NoError(t, json.Unmarshal([]byte(view), &ov))
	assert.Equal(t, (24 * time.Hour).Milliseconds(), ov.Head.ClockOffsetMS)
}

// A live session on a node not in development mode keeps the world's
// time: the advance is refused (409 conflict.clock_fixed) and the
// follow-up stays a day out; the session read carries no offset.
func TestALiveSessionsClockIsFixed(t *testing.T) {
	n := arbortest.New(t)
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite, domain.ScopeAdminRead, domain.ScopeSessionsReadAll, domain.ScopeSessionsRead)
	app, sid, desk := openFollowUp(t, n)

	code, body := arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/clock/advance", ops.Token, map[string]any{"by": "24h"})
	assert.Equal(t, http.StatusConflict, code, "%s", body)
	assert.Contains(t, string(body), usecase.CodeClockFixed)
	code, body = arbortest.HTTP(t, n, http.MethodPost, "/v1/admin/sessions/"+sid+"/clock/advance", ops.Token, map[string]any{"by": "soon"})
	assert.Equal(t, http.StatusBadRequest, code, "%s", body)

	assert.Len(t, arbortest.Replies(n.Ledger(sid), desk), 1, "no follow-up")
	code, read := arbortest.HTTPGet(t, n, "/v1/apps/"+app+"/sessions/"+sid, ops.Token)
	require.Equal(t, http.StatusOK, code, read)
	assert.NotContains(t, read, "clock_offset_ms")
}
