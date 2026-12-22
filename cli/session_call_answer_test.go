package cli

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor"
	"github.com/loaapp/arbor/arbortest"
	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/scripted"
	"github.com/loaapp/arbor/usecase"
)

// A call's id is a flag. A positional argument is refused before any
// request, naming --call and the id given, the way an agent that passed the
// id as a word needs to read it.
func TestSessionCallAnswerRefusesAPositionalCallID(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"calls":[]}`))
	}))
	defer srv.Close()
	cfg := &cliConfig{Server: srv.URL}

	_, _, err := runSession(t, cfg, "call", "answer", "--session", "s1", "--app", "care", "call_bhvdh2za", "--approve")
	require.Error(t, err)
	assert.True(t, domain.HasCode(err, "req.invalid.params"), "%v", err)
	assert.Equal(t, 2, ExitCode(err))
	e := domain.As(err)
	require.NotNil(t, e)
	require.Len(t, e.Details, 1)
	assert.Equal(t, "call", e.Details[0].Field)
	assert.Equal(t, "the call's id goes in --call: arbor session call answer --session s1 --call call_bhvdh2za --approve", e.Reason)
	assert.Zero(t, requests.Load(), "refused before any request")
}

// Under --json the refusal is the error envelope on stderr, as for every
// other error (exit 2).
func TestSessionCallAnswerPositionalRefusalAsJSON(t *testing.T) {
	root := NewRoot()
	var out, errb strings.Builder
	root.SetOut(&out)
	root.SetErr(&errb)
	root.SetArgs([]string{"session", "call", "answer", "--session", "s1", "--app", "care", "c-7", "--deny", "--json"})
	err := root.ExecuteContext(context.Background())
	require.Error(t, err)
	assert.Equal(t, 2, ExitCode(err))
	printError(&errb, err, true)
	var env struct {
		Code    string `json:"code"`
		Reason  string `json:"reason"`
		Details []struct {
			Field string `json:"field"`
		} `json:"details"`
	}
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(lastLine(errb.String()))), &env), errb.String())
	assert.Equal(t, "req.invalid.params", env.Code)
	assert.Contains(t, env.Reason, "--call c-7")
	require.Len(t, env.Details, 1)
	assert.Equal(t, "call", env.Details[0].Field)
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// staffApprovalApp's desk asks the staff role to approve a refund: the
// approval is addressed to a role, not to whoever holds the node's operator
// token.
const staffApprovalApp = `import { agent, bundle, wakePresets } from '@arbor/sdk';

const desk = agent('desk', { instructions: 'You refund orders.' })
  .wake({ ...wakePresets.chat, on: ['user_msg'] })
  .participants(['host', 'customer', 'staff'])
  .tool({
    name: 'refund',
    description: 'Refunds an order.',
    params: { type: 'object' },
    needsApproval: { to: { role: 'staff' } },
    handler: () => ({ refunded: true }),
  });

