package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func summaryOf(c domain.Compaction) domain.Item {
	it := domain.UserText("summary")
	it.Arbor = &domain.ItemMeta{Kind: domain.ItemKindCompaction, Compaction: &c}
	return it
}

func textsOf(items []domain.Item, idx []int) []string {
	out := []string{}
	for _, i := range idx {
		out = append(out, items[i].Text())
	}
	return out
}

// The cover rule (§9): a fold summarizes the oldest items and keeps the
// rest, and its compaction item is journaled after the items it kept. The
// history rebuilds to the summary, then the Kept items journaled right
// before it (an older summary among them is not counted: the new one
// carries it), then everything journaled after it.
func TestRebuildHistoryKeepsWhatTheFoldKept(t *testing.T) {
	items := []domain.Item{
		domain.UserText("q1"), domain.AssistantText("a1"), // covered (epoch 3)
		domain.UserText("q2"), domain.AssistantText("a2"), // kept (epoch 4)
		summaryOf(domain.Compaction{FromEpoch: 3, ThroughEpoch: 3, Items: 2, Kept: 2}), // epoch 5
		domain.UserText("q5"), domain.AssistantText("a5"), // after it (epoch 5)
	}
	epochs := []int64{3, 3, 4, 4, 5, 5, 5}
	idx := domain.RebuildHistory(items, epochs)
	assert.Equal(t, []string{"summary", "q2", "a2", "q5", "a5"}, textsOf(items, idx))

	// the cover may end mid-epoch: Kept counts items, not epochs
	mid := summaryOf(domain.Compaction{FromEpoch: 3, ThroughEpoch: 4, Items: 3, Kept: 1})
	idx = domain.RebuildHistory([]domain.Item{items[0], items[1], items[2], items[3], mid}, []int64{3, 3, 4, 4, 5})
	assert.Equal(t, []int{4, 3}, idx)

	// an older summary (the head of a cached history) is not counted, and is
	// covered by the newer one
	old := summaryOf(domain.Compaction{FromEpoch: 1, ThroughEpoch: 2, Items: 4, Kept: 2})
	again := []domain.Item{old, domain.UserText("k1"), domain.UserText("k2"), domain.UserText("k3"),
		summaryOf(domain.Compaction{FromEpoch: 2, ThroughEpoch: 3, Items: 2, Kept: 2}), domain.UserText("after")}
	idx = domain.RebuildHistory(again, []int64{2, 3, 3, 4, 5, 5})
	assert.Equal(t, []string{"summary", "k2", "k3", "after"}, textsOf(again, idx))
	assert.Equal(t, 4, idx[0], "the newer summary heads it")

	// a history already rebuilt (the summary at its head) rebuilds to itself
	idx = domain.RebuildHistory([]domain.Item{old, domain.UserText("x"), domain.UserText("y")}, []int64{5, 3, 6})
	assert.Equal(t, []int{0, 1, 2}, idx)

	// no summary: everything
	assert.Equal(t, []int{0, 1}, domain.RebuildHistory(items[:2], epochs[:2]))
}

// A compaction item keeps the newest Kept items journaled before it.
func TestCompactionKeepsTheNewestKeptItems(t *testing.T) {
	kept := domain.Compaction{Kept: 2}
	assert.True(t, kept.Keeps(2, 1))
	assert.False(t, kept.Keeps(3, 9))
}

// The pinned summary (§9) does not count toward the window: the estimate's
// Items are the items after it.
func TestEstimateDoesNotCountThePinnedSummary(t *testing.T) {
	items := []domain.Item{summaryOf(domain.Compaction{Kept: 1}), domain.UserText("q"), domain.AssistantText("a")}
	assert.Equal(t, 2, domain.Estimate(items, 0, 0, 0).Items)
	assert.Equal(t, 2, domain.Estimate(items[1:], 0, 0, 0).Items)
}
