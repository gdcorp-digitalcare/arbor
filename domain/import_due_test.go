package domain_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// An archive's message row keeps its due time (LedgerEntry.DeliverAt), so
// an import's copy of a timer is due when the origin's was; a row with
// none is due at its arrival.
func TestForkSourceOf_KeepsAMessagesDueTime(t *testing.T) {
	at := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	due := at.Add(time.Hour)
	src := domain.ForkSourceOf(domain.Archive{Head: 2, Entries: []domain.LedgerEntry{
		{Pos: 1, Entry: "message", Kind: "wake", ToAgent: "a", Seq: 1, At: at, DeliverAt: &due},
		{Pos: 2, Entry: "message", Kind: "user_msg", ToAgent: "a", Seq: 2, At: at, ForkPoint: true},
	}})
	require.Len(t, src.Messages, 2)
	assert.Equal(t, due, src.Messages[0].DeliverAt, "the timer is due when the origin's was")
	assert.Equal(t, at, src.Messages[1].DeliverAt, "a message with none is due at its arrival")
}
