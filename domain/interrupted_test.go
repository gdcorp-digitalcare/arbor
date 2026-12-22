package domain_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// ledgerOf is an agent's own ledger in memory, oldest first.
type ledgerOf []domain.ActorEntry

func (l ledgerOf) ActorLedger(_ context.Context, _, _ string, from int64, limit int, backward bool) ([]domain.ActorEntry, error) {
	var out []domain.ActorEntry
	if backward {
		start := int64(len(l))
		if from > 0 && from < start {
			start = from
		}
		for i := start; i >= 1 && (limit <= 0 || len(out) < limit); i-- {
			out = append(out, l[i-1])
		}
		return out, nil
	}
	if from <= 0 {
		from = 1
	}
	for i := from; i <= int64(len(l)) && (limit <= 0 || len(out) < limit); i++ {
		out = append(out, l[i-1])
	}
	return out, nil
}

func indexed(es ...domain.ActorEntry) ledgerOf {
	for i := range es {
		es[i].Index = int64(i + 1)
	}
	return es
}

func stepEntry(body string) domain.ActorEntry {
	return domain.ActorEntry{Kind: domain.ActorRecorded, Entry: domain.EntryStep, Type: domain.EntryStep, Body: json.RawMessage(body)}
}

func eventEntry(kind, body string) domain.ActorEntry {
	return domain.ActorEntry{Kind: domain.ActorSent, Entry: "event", Type: kind, Body: json.RawMessage(body)}
}

// The turn after an unpark knows it follows the park of a call in flight
// from the actor's own ledger: a park of reason parked_resume since the
// step that journaled the call. A park before the call, or of another
// reason, is not one; the read stops at the call's step.
func TestParkedOnResumeReadsTheParkSinceTheCall(t *testing.T) {
	ctx := context.Background()
	call := `[{"type":"function_call","callId":"k1","name":"wipe","arguments":"{}"}]`
	park := eventEntry(domain.LedgerEventPark, `{"reason":"parked_resume","error":"x","step":1}`)
	unpark := eventEntry(domain.LedgerEventUnpark, `{"by":"operator","reason":"parked_resume"}`)
	cases := []struct {
		name string
		l    ledgerOf
		want bool
	}{
		{"parked on it, then unparked", indexed(stepEntry(call), stepEntry(`[]`), park, stepEntry(`[]`), unpark), true},
		{"never parked", indexed(stepEntry(call), stepEntry(`[]`)), false},
		{"parked before the call", indexed(park, unpark, stepEntry(call)), false},
		{"parked for another reason", indexed(stepEntry(call), eventEntry(domain.LedgerEventPark, `{"reason":"max_retries"}`), unpark), false},
		{"a run's inner call, by its begun entry", indexed(stepEntry(`[{"role":"run","run":"r1","id":"k1","kind":"call","phase":"open"}]`), park, unpark), true},
		{"an empty ledger", nil, false},
	}
	for _, c := range cases {
		got, err := domain.ParkedOnResume(ctx, domain.NewLedgerReader(c.l, "s1", "a1"), "k1")
		require.NoError(t, err, c.name)
		assert.Equal(t, c.want, got, c.name)
	}
	got, err := domain.ParkedOnResume(ctx, nil, "k1")
	require.NoError(t, err)
	assert.False(t, got, "no reader reads nothing")
}
