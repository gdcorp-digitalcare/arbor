package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// A participant's subject, audience and scopes are read by a ledger reader
// and by the participant themself, and by nobody else, on every kind of
// participant fact and on the participant rows (domain.Caller.SeesIdentityOf).
func TestAParticipantsIdentityIsReadByTheRecordsReadersAndThemselfAlone(t *testing.T) {
	ana := domain.Participant{ID: "p2", Role: "customer", Subject: "ana", Audience: "customer"}
	sam := domain.Participant{ID: "p3", Role: "staff", Subject: "sam", Audience: "staff", Scopes: []string{"sessions:write"}, Name: "Sam"}
	customer := domain.Caller{Identity: domain.Identity{Subject: "ana", Audience: "customer"}, Kind: domain.CallerParticipant, Participant: &ana}
	operator := domain.Caller{Identity: domain.Identity{Subject: "ops", Audience: domain.AudienceEmployee, Scopes: []string{domain.ScopeSessionsReadAll}}, Kind: domain.CallerOperator}

	for _, kind := range []string{domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft, domain.LedgerEventParticipantIdentified} {
		other := json.RawMessage(`{"participant":"p3","role":"staff","subject":"sam","audience":"staff","name":"Sam"}`)
		got := string(customer.OutboxPayload(kind, other))
		assert.NotContains(t, got, `"sam"`, kind)
		assert.NotContains(t, got, `"audience"`, kind)
		assert.Contains(t, got, `"role":"staff"`, "%s: the role is everyone's", kind)
		assert.Contains(t, got, `"name":"Sam"`, "%s: the name is everyone's", kind)
		assert.Contains(t, got, `"participant":"p3"`, kind)

		own := json.RawMessage(`{"participant":"p2","role":"customer","subject":"ana","audience":"customer"}`)
		assert.JSONEq(t, string(own), string(customer.OutboxPayload(kind, own)), "%s: ana reads her own", kind)
		assert.JSONEq(t, string(other), string(operator.OutboxPayload(kind, other)), "%s: an operator reads the record", kind)

		cut := json.RawMessage(`{"participant":"p3","subject":"sam"`)
		assert.NotContains(t, string(customer.OutboxPayload(kind, cut)), "sam", "%s: a payload that does not parse fails closed", kind)
	}

	got := customer.ParticipantRead(sam)
	assert.Equal(t, domain.Participant{ID: "p3", Role: "staff", Name: "Sam"}, got, "another's row: id, role and name")
	assert.Equal(t, ana, customer.ParticipantRead(ana), "her own row whole")
	assert.Equal(t, sam, operator.ParticipantRead(sam), "an operator reads the record")

	// the opener of a keyed open, no participant of the scope: their own row by
	// their identity, another's not
	opener := domain.Caller{Identity: domain.Identity{Subject: "ana", Audience: "customer"}}
	assert.Equal(t, ana, opener.ParticipantRead(ana))
	assert.Empty(t, opener.ParticipantRead(sam).Subject)
}
