package domain

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// G-5: the activity note is re-keyed in its three lists and nothing else of
// it changes: a field the struct does not hold is kept as written, the rule
// Postgres's _fork_rekey_note follows (body || the re-keyed lists).
func TestRekeyActivityNoteKeepsAFieldTheStructLacks(t *testing.T) {
	ids := map[string]string{"c1": "c1~f1", "p": "p~f1"}
	in := []Note{{Type: NoteActivity, Body: json.RawMessage(`{"epoch":2,"owed":["c1"],"held":["p:2:0:0"],"future":{"x":[1,2]},"open":true}`)}}
	out := RekeyActivityNote(in, ids)
	require.Len(t, out, 1)
	assert.JSONEq(t, `{"epoch":2,"owed":["c1~f1"],"held":["p~f1:2:0:0"],"future":{"x":[1,2]},"open":true}`, string(out[0].Body))
	// the origin's note is not touched
	assert.JSONEq(t, `{"epoch":2,"owed":["c1"],"held":["p:2:0:0"],"future":{"x":[1,2]},"open":true}`, string(in[0].Body))
}

// Every note a step stores that has a typed body decodes with no field
// left over: a field added to what a writer stores is added to its struct
// (and so to a re-key's rule) in the same change.
func TestEveryStoredNoteKindDecodesStrictly(t *testing.T) {
	st := ActivityStateAt("a", 1, 1)
	st.Hold("a:1:0:0")
	st.Spawned("child")
	st.Recorded("a:1:0:0")
	cases := []struct {
		note Note
		into any
	}{
		{ActivityNoteOf(st), &ActivityNote{}},
		{InlineActivityNote(), &ActivityNote{}},
		{BoundNote([]Bound{{Binding: "b", Address: "a/*", Actor: "a", Types: []string{"x"}, Op: BoundSubscribe}}), &[]Bound{}},
		{SummaryNote("did a thing"), &struct {
			Text string `json:"text"`
		}{}},
		{LabelsNote(map[string]string{"k": "v"}), &map[string]string{}},
		{NoProgressNote("empty_completion"), &map[string]string{}},
		{RetryNote(2), &map[string]int{}},
	}
	for _, c := range cases {
		dec := json.NewDecoder(bytes.NewReader(c.note.Body))
		dec.DisallowUnknownFields()
		assert.NoError(t, dec.Decode(c.into), "the %s note", c.note.Type)
	}
}

// G-5 at its edge: a list element that is not a string is read as its text
// and written as a string, a null stays null and sorts last, as Postgres's
// jsonb_array_elements_text and jsonb_agg do; a list that is not a list is
// kept.
func TestRekeyActivityNoteListElementsAsPostgresReadsThem(t *testing.T) {
	ids := map[string]string{"a": "a~f1"}
	in := []Note{{Type: NoteActivity, Body: json.RawMessage(`{"owed":["a",7,null,true],"held":[],"pending":"x"}`)}}
	out := RekeyActivityNote(in, ids)
	assert.JSONEq(t, `{"owed":["7","a~f1","true",null],"held":[],"pending":"x"}`, string(out[0].Body))
}

// A body's "<", ">", "&", U+2028 and U+2029 are the characters whether the
// bytes spell them or encoding/json's escapes do (Postgres's jsonb holds the
// characters): an id next to one is a token either way, and an escaped
// backslash is not an escape. A body no id changes is the origin's bytes.
func TestRekeyNotesReadsEscapedCharacters(t *testing.T) {
	ids := map[string]string{"a": "z"}
	got := RekeyNotes([]Note{
		{Type: "loop.x", Body: json.RawMessage(`{"p":"\u003ca\u003e","q":"\u0026a","r":"\\u003ca","s":"<a>"}`)},
		{Type: "loop.y", Body: json.RawMessage(`{"p":"\u003cb\u003e"}`)},
	}, ids, nil)
	assert.JSONEq(t, `{"p":"<z>","q":"&z","r":"\\u003ca","s":"<z>"}`, string(got[0].Body))
	assert.Equal(t, `{"p":"\u003cb\u003e"}`, string(got[1].Body))
}

// A binding id that is an agent's id: the binding's new id wins everywhere
// the text occurs in the bound note.
func TestRekeyNotesBindingIDWinsOverAnAgentID(t *testing.T) {
	got := RekeyNotes([]Note{{Type: NoteBound, Body: json.RawMessage(`[{"binding":"c","address":"c","actor":"a","op":"bind"}]`)}},
		map[string]string{"a": "a2", "c": "c2"}, map[string]string{"c": "b9"})
	assert.JSONEq(t, `[{"binding":"b9","address":"b9","actor":"a2","op":"bind"}]`, string(got[0].Body))
}
