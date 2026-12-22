package model_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/model"
)

func TestFromStatusClassifies(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   model.Class
	}{
		{429, "", model.ClassRateLimited},
		{500, "", model.ClassTransient},
		{529, "overloaded", model.ClassTransient},
		{408, "", model.ClassTransient},
		{401, "", model.ClassAuth},
		{403, "", model.ClassAuth},
		{400, `{"error":{"code":"context_length_exceeded"}}`, model.ClassContextLength},
		{400, `{"error":{"message":"prompt is too long: 250000 tokens > 200000 maximum"}}`, model.ClassContextLength},
		{400, `{"error":{"code":"content_filter"}}`, model.ClassContentFilter},
		{400, `{"error":{"message":"unknown parameter"}}`, model.ClassInvalid},
		{404, "", model.ClassInvalid},
		{422, "", model.ClassInvalid},
	} {
		e := model.FromStatus("chat", tc.status, nil, tc.body)
		assert.Equal(t, tc.want, e.Class, "%d %s", tc.status, tc.body)
		assert.Equal(t, tc.status, e.Status)
	}
}

// A wait from Retry-After is whole microseconds, rounded up, never shorter
// than the provider asked: a wake made from it (now, the clock's own
// microseconds, plus the wait) carries no sub-microsecond part, which
// memory and SQLite would keep and Postgres would cut.
func TestARetryAfterWaitIsWholeMicroseconds(t *testing.T) {
	for _, c := range []struct {
		header, value string
		want          time.Duration
	}{
		{"Retry-After", "1.2345678", 1234568 * time.Microsecond},
		{"Retry-After", "0.0000015", 2 * time.Microsecond},
		{"Retry-After-Ms", "0.0004", time.Microsecond},
		{"Retry-After-Ms", "750", 750 * time.Millisecond},
	} {
		h := http.Header{}
		h.Set(c.header, c.value)
		assert.Equal(t, c.want, model.FromStatus("chat", 429, h, "").RetryAfter, "%s: %s", c.header, c.value)
	}
}

func TestRetryAfterForms(t *testing.T) {
	h := http.Header{}
	h.Set("Retry-After", "2.5")
	assert.Equal(t, 2500*time.Millisecond, model.FromStatus("chat", 429, h, "").RetryAfter)
	h = http.Header{}
	h.Set("Retry-After-Ms", "750")
	assert.Equal(t, 750*time.Millisecond, model.FromStatus("chat", 429, h, "").RetryAfter)
	h = http.Header{}
	h.Set("Retry-After", "Wed, 21 Oct 2026 07:28:00 GMT")
	e := model.FromStatus("chat", 429, h, "")
	assert.Zero(t, e.RetryAfter, "a date needs a clock: the gateway turns RetryAt into a wait with its own")
	assert.True(t, time.Date(2026, 10, 21, 7, 28, 0, 0, time.UTC).Equal(e.RetryAt), "the HTTP-date form is kept as an instant")
}

// A spent budget is its own class (tasks 25b): the allowance or the
// credits are spent, so retrying cannot help until someone raises it or it
// renews. Both real bodies (Workers AI's daily allocation, the AI Gateway's
// wholesale credits), a 402, and OpenAI's insufficient_quota.
func TestQuotaIsItsOwnClass(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{429, `{"errors":[{"message":"AiError: Capacity temporarily exceeded... you have used up your daily free allocation of 10,000 neurons, please upgrade to Cloudflare's Workers Paid plan"}]}`},
		{429, `{"success":false,"result":[],"messages":[],"error":[{"code":2003,"message":"Insufficient wholesale credits"}]}`},
		{402, `{"error":"payment required"}`},
		{402, ""},
		{429, `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","code":"insufficient_quota"}}`},
		{400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`},
	} {
		e := model.FromStatus("chat", tc.status, nil, tc.body)
		assert.Equal(t, model.ClassBudget, e.Class, "%d %s", tc.status, tc.body)
		assert.False(t, e.Retryable(), "not retryable: nothing retries a spent budget")
		wait, quota, ok := e.Unavailable()
		assert.True(t, ok)
		assert.True(t, quota)
		assert.Zero(t, wait)
	}
	assert.Equal(t, model.ClassRateLimited, model.FromStatus("chat", 429, nil, `{"error":"rate limit exceeded, slow down"}`).Class, "a plain rate limit is not a budget")
	h := http.Header{}
	h.Set("Retry-After", "30")
	wait, quota, ok := model.FromStatus("chat", 429, h, "").Unavailable()
	assert.True(t, ok)
	assert.False(t, quota)
	assert.Equal(t, 30*time.Second, wait)
	_, _, ok = (&model.Error{Class: model.ClassTransient}).Unavailable()
	assert.False(t, ok, "a 5xx is a failure, not a hold")
}

func TestRetryableAndClassOf(t *testing.T) {
	assert.True(t, (&model.Error{Class: model.ClassTransient}).Retryable())
	assert.True(t, (&model.Error{Class: model.ClassRateLimited}).Retryable())
	for _, c := range []model.Class{model.ClassAuth, model.ClassInvalid, model.ClassContextLength, model.ClassContentFilter, model.ClassMalformed} {
		assert.False(t, (&model.Error{Class: c}).Retryable(), string(c))
	}
	assert.Equal(t, model.Class(""), model.ClassOf(context.Canceled))
	assert.Equal(t, model.ClassMalformed, model.ClassOf(model.Malformed("chat", "x", errors.New("y"))))
}

func TestFromTransportLeavesTheCallersContextAlone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := model.FromTransport(ctx, "chat", errors.New("read: connection reset"))
	assert.ErrorIs(t, err, context.Canceled)
	err = model.FromTransport(context.Background(), "chat", errors.New("read: connection reset"))
	assert.Equal(t, model.ClassTransient, model.ClassOf(err))
	assert.NoError(t, model.FromTransport(context.Background(), "chat", nil))
}
