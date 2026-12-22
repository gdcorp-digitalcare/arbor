package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// Models pass numbers and booleans as strings ("1", "true"); found by the
// first live artifact run on an open-weights model (2026-10-04: if_version
// "0" failed to unmarshal twice in one turn). Before a tool runs, a value
// is coerced to the primitive type its schema declares when the
// conversion is exact; anything else is left for the tool's validation.
func TestCoerceArguments(t *testing.T) {
	const sheetTool = `{"type":"object","properties":{
	  "kind":{"type":"string"},
	  "if_version":{"type":"integer","minimum":0},
	  "ratio":{"type":"number"},
	  "dry":{"type":"boolean"},
	  "label":{"type":["string","integer"]},
	  "maybe":{"type":["integer","null"]},
	  "patch":{"type":"object","properties":{"hp":{"type":"integer"},"stats":{"type":"object","additionalProperties":{"type":"integer"}}}},
	  "ids":{"type":"array","items":{"type":"integer"}},
	  "pair":{"type":"array","prefixItems":[{"type":"boolean"},{"type":"number"}]},
	  "either":{"type":["string","object"],"properties":{"hp":{"type":"integer"}}},
	  "free":{}
	}}`
	cases := []struct {
		name, args, want string
	}{
		{"an integer as a string", `{"kind":"sheet","if_version":"1"}`, `{"if_version":1,"kind":"sheet"}`},
		{"zero", `{"if_version":"0"}`, `{"if_version":0}`},
		{"a negative integer", `{"if_version":"-3"}`, `{"if_version":-3}`},
		{"an integral decimal string", `{"if_version":"2.0"}`, `{"if_version":2}`},
		{"an integral number", `{"if_version":1.0}`, `{"if_version":1}`},
		{"an exponent that is integral", `{"if_version":1e2}`, `{"if_version":100}`},
		{"a fraction is not an integer", `{"if_version":"1.5"}`, ``},
		{"a fractional number stays", `{"if_version":1.5}`, ``},
		{"words are not a number", `{"if_version":"one"}`, ``},
		{"padded is not exact", `{"if_version":" 1"}`, ``},
		{"hex is not JSON", `{"if_version":"0x1"}`, ``},
		{"a number as a string", `{"ratio":"0.25"}`, `{"ratio":0.25}`},
		{"a boolean as a string", `{"dry":"true"}`, `{"dry":true}`},
		{"false", `{"dry":"false"}`, `{"dry":false}`},
		{"yes is not a boolean", `{"dry":"yes"}`, ``},
		{"a string the schema allows stays", `{"label":"7"}`, ``},
		{"a nullable integer", `{"maybe":"4"}`, `{"maybe":4}`},
		{"nested in an object", `{"patch":{"hp":"7"}}`, `{"patch":{"hp":7}}`},
		{"additionalProperties", `{"patch":{"stats":{"might":"2","wits":3}}}`, `{"patch":{"stats":{"might":2,"wits":3}}}`},
		{"array items", `{"ids":["1",2,"x"]}`, `{"ids":[1,2,"x"]}`},
		{"tuple items", `{"pair":["true","2.5"]}`, `{"pair":[true,2.5]}`},
		{"a double-encoded object", `{"patch":"{\"hp\":7}"}`, `{"patch":{"hp":7}}`},
		{"a double-encoded object coerces inside too", `{"patch":"{\"hp\":\"7\"}"}`, `{"patch":{"hp":7}}`},
		{"a double-encoded array", `{"ids":"[\"1\",2,\"x\"]"}`, `{"ids":[1,2,"x"]}`},
		{"JSON of the wrong type stays a string", `{"patch":"[1,2]"}`, ``},
		{"a string the schema allows over an object stays", `{"either":"{\"hp\":7}"}`, ``},
		{"invalid JSON stays a string", `{"patch":"{not json}"}`, ``},
		{"the whole arguments double-encoded", `"{\"if_version\":\"1\"}"`, `{"if_version":1}`},
		{"no schema for the field", `{"free":"1","other":"2"}`, ``},
		{"already right", `{"if_version":1,"dry":true}`, ``},
		{"not JSON", `{"if_version":`, ``},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, changed := domain.CoerceArguments(json.RawMessage(sheetTool), json.RawMessage(c.args))
			if c.want == "" {
				assert.False(t, changed)
				assert.Equal(t, c.args, string(got), "left as the model wrote it")
				return
			}
			assert.True(t, changed)
			assert.JSONEq(t, c.want, string(got))
		})
	}
	got, changed := domain.CoerceArguments(nil, json.RawMessage(`{"a":"1"}`))
	assert.False(t, changed, "no schema")
	assert.Equal(t, `{"a":"1"}`, string(got))
	got, changed = domain.CoerceArguments(json.RawMessage(`{"type":"object","properties":{"big":{"type":"integer"}}}`), json.RawMessage(`{"big":"12345678901234567890123"}`))
	assert.True(t, changed)
	assert.Equal(t, `{"big":12345678901234567890123}`, string(got), "exact: no float rounding")
}
