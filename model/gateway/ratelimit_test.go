package gateway_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/model/breaker"
)

// A rate limit the gateway could not wait out in the call (a Retry-After
// past max_backoff) on every candidate is a limit (limit.rate with the
// wait), so the runtime waits exactly that long; one call per candidate,
// each endpoint throttled. A mix with a candidate that is down is not.
func TestARateLimitOnEveryCandidateIsALimit(t *testing.T) {
	h := newHarness(t)
	for _, pr := range []*provider{h.a, h.b, h.c} {
		pr.plan = []step{{err: limited(time.Minute)}}
	}
	p := policy()
	r := h.run(context.Background(), p, askFor("shop"))
	require.Error(t, r.err)
	assert.Equal(t, model.ClassRateLimited, model.ClassOf(r.err))
	l, ok := domain.ModelLimitOf(r.err)
	require.True(t, ok, "%v", r.err)
	assert.Equal(t, domain.CodeLimitRate, l.Code)
	assert.Equal(t, time.Minute, l.RetryAfter)
	assert.Equal(t, 3, h.a.calls()+h.b.calls()+h.c.calls(), "one call per candidate, none retried in the call")
	assert.Equal(t, breaker.Throttled, h.breaker.State(keyOf(p, 0)))

	h = newHarness(t)
	h.a.plan = []step{{err: limited(time.Minute)}}
	h.b.plan = []step{{err: transient()}, {err: transient()}, {err: transient()}}
	h.c.plan = []step{{err: limited(time.Minute)}}
	r = h.run(context.Background(), policy(), askFor("shop"))
	require.Error(t, r.err)
	_, ok = domain.ModelLimitOf(r.err)
	assert.False(t, ok, "a candidate down is part of the story: today's retry wakes")

	h = newHarness(t)
	for _, pr := range []*provider{h.a, h.b, h.c} {
		pr.plan = []step{{err: limited(0)}, {err: limited(0)}, {err: limited(0)}}
	}
	r = h.run(context.Background(), policy(), askFor("shop"))
	require.Error(t, r.err)
	_, ok = domain.ModelLimitOf(r.err)
	assert.False(t, ok, "a rate limit that named no wait is retried with a backoff, as before")
}

// Inside the throttle a rate limit left, a call asks nothing and its
// failure is still the rate limit, with what is left of its wait.
func TestAThrottledCircuitSaysWhatIsLeftOfItsWait(t *testing.T) {
	h := newHarness(t)
	for _, pr := range []*provider{h.a, h.b, h.c} {
		pr.plan = []step{{err: limited(time.Minute)}}
	}
	h.run(context.Background(), policy(), askFor("shop"))
	require.Equal(t, 3, h.a.calls()+h.b.calls()+h.c.calls())
	h.timers.advance(20 * time.Second)
	r := h.run(context.Background(), policy(), askFor("shop"))
	require.Error(t, r.err)
	assert.Equal(t, 3, h.a.calls()+h.b.calls()+h.c.calls(), "throttled: nothing asked")
	l, ok := domain.ModelLimitOf(r.err)
	require.True(t, ok, "%v", r.err)
	assert.Equal(t, domain.CodeLimitRate, l.Code)
	assert.Equal(t, 40*time.Second, l.RetryAfter, "what is left of the wait")
	h.timers.advance(40 * time.Second)
	h.run(context.Background(), policy(), askFor("shop"))
	assert.Equal(t, 4, h.a.calls()+h.b.calls()+h.c.calls(), "asked again once the wait is over")
}
