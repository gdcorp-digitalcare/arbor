package memory_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/quality"
	"github.com/loaapp/arbor/module/quality/store/memory"
	"github.com/loaapp/arbor/module/quality/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) quality.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (quality.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

// The failure modes the store models: down, and one call of an op.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	s.Unavailable(true)
	err := s.CreateCase(ctx, storetest.SampleCase("shop", "c1", storetest.T0))
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.ListRuns(ctx, "shop", quality.RunFilter{})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	s.Unavailable(false)
	require.NoError(t, s.CreateCase(ctx, storetest.SampleCase("shop", "c1", storetest.T0)))

	s.FailNext(memory.OpGetCase, 1)
	_, err = s.GetCase(ctx, "shop", "c1")
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.GetCase(ctx, "shop", "c1")
	require.NoError(t, err, "only the next call fails")

	require.NoError(t, s.CreateRun(ctx, storetest.SampleRun("shop", "r1", storetest.T0)))
	s.FailNext(memory.OpUpdateRun, 1)
	_, err = s.UpdateRun(ctx, "shop", "r1", quality.RunUpdate{Status: quality.RunRunning})
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	r, err := s.GetRun(ctx, "shop", "r1")
	require.NoError(t, err)
	assert.Equal(t, quality.RunPlanned, r.Status, "a failed update changes nothing")
}
