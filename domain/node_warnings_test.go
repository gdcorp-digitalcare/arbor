package domain_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

// The node's warnings merged with the live ones (MergeWarnings): the
// fixed ones first, then the live ones; a live warning replaces a fixed one
// of its code in place; at most MaxLiveWarnings live ones are taken; a
// live warning keeps its own Since, and a zero one is stamped with since,
// as the fixed ones are.
func TestMergeWarnings(t *testing.T) {
	start := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	failed := start.Add(5 * time.Minute)
	dev := domain.NodeWarning{Code: domain.WarningDevSecret, Reason: "dev"}
	box := domain.NodeWarning{Code: domain.WarningCodingSandboxNone, Reason: "box"}

	assert.Equal(t, []domain.NodeWarning{{Code: domain.WarningDevSecret, Reason: "dev", Since: start}},
		domain.MergeWarnings([]domain.NodeWarning{dev}, nil, start), "nil live: the fixed list, stamped")
	assert.Nil(t, domain.MergeWarnings(nil, nil, start), "none of either: none")

	issuer := domain.NodeWarning{Code: domain.WarningIdentityIssuer, Reason: "down", Since: failed}
	assert.Equal(t, []domain.NodeWarning{
		{Code: domain.WarningDevSecret, Reason: "dev", Since: start},
		{Code: domain.WarningCodingSandboxNone, Reason: "box", Since: start},
		issuer,
	}, domain.MergeWarnings([]domain.NodeWarning{dev, box}, []domain.NodeWarning{issuer}, start), "fixed then live, the live one's own since")

	live := domain.NodeWarning{Code: domain.WarningDevSecret, Reason: "live dev"}
	assert.Equal(t, []domain.NodeWarning{
		{Code: domain.WarningDevSecret, Reason: "live dev", Since: start},
		{Code: domain.WarningCodingSandboxNone, Reason: "box", Since: start},
	}, domain.MergeWarnings([]domain.NodeWarning{dev, box}, []domain.NodeWarning{live}, start), "the live one wins in place; a zero since stamped")

	var many []domain.NodeWarning
	for i := range domain.MaxLiveWarnings + 3 {
		many = append(many, domain.NodeWarning{Code: fmt.Sprintf("live_%d", i), Since: failed})
	}
	got := domain.MergeWarnings([]domain.NodeWarning{dev}, many, start)
	assert.Len(t, got, 1+domain.MaxLiveWarnings, "past the bound the rest are dropped")
	assert.Equal(t, "live_0", got[1].Code)
	assert.Equal(t, fmt.Sprintf("live_%d", domain.MaxLiveWarnings-1), got[len(got)-1].Code)

	fixed := []domain.NodeWarning{dev}
	domain.MergeWarnings(fixed, []domain.NodeWarning{live}, start)
	assert.Equal(t, []domain.NodeWarning{dev}, fixed, "the fixed list is not written")
}
