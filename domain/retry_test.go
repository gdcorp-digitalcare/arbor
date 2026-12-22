package domain_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

func TestRetryWakesDefaultsLikeMaxRetries(t *testing.T) {
	assert.Equal(t, 5, domain.DefaultLifetime().RetryWakes)

	none, err := domain.LifetimeOf(domain.Agent{})
	require.NoError(t, err)
	assert.Equal(t, 5, none.RetryWakes, "no lifetime module: the default")

	omitted, err := domain.LifetimeOf(domain.Agent{Modules: map[string]json.RawMessage{
		domain.ModuleLifetime: json.RawMessage(`{"max":"1h","onCrash":"park"}`),
	}})
	require.NoError(t, err)
	assert.Equal(t, 5, omitted.RetryWakes, "module without the field: the default")

	explicit, err := domain.LifetimeOf(domain.Agent{Modules: map[string]json.RawMessage{
		domain.ModuleLifetime: json.RawMessage(`{"max":"1h","retry_wakes":2}`),
	}})
	require.NoError(t, err)
	assert.Equal(t, 2, explicit.RetryWakes)
}

// A retry is a wake, not a state record: the next attempt is one more than
// the retry wake the turn consumes, the pending one is read off the inbox,
// and it holds the agent until it is due.
func TestRetryIsAWake(t *testing.T) {
	t0 := time.Date(2026, 9, 13, 12, 0, 0, 0, time.UTC)
	wake := func(attempt int, due time.Time) domain.Message {
		p, _ := json.Marshal(domain.RetryPayload{Kind: domain.WakeRetry, Attempt: attempt, Reason: "crash", Backoff: domain.Duration(domain.RetryBackoff(attempt)), Error: "503"})
		return domain.Message{Kind: domain.KindWake, Payload: p, DeliverAt: due}
	}
	user := domain.Message{Kind: domain.KindUserMsg, DeliverAt: t0}

	assert.Equal(t, 1, domain.NextRetryAttempt([]domain.Message{user}), "no retry wake consumed: the first attempt")
	assert.Equal(t, 1, domain.NextRetryAttempt(nil))
	assert.Equal(t, 3, domain.NextRetryAttempt([]domain.Message{user, wake(2, t0)}), "one more than the wake that brought this turn")

	p, ok := domain.IsRetryWake(wake(2, t0))
	require.True(t, ok)
	assert.Equal(t, domain.Duration(2*time.Minute), p.Backoff)
	assert.Equal(t, "503", p.Error)

	_, ok = domain.PendingRetryOf([]domain.Message{user})
	assert.False(t, ok, "no retry wake: nothing pending")
	pr, ok := domain.PendingRetryOf([]domain.Message{user, wake(2, t0.Add(2*time.Minute))})
	require.True(t, ok)
	assert.Equal(t, domain.PendingRetry{Attempt: 2, Reason: "crash", Error: "503", DueAt: t0.Add(2 * time.Minute)}, pr)
	done := wake(1, t0)
	done.ProcessedAt = &t0
	_, ok = domain.PendingRetryOf([]domain.Message{done})
	assert.False(t, ok, "a consumed wake is not pending")

	inbox := []domain.Message{user, wake(1, t0.Add(time.Minute))}
	assert.True(t, domain.RetryHolds(inbox, t0), "held: the backoff has not passed")
	assert.True(t, domain.RetryHolds(inbox, t0.Add(59*time.Second)))
	assert.False(t, domain.RetryHolds(inbox, t0.Add(time.Minute)), "the wake is due: it claims, with the batch")
	assert.False(t, domain.RetryHolds(append(inbox, domain.Message{Kind: domain.KindTerminate, DeliverAt: t0}), t0), "a terminate is never held")
	assert.False(t, domain.RetryHolds(append(inbox, domain.Message{Kind: domain.KindBoot, DeliverAt: t0}), t0), "nor a boot")
	assert.False(t, domain.RetryHolds([]domain.Message{user}, t0), "no retry pending: nothing held")
}

func TestRetryBackoffDoublesToACap(t *testing.T) {
	assert.Equal(t, time.Minute, domain.RetryBackoff(1))
	assert.Equal(t, 2*time.Minute, domain.RetryBackoff(2))
	assert.Equal(t, 4*time.Minute, domain.RetryBackoff(3))
	assert.Equal(t, 16*time.Minute, domain.RetryBackoff(5))
	assert.Equal(t, 30*time.Minute, domain.RetryBackoff(6), "capped")
	assert.Equal(t, 30*time.Minute, domain.RetryBackoff(40), "capped, no overflow")
	assert.Equal(t, time.Minute, domain.RetryBackoff(0), "a zero attempt is the first")
}

func TestIsRetryWake(t *testing.T) {
	p, ok := domain.IsRetryWake(domain.Message{Kind: domain.KindWake, Payload: json.RawMessage(`{"kind":"retry","attempt":3,"reason":"provider_error"}`)})
	require.True(t, ok)
	assert.Equal(t, 3, p.Attempt)
	assert.Equal(t, "provider_error", p.Reason)
	_, ok = domain.IsRetryWake(domain.Message{Kind: domain.KindWake, Payload: json.RawMessage(`{"kind":"checkup","child":"c"}`)})
	assert.False(t, ok)
	_, ok = domain.IsRetryWake(domain.Message{Kind: domain.KindUserMsg, Payload: json.RawMessage(`{"kind":"retry"}`)})
	assert.False(t, ok, "only a wake")
}
