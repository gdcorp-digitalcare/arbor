package usecase

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/loaapp/arbor/domain"
)

func hashOf(s string) uint64 {
	sum := sha256.Sum256([]byte(s))
	return binary.BigEndian.Uint64(sum[:8])
}

// worstMeter is a meter with every counter the kernel keeps, at large values,
// and four server tools' counters.
func worstMeter(seed int) domain.Meter {
	m := domain.Meter{}
	for _, k := range []string{domain.CounterSteps, domain.CounterCostMicros, domain.CounterModelMicros, domain.CounterToolMicros,
		domain.CounterModelCalls, domain.CounterToolCalls, domain.CounterUnpricedCalls, domain.CounterTokensIn, domain.CounterTokensOut,
		domain.CounterTokensCacheRead, domain.CounterTokensCacheWrite, domain.CounterHTTPCalls, domain.CounterHTTPBytesOut,
		domain.CounterHTTPBytesIn, domain.CounterNodeCalls} {
		m[k] = 1_000_000_000 + int64(hashOf(fmt.Sprint(seed, k))%9_000_000_000)
	}
	for _, name := range []string{"web_search", "code_execution", "web_fetch", "computer_use"} {
		m[domain.CounterServerToolPrefix+name] = 1_000_000_000 + int64(hashOf(fmt.Sprint(seed, name))%9_000_000_000)
	}
	return m
}

// worstCursor is the biggest realistic cursor of a session in the middle of
// its ledger with n actors in the round: uuid-length ids, full meters.
func worstCursor(n int) checkCursor {
	acc := domain.CheckAcc{LastPos: 9_876_543_210, LastStep: 9_876_543_210, Steps: 9_876_543_210, Round: 99, Total: worstMeter(-1), Actors: map[string]domain.CheckActorAcc{}}
	for i := range n {
		h := fmt.Sprintf("%x", sha256.Sum256([]byte{byte(i)}))
		id := h[:8] + "-" + h[8:12] + "-7" + h[12:15] + "-8" + h[15:18] + "-" + h[18:30] // a uuid's shape and entropy
		acc.Actors[id] = domain.CheckActorAcc{Final: 999_999, LastStep: 1_000_000_000 + int64(hashOf(id)%9_000_000_000), Meter: worstMeter(i)}
	}
	id := "care.0190a1b2-c3d4-7e5f-8a9b-0123456789ab"
	at := time.Date(2026, 12, 16, 12, 34, 56, 123456789, time.UTC)
	return checkCursor{V: checkCursorVersion, After: &domain.SessionCursor{CreatedAt: at, ID: id},
		Session: &checkSession{ID: id, At: at, App: "customer-support-app", Partition: "0190a1b2-c3d4-7e5f-8a9b-0123456789ab", Seen: true, Head: 9_876_543_210, Pos: 9_876_543_210, Acc: acc}}
}

// The cursor travels in a query string, so its worst realistic size, at the
// default cap, is under MaxCheckCursorBytes.
func TestTheWorstRealisticCursorIsUnderTheBoundAtTheDefaultCap(t *testing.T) {
	for _, n := range []int{1, 2, 4, 8, 11, 12, 13, 14, 15, 16, 32} {
		t.Logf("%2d actors: %d bytes", n, len(worstCursor(n).encode()))
	}
	got := len(worstCursor(DefaultCheckActorCap).encode())
	assert.LessOrEqual(t, got, CheckCursorTargetBytes, "%d actors encode to %d bytes: past %d%% of the bound", DefaultCheckActorCap, got, CheckCursorMarginPercent)
	over := len(worstCursor(DefaultCheckActorCap + 1).encode())
	assert.Greater(t, over, CheckCursorTargetBytes, "the cap is the largest that keeps the margin: %d actors encode to %d bytes", DefaultCheckActorCap+1, over)
	assert.Less(t, CheckCursorTargetBytes, MaxCheckCursorBytes)
}
