package loop_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The reason an agent parks with carries the provider's own sentence, so
// the console says why the request was refused; it is third-party text
// going into the ledger, so it is stripped of control characters and
// bounded. The code and the retryability are the same as ever.
func TestTheRequestInvalidReasonCarriesTheProvidersSentence(t *testing.T) {
	const body = `{"name":"AiError","internalCode":8007,"httpCode":400,"message":"AiError: AiError: {\"error\":{\"message\":\"Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.\",\"type\":\"BadRequestError\",\"param\":null,\"code\":400}} (c23948cc)","description":"{\"error\":{\"message\":\"Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.\",\"type\":\"BadRequestError\",\"param\":null,\"code\":400}}","requestId":"c23948cc"}`
	reasonOf := func(e error) string {
		h := newHarness(t)
		h.gw.plan = []reply{{err: e}}
		_, err := h.engine.Run(context.Background(), h.request(h.turn([]domain.Message{h.msg(1, domain.KindUserMsg, `{}`)})))
		require.Error(t, err)
		assert.Equal(t, "internal.request_invalid", domain.CodeOf(err))
		assert.False(t, domain.IsRetryable(err))
		return domain.As(err).Reason
	}
	assert.Equal(t, "the model request was rejected as invalid: Unexpected reasoning effort none. Supported types are xhigh (default), medium, and low.",
		reasonOf(model.FromStatus("chat", 400, nil, body)))

	// capped, and no control characters
	hostile := "bad\x1b[2J" + strings.Repeat("x", 600) + "\x00"
	reason := reasonOf(model.FromStatus("chat", 400, nil, `{"error":{"message":`+quote(hostile)+`}}`))
	assert.True(t, strings.HasPrefix(reason, "the model request was rejected as invalid: bad "), reason)
	assert.True(t, strings.HasSuffix(reason, "…"))
	assert.NotContains(t, reason, "\x1b")
	assert.NotContains(t, reason, "\x00")
	assert.LessOrEqual(t, len([]rune(reason)), len([]rune("the model request was rejected as invalid: "))+300)

	// a failure that says nothing leaves the reason as it was
	assert.Equal(t, "the model request was rejected as invalid", reasonOf(model.Invalid("chat", "")))
}

func quote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r < 0x20:
			b.WriteString(`\u00`)
			b.WriteString(string("0123456789abcdef"[r>>4]))
			b.WriteString(string("0123456789abcdef"[r&15]))
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