export default bundle({
  app: 'staffapproval',
  roots: [desk],
  session: { roles: { host: { max: 1, principal: true }, customer: { max: 2 }, staff: { max: 2 } }, exposed: [desk] },
});
`

// A seated participant answers a held approval as themselves: their token
// minted by arbor dev token, their seat taken with arbor session join, and
// the answer's by is their subject, never the node operator's.
func TestSessionCallAnswerAsASeatedParticipant(t *testing.T) {
	answerAsSam(t, false)
}

// The same when staff is a role joined by invitation (join: 'invite'): Sam's
// own join is refused, the operator seats him with --subject and --audience,
// and the answer carrying his token is still his.
func TestSessionCallAnswerAsAnInvitedParticipant(t *testing.T) {
	answerAsSam(t, true)
}

func answerAsSam(t *testing.T, invite bool) {
	model := func(req model.Request) scripted.Reply {
		if scripted.CalledSinceUser(req, "refund") {
			return scripted.Text("refunded")
		}
		return scripted.Calls(scripted.Call{Name: "refund", Args: map[string]any{}})
	}
	n := arbortest.New(t, arbortest.WithResponder(model),
		arbortest.WithConfig(func(c *arbor.Config) {
			c.Dev = true
			c.AudienceScopes = map[domain.Audience][]string{
				"customer": {domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite},
			}
		}))
	src := staffApprovalApp
	if invite {
		src = strings.Replace(src, "staff: { max: 2 }", "staff: { max: 2, join: 'invite' }", 1)
		require.Contains(t, src, "join: 'invite'")
	}
	app := n.Publish(fstest.MapFS{"app.ts": {Data: []byte(src)}})
	n.PutSettings(domain.AppSettings{App: app, Roles: map[string][]domain.Admit{
		"host":     {domain.AdmitAudience(domain.AudienceService)},
		"customer": {domain.AdmitAudience("customer")},
		"staff":    {domain.AdmitAudience(domain.AudienceEmployee)},
	}})
	ops := n.Identity("ops", domain.AudienceEmployee, domain.ScopeAdminWrite)
	opsCfg := &cliConfig{Server: n.URL(), Token: ops.Token}

	sid := n.Open(app, nil).Session.ID
	pat := n.Identity("pat", "customer")
	_, err := arbortest.CallAs(pat.Context(n.Ctx), n.App.JoinParticipant.Coord, sid, "", n.App.JoinParticipant.Do, usecase.JoinParticipantCmd{Role: "customer", Name: "Pat"})
	require.NoError(t, err)

	// Sam's token, minted on the dev node, and Sam's seat in staff
	out, errOut, err := runDev(t, opsCfg, "token", "--subject", "sam", "--audience", "employee")
	require.NoError(t, err, errOut)
	samCfg := &cliConfig{Server: n.URL(), Token: strings.TrimSpace(out)}
	if invite {
		_, _, err = runSession(t, samCfg, "join", "--session", sid, "--app", app, "--role", "staff")
		require.Error(t, err, "a role joined by invitation refuses a self-join")
		assert.Equal(t, domain.CodeForbidden, domain.CodeOf(err), "%v", err)
		out, errOut, err = runSession(t, opsCfg, "join", "--session", sid, "--app", app, "--role", "staff", "--subject", "sam", "--audience", "employee")
	} else {
		out, errOut, err = runSession(t, samCfg, "join", "--session", sid, "--app", app, "--role", "staff")
	}
	require.NoError(t, err, errOut)
	require.NotEmpty(t, strings.TrimSpace(out))

	desk := n.Say(sid, "desk", "refund my order", pat)
	held := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return arbortest.HasOutboxKind(r, desk, domain.OutboxCallWaiting) && arbortest.Quiet(r)
	})

	out, errOut, err = runSession(t, samCfg, "call", "list", "--session", sid, "--app", app, "--json")
	require.NoError(t, err, errOut)
	var listed struct {
		Calls []waitingCall `json:"calls"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &listed), out)
	require.Len(t, listed.Calls, 1, arbortest.Dump(held))
	callID := listed.Calls[0].CallID

	out, errOut, err = runSession(t, samCfg, "call", "answer", "--session", sid, "--app", app, "--call", callID, "--approve", "--note", "checked")
	require.NoError(t, err, errOut+out)

	settled := n.WaitLedger(sid, func(r usecase.ReadLedgerResult) bool {
		return len(arbortest.Replies(r, desk)) > 0 && arbortest.Quiet(r)
	})
	var by string
	for _, e := range settled.Entries {
		if e.Entry != "message" || e.Kind != string(domain.KindClientEvent) {
			continue
		}
		var p struct {
			Subtype string `json:"subtype"`
			CallID  string `json:"call_id"`
			By      string `json:"by"`
		}
		if json.Unmarshal(e.Payload, &p) == nil && p.Subtype == domain.ClientEventCallAnswer && p.CallID == callID {
			by = p.By
		}
	}
	assert.Equal(t, "sam", by, "the answer is Sam's, not the operator's:\n%s", arbortest.Dump(settled))
	assert.NotEqual(t, "ops", by)
}
