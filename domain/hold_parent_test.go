package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A hold addressed to the parent waits on the actor that spawned the
// holder, which answers through the node's relay (usecase.AnswerChildHold),
// never at the door: no participant answers it, an operator or the service
// still may (the floor every hold has).
func TestAHoldAddressedToTheParentIsAnsweredByNoParticipant(t *testing.T) {
	s := domain.Session{Participants: []domain.Participant{{ID: "p1", Role: "customer", Subject: "ana", Audience: "player"}}}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	op := domain.Identity{Subject: "op-1", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}
	svc := domain.Identity{Subject: "house", Audience: domain.AudienceService}
	yes := true
	call := domain.HeldCall{CallID: "c1", Tool: "ws_push", Reason: domain.HoldApproval, To: &domain.CallAddressee{Parent: true}}
	holder := heldAgent(call)

	_, err := domain.CheckCallAnswer(holder, as(s, ana), domain.AnswerInput{CallID: "c1", Approved: &yes})
	assert.True(t, domain.HasCode(err, "auth.forbidden"), "a participant, the client of the task included, may not answer the child's hold: %v", err)
	_, err = domain.CheckCallAnswer(holder, as(s, op), domain.AnswerInput{CallID: "c1", Approved: &yes})
	assert.NoError(t, err, "an operator answers any hold")
	_, err = domain.CheckCallAnswer(holder, as(s, svc), domain.AnswerInput{CallID: "c1", Approved: &yes})
	assert.NoError(t, err)

	assert.False(t, as(s, ana).MayAnswer(call), "the listing does not offer it to the participant")
	assert.True(t, as(s, op).MayAnswer(call))
	assert.Equal(t, "its parent", call.To.Describe())
}

func TestAnAddresseeNamesExactlyOneOfTheFourKinds(t *testing.T) {
	for name, c := range map[string]struct {
		to domain.CallAddressee
		ok bool
	}{
		"parent":        {domain.CallAddressee{Parent: true}, true},
		"role":          {domain.CallAddressee{Role: "gm"}, true},
		"parent + role": {domain.CallAddressee{Parent: true, Role: "gm"}, false},
		"parent + ops":  {domain.CallAddressee{Parent: true, Operators: true}, false},
		"parent + p":    {domain.CallAddressee{Parent: true, Participant: "p1"}, false},
		"none":          {domain.CallAddressee{}, false},
	} {
		to := c.to
		err := domain.ValidateGuardrails("guardrails", domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "ws_push", Action: domain.GuardApprove, To: &to}}})
		if c.ok {
			assert.NoError(t, err, name)
			continue
		}
		require.Error(t, err, name)
		assert.True(t, domain.HasCode(err, "req.invalid"), name)
	}
}

// An allow rule may name who answers the approval the tool asks for itself;
// a rule that holds nothing (block, warn, halt) names no one.
func TestOnlyAnApproveOrAllowRuleNamesWhoAnswers(t *testing.T) {
	for action, ok := range map[string]bool{domain.GuardApprove: true, domain.GuardAllow: true, domain.GuardBlock: false, domain.GuardWarn: false, domain.GuardHalt: false} {
		err := domain.ValidateGuardrails("guardrails", domain.GuardrailsConfig{Rules: []domain.GuardrailRule{{Match: "ws_push", Action: action, To: &domain.CallAddressee{Parent: true}}}})
		if ok {
			assert.NoError(t, err, action)
		} else {
			assert.True(t, domain.HasCode(err, "req.invalid"), action)
		}
	}
}
