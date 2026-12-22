package domain_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func TestTraceContextFrom_DefaultsToEmpty(t *testing.T) {
	assert.Equal(t, "", domain.TraceContextFrom(context.Background()))
}

func TestTraceContextFrom_RoundTripsThroughContext(t *testing.T) {
	ctx := domain.WithTraceContext(context.Background(), "00-abc-def-01")
	assert.Equal(t, "00-abc-def-01", domain.TraceContextFrom(ctx))
}
