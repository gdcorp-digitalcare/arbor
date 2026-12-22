//go:build integration

package streams_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain/coordtest"
	"github.com/loaapp/arbor/store/postgres"
)

// A stream's prev held to its definition on all six generated seeds and the
// whole matrix of reads (the contract suite runs two seeds and a trimmed
// matrix).
func TestAStreamsPrevIsTheDefinitionsOnEverySeed(t *testing.T) {
	s, err := postgres.NewCoordinationStore(context.Background(), newPool(t))
	require.NoError(t, err)
	coordtest.StreamPrevOnSeeds(t, s, []int{1, 2, 3, 4, 5, 6}, true)
}
