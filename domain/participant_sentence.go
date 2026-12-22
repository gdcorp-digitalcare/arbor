package domain

import (
	"encoding/json"
	"strings"
)

// A participant fact (participant_joined, participant_left,
// participant_identified) carries the participant's subject and audience,
// which are identity data: the ledger keeps them as the operator's record,
// and no model reads them, by any path. A model reads the fact as one
// plain sentence naming the role and, when the session knows one, the
// name ("staff Richard joined", "customer signed in"). Every path that
// hands ledger content to a model renders through these functions.

// participantFactVerbs is the plain-English verb of each participant fact.
var participantFactVerbs = map[string]string{
	LedgerEventParticipantJoined:     "joined",
	LedgerEventParticipantLeft:       "left",
	LedgerEventParticipantIdentified: "signed in",
}

// IsParticipantFact reports whether kind is a participant fact's kind.
func IsParticipantFact(kind string) bool {
	_, ok := participantFactVerbs[kind]
	return ok
}

// ParticipantFactSentence renders a participant fact whose payload names
// its kind in "type" (the client_event form a root reads) as one sentence.
// ok is false for any other payload, which the caller renders as it
// always did.
func ParticipantFactSentence(payload string) (string, bool) {
	var ev ParticipantEventPayload
	if json.Unmarshal([]byte(payload), &ev) != nil {
		return "", false
	}
	return participantSentence(ev.Type, ev)
}

// ParticipantFactSentenceOf is ParticipantFactSentence for the form with
// the kind given apart from the payload (a delivered message, a ledger
// row): kind is the message's kind. A client_event kind reads the payload's
// "type", as ParticipantFactSentence does. It fails closed: a participant
// fact's kind whose payload does not parse is still a fact, read as one
// with no one named ("a participant joined"), never as its payload.
func ParticipantFactSentenceOf(kind string, payload []byte) (string, bool) {
	if kind == string(KindClientEvent) {
		return ParticipantFactSentence(string(payload))
	}
	if !IsParticipantFact(kind) {
		return "", false
	}
	var ev ParticipantEventPayload
	if json.Unmarshal(payload, &ev) != nil {
		ev = ParticipantEventPayload{}
	}
	return participantSentence(kind, ev)
}

func participantSentence(kind string, ev ParticipantEventPayload) (string, bool) {
	verb, ok := participantFactVerbs[kind]
	if !ok {
		return "", false
	}
	who := ev.Role
	if ev.Name != "" {
		who += " " + ev.Name
	}
	if strings.TrimSpace(who) == "" {
		who = "a participant"
	}
	return strings.TrimSpace(who + " " + verb), true
}

// ModelFacingEntries is a step's recorded entries (TurnStep.Entries) as a
// model may read them: a participant fact the loop journaled as a
// client_event user item (its text the raw payload) becomes its sentence;
// a provider's own tool's block (a server tool's use or result) becomes its
// plain sentence (ServerToolSentences); everything else stays. Entries that are no items are returned as they
// are.
func ModelFacingEntries(entries json.RawMessage) json.RawMessage {
	var items []Item
	if json.Unmarshal(entries, &items) != nil {
		return entries
	}
	changed := false
	for i, it := range items {
		if it.Kind() != ItemMessage || it.Role != RoleUser || it.Arbor == nil || it.Arbor.Kind != string(KindClientEvent) {
			continue
		}
		if s, ok := ParticipantFactSentence(it.Text()); ok {
			items[i].Content = Parts(Part{Type: PartInputText, Text: s})
			changed = true
		}
	}
	if rest, ok := serverToolFacing(items); ok {
		items, changed = rest, true
	}
	if !changed {
		return entries
	}
	out, err := json.Marshal(items)
	if err != nil {
		return entries
	}
	return out
}

// ModelConsumedLines are the step's consumed slot as a model reads it:
// ConsumedLines, with a participant fact as its sentence.
func (s CanonicalStep) ModelConsumedLines() []string {
	out := []string{}
	for _, m := range s.Consumed {
		if m.Missing {
			out = append(out, "?")
			continue
		}
		if sentence, ok := ParticipantFactSentenceOf(m.Kind, []byte(m.Payload)); ok {
			out = append(out, string(KindClientEvent)+" "+sentence)
			continue
		}
		out = append(out, m.Kind+" "+m.Payload)
	}
	return out
}

// ModelRecordedLines are the step's calls slot as a model reads it:
// RecordedLines, a raw entry (no items) with its participant facts as
// sentences.
func (s CanonicalStep) ModelRecordedLines() []string {
	out := []string{}
	for _, r := range s.Recorded {
		switch r.Kind {
		case RecordedRaw:
			out = append(out, string(ModelFacingEntries(json.RawMessage(r.Body))))
		case RecordedReply, RecordedServerTool:
			out = append(out, r.Kind+" "+r.Body)
		default:
			out = append(out, r.Kind+" "+r.Name+" "+r.Body)
		}
	}
	return out
}

// ModelSentLines are the step's sent slot as a model reads it: SentLines,
// with a participant fact as its sentence.
func (s CanonicalStep) ModelSentLines() []string {
	out := []string{}
	for _, x := range s.Sent {
		if sentence, ok := ParticipantFactSentenceOf(x.Kind, []byte(x.Payload)); ok {
			out = append(out, x.Entry+" "+x.Kind+" "+sentence)
			continue
		}
		out = append(out, x.Entry+" "+x.Kind+" "+x.Payload)
	}
	return out
}
