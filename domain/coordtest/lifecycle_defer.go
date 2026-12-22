package coordtest

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
)

// A call that keeps failing goes to the back of the line
// (Sessions.DeferLifecycleCall): the owed list puts the calls never
// attempted first, by id, then the attempted ones by their last attempt,
// oldest first, so a limit takes a newer call before a failing older one.
// A deferral of an id owed no more is a no-op; a cancelled one is
// unavailable and changes nothing.
func testDeferLifecycleCallGoesToTheBack(t *testing.T, s SessionsStore) {
	ctx := context.Background()
	usingForest(t, s, s1ID)
	usingForest(t, s, s2ID)
	closeSession(t, s, s1ID, T0().Add(time.Minute))
	closeSession(t, s, s2ID, T0().Add(time.Minute))
	all := owedCalls(t, s, "")
	require.Len(t, all, 4)
	for _, c := range all {
		assert.Nil(t, c.AttemptedAt, "never attempted")
	}
	ids := func(cs []domain.LifecycleCall) []int64 { return idsOf(cs) }
	r1, r2, r3, r4 := all[0].ID, all[1].ID, all[2].ID, all[3].ID
	of := map[int64]string{} // each call's session, which places its row
	for _, c := range all {
		of[c.ID] = c.Session
	}

	t1, t2, t3 := T0().Add(time.Hour), T0().Add(2*time.Hour), T0().Add(3*time.Hour)
	require.NoError(t, s.DeferLifecycleCall(ctx, of[r1], r1, t1))
	assert.Equal(t, []int64{r2, r3, r4, r1}, ids(owedCalls(t, s, "")), "the failed call goes behind every one never attempted")
	got := owedCalls(t, s, "")
	require.NotNil(t, got[3].AttemptedAt)
	assert.True(t, got[3].AttemptedAt.Equal(t1), "its attempt is on the row: %v", got[3].AttemptedAt)

	require.NoError(t, s.DeferLifecycleCall(ctx, of[r2], r2, t2))
	assert.Equal(t, []int64{r3, r4, r1, r2}, ids(owedCalls(t, s, "")), "then by the last attempt, oldest first")
	two, err := s.OwedLifecycleCalls(ctx, "", 2)
	require.NoError(t, err)
	assert.Equal(t, []int64{r3, r4}, ids(two), "a limit takes the calls not yet failing")
	assert.Equal(t, []int64{r1, r2}, ids(owedCalls(t, s, s1ID)), "one session's, in the same order")

	require.NoError(t, s.DeferLifecycleCall(ctx, of[r1], r1, t3))
	assert.Equal(t, []int64{r3, r4, r2, r1}, ids(owedCalls(t, s, "")), "failing again, behind the one that failed since")

	before := owedCalls(t, s, "")
	require.NoError(t, s.DeferLifecycleCall(ctx, of[r4], r4+1000, t3), "an id never owed: a no-op")
	require.NoError(t, s.AckLifecycleCall(ctx, of[r2], r2))
	require.NoError(t, s.DeferLifecycleCall(ctx, of[r2], r2, t3), "an id acknowledged: a no-op")
	other := s1ID
	if of[r3] == s1ID {
		other = s2ID
	}
	require.NoError(t, s.DeferLifecycleCall(ctx, other, r3, t3), "an id of another session: a no-op")
	assert.Equal(t, []int64{r3, r4, r1}, ids(owedCalls(t, s, "")))

	dead, cancel := context.WithCancel(ctx)
	cancel()
	assert.True(t, domain.HasCode(s.DeferLifecycleCall(dead, of[r3], r3, t3), domain.CodeUnavailable))
	assert.Equal(t, []domain.LifecycleCall{before[0], before[1], before[3]}, owedCalls(t, s, ""), "a cancelled deferral changes nothing")
}
