package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func answered(text string, u domain.Usage) domain.Item {
	it := domain.AssistantText(text)
	it.Arbor = &domain.ItemMeta{Usage: &u}
	return it
}

// The estimate is anchored on the newest response that reported usage: its
// prompt tokens (uncached, cache reads and writes) plus what came after, at
// the observed ratio; with no anchor, everything at the ratio (chars/4 when
// none was observed). A summary's usage measures the span it read, so it is
// never the anchor.
func TestEstimateIsAnchoredOnTheLastReportedUsage(t *testing.T) {
	items := []domain.Item{
		domain.UserText("12345678"), // 8
		answered("abcd", domain.Usage{Input: 100, CacheRead: 900, CacheWrite: 0}),
		domain.UserText("0123456789012345678901234567890123456789"), // 40
	}
	est := domain.Estimate(items, 20, 6, 0.5)
	assert.Equal(t, 1, est.Anchor)
	assert.EqualValues(t, 1000, est.LastInputTokens)
	assert.Equal(t, 52, est.Chars)
	assert.EqualValues(t, 1000+25, est.EstTokens, "the anchor's prompt, then (4 + 40) chars and the 6 incoming at 0.5")

	none := domain.Estimate(items[:1], 20, 0, 0)
	assert.Equal(t, -1, none.Anchor)
	assert.EqualValues(t, 7, none.EstTokens, "(8 + 20) chars at the default 1/4")

	summary := domain.UserText("earlier")
	summary.Arbor = &domain.ItemMeta{Kind: domain.ItemKindCompaction, Usage: &domain.Usage{Input: 5000}}
	assert.Equal(t, -1, domain.Estimate([]domain.Item{summary}, 0, 0, 0).Anchor)
}

func TestItemCharsCountsWhatTheModelReads(t *testing.T) {
	assert.Equal(t, 2, domain.ItemChars(domain.UserText("hi")))
	assert.Equal(t, len("echo")+len(`{"a":1}`), domain.ItemChars(domain.FunctionCall("c", "echo", `{"a":1}`)))
	assert.Equal(t, 3, domain.ItemChars(domain.FunctionResult("c", "echo", "out")))
}

func TestUserTurnsArePlainUserMessagesAndBoots(t *testing.T) {
	plain := domain.UserText("q")
	assert.True(t, domain.IsUserTurn(plain))
	for kind, want := range map[string]bool{"user_msg": true, "boot": true, "child_report": false, "wake": false, "compaction": false, "peer_msg": false} {
		it := domain.UserText("x")
		it.Arbor = &domain.ItemMeta{Kind: kind}
		assert.Equal(t, want, domain.IsUserTurn(it), kind)
	}
	assert.False(t, domain.IsUserTurn(domain.AssistantText("a")))
}

func TestPositionKey(t *testing.T) {
	base, pos, ok := domain.PositionKey("span:e4-e5#12")
	assert.True(t, ok)
	assert.Equal(t, "span:e4-e5", base)
	assert.Equal(t, 12, pos)
	for _, k := range []string{"span:e4-e5", "span:e4-e5#", "#3", "span:e4#x", "fact:a#-1"} {
		_, _, ok := domain.PositionKey(k)
		assert.False(t, ok, k)
	}
}
