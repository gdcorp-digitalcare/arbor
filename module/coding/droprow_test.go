package coding_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/module/coding"
)

// dropRow removes the actor's row, as a lost row is made in the tests.
func dropRow(t *testing.T, ctx context.Context, s coding.Store, actor string) {
	t.Helper()
	_, _, err := s.Delete(ctx, actor)
	require.NoError(t, err)
}
