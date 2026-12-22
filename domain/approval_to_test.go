package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// Approvals are addressed (tasks 26): an approval names who answers it, as
// a client call does ({role}, {participant}, or the operators). Unaddressed
// (an approval recorded before 2026-10-04, or one in an app that declares
// no participants) it stays anyone's who may post.
func TestAnApprovalIsAnsweredByItsAddressee(t *testing.T) {
	s := domain.Session{Participants: []domain.Participant{
		{ID: "p1", Role: "player", Subject: "ana", Audience: "player"},
		{ID: "p2", Role: "gm", Subject: "gus", Audience: "player"},
	}}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	gus := domain.Identity{Subject: "gus", Audience: "player"}
	op := domain.Identity{Subject: "op-1", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}} // an operator: it reads any session
	svc := domain.Identity{Subject: "house", Audience: domain.AudienceService}
	yes := true
	answer := func(c domain.HeldCall, who domain.Caller) (domain.CallAnswer, error) {
		return domain.CheckCallAnswer(heldAgent(c), who, domain.AnswerInput{CallID: c.CallID, Approved: &yes})
	}
	self := func(id domain.Identity) domain.Caller { return as(s, id) }

	operators := domain.HeldCall{CallID: "c1", Tool: "refund", Reason: domain.HoldApproval, To: &domain.CallAddressee{Operators: true}}
	_, err := answer(operators, self(ana))
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a participant may not answer an operators' approval: %v", err)
	ans, err := answer(operators, self(op))
	require.NoError(t, err)
	assert.Equal(t, "op-1", ans.By)
	_, err = answer(operators, self(svc))
	assert.NoError(t, err, "the service answers an operators' approval")
	_, err = answer(operators, acting(s, svc, ana))
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "acting as a participant is answering as them")

	role := domain.HeldCall{CallID: "c2", Tool: "reveal", Reason: domain.HoldApproval, To: &domain.CallAddressee{Role: "gm"}}
	_, err = answer(role, self(ana))
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "ana holds no gm role")
	ans, err = answer(role, self(gus))
	require.NoError(t, err, "the gm answers")
	assert.Equal(t, "gus", ans.By)
	ans, err = answer(role, self(op))
	require.NoError(t, err, "an operator answers for the addressee")
	assert.Equal(t, "op-1", ans.PostedBy)
	ans, err = answer(role, acting(s, svc, gus))
	require.NoError(t, err, "the house acting as the gm")
	assert.Equal(t, "gus", ans.By)
	assert.Equal(t, "house", ans.PostedBy)

	one := domain.HeldCall{CallID: "c3", Tool: "spend", Reason: domain.HoldApproval, To: &domain.CallAddressee{Participant: "p1"}}
	_, err = answer(one, self(gus))
	assert.True(t, domain.HasCode(err, "auth.forbidden"))
	_, err = answer(one, self(ana))
	assert.NoError(t, err)

	anyone := domain.HeldCall{CallID: "c4", Tool: "refund", Reason: domain.HoldApproval}
	_, err = answer(anyone, self(ana))
	assert.NoError(t, err, "unaddressed: anyone who may post (the caller checked that)")

	for _, c := range []struct {
		call domain.HeldCall
		id   domain.Identity
		may  bool
	}{
		{operators, ana, false}, {operators, op, true}, {operators, svc, true},
		{role, ana, false}, {role, gus, true}, {role, op, true},
		{one, gus, false}, {one, ana, true},
		{anyone, ana, true},
	} {
		assert.Equal(t, c.may, as(s, c.id).MayAnswer(c.call), "%s by %s", c.call.CallID, c.id.Subject)
	}
	assert.Equal(t, "the operators", (&domain.CallAddressee{Operators: true}).Describe())
}

// Everyone else reads that an approval waits, on which tool, for whom,
// never its arguments (its ledger events are the journal: no participant
// reads them).
func TestAParticipantReadsAnApprovalWithoutItsArguments(t *testing.T) {
	s := domain.Session{Participants: []domain.Participant{
		{ID: "p1", Role: "player", Subject: "ana", Audience: "player"},
		{ID: "p2", Role: "gm", Subject: "gus", Audience: "player"},
	}}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	gus := domain.Identity{Subject: "gus", Audience: "player"}
	w := json.RawMessage(`{"call_id":"c","tool":"reveal","reason":"approval","to":{"role":"gm"},"arguments":{"secret":"the duke"},"prompt":"show it?"}`)
	got := as(s, ana).OutboxPayload(domain.OutboxCallWaiting, w)
	assert.NotContains(t, string(got), "the duke")
	assert.JSONEq(t, `{"call_id":"c","tool":"reveal","reason":"approval","to":{"role":"gm"},"prompt":"show it?"}`, string(got))
	assert.JSONEq(t, string(w), string(as(s, gus).OutboxPayload(domain.OutboxCallWaiting, w)), "the gm reads it whole")

	held := &domain.HoldState{Calls: []domain.HeldCall{
		{CallID: "c", Tool: "reveal", Reason: domain.HoldApproval, To: &domain.CallAddressee{Role: "gm"}, Arguments: json.RawMessage(`{"secret":"the duke"}`)},
	}}
	seen := as(s, ana).ReadFilter(nil).Agent(domain.Agent{State: domain.WithHeld(nil, held)})
	assert.NotContains(t, string(seen.State), "the duke")
	assert.Contains(t, string(seen.State), `"reveal"`, "it says what waits")
}

// The addressee is declared where approvals are: a guardrail's approve rule
// names one (and only an approve rule may), and a tool's run-time ask does
// (domain.ApprovalFrom).
func TestAnApprovalAddresseeIsDeclared(t *testing.T) {
	ok := domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "refund", Action: domain.GuardApprove, To: &domain.CallAddressee{Role: "gm"}}}}
	assert.NoError(t, domain.ValidateGuardrails("guardrails", ok))
	for name, c := range map[string]struct {
		rule  domain.GuardrailRule
		field string
	}{
		"to on a block": {domain.GuardrailRule{Match: "x", Action: domain.GuardBlock, To: &domain.CallAddressee{Operators: true}}, "guardrails.rules[0].to"},
		"to names none": {domain.GuardrailRule{Match: "x", Action: domain.GuardApprove, To: &domain.CallAddressee{}}, "guardrails.rules[0].to"},
		"to names two":  {domain.GuardrailRule{Match: "x", Action: domain.GuardApprove, To: &domain.CallAddressee{Role: "gm", Operators: true}}, "guardrails.rules[0].to"},
		"a bad role":    {domain.GuardrailRule{Match: "x", Action: domain.GuardApprove, To: &domain.CallAddressee{Role: "Game Master"}}, "guardrails.rules[0].to.role"},
	} {
		err := domain.ValidateGuardrails("guardrails", domain.GuardrailsConfig{Rules: []domain.GuardrailRule{c.rule}})
		require.Error(t, err, name)
		assert.Contains(t, errFields(err), c.field, name)
	}

	h, held := domain.AsHold(domain.ApprovalFrom(domain.CallAddressee{Role: "gm"}, " show the map? "))
	require.True(t, held)
	assert.Equal(t, domain.HoldApproval, h.Reason)
	assert.Equal(t, "show the map?", h.Prompt)
	assert.Equal(t, &domain.CallAddressee{Role: "gm"}, h.To)
}

func errFields(err error) []string {
	var out []string
	if de := domain.As(err); de != nil {
		for _, d := range de.Details {
			out = append(out, d.Field)
		}
	}
	return out
}
