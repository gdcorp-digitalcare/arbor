package runtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The batch predicate's edges (docs/2026-11-15-report-mutation-triage-kernel-a.md,
// runtime/policy.go): what a batch with neither a count nor an age holds, a
// count of one, an age alone, an age of one nanosecond, the oldest of a
// batch whose messages are not in the order they were due, and a deadline
// with nothing to hold.

func TestABatchWithNeitherCountNorAgeHoldsNothing(t *testing.T) {
	p := DefaultPolicy{}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	one := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}}
	empty := domain.WakeConfig{Batch: &domain.WakeBatch{}}
	assert.True(t, p.ShouldClaim(domain.Agent{}, empty, one, nil, t0), "a batch that sets nothing is no batch: the message claims at once")
	assert.True(t, BatchDeadline(empty, one).IsZero(), "and holds for no deadline")
}

func TestABatchOfAnAgeAloneHoldsUntilTheOldestHasWaited(t *testing.T) {
	p := DefaultPolicy{}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	one := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}}
	ageOnly := domain.WakeConfig{Batch: &domain.WakeBatch{Within: domain.Duration(10 * time.Second)}}
	assert.False(t, p.ShouldClaim(domain.Agent{}, ageOnly, one, nil, t0), "no count: a fresh message is not enough")
	assert.True(t, p.ShouldClaim(domain.Agent{}, ageOnly, one, nil, t0.Add(10*time.Second)), "the age releases it")
	// even a very long list of fresh messages, with no count, waits for the age
	many := []domain.Message{one[0], one[0], one[0], one[0]}
	assert.False(t, p.ShouldClaim(domain.Agent{}, ageOnly, many, nil, t0), "no count: many fresh messages wait too")
}

func TestABatchOfOneMessageClaimsOnTheCountNotTheAge(t *testing.T) {
	p := DefaultPolicy{}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	one := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}}
	cfg := domain.WakeConfig{Batch: &domain.WakeBatch{Count: 1, Within: domain.Duration(time.Hour)}}
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, one, nil, t0), "a count of one is met by one message, whatever the age")
}

func TestABatchOfOneNanosecondIsAnAgeLikeAnyOther(t *testing.T) {
	p := DefaultPolicy{}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	one := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}}
	cfg := domain.WakeConfig{Batch: &domain.WakeBatch{Within: 1}}
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, one, nil, t0), "the age has not run")
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, one, nil, t0.Add(time.Nanosecond)), "the age has run")
	assert.Equal(t, t0.Add(time.Nanosecond), BatchDeadline(cfg, one))
}

func TestABatchAgesFromTheOldestMessageWhateverItsPlaceInTheList(t *testing.T) {
	p := DefaultPolicy{}
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	// the inbox lists messages by seq, and a message's due time need not follow it
	due := []domain.Message{
		{Kind: domain.KindWiretap, DeliverAt: t0.Add(5 * time.Second)},
		{Kind: domain.KindWiretap, DeliverAt: t0},
		{Kind: domain.KindWiretap, DeliverAt: t0.Add(8 * time.Second)},
	}
	cfg := domain.WakeConfig{Batch: &domain.WakeBatch{Within: domain.Duration(10 * time.Second)}}
	assert.False(t, p.ShouldClaim(domain.Agent{}, cfg, due, nil, t0.Add(9*time.Second)))
	assert.True(t, p.ShouldClaim(domain.Agent{}, cfg, due, nil, t0.Add(10*time.Second)), "the oldest is the second message")
	assert.Equal(t, t0.Add(10*time.Second), BatchDeadline(cfg, due))
}

func TestABatchDeadlineHoldsForNothingThereIsNoAgeFor(t *testing.T) {
	t0 := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	one := []domain.Message{{Kind: domain.KindWiretap, DeliverAt: t0}}
	assert.True(t, BatchDeadline(domain.WakeConfig{}, one).IsZero(), "no batch")
	assert.True(t, BatchDeadline(domain.WakeConfig{Batch: &domain.WakeBatch{Within: domain.Duration(time.Second)}}, nil).IsZero(), "nothing due")
}
