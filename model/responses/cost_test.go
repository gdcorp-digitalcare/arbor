package responses

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	oai "github.com/openai/openai-go/v3/responses"
)

// A gateway that reports the call's dollar cost in usage.cost is believed
// (source: provider); an API that does not is priced elsewhere.
func TestCostFromUsage(t *testing.T) {
	var u oai.ResponseUsage
	require.NoError(t, json.Unmarshal([]byte(`{"input_tokens":14,"output_tokens":2,"total_tokens":16,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0},"cost":8.8e-06}`), &u))
	c := costFromUsage(u)
	require.NotNil(t, c)
	assert.EqualValues(t, 9, *c, "8.8 micro-dollars rounds to 9")

	var plain oai.ResponseUsage
	require.NoError(t, json.Unmarshal([]byte(`{"input_tokens":14,"output_tokens":2,"total_tokens":16}`), &plain))
	assert.Nil(t, costFromUsage(plain))

	var bad oai.ResponseUsage
	require.NoError(t, json.Unmarshal([]byte(`{"input_tokens":1,"output_tokens":1,"total_tokens":2,"cost":"free"}`), &bad))
	assert.Nil(t, costFromUsage(bad), "a cost that is not a number is no cost")
}
