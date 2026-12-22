package usecase_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// An actor at rest by its wake policy (field report 15): a message its
// wake.on excludes is never consumed until a listed kind arrives, so it
// does not keep the session from rest; one of a listed kind does, as
// does anything when On is empty, and a message that always wakes.
func TestAtRest_IgnoresWhatTheWakePolicyIgnores(t *testing.T) {
	wake := func(on ...domain.MessageKind) map[string]json.RawMessage {
		b, _ := json.Marshal(domain.WakeConfig{On: on})
		return map[string]json.RawMessage{domain.ModuleWake: b}
	}
	final := []domain.TurnStep{{AgentID: "a1", Epoch: 1, Step: 1, Final: true}}
	msg := func(kind, from string) []domain.LedgerEntry {
		return []domain.LedgerEntry{{Pos: 1, Entry: "message", Kind: kind, FromAgent: from, ToAgent: "a1", Seq: 1, Payload: json.RawMessage(`{}`)}}
	}
	for name, tc := range map[string]struct {
		modules map[string]json.RawMessage
		entries []domain.LedgerEntry
		rest    bool
	}{
		"a join unlisted by on is at rest":          {wake(domain.KindUserMsg), msg("participant_joined", ""), true},
		"a user message listed by on is not":        {wake(domain.KindUserMsg), msg(string(domain.KindUserMsg), ""), false},
		"a join read as a client_event is not":      {wake(domain.KindClientEvent), msg("participant_joined", ""), false},
		"an actor's send unlisted by on is":         {wake(domain.KindUserMsg), msg("note", "a2"), true},
		"no on: anything keeps it from rest":        {nil, msg("participant_joined", ""), false},
		"a terminate always wakes":                  {wake(domain.KindUserMsg), msg(string(domain.KindTerminate), ""), false},
		"an actor's send under a wiretap on is not": {wake(domain.KindWiretap), msg("note", "a2"), false},
	} {
		t.Run(name, func(t *testing.T) {
			agents := []domain.Agent{{ID: "a1", Status: domain.AgentRunning, Modules: tc.modules}}
			assert.Equal(t, tc.rest, usecase.AtRest(agents, tc.entries, final, T0))
		})
	}
}
