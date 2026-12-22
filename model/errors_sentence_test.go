package model_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/model"
)

const cfBody = `{"name":"AiError","internalCode":8007,"httpCode":400,"message":"AiError: AiError: {\"error\":{\"message\":\"Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.\",\"type\":\"BadRequestError\",\"param\":null,\"code\":400}} (c23948cc)","description":"{\"error\":{\"message\":\"Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.\",\"type\":\"BadRequestError\",\"param\":null,\"code\":400}}","requestId":"c23948cc"}`

// SentenceOf is what the provider said, as one line safe to record: read
// from the shapes providers use, from Cloudflare's nested AiError, stripped
// of control characters and bounded.
func TestTheProvidersSentenceIsRead(t *testing.T) {
	const want = "Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low."
	for name, tc := range map[string]struct{ body, want string }{
		"Cloudflare's nested AiError": {cfBody, want},
		"its message alone":           {`{"name":"AiError","message":"AiError: AiError: {\"error\":{\"message\":\"` + want + `\"}} (id)"}`, want},
		"OpenAI's shape":              {`{"error":{"message":"bad thing","type":"invalid_request_error"}}`, "bad thing"},
		"a plain string":              {`{"error":"just text"}`, "just text"},
		"no JSON":                     {"<html>no</html>", ""},
		"controls stripped":           {"{\"error\":{\"message\":\"a\\u001b[31mb\\nc\\u0000d\"}}", "a [31mb c d"},
	} {
		err := model.FromStatus("chat", 400, nil, tc.body)
		assert.Equal(t, tc.want, model.SentenceOf(err), name)
	}
	long := strings.Repeat("é", 500)
	got := model.SentenceOf(model.FromStatus("chat", 400, nil, `{"error":{"message":"`+long+`"}}`))
	assert.Equal(t, 300, len([]rune(got)))
	assert.True(t, strings.HasSuffix(got, "…"))
	assert.Equal(t, "", model.SentenceOf(nil))
}
