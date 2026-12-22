package model_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// A provider's answer is read, not searched: the JSON body's own code and
// message are parsed from the shapes providers use, a recognized code
// decides the class whatever the message says, and the raw body is kept as
// it was.
func TestAProvidersAnswerIsRead(t *testing.T) {
	budget := `{"error": {"code": "limit.budget", "message": "The app's monthly budget is spent.", "details": [{"field": "limit", "value": "app_budget"}, {"field": "resets_at", "value": "2026-12-01T00:00:00Z"}], "requestId": "req-7"}}`
	rate := `{"error": {"code": "limit.rate", "message": "Too many requests; your quota of requests resets in a minute."}}`
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		class   model.Class
		code    string
		reason  string
		request string
	}{
		{"the metering endpoint's budget refusal", 402, budget, model.ClassBudget, "limit.budget", "The app's monthly budget is spent.", "req-7"},
		{"its rate refusal, whose message mentions a quota", 429, rate, model.ClassRateLimited, "limit.rate", "Too many requests; your quota of requests resets in a minute.", ""},
		{"a parsed rate code on a 402 is still a rate limit", 402, `{"error":{"code":"limit.rate","message":"slow down"}}`, model.ClassRateLimited, "limit.rate", "slow down", ""},
		{"a parsed budget code on a 429", 429, `{"error":{"code":"limit.budget","message":"balance is zero"}}`, model.ClassBudget, "limit.budget", "balance is zero", ""},
		{"OpenAI's insufficient_quota", 429, `{"error":{"message":"You exceeded your current quota, please check your plan and billing details.","type":"insufficient_quota","param":null,"code":"insufficient_quota"}}`, model.ClassBudget, "insufficient_quota", "You exceeded your current quota, please check your plan and billing details.", ""},
		{"OpenAI's rate limit", 429, `{"error":{"message":"Rate limit reached for gpt-4o in organization org-x on requests per min (RPM): Limit 500. Please try again in 120ms.","type":"requests","param":null,"code":"rate_limit_exceeded"}}`, model.ClassRateLimited, "rate_limit_exceeded", "Rate limit reached for gpt-4o in organization org-x on requests per min (RPM): Limit 500. Please try again in 120ms.", ""},
		{"Anthropic's rate limit, by its type", 429, `{"type":"error","error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your per-minute rate limit"}}`, model.ClassRateLimited, "rate_limit_error", "Number of request tokens has exceeded your per-minute rate limit", ""},
		{"Anthropic's credit balance, by its words", 400, `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`, model.ClassBudget, "invalid_request_error", "Your credit balance is too low to access the Anthropic API.", ""},
		{"Workers AI's daily allocation", 429, `{"errors":[{"message":"AiError: you have used up your daily free allocation of 10,000 neurons"}]}`, model.ClassBudget, "", "AiError: you have used up your daily free allocation of 10,000 neurons", ""},
		{"the AI Gateway's credits, a numeric code", 429, `{"success":false,"result":[],"messages":[],"error":[{"code":2003,"message":"Insufficient wholesale credits"}]}`, model.ClassBudget, "2003", "Insufficient wholesale credits", ""},
		{"an error that is a string", 503, `{"error":"upstream is down"}`, model.ClassTransient, "", "upstream is down", ""},
		{"a Google-style per-minute quota is a rate, not a budget", 429, `{"error":{"code":429,"message":"Quota exceeded for quota metric 'Generate requests' per minute","status":"RESOURCE_EXHAUSTED"}}`, model.ClassRateLimited, "429", "Quota exceeded for quota metric 'Generate requests' per minute", ""},
		{"a body that is not JSON", 502, `<html>Bad Gateway</html>`, model.ClassTransient, "", "", ""},
		{"a 402 that says nothing", 402, "", model.ClassBudget, "", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := model.FromStatus("chat", tc.status, nil, tc.body)
			assert.Equal(t, tc.class, e.Class)
			assert.Equal(t, tc.code, e.Code)
			assert.Equal(t, tc.reason, e.Reason)
			assert.Equal(t, tc.request, e.RequestID)
			assert.Equal(t, tc.status, e.Status)
			assert.Equal(t, tc.body, e.Message, "the raw body is kept as it was")
		})
	}
}

// The endpoint's details are kept as details, and resets_at is read.
func TestABudgetRefusalKeepsItsDetails(t *testing.T) {
	e := model.FromStatus("chat", 402, nil, `{"error": {"code": "limit.budget", "message": "spent", "details": [{"field": "limit", "value": "tenant_budget"}, {"field": "resets_at", "value": "2026-12-01T00:00:00Z"}]}}`)
	assert.Equal(t, []domain.Detail{{Field: "limit", Value: "tenant_budget"}, {Field: "resets_at", Value: "2026-12-01T00:00:00Z"}}, e.Details)
	assert.True(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).Equal(e.ResetsAt))
	assert.False(t, e.Retryable(), "a spent budget is not retryable")

	h := http.Header{}
	h.Set("Retry-After", "60")
	r := model.FromStatus("chat", 429, h, `{"error": {"code": "limit.rate", "message": "slow down"}}`)
	assert.Equal(t, 60*time.Second, r.RetryAfter)
	assert.True(t, r.Retryable())
	assert.Empty(t, r.Details)

	b := model.FromStatus("chat", 402, nil, `{"error": {"code": "limit.budget", "message": "balance", "details": [{"field": "limit", "value": "balance"}]}}`)
	require.Len(t, b.Details, 1)
	assert.True(t, b.ResetsAt.IsZero(), "a balance does not reset")
}

// A code read from a reply's error event (a 2xx stream) is classed the
// same way.
func TestClassOfCode(t *testing.T) {
	for code, want := range map[string]model.Class{
		"limit.budget": model.ClassBudget, "insufficient_quota": model.ClassBudget, "billing_hard_limit_reached": model.ClassBudget,
		"limit.rate": model.ClassRateLimited, "rate_limit_exceeded": model.ClassRateLimited, "rate_limit_error": model.ClassRateLimited,
	} {
		got, ok := model.ClassOfCode(code)
		assert.True(t, ok, code)
		assert.Equal(t, want, got, code)
	}
	_, ok := model.ClassOfCode("invalid_request_error")
	assert.False(t, ok)
}
