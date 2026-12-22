package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// What a participant reads (docs/2026-10-04-design-access.md §4 "Decided" 1): never the
// ledger (no rule here makes a row of it theirs: the ledger read refuses
// them), the outbox as the audience admits it, the read models filtered.
func TestParticipantReadsTheOutbox(t *testing.T) {
	s := domain.Session{
		ID:         "s1",
		Definition: domain.Definition{App: "tale"},
		Participants: []domain.Participant{
			{ID: "p1", Role: "player", Subject: "ana", Audience: "player"},
			{ID: "p2", Role: "player", Subject: "bo", Audience: "player"},
		},
	}
	ana := domain.Identity{Subject: "ana", Audience: "player"}
	op := domain.Identity{Subject: "op", Audience: "staff", Scopes: []string{domain.ScopeSessionsReadAll}}
	svc := domain.Identity{Subject: "svc", Audience: domain.AudienceService}
	assert.False(t, as(s, ana).ReadsLedger())
	assert.True(t, as(s, op).ReadsLedger())
	assert.True(t, as(s, svc).ReadsLedger(), "the platform's machinery reads the journal whatever its scopes")
	assert.False(t, as(s, domain.Identity{Audience: domain.AudienceAnonymous, Scopes: []string{domain.ScopeSessionsReadAll}}).ReadsLedger())

	// a role granted ledger.read reads the journal; the grant is the
	// role's, in the module actions' vocabulary
	s.Params = json.RawMessage(`{"may":{"player":["ledger.read"]}}`)
	assert.True(t, as(s, ana).ReadsLedger(), "a role granted ledger.read")
	assert.True(t, as(s, ana).May(domain.ActionLedgerRead))
	s.Params = json.RawMessage(`{"may":{"player":["ledger.*"]}}`)
	assert.True(t, as(s, ana).ReadsLedger(), "the grant's wildcard")
	s.Params = nil
	assert.False(t, as(s, ana).May(domain.ActionLedgerRead), "no role holds it by default")
	assert.True(t, as(s, op).May(domain.ActionLedgerRead))

	// call_waiting on the outbox: the addressee reads it whole; anyone
	// else that it waits, on what, for whom, never its arguments
	w := json.RawMessage(`{"call_id":"c","tool":"player_roll","reason":"client","to":{"participant":"p2"},"arguments":{"stat":"stealth"},"params":{"type":"object"}}`)
	assert.JSONEq(t, `{"call_id":"c","tool":"player_roll","reason":"client","to":{"participant":"p2"}}`, string(as(s, ana).OutboxPayload(domain.OutboxCallWaiting, w)))
	assert.JSONEq(t, string(w), string(as(s, domain.Identity{Subject: "bo", Audience: "player"}).OutboxPayload(domain.OutboxCallWaiting, w)))
	assert.JSONEq(t, string(w), string(as(s, op).OutboxPayload(domain.OutboxCallWaiting, w)))
	assert.JSONEq(t, `{"text":"hi","arguments":1}`, string(as(s, ana).OutboxPayload("reply", json.RawMessage(`{"text":"hi","arguments":1}`))), "any other kind is as emitted")

	// the audience floor: for all, for the reader, for the reader's role;
	// never for none, never another participant's
	assert.True(t, as(s, ana).Admits(domain.ForAll))
	assert.True(t, as(s, ana).Admits(domain.ForParticipant("p1")))
	assert.True(t, as(s, ana).Admits(domain.ForRole("player")))
	assert.False(t, as(s, ana).Admits(domain.ForParticipant("p2")))
	assert.False(t, as(s, ana).Admits(domain.ForRole("gm")))
	assert.False(t, as(s, ana).Admits(domain.ForNone))
	assert.False(t, as(s, op).Admits(domain.ForNone), "no listener hears For none")

	// the agent's state: held calls only, arguments for who may answer
	held := &domain.HoldState{Calls: []domain.HeldCall{
		{CallID: "c-bo", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p2"}, Arguments: json.RawMessage(`{"x":1}`)},
		{CallID: "c-ana", Reason: domain.HoldClient, To: &domain.CallAddressee{Participant: "p1"}, Arguments: json.RawMessage(`{"x":2}`), TokenHash: "h"},
	}}
	a := domain.Agent{ID: "a1", State: domain.WithHeld(json.RawMessage(`{"secret":"the duke"}`), held)}
	seen := as(s, ana).ReadFilter(nil).Agent(a)
	assert.NotContains(t, string(seen.State), "the duke", "the app's state is the agent's")
	hs, ok := domain.HeldOf(seen.State)
	assert.True(t, ok)
	assert.Empty(t, hs.Calls[0].Arguments)
	assert.JSONEq(t, `{"x":2}`, string(hs.Calls[1].Arguments))
	assert.Empty(t, hs.Calls[1].TokenHash)
	assert.Equal(t, a, as(s, op).ReadFilter(nil).Agent(a))
	assert.JSONEq(t, `{}`, string(as(s, ana).ReadFilter(nil).Agent(domain.Agent{State: json.RawMessage(`{"k":1}`)}).State))

	// blobs: what clients uploaded, never an agent's or the platform's
	assert.True(t, as(s, ana).ReadsBlob(domain.Artifact{CreatedBy: "bo", Mime: "image/png"}))
	assert.True(t, as(s, ana).ReadsBlob(domain.Artifact{CreatedBy: "ana", Mime: "text/plain"}))
	assert.False(t, as(s, ana).ReadsBlob(domain.Artifact{CreatedBy: "a1", Mime: "text/plain"}), "an agent's")
	assert.False(t, as(s, ana).ReadsBlob(domain.Artifact{CreatedBy: "arbor.llm", Mime: domain.ExchangeMIME}), "an exchange")
	assert.True(t, as(s, op).ReadsBlob(domain.Artifact{CreatedBy: "arbor.llm", Mime: domain.ExchangeMIME}))
}
