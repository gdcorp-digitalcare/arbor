package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// Extraction (model.md §9 "Extraction", §14): Arbor validates the shape a
// long-term extraction hands off, and records the event; it runs no
// extraction itself.

func TestValidateFactsAcceptsAWellFormedFact(t *testing.T) {
	err := domain.ValidateFacts([]domain.Fact{
		{Subject: "customer:c-1", Predicate: "plan_tier", Object: "gold", Source: "agent:a1"},
	})
	assert.NoError(t, err)
}

func TestValidateFactsRequiresAtLeastOneFact(t *testing.T) {
	err := domain.ValidateFacts(nil)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Contains(t, err.Error(), "at least one fact")
}

func TestValidateFactsBoundsTheCount(t *testing.T) {
	facts := make([]domain.Fact, domain.MaxFactsPerExtract+1)
	for i := range facts {
		facts[i] = domain.Fact{Subject: "s", Predicate: "p"}
	}
	err := domain.ValidateFacts(facts)
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Contains(t, err.Error(), "at most 100")
}

func TestValidateFactsRequiresSubjectAndPredicate(t *testing.T) {
	err := domain.ValidateFacts([]domain.Fact{{Predicate: "plan_tier", Object: "gold"}})
	assert.Contains(t, err.Error(), "subject is required")

	err = domain.ValidateFacts([]domain.Fact{{Subject: "customer:c-1", Object: "gold"}})
	assert.Contains(t, err.Error(), "predicate is required")
}

func TestValidateFactsBoundsEachFieldsLength(t *testing.T) {
	long := make([]byte, domain.MaxFactFieldChars+1)
	for i := range long {
		long[i] = 'x'
	}
	err := domain.ValidateFacts([]domain.Fact{{Subject: "s", Predicate: "p", Object: string(long)}})
	assert.True(t, domain.HasCode(err, "req.invalid"))
	assert.Contains(t, err.Error(), "object")
	assert.Contains(t, err.Error(), "at most 400")
}
