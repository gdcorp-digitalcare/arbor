package jsonmerge_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/jsonmerge"
)

// RFC 7386 §3's examples, plus the ones a character sheet leans on.
func TestMergePatch(t *testing.T) {
	for _, tc := range []struct{ target, patch, want string }{
		{`{"a":"b"}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"b"}`, `{"b":"c"}`, `{"a":"b","b":"c"}`},
		{`{"a":"b"}`, `{"a":null}`, `{}`},
		{`{"a":"b","b":"c"}`, `{"a":null}`, `{"b":"c"}`},
		{`{"a":["b"]}`, `{"a":"c"}`, `{"a":"c"}`},
		{`{"a":"c"}`, `{"a":["b"]}`, `{"a":["b"]}`},
		{`{"a":{"b":"c"}}`, `{"a":{"b":"d","c":null}}`, `{"a":{"b":"d"}}`},
		{`{"a":[{"b":"c"}]}`, `{"a":[1]}`, `{"a":[1]}`},
		{`["a","b"]`, `["c","d"]`, `["c","d"]`},
		{`{"a":"b"}`, `["c"]`, `["c"]`},
		{`{"a":"foo"}`, `null`, `null`},
		{`{"a":"foo"}`, `"bar"`, `"bar"`},
		{`{"e":null}`, `{"a":1}`, `{"e":null,"a":1}`},
		{`[1,2]`, `{"a":"b","c":null}`, `{"a":"b"}`},
		{`{}`, `{"a":{"bb":{"ccc":null}}}`, `{"a":{"bb":{}}}`},
		{``, `{"a":1}`, `{"a":1}`},
		// a sheet: hp changes, the rest is untouched, numbers stay exact
		{`{"name":"Ana","hp":12,"stats":{"str":3,"dex":2},"inventory":["rope","torch"],"gold":9007199254740993}`,
			`{"hp":7}`,
			`{"name":"Ana","hp":7,"stats":{"str":3,"dex":2},"inventory":["rope","torch"],"gold":9007199254740993}`},
		// an array is replaced whole, never merged
		{`{"inventory":["rope","torch"]}`, `{"inventory":["rope"]}`, `{"inventory":["rope"]}`},
	} {
		got, err := jsonmerge.Apply(json.RawMessage(tc.target), json.RawMessage(tc.patch))
		require.NoError(t, err, "%s + %s", tc.target, tc.patch)
		assert.JSONEq(t, tc.want, string(got), "%s + %s", tc.target, tc.patch)
	}
	got, err := jsonmerge.Apply(json.RawMessage(`{"gold":9007199254740993}`), json.RawMessage(`{"hp":1}`))
	require.NoError(t, err)
	assert.Contains(t, string(got), "9007199254740993", "an untouched number is not rounded")

	_, err = jsonmerge.Apply(json.RawMessage(`{}`), json.RawMessage(`{"a":`))
	assert.Error(t, err)
	_, err = jsonmerge.Apply(json.RawMessage(`{`), json.RawMessage(`{}`))
	assert.Error(t, err)
}
