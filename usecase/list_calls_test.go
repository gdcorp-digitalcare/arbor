package usecase_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/loaapp/arbor/domain/coordtest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// holdCalls commits a step that holds calls on the agent.
func (e *env) holdCalls(t *testing.T, agentID string, calls ...domain.HeldCall) {
	t.Helper()
	ctx := context.Background()
	c, ok, err := e.coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, e.clock.Now())
	require.NoError(t, err)
	require.True(t, ok)
	// the agent keeps its held calls in its state and shows them in its
	// projection, which is what a list reads
	held := domain.WithHeld(json.RawMessage(`{}`), &domain.HoldState{Calls: calls})
	require.NoError(t, coordtest.CommitStamped(ctx, e.coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a", Out: domain.Step{Recorded: json.RawMessage(`[]`), State: held, Projection: domain.ProjectAgent(held), Done: true}}, e.clock.Now()))
	require.NoError(t, e.coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// A client call answered with a result lands normalized; an external call
// refuses a customer without the token and takes one with it, never storing
// the token.
func TestPostMessage_CallAnswers(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one,
		domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
		domain.HeldCall{CallID: "c3", Tool: "start_export", Reason: domain.HoldExternal, Correlation: "job-7", TokenHash: domain.HashCallToken("s3cret")},
	)
	post := func(payload string) error {
		_, err := call(as(customer), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
		return err
	}
	assert.True(t, domain.HasCode(post(`{"subtype":"call_answer","call_id":"c2","approved":true}`), "req.invalid"), "a client call is not approved")
	require.NoError(t, post(`{"subtype":"call_answer","call_id":"c2","result":{"slot":"fri-09"}}`))
	assert.True(t, domain.HasCode(post(`{"subtype":"call_answer","call_id":"c3","result":{}}`), "auth.forbidden"), "external work is completed by a service, an operator, or the token")
	require.NoError(t, post(`{"subtype":"call_answer","call_id":"c3","error":"render failed","token":"s3cret"}`))
	due := e.dueFor(t, one)
	require.Len(t, due, 2)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c2","kind":"result","result":{"slot":"fri-09"},"by":"cust-1"}`, string(due[0].Payload))
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c3","kind":"fail","note":"render failed","by":"cust-1"}`, string(due[1].Payload))
}

func TestListCalls(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one,
		domain.HeldCall{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval},
		domain.HeldCall{CallID: "c2", Tool: "pick_delivery_slot", Reason: domain.HoldClient},
		domain.HeldCall{CallID: "c3", Tool: "start_export", Reason: domain.HoldExternal},
	)
	u := usecase.ListCalls{Coord: e.coord}
	calls, err := call0(as(customer), u.Coord, created.Session.ID, u.Do)
	require.NoError(t, err)
	var ids []string
	for _, c := range calls {
		assert.Equal(t, one, c.AgentID)
		ids = append(ids, c.Call.CallID)
	}
	assert.Equal(t, []string{"c1", "c2"}, ids, "the customer answers the approval and the client call, not the external work")

	// an operator who holds no seat answers every one of them as itself
	// (PostMessage takes its call_answer without a post grant), so it
	// lists them all
	opCalls, err := call0(as(employee), u.Coord, created.Session.ID, u.Do)
	require.NoError(t, err)
	var opIDs []string
	for _, c := range opCalls {
		assert.Equal(t, one, c.AgentID)
		opIDs = append(opIDs, c.Call.CallID)
	}
	assert.Equal(t, []string{"c1", "c2", "c3"}, opIDs, "the operator lists the approval, the client call and the external work")

	_, err = call0(as(domain.Identity{Subject: "stranger", Audience: domain.AudienceCustomer}), u.Coord, created.Session.ID, u.Do)
	assert.True(t, domain.HasCode(err, "auth.forbidden"))
}

// Approvals are addressed (tasks 26): one asked of the operators is not the
// customer's to list or answer; an employee answers it; an unaddressed one
// (recorded before addressing, or in an app without participants) stays
// anyone's who may post.
func TestAnAddressedApprovalIsTheAddressees(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	one := created.Roots["one"]
	e.bootAgent(t, one)
	e.holdCalls(t, one,
		domain.HeldCall{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, To: &domain.CallAddressee{Operators: true}, Arguments: json.RawMessage(`{"order":"8"}`)},
		domain.HeldCall{CallID: "c4", Tool: "note", Reason: domain.HoldApproval},
	)
	u := usecase.ListCalls{Coord: e.coord}
	calls, err := call0(as(customer), u.Coord, created.Session.ID, u.Do)
	require.NoError(t, err)
	require.Len(t, calls, 1, "the customer lists only the unaddressed approval")
	assert.Equal(t, "c4", calls[0].Call.CallID)

	post := func(id domain.Identity, payload string) error {
		_, err := call(as(id), e.post.Coord, created.Session.ID, "", e.post.Do, usecase.PostMessageCmd{AgentID: one, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
		return err
	}
	assert.True(t, domain.HasCode(post(customer, `{"subtype":"call_answer","call_id":"c1","approved":true}`), "auth.forbidden"), "the operators' approval is not the customer's")
	require.NoError(t, post(customer, `{"subtype":"call_answer","call_id":"c4","approved":true}`))
	require.NoError(t, post(employee, `{"subtype":"call_answer","call_id":"c1","approved":false,"note":"too much"}`), "an operator answers a held call without a post grant")
	assert.True(t, domain.HasCode(post(employee, `{"subtype":"hello"}`), "auth.forbidden"), "and posts nothing else")
	due := e.dueFor(t, one)
	require.Len(t, due, 2)
	assert.JSONEq(t, `{"subtype":"call_answer","call_id":"c1","kind":"deny","note":"too much","by":"emp-1","by_privileged":true}`, string(due[1].Payload))
}

// officeManifest is a front desk with a back office: "front" is exposed, its
// gate admitting the host and the guests; "back" is internal (no http
// module), reached by Arbor's own machinery alone.
const officeManifest = `{"app": "office", "roots": ["front", "back"], "session": {"roles": {"host": {"max": 1, "principal": true}, "guest": {"max": 4}}, "exposed": ["front"]},
  "agents": {"front": {"participants": ["host", "guest"], "modules": {}}, "back": {"modules": {}}}}`

var (
	officeHost  = domain.Identity{Subject: "hana", Audience: "member", Scopes: []string{domain.ScopeSessionsCreate, domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
	officeGuest = domain.Identity{Subject: "gus", Audience: "member", Scopes: []string{domain.ScopeSessionsRead, domain.ScopeSessionsWrite}}
)

// officeEnv is one desk session: the host and a guest seated, both roots
// running, each holding officeCalls.
type officeEnv struct {
	*env
	sid, front, back string
	host             string // the host's participant id
}

// officeCalls is what each root of an office holds: an approval unaddressed,
// addressed to the operators, to the host by id and to the host's role; a
// client call unaddressed and one addressed to the host; external work.
func officeCalls(host string) []domain.HeldCall {
	return []domain.HeldCall{
		{CallID: "appr-none", Tool: "refund", Reason: domain.HoldApproval},
		{CallID: "appr-ops", Tool: "refund", Reason: domain.HoldApproval, To: &domain.CallAddressee{Operators: true}},
		{CallID: "appr-pt", Tool: "refund", Reason: domain.HoldApproval, To: &domain.CallAddressee{Participant: host}},
		{CallID: "appr-role", Tool: "refund", Reason: domain.HoldApproval, To: &domain.CallAddressee{Role: "host"}},
		{CallID: "client-none", Tool: "pick_slot", Reason: domain.HoldClient},
		{CallID: "client-pt", Tool: "pick_slot", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: host}},
		{CallID: "external", Tool: "start_export", Reason: domain.HoldExternal, Correlation: "job-1", TokenHash: domain.HashCallToken("s3cret")},
	}
}

func newOffice(t *testing.T) *officeEnv {
	t.Helper()
	e := newEnv(t)
	e.publishManifest(t, officeManifest)
	_, err := e.putSettings.Do(as(service), envDoc(domain.AppSettings{App: "office",
		Roles: map[string][]domain.Admit{"host": {domain.AdmitAudience("member")}, "guest": {domain.AdmitAudience("member")}}}))
	require.NoError(t, err)
	e.revise(t, "office")
	// the host opens the session and takes the principal role's seat
	res, err := e.create.Do(as(officeHost), usecase.CreateSessionCmd{App: "office"})
	require.NoError(t, err)
	res = e.everyRoot(t, res)
	d := &officeEnv{env: e, sid: res.Session.ID, front: res.Roots["front"], back: res.Roots["back"]}
	require.NotEmpty(t, d.front)
	require.NotEmpty(t, d.back)
	hostSeat, ok := domain.PresentParticipant(res.Session, officeHost.Subject)
	require.True(t, ok, "the host holds the principal seat")
	require.Equal(t, "host", hostSeat.Role)
	d.host = hostSeat.ID
	join := usecase.JoinParticipant{Coord: e.coord, Clock: e.clock, IDs: e.ids}
	_, err = call(as(officeGuest), join.Coord, d.sid, "", join.Do, usecase.JoinParticipantCmd{Role: "guest"})
	require.NoError(t, err)
	for _, id := range []string{d.front, d.back} {
		e.bootAgent(t, id)
		e.holdCalls(t, id, officeCalls(d.host)...)
	}
	front, err := e.coord.GetAgent(context.Background(), d.front)
	require.NoError(t, err)
	back, err := e.coord.GetAgent(context.Background(), d.back)
	require.NoError(t, err)
	require.True(t, domain.IsExposed(front), "front is exposed")
	require.False(t, domain.IsExposed(back), "back is internal")
	return d
}

// A held call is listed to a caller exactly when that caller's answer to
// it would be accepted (docs/console-asks.md S14): the listing asks the
// question the answer asks, caller by caller, actor by actor, call by call.
// A listing refused as a whole lists nothing.
func TestACallIsListedExactlyWhereItsAnswerIsAccepted(t *testing.T) {
	type caller struct {
		name string
		id   domain.Identity
		dev  bool
		// grant, when set, is a grant added to the session the caller is
		// resolved against: a seat whose grants cover the internal actor
		grant func(d *officeEnv) domain.Grant
	}
	callers := []caller{
		{name: "host (the addressee)", id: officeHost},
		{name: "guest (another role)", id: officeGuest},
		{name: "operator, no seat", id: employee},
		{name: "service via the API", id: service},
		{name: "Arbor's machinery", id: domain.ServiceIdentity("arbor")},
		{name: "stranger", id: stranger},
		{name: "operator, dev node", id: employee, dev: true},
		{name: "guest granted back", id: officeGuest, grant: func(d *officeEnv) domain.Grant {
			return domain.Grant{Principal: domain.Principal{Kind: domain.PrincipalRole, Value: "guest"}, Actions: []domain.Action{domain.ActionPost}, AgentID: d.back}
		}},
	}
	type cell struct{ caller, actor, call string }
	type outcome struct {
		listed, accepted bool
		why              string
	}
	var order []cell
	got := map[cell]outcome{}
	for _, cl := range callers {
		d := newOffice(t)
		c, err := usecase.Callers{Coord: d.coord}.Session(as(cl.id), d.sid)
		resolved := err == nil
		if resolved && cl.grant != nil {
			s := *c.Session
			s.Grants = append(append([]domain.Grant(nil), s.Grants...), cl.grant(d))
			c.Session = &s
		}
		listed := map[string]bool{}
		if resolved {
			calls, err := usecase.ListCalls{Coord: d.coord, Dev: cl.dev}.Do(as(cl.id), c)
			if err == nil {
				for _, w := range calls {
					listed[w.AgentID+"/"+w.Call.CallID] = true
				}
			}
		}
		post := usecase.PostMessage{Coord: d.coord, Clock: d.clock, IDs: d.ids, Dev: cl.dev}
		for _, actor := range []struct{ name, id string }{{"front", d.front}, {"back", d.back}} {
			for _, hc := range officeCalls(d.host) {
				payload := `{"subtype":"call_answer","call_id":"` + hc.CallID + `","result":{"ok":true}}`
				if hc.Reason == domain.HoldApproval {
					payload = `{"subtype":"call_answer","call_id":"` + hc.CallID + `","approved":true}`
				}
				o := outcome{listed: listed[actor.id+"/"+hc.CallID]}
				if resolved {
					_, err := post.Do(as(cl.id), c, usecase.PostMessageCmd{AgentID: actor.id, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
					o.accepted = err == nil
					if err != nil {
						o.why = domain.As(err).Code
					}
				} else {
					o.why = "unresolved: " + domain.As(err).Code
				}
				k := cell{cl.name, actor.name, hc.CallID}
				order = append(order, k)
				got[k] = o
			}
		}
	}
	var table strings.Builder
	fmt.Fprintf(&table, "%-22s %-6s %-12s %-7s %-9s %s\n", "caller", "actor", "call", "listed", "accepted", "refusal")
	disagree := 0
	for _, k := range order {
		o := got[k]
		if o.listed == o.accepted {
			continue
		}
		disagree++
		fmt.Fprintf(&table, "%-22s %-6s %-12s %-7t %-9t %s\n", k.caller, k.actor, k.call, o.listed, o.accepted, o.why)
	}
	assert.Zero(t, disagree, "a call is listed exactly where its answer is accepted; the cells that disagree:\n%s", table.String())
	// the table is not vacuous: a few cells as the rule reads
	for k, want := range map[cell]bool{
		{"host (the addressee)", "front", "appr-pt"}:   true,
		{"host (the addressee)", "front", "appr-ops"}:  false,
		{"host (the addressee)", "front", "external"}:  false,
		{"host (the addressee)", "back", "appr-none"}:  false,
		{"guest (another role)", "front", "appr-none"}: true,
		{"guest (another role)", "front", "appr-role"}: false,
		{"operator, no seat", "front", "external"}:     true,
		{"operator, no seat", "back", "appr-ops"}:      true,
		{"service via the API", "front", "external"}:   true,
		{"service via the API", "back", "appr-none"}:   false,
		{"Arbor's machinery", "back", "external"}:      true,
		{"stranger", "front", "appr-none"}:             false,
	} {
		assert.Equal(t, want, got[k].accepted, "%v accepted", k)
	}

	// The one stated exception, decided: an actor parked for a fault. A park
	// is a state that passes, so the listing keeps its waiting calls visible
	// to every caller it would list them to unparked, and the answer is
	// refused with conflict.parked and a detail saying unparking comes first
	// (call_id, actor_parked).
	parked := 0
	for _, cl := range callers {
		d := newOffice(t)
		for _, id := range []string{d.front, d.back} {
			d.parkFor(t, id, domain.Park{Reason: "max_retries", Error: "crashed 3 times", Step: 2})
		}
		c, err := usecase.Callers{Coord: d.coord}.Session(as(cl.id), d.sid)
		if err != nil {
			continue
		}
		if cl.grant != nil {
			s := *c.Session
			s.Grants = append(append([]domain.Grant(nil), s.Grants...), cl.grant(d))
			c.Session = &s
		}
		listed := map[string]bool{}
		if calls, err := (usecase.ListCalls{Coord: d.coord, Dev: cl.dev}).Do(as(cl.id), c); err == nil {
			for _, w := range calls {
				listed[w.AgentID+"/"+w.Call.CallID] = true
			}
		}
		post := usecase.PostMessage{Coord: d.coord, Clock: d.clock, IDs: d.ids, Dev: cl.dev}
		for _, actor := range []struct{ name, id string }{{"front", d.front}, {"back", d.back}} {
			for _, hc := range officeCalls(d.host) {
				k := cell{cl.name, actor.name, hc.CallID}
				isListed := listed[actor.id+"/"+hc.CallID]
				assert.Equal(t, got[k].listed, isListed, "%v: parked, listed as unparked", k)
				payload := `{"subtype":"call_answer","call_id":"` + hc.CallID + `","result":{"ok":true}}`
				if hc.Reason == domain.HoldApproval {
					payload = `{"subtype":"call_answer","call_id":"` + hc.CallID + `","approved":true}`
				}
				_, err := post.Do(as(cl.id), c, usecase.PostMessageCmd{AgentID: actor.id, Kind: domain.KindClientEvent, Payload: json.RawMessage(payload)})
				require.Error(t, err, "%v: parked, no answer is accepted", k)
				if !isListed {
					continue
				}
				parked++
				de := domain.As(err)
				assert.Equal(t, domain.CodeParked, de.Code, "%v", k)
				assert.Contains(t, de.Details, domain.Detail{Field: "call_id", Code: "actor_parked", Message: "the call's actor is parked; it is unparked before the call can be answered", Value: hc.CallID}, "%v", k)
			}
		}
	}
	assert.NotZero(t, parked, "the parked exception is not vacuous")
}
