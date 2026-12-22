//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// fork_session re-keys every note that names an id a fork renames with
// _fork_rekey_note(note, agent ids, binding ids), the rule of
// domain.RekeyNotes: the loop's notes and the bound note whole, by the token
// rule over both maps; the activity note's lists, every other field of it
// kept as written (G-5); any other note, and the arbor.state note (its own
// function), as they were.
func TestForkRekeyNoteRekeysEveryNoteThatNamesAnId(t *testing.T) {
	ctx := context.Background()
	pool := newPool(t)
	ids := `{"a":"a~f1","c":"c~f1"}`
	bids := `{"c:spawn":"c~f1:spawn","declared-1":"declared-9"}`
	for name, c := range map[string]struct{ in, want string }{
		"loop call_answered": {`{"type":"loop.call_answered","body":{"call_id":"a:1:0:0","by":"x"}}`,
			`{"type":"loop.call_answered","body":{"call_id":"a~f1:1:0:0","by":"x"}}`},
		"loop fork_replayed": {`{"type":"loop.fork_replayed","body":{"agent_id":"a","call_id":"a:1:0:0","origin_call_id":"o:1:0:0"}}`,
			`{"type":"loop.fork_replayed","body":{"agent_id":"a~f1","call_id":"a~f1:1:0:0","origin_call_id":"o:1:0:0"}}`},
		"bound": {`{"type":"arbor.bound","body":[{"binding":"c:spawn","address":"c","actor":"a","op":"spawn"},{"binding":"declared-1","address":"a/*","actor":"c","op":"bind"}]}`,
			`{"type":"arbor.bound","body":[{"binding":"c~f1:spawn","address":"c~f1","actor":"a~f1","op":"spawn"},{"binding":"declared-9","address":"a~f1/*","actor":"c~f1","op":"bind"}]}`},
		"activity keeps what the struct lacks": {`{"type":"arbor.activity","body":{"owed":["c"],"future":{"x":1},"open":true}}`,
			`{"type":"arbor.activity","body":{"owed":["c~f1"],"future":{"x":1},"open":true}}`},
		"activity list elements": {`{"type":"arbor.activity","body":{"owed":["a",7,null,true],"held":[],"pending":"x"}}`,
			`{"type":"arbor.activity","body":{"owed":["7","a~f1","true",null],"held":[],"pending":"x"}}`},
		"escapes and nesting": {`{"type":"loop.model_failure","body":{"p":"<a>&c","q":"\u003ca\u003e","r":{"d":[{"e":"a:1:0:0"}]},"s":"\\u003ca"}}`,
			`{"type":"loop.model_failure","body":{"p":"<a~f1>&c~f1","q":"<a~f1>","r":{"d":[{"e":"a~f1:1:0:0"}]},"s":"\\u003ca"}}`},
		"a binding id that is an agent id": {`{"type":"arbor.bound","body":[{"binding":"c","address":"c","actor":"a","op":"bind"}]}`,
			`{"type":"arbor.bound","body":[{"binding":"c-bound","address":"c-bound","actor":"a~f1","op":"bind"}]}`},
		"a foreign note": {`{"type":"test.names_an_agent","body":{"told":"a"}}`, `{"type":"test.names_an_agent","body":{"told":"a"}}`},
		"the state note": {`{"type":"arbor.state","body":{"sha256":"a"}}`, `{"type":"arbor.state","body":{"sha256":"a"}}`},
	} {
		bd := bids
		if name == "a binding id that is an agent id" {
			bd = `{"c":"c-bound"}`
		}
		var got string
		require.NoError(t, pool.QueryRow(ctx, `SELECT _fork_rekey_note($1::jsonb, $2::jsonb, $3::jsonb)::text`, c.in, ids, bd).Scan(&got), name)
		assert.JSONEq(t, c.want, got, name)
		// and the Go rule, domain.RekeyNotes, gives the same body
		var in, want domain.Note
		require.NoError(t, json.Unmarshal([]byte(c.in), &in), name)
		require.NoError(t, json.Unmarshal([]byte(c.want), &want), name)
		var goBids map[string]string
		require.NoError(t, json.Unmarshal([]byte(bd), &goBids), name)
		goGot := domain.RekeyNotes([]domain.Note{in}, map[string]string{"a": "a~f1", "c": "c~f1"}, goBids)
		assert.JSONEq(t, string(want.Body), string(goGot[0].Body), "%s: the Go rule", name)
	}
}
