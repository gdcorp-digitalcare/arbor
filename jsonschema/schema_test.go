package jsonschema_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/jsonschema"
)

const sheetSchema = `{
  "type": "object",
  "properties": {
    "name": {"type": "string", "minLength": 1},
    "hp": {"type": "integer", "minimum": 0, "maximum": 40},
    "class": {"enum": ["fighter", "scout", "mystic"]},
    "stats": {"type": "object", "properties": {"str": {"type": "integer"}, "dex": {"type": "integer"}}, "additionalProperties": false},
    "inventory": {"type": "array", "items": {"type": "string"}, "maxItems": 3},
    "notes": {"type": ["string", "null"]}
  },
  "required": ["name", "hp"],
  "additionalProperties": false
}`

func fields(ds []jsonschema.Problem) map[string]string {
	out := map[string]string{}
	for _, d := range ds {
		out[d.Field] = d.Code
	}
	return out
}

func TestValidateJSONSubset(t *testing.T) {
	s := json.RawMessage(sheetSchema)
	require.NoError(t, jsonschema.Check(s))
	assert.Empty(t, jsonschema.Validate(s, json.RawMessage(`{"name":"Ana","hp":12,"class":"scout","stats":{"str":1,"dex":3},"inventory":["rope"],"notes":null}`)))
	assert.Empty(t, jsonschema.Validate(s, json.RawMessage(`{"name":"Ana","hp":12.0}`)), "12.0 is an integer")

	got := fields(jsonschema.Validate(s, json.RawMessage(`{"hp":"seven","class":"bard","stats":{"str":1.5,"luck":2},"inventory":["a",2,"c","d"],"extra":true}`)))
	assert.Equal(t, map[string]string{
		"name": "required", "hp": "type", "class": "enum", "stats.str": "type", "stats.luck": "unknown_property",
		"inventory": "max_items", "inventory[1]": "type", "extra": "unknown_property",
	}, got)
	got = fields(jsonschema.Validate(s, json.RawMessage(`{"name":"","hp":-1}`)))
	assert.Equal(t, map[string]string{"name": "min_length", "hp": "minimum"}, got)
	ds := jsonschema.Validate(s, json.RawMessage(`{"name":"Ana","hp":41}`))
	require.Len(t, ds, 1)
	assert.Equal(t, "hp must be at most 40", ds[0].Message)
	assert.Equal(t, map[string]string{"": "type"}, fields(jsonschema.Validate(s, json.RawMessage(`[1]`))))

	// additionalProperties as a schema; const; pattern
	assert.Equal(t, map[string]string{"b": "type"}, fields(jsonschema.Validate(json.RawMessage(`{"additionalProperties":{"type":"integer"}}`), json.RawMessage(`{"a":1,"b":"x"}`))))
	assert.Equal(t, map[string]string{"": "const"}, fields(jsonschema.Validate(json.RawMessage(`{"const":2}`), json.RawMessage(`3`))))
	assert.Equal(t, map[string]string{"": "pattern"}, fields(jsonschema.Validate(json.RawMessage(`{"type":"string","pattern":"^[a-z]+$"}`), json.RawMessage(`"A1"`))))
}

// Numbers are compared exactly, at any number of digits.
func TestNumbersAreComparedExactly(t *testing.T) {
	v := func(schema, value string) []jsonschema.Problem {
		return jsonschema.Validate(json.RawMessage(schema), json.RawMessage(value))
	}
	assert.Equal(t, map[string]string{"": "maximum"}, fields(v(`{"maximum":18446744073709551616}`, `18446744073709551617`)))
	assert.Equal(t, map[string]string{"": "minimum"}, fields(v(`{"minimum":18446744073709551616}`, `18446744073709551615`)))
	assert.Empty(t, v(`{"maximum":18446744073709551616}`, `18446744073709551616`))
	assert.Equal(t, map[string]string{"": "maximum"}, fields(v(`{"maximum":0.12345678901234567890}`, `0.12345678901234567891`)))
	assert.Equal(t, map[string]string{"": "const"}, fields(v(`{"const":12345678901234567890123}`, `12345678901234567890124`)))
	assert.Empty(t, v(`{"const":12345678901234567890123}`, `1.2345678901234567890123e22`))
	assert.Equal(t, map[string]string{"": "enum"}, fields(v(`{"enum":[12345678901234567890123]}`, `12345678901234567890124`)))
	assert.Empty(t, v(`{"type":"integer"}`, `123456789012345678901234567890`))
	assert.Empty(t, v(`{"type":"integer"}`, `100000000000000000000000000000.0`))
	assert.Equal(t, map[string]string{"": "type"}, fields(v(`{"type":"integer"}`, `100000000000000000000000000000.00000000000000000001`)))
	assert.Equal(t, map[string]string{"": "maximum"}, fields(v(`{"maximum":10}`, `1e999999999999`)), "an absurd exponent is bounded, not expanded")
}

func TestCheckSchemaRefusesWhatItCannotEnforce(t *testing.T) {
	for _, bad := range []string{
		`[]`, `{"type":"thing"}`, `{"oneOf":[{"type":"string"}]}`, `{"properties":{"a":{"$ref":"#/x"}}}`,
		`{"minimum":"one"}`, `{"enum":[]}`, `{"pattern":"("}`, `{"maxLength":-1}`,
		`{"properties":{"a":{}},"required":["b"],"additionalProperties":false}`,
	} {
		assert.Error(t, jsonschema.Check(json.RawMessage(bad)), bad)
	}
	err := jsonschema.Check(json.RawMessage(`{"properties":{"stats":{"properties":{"str":{"anyOf":[]}}}}}`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stats.str")
	assert.NoError(t, jsonschema.Check(json.RawMessage(`{"title":"t","description":"d","$schema":"x","format":"email","type":"string"}`)))
}
