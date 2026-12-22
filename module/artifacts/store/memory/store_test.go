package memory_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/artifacts"
	"github.com/loaapp/arbor/module/artifacts/store/memory"
	"github.com/loaapp/arbor/module/artifacts/storetest"
)

func TestContract(t *testing.T) {
	storetest.Run(t, func(*testing.T) artifacts.Store { return memory.New() })
}

func TestDown(t *testing.T) {
	storetest.RunDown(t, func(*testing.T) (artifacts.Store, func()) {
		s := memory.New()
		return s, func() { s.Unavailable(true) }
	})
}

// The failure modes the store models: down, and one call of an op.
func TestFaults(t *testing.T) {
	ctx := context.Background()
	s := memory.New()
	v := artifacts.Version{ID: artifacts.ID{App: "a", Scope: "app", Kind: "k", Name: "n"}, Ref: "r", CreatedBy: "x", CreatedAt: storetest.T0}
	s.Unavailable(true)
	_, _, err := s.Put(ctx, v, nil)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	s.Unavailable(false)
	s.FailNext(memory.OpPut, 1)
	_, _, err = s.Put(ctx, v, nil)
	assert.True(t, domain.HasCode(err, "unavailable"), "%v", err)
	_, stored, err := s.Put(ctx, v, nil)
	require.NoError(t, err, "only the next call fails")
	assert.True(t, stored)
	s.FailNext(memory.OpCopySession, 1)
	assert.True(t, domain.HasCode(s.CopySession(ctx, "a", "s1", "s2", time.Time{}), "unavailable"))
	assert.NoError(t, s.CopySession(ctx, "a", "s1", "s2", time.Time{}))
}
