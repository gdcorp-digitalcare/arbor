package domain_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An activation at the first epoch (or a nil reader) has no turn before it
// to resume, whatever the ledger holds: the read does not look. (A step
// at epoch 0 is a row the stores would accept from an actor no node has
// claimed; the resume of the first claim never takes it up.)
func TestAnActivationAtTheFirstEpochResumesNoTurn(t *testing.T) {
	rec := func(idx, epoch int64, step int) domain.ActorEntry {
		return domain.ActorEntry{Index: idx, Kind: domain.ActorRecorded, Epoch: epoch, Step: step,
			Recorded: &domain.TurnStep{Epoch: epoch, Step: step, Entries: json.RawMessage(`[]`)}}
	}
	ledger := entries{rec(1, 0, 1)}
	for _, epoch := range []int64{1, 0, -1} {
		steps, err := domain.UnfinishedTurn(context.Background(), ledger, "a", epoch)
		require.NoError(t, err)
		assert.Nil(t, steps, "epoch %d", epoch)
	}
	steps, err := domain.UnfinishedTurn(context.Background(), ledger, "a", 2)
	require.NoError(t, err)
	assert.Len(t, steps, 1, "the next epoch resumes the turn the first left")
	steps, err = domain.UnfinishedTurn(context.Background(), nil, "a", 5)
	require.NoError(t, err)
	assert.Nil(t, steps)
}
