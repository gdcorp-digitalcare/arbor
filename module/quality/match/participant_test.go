package match_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality/match"
)

// arrivePayload is arrive with a payload of its own.
func (l *ledger) arrivePayload(to, kind, payload string) int64 {
	p := l.row(domain.LedgerEntry{Entry: "message", Kind: kind, ToAgent: to, Payload: json.RawMessage(payload)})
	l.entries[len(l.entries)-1].Seq = p
	l.kinds[p] = kind
	l.end()
	return p
}

// No participant's subject or audience reaches a model, the judge's
// included: the transcript a judge reads renders a participant fact the
// agent consumed as the sentence the agent read, and the ledger keeps the
// record as it is.
func TestTheTranscriptCarriesNoParticipantSubjectOrAudience(t *testing.T) {
	l := newLedger().actor("r", "support", "")
	joined := l.arrivePayload("r", domain.LedgerEventParticipantJoined,
		`{"participant":"p2","role":"staff","subject":"richard-subject","audience":"employee-audience","name":"Richard"}`)
	left := l.arrivePayload("r", domain.LedgerEventParticipantLeft,
		`{"participant":"p2","role":"staff","subject":"richard-subject","audience":"employee-audience","name":"Richard"}`)
	identified := l.arrivePayload("r", domain.LedgerEventParticipantIdentified,
		`{"participant":"p1","role":"customer","subject":"cust-subject","audience":"customer-audience"}`)
	l.commit(step{agent: "r", consume: []int64{joined, left, identified}, reply: "hello", final: true})

	text := match.Transcript(l.agents, l.entries, nil, slice(1, 100, 0, "r"), match.Context{})
	for _, secret := range []string{"richard-subject", "employee-audience", "cust-subject", "customer-audience"} {
		assert.NotContains(t, text, secret)
	}
	assert.Contains(t, text, "staff Richard joined")
	assert.Contains(t, text, "staff Richard left")
	assert.Contains(t, text, "customer signed in")
	assert.Contains(t, string(l.entries[0].Payload), "richard-subject", "the ledger's record is the operator's: it keeps the payload")
}
