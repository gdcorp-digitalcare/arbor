package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A participant fact reads as one sentence naming the role and the name,
// never the subject or the audience, from either form: the type in the
// payload (a client event) or the kind given apart (a message, a row).
func TestParticipantFactSentence(t *testing.T) {
	const subject, audience = "sub-secret", "aud-secret"
	cases := []struct {
		kind, name, want string
	}{
		{domain.LedgerEventParticipantJoined, "Richard", "staff Richard joined"},
		{domain.LedgerEventParticipantJoined, "", "staff joined"},
		{domain.LedgerEventParticipantLeft, "Richard", "staff Richard left"},
		{domain.LedgerEventParticipantLeft, "", "staff left"},
		{domain.LedgerEventParticipantIdentified, "Richard", "staff Richard signed in"},
		{domain.LedgerEventParticipantIdentified, "", "staff signed in"},
	}
	for _, c := range cases {
		typed, _ := json.Marshal(domain.ParticipantEventPayload{Type: c.kind, Participant: "p1", Role: "staff", Subject: subject, Audience: audience, Name: c.name})
		untyped, _ := json.Marshal(domain.ParticipantEventPayload{Participant: "p1", Role: "staff", Subject: subject, Audience: audience, Name: c.name})

		got, ok := domain.ParticipantFactSentence(string(typed))
		assert.True(t, ok, c.kind)
		assert.Equal(t, c.want, got)

		got, ok = domain.ParticipantFactSentenceOf(c.kind, untyped)
		assert.True(t, ok, c.kind)
		assert.Equal(t, c.want, got, "the kind given apart")

		got, ok = domain.ParticipantFactSentenceOf(string(domain.KindClientEvent), typed)
		assert.True(t, ok, c.kind)
		assert.Equal(t, c.want, got, "a client event names its kind in the payload")
	}
}

func TestParticipantFactSentenceRefusesWhatIsNoFact(t *testing.T) {
	for name, in := range map[string]struct{ kind, payload string }{
		"another client event": {"client_event", `{"type":"call_answer","role":"staff"}`},
		"no type":              {"client_event", `{"role":"staff"}`},
		"a user message":       {"user_msg", `{"text":"staff joined"}`},
		"malformed":            {"client_event", `{`},
	} {
		_, ok := domain.ParticipantFactSentenceOf(in.kind, []byte(in.payload))
		assert.False(t, ok, name)
	}
	_, ok := domain.ParticipantFactSentence(`{"type":"nope","role":"staff"}`)
	assert.False(t, ok)
}

// A step's recorded entries read as a model may: the journaled client
// event item of a participant fact becomes its sentence, other items stay.
func TestModelFacingEntriesCarryNoSubjectOrAudience(t *testing.T) {
	fact := domain.UserText(`{"type":"participant_joined","participant":"p2","role":"staff","subject":"sub-secret","audience":"aud-secret","name":"Richard"}`)
	fact.Arbor = &domain.ItemMeta{Kind: string(domain.KindClientEvent)}
	other := domain.UserText(`{"type":"call_answer","subject":"keep"}`)
	other.Arbor = &domain.ItemMeta{Kind: string(domain.KindClientEvent)}
	raw, err := json.Marshal([]domain.Item{fact, other, domain.AssistantText("ok")})
	assert.NoError(t, err)

	out := string(domain.ModelFacingEntries(raw))
	assert.NotContains(t, out, "sub-secret")
	assert.NotContains(t, out, "aud-secret")
	assert.Contains(t, out, "staff Richard joined")
	assert.Contains(t, out, `\"subject\":\"keep\"`, "another client event stays as it is")

	plain := json.RawMessage(`[{"type":"message","role":"assistant","content":"hi"}]`)
	assert.Equal(t, string(plain), string(domain.ModelFacingEntries(plain)), "nothing to change: the same bytes")
	assert.Equal(t, `not json`, string(domain.ModelFacingEntries(json.RawMessage(`not json`))))
}

// A participant fact's kind with a payload that does not parse fails
// closed: a sentence naming no one, never the payload's bytes.
func TestAMalformedParticipantFactReadsAsAFactNamingNoOne(t *testing.T) {
	for kind, want := range map[string]string{
		domain.LedgerEventParticipantJoined:     "a participant joined",
		domain.LedgerEventParticipantLeft:       "a participant left",
		domain.LedgerEventParticipantIdentified: "a participant signed in",
	} {
		for _, payload := range [][]byte{[]byte(`{"subject":"leak-subject","audience":"leak-audience"`), []byte(`"leak-x"`)} { // cut short; not an object
			got, ok := domain.ParticipantFactSentenceOf(kind, payload)
			require.True(t, ok, kind)
			assert.Equal(t, want, got)
			st := domain.CanonicalStep{Consumed: []domain.ConsumedMessage{{Kind: kind, Payload: string(payload)}},
				Sent: []domain.SentEntry{{Entry: "fact", Kind: kind, Payload: string(payload)}}}
			for _, line := range append(st.ModelConsumedLines(), st.ModelSentLines()...) {
				assert.NotContains(t, line, "leak-", "%s: %q", kind, line)
			}
		}
	}
}
