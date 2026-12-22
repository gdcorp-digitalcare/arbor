package domain_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

const triageSchema = `{"type":"object","properties":{"category":{"enum":["billing","bug","other"]},"summary":{"type":"string"}},"required":["category","summary"]}`

// A typed final reply is declared on the agent's definition (reply:
// {schema, retries}): the schema is an object schema, retries how many
// further model calls a reply that breaks it may cost.
func TestParseManifest_Reply(t *testing.T) {
	m, err := domain.ParseManifest(retryManifest(`{"modules": {}, "reply": {"schema": ` + triageSchema + `, "retries": 3}}`))
	require.NoError(t, err)
	r := m.Agents["a"].Reply
	require.NotNil(t, r)
	assert.JSONEq(t, triageSchema, string(r.Schema))
	assert.Equal(t, 3, r.RetriesOrDefault())

	m, err = domain.ParseManifest(retryManifest(`{"modules": {}, "reply": {"schema": ` + triageSchema + `}}`))
	require.NoError(t, err)
	assert.Equal(t, domain.DefaultReplyRetries, m.Agents["a"].Reply.RetriesOrDefault(), "retries absent: the default")

	m, err = domain.ParseManifest(retryManifest(`{"modules": {}, "reply": {"schema": ` + triageSchema + `, "retries": 0}}`))
	require.NoError(t, err)
	assert.Equal(t, 0, m.Agents["a"].Reply.RetriesOrDefault(), "zero is no retry, not the default")

	m, err = domain.ParseManifest(retryManifest(`{"modules": {}}`))
	require.NoError(t, err)
	assert.Nil(t, m.Agents["a"].Reply, "an untyped agent declares none")
}

// A schema whose root is not an object, a schema that is not JSON Schema
// at all, and retries out of range are each refused with a field detail.
func TestParseManifest_ReplyIsChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		reply string
		want  map[string]string
	}{
		"no schema":        {`{"retries": 1}`, map[string]string{"agents.a.reply.schema": "required"}},
		"not an object":    {`{"schema": "string"}`, map[string]string{"agents.a.reply.schema": "format.schema"}},
		"root is a string": {`{"schema": {"type": "string"}}`, map[string]string{"agents.a.reply.schema.type": "format.schema"}},
		"root is untyped":  {`{"schema": {"properties": {}}}`, map[string]string{"agents.a.reply.schema.type": "format.schema"}},
		"root is a list":   {`{"schema": {"type": ["object", "null"]}}`, map[string]string{"agents.a.reply.schema.type": "format.schema"}},
		"too many retries": {`{"schema": {"type": "object"}, "retries": 6}`, map[string]string{"agents.a.reply.retries": "range"}},
		"negative retries": {`{"schema": {"type": "object"}, "retries": -1}`, map[string]string{"agents.a.reply.retries": "range"}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := domain.ParseManifest(retryManifest(`{"modules": {}, "reply": ` + tc.reply + `}`))
			assert.Equal(t, tc.want, detailCodes(t, err))
		})
	}
}

// An actor has no loop and no model to hold to a reply's schema.
func TestParseManifest_ActorHasNoReply(t *testing.T) {
	_, err := domain.ParseManifest(retryManifest(`{"kind": "actor", "modules": {}, "reply": {"schema": {"type": "object"}}}`))
	assert.Equal(t, map[string]string{"agents.a.reply": "not_applicable"}, detailCodes(t, err))
}

// The reply's schema is what a client binds to: it is in the contract,
// and changing it changes the contract's hash; the retries are how the app
// works, not what it answers, and are not.
func TestContract_ReplySchema(t *testing.T) {
	parse := func(agent string) domain.Manifest {
		t.Helper()
		m, err := domain.ParseManifest(retryManifest(agent))
		require.NoError(t, err)
		return m
	}
	plain := domain.ContractOf(parse(`{"modules": {}}`))
	typed := domain.ContractOf(parse(`{"modules": {}, "reply": {"schema": ` + triageSchema + `, "retries": 1}}`))
	assert.Empty(t, plain.Replies)
	assert.NotContains(t, string(plain.JSON()), `"replies"`, "an app without a typed reply hashes as before")
	require.Contains(t, typed.Replies, "a")
	assert.JSONEq(t, triageSchema, string(typed.Replies["a"]))
	assert.NotEqual(t, plain.Hash(), typed.Hash())

	again := domain.ContractOf(parse(`{"modules": {}, "reply": {"retries": 4, "schema": {"required":["category","summary"],"type":"object","properties":{"summary":{"type":"string"},"category":{"enum":["billing","bug","other"]}}}}}`))
	assert.Equal(t, typed.Hash(), again.Hash(), "a respelling and another retry count are the same contract")

	changed := domain.ContractOf(parse(`{"modules": {}, "reply": {"schema": {"type":"object","properties":{"category":{"type":"string"}}}}}`))
	assert.NotEqual(t, typed.Hash(), changed.Hash())
}

// The reply's value travels beside its text on the loop's result.
func TestLoopResult_ReplyValue(t *testing.T) {
	res := domain.LoopResult{Reply: `{"category":"bug"}`, ReplyValue: json.RawMessage(`{"category":"bug"}`)}
	assert.JSONEq(t, res.Reply, string(res.ReplyValue))
	assert.False(t, domain.IsRetryable(domain.New(domain.CodeInvalidReply, "x").WithRetryable(false)))
}
