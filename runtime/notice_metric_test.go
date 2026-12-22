package runtime

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The work notices a node takes off its watch are counted, by what became of
// them (arbor.runtime.notices, notice.outcome: domain.Notice*), whether or not
// the node writes events: the count is exact where the events' window is
// bounded.

var noticeOutcomes = []string{domain.NoticeResident, domain.NoticeLingerStarted, domain.NoticeLingerJoined, domain.NoticeDeferredFull}

// noticesCounted is the notices counted so far, by outcome.
func noticesCounted(t *testing.T, h *harness, tel *telemetry.Telemetry) map[string]float64 {
	t.Helper()
	got := map[string]float64{}
	for _, o := range noticeOutcomes {
		got[o] = sum(t, tel, h.clock.Now(), telemetry.MetricRuntimeNotices, map[string]string{"notice.outcome": o, "node.id": nodeA})
	}
	return got
}

// wantNotices asserts the counts: every outcome zero but those given.
func wantNotices(t *testing.T, h *harness, tel *telemetry.Telemetry, want map[string]float64) {
	t.Helper()
	exp := map[string]float64{}
	for _, o := range noticeOutcomes {
		exp[o] = want[o]
	}
	assert.Equal(t, exp, noticesCounted(t, h, tel))
}

func noticeMetricsHarness(t *testing.T, mod func(*Config)) (*harness, *telemetry.Telemetry, chan heard) {
	t.Helper()
	h, tel := metricsHarness(t, mod)
	notices := make(chan heard, 64)
	h.node.hooks.notice = func(agentID, outcome, state string) { notices <- heard{agentID, outcome, state} }
	return h, tel, notices
}

func TestANoticeThatStartsALingerIsCounted(t *testing.T) {
	h, tel, notices := noticeMetricsHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	h.bootDirect(f)
	h.start()
	h.joined(f, "p1", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerStarted, recv(t, notices, "the notice").outcome)
	wantNotices(t, h, tel, map[string]float64{domain.NoticeLingerStarted: 1})
}

func TestANoticeForAnActorAlreadyLingeringIsCounted(t *testing.T) {
	h, tel, notices := noticeMetricsHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	h.bootDirect(f)
	h.start()
	h.joined(f, "p1", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerStarted, recv(t, notices, "the first notice").outcome)
	h.joined(f, "p2", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerJoined, recv(t, notices, "the second notice").outcome)
	wantNotices(t, h, tel, map[string]float64{domain.NoticeLingerStarted: 1, domain.NoticeLingerJoined: 1})
}

func TestANoticeOnAFullNodeIsCounted(t *testing.T) {
	h, tel, notices := noticeMetricsHarness(t, func(c *Config) { c.MaxResidents = 1 })
	lingerer := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	other := h.createForest(nil)
	h.bootDirect(lingerer)
	h.bootDirect(other)
	h.start()
	h.joined(lingerer, "p1", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerStarted, recv(t, notices, "the lingerer's notice").outcome)
	h.joined(other, "p2", h.clock.Now())
	assert.Equal(t, domain.NoticeDeferredFull, recv(t, notices, "the other's notice").outcome)
	wantNotices(t, h, tel, map[string]float64{domain.NoticeLingerStarted: 1, domain.NoticeDeferredFull: 1})
}

func TestANoticeForAResidentIsCounted(t *testing.T) {
	h, tel, notices := noticeMetricsHarness(t, nil)
	f := h.createForest(nil)
	h.bootDirect(f)
	h.beh.set(func(b *fakeBehavior) { b.gated = true })
	h.start()
	h.post(f, "one", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerStarted, recv(t, notices, "the first notice").outcome)
	recv(t, h.beh.started, "Receive")
	call := recv(t, h.beh.steps, "step 1, held")
	h.post(f, "two", h.clock.Now())
	assert.Equal(t, domain.NoticeResident, recv(t, notices, "the notice during the turn").outcome)
	wantNotices(t, h, tel, map[string]float64{domain.NoticeLingerStarted: 1, domain.NoticeResident: 1})
	h.beh.set(func(b *fakeBehavior) { b.gated = false })
	close(call.Release)
	recv(t, h.turnEnds, "turn end")
}

// The count does not depend on the node writing events.
func TestNoticesAreCountedWithNoActivity(t *testing.T) {
	h, tel, notices := noticeMetricsHarness(t, nil)
	h.node.d.Activity = nil
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	h.bootDirect(f)
	h.start()
	h.joined(f, "p1", h.clock.Now())
	assert.Equal(t, domain.NoticeLingerStarted, recv(t, notices, "the notice").outcome)
	wantNotices(t, h, tel, map[string]float64{domain.NoticeLingerStarted: 1})
}

// N notices are N, summed over the outcomes.
func TestNNoticesSumToN(t *testing.T) {
	h, tel, notices := noticeMetricsHarness(t, nil)
	f := h.createForest(map[string]json.RawMessage{domain.ModuleWake: raw(hourWake)})
	h.bootDirect(f)
	h.start()
	const n = 5
	for i := 0; i < n; i++ {
		h.joined(f, "p"+string(rune('a'+i)), h.clock.Now())
		recv(t, notices, "a notice")
	}
	got := noticesCounted(t, h, tel)
	total := 0.0
	for _, v := range got {
		total += v
	}
	assert.Equal(t, float64(n), total)
	assert.Equal(t, map[string]float64{domain.NoticeLingerStarted: 1, domain.NoticeLingerJoined: n - 1}, map[string]float64{
		domain.NoticeLingerStarted: got[domain.NoticeLingerStarted], domain.NoticeLingerJoined: got[domain.NoticeLingerJoined]})
}
