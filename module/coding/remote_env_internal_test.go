package coding

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/workspace/engine"
)

// What a host's answer may still carry of a command's environment is taken out
// by Arbor's own rule, whatever the host's own redaction did.
func TestAHostsAnswerIsRedactedOfTheEnvironmentValuesOnTheNode(t *testing.T) {
	const v = "s3cr3t-value-0123456789"
	secrets := map[string]string{"APP_TOKEN": v}
	r := engine.Reply{
		Result: json.RawMessage(`{"output":"a ` + v + ` b","nested":{"list":["x ` + v + `",1,true,null]},"n":12345678901234567890}`),
		Fact:   &engine.Fact{Kind: engine.FactExec, Body: json.RawMessage(`{"command":"echo ` + v + `"}`)},
		Facts:  []engine.Fact{{Kind: engine.FactExec, Body: json.RawMessage(`{"command":"` + v + `"}`)}},
	}
	out := redactReply(r, secrets)
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), v)
	assert.Contains(t, string(out.Result), "[coding.env.APP_TOKEN]", "by Arbor's label")
	assert.Contains(t, string(out.Result), "12345678901234567890", "a number keeps every digit")
	assert.Contains(t, string(raw), "echo [coding.env.APP_TOKEN]")

	err = redactError(domain.New("x", "refused "+v).WithDetails(domain.Detail{Field: "f", Message: v, Value: v}), secrets)
	de := domain.As(err)
	assert.NotContains(t, de.Reason+de.Details[0].Message+de.Details[0].Value, v)

	// nothing to take out is the reply as it was
	same := redactReply(r, nil)
	assert.JSONEq(t, string(r.Result), string(same.Result))
}

// A coding.env no variable of which the daemon refuses is no refusal, and
// every one that it refuses is named once.
func TestTheOpensCheckOfAnEnvironmentNamesEachRefusedVariableOnce(t *testing.T) {
	assert.Empty(t, remoteEnvCheck(nil))
	assert.Empty(t, remoteEnvCheck(map[string]string{"A_NAME": "abcd", "B_NAME": "secret:b", "C_NAME": ""}))
	d := remoteEnvCheck(map[string]string{"GIT_DIR": "abcdefgh", "LD_PRELOAD": "secret:x", "OK": "abcdefgh", "SHORT": "abc"})
	var fields []string
	for _, x := range d {
		fields = append(fields, x.Field)
		assert.NotContains(t, x.Message, "abcdefgh")
	}
	assert.Equal(t, []string{"coding.env.GIT_DIR", "coding.env.LD_PRELOAD", "coding.env.SHORT"}, fields)
}
