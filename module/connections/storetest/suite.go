// Package storetest is the connections module's Store contract: one suite,
// run against the in-memory store and the SQLite and Postgres ones. A
// behavior difference between them is a bug in the contract.
package storetest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/module/connections"
)

// T0 is the scenarios' clock.
func T0() time.Time { return time.Date(2026, 11, 10, 9, 0, 0, 0, time.UTC) }

// Run runs every scenario on a fresh store from open.
func Run(t *testing.T, open func(t *testing.T) connections.Store) {
	for name, fn := range map[string]func(*testing.T, connections.Store){
		"StateRoundTrip":              testStateRoundTrip,
		"StateTakenOnce":              testStateTakenOnce,
		"StateExpires":                testStateExpires,
		"StateIDTaken":                testStateIDTaken,
		"StateSweep":                  testStateSweep,
		"StatusRoundTrip":             testStatusRoundTrip,
		"StatusByHolder":              testStatusByHolder,
		"StatusDelete":                testStatusDelete,
		"RefreshLease":                testRefreshLease,
		"RefreshConcurrent":           testRefreshConcurrent,
		"Cancelled":                   testCancelled,
		"WaitsTaken":                  testWaitsTaken,
		"WaitsReplace":                testWaitsReplace,
		"WaitsExpire":                 testWaitsExpire,
		"DeleteHolderTakesEverything": testDeleteHolderTakesEverything,
		"DeleteSession":               testDeleteSession,
		"SessionSweep":                testSessionSweep,

		"InstantsReadBackToTheMicrosecond": testInstantsReadBackToTheMicrosecond,
		"BoundsAreCutLikeStoredTimes":      testBoundsAreCutLikeStoredTimes,
	} {
		t.Run(name, func(t *testing.T) { fn(t, open(t)) })
	}
}

var (
	alice = connections.ParticipantHolder("support", "okta|alice")
	bob   = connections.ParticipantHolder("support", "okta|bob")
	app   = connections.AppHolder("support")
	acme  = connections.PartitionHolder("support", "acme")
)

func state(id string) connections.State {
	return connections.State{ID: id, Holder: alice, Name: "jira", Provider: "atlassian", Session: "s1", Scopes: []string{"read:jira-work", "offline_access"},
		Verifier:    domain.Envelope{KeyID: "app/support#v1", Version: 1, Data: []byte{1, 2, 3}},
		RedirectURI: "https://node.example/v1/connections/callback", ReturnTo: "https://app.example/done",
		CreatedAt: T0(), ExpiresAt: T0().Add(10 * time.Minute)}
}

func status(h connections.Holder, name string) connections.Status {
	return connections.Status{Holder: h, Name: name, Provider: "atlassian", Scopes: []string{"read:jira-work"}, ObtainedAt: T0(), ExpiresAt: T0().Add(time.Hour),
		Refreshable: true, UpdatedAt: T0()}
}

func norm(s connections.State) connections.State {
	s.CreatedAt, s.ExpiresAt = s.CreatedAt.UTC(), s.ExpiresAt.UTC()
	return s
}

func normStatus(s connections.Status) connections.Status {
	s.ObtainedAt, s.ExpiresAt, s.LeaseUntil, s.UpdatedAt = s.ObtainedAt.UTC(), s.ExpiresAt.UTC(), s.LeaseUntil.UTC(), s.UpdatedAt.UTC()
	return s
}

func testStateRoundTrip(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutState(ctx, state("st1")))
	got, err := s.TakeState(ctx, "st1", T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, state("st1"), norm(got), "every field")

	bare := connections.State{ID: "st2", Holder: app, Name: "github", CreatedAt: T0(), ExpiresAt: T0().Add(time.Minute)}
	require.NoError(t, s.PutState(ctx, bare))
	got, err = s.TakeState(ctx, "st2", T0())
	require.NoError(t, err)
	assert.Empty(t, got.Scopes)
	assert.Empty(t, got.Verifier.Data, "no PKCE: no verifier")
	assert.Equal(t, app, got.Holder)
}

func testStateTakenOnce(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutState(ctx, state("st1")))
	_, err := s.TakeState(ctx, "st1", T0())
	require.NoError(t, err)
	_, err = s.TakeState(ctx, "st1", T0())
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "a state is taken once: %v", err)
	_, err = s.TakeState(ctx, "never", T0())
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "%v", err)
}

func testStateExpires(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutState(ctx, state("st1")))
	_, err := s.TakeState(ctx, "st1", T0().Add(10*time.Minute))
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "at its expiry it is gone: %v", err)
	_, err = s.TakeState(ctx, "st1", T0())
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "and removed: %v", err)
}

func testStateIDTaken(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutState(ctx, state("st1")))
	err := s.PutState(ctx, state("st1"))
	assert.True(t, domain.HasCode(err, connections.CodeStateTaken), "%v", err)
}

func testStateSweep(t *testing.T, s connections.Store) {
	ctx := context.Background()
	for i, id := range []string{"a", "b", "c"} {
		st := state(id)
		st.ExpiresAt = T0().Add(time.Duration(i+1) * time.Minute)
		require.NoError(t, s.PutState(ctx, st))
	}
	n, err := s.SweepStates(ctx, T0().Add(2*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 2, n, "a and b expired by then")
	_, err = s.TakeState(ctx, "c", T0())
	require.NoError(t, err, "c is left")
}

func testStatusRoundTrip(t *testing.T, s connections.Store) {
	ctx := context.Background()
	_, err := s.GetStatus(ctx, alice, "jira")
	assert.True(t, domain.HasCode(err, connections.CodeStatusNotFound), "%v", err)
	st := status(alice, "jira")
	st.Owner, st.LeaseUntil = "n1", T0().Add(time.Minute)
	require.NoError(t, s.PutStatus(ctx, st))
	got, err := s.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	want := status(alice, "jira")
	assert.Equal(t, want, normStatus(got), "every field; a put releases the lease")

	st = status(alice, "jira")
	st.Expired, st.Refreshable, st.ExpiresAt, st.Scopes = true, false, time.Time{}, nil
	require.NoError(t, s.PutStatus(ctx, st))
	got, err = s.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, got.Expired)
	assert.False(t, got.Refreshable)
	assert.True(t, got.ExpiresAt.IsZero())
	assert.Empty(t, got.Scopes, "a put replaces")
}

func testStatusByHolder(t *testing.T, s connections.Store) {
	ctx := context.Background()
	for _, st := range []connections.Status{status(alice, "jira"), status(alice, "github"), status(bob, "jira"), status(app, "jira"), status(acme, "jira")} {
		require.NoError(t, s.PutStatus(ctx, st))
	}
	all, err := s.ListStatus(ctx, alice)
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, []string{"github", "jira"}, []string{all[0].Name, all[1].Name}, "by name")
	for _, h := range []connections.Holder{bob, app, acme} {
		got, err := s.ListStatus(ctx, h)
		require.NoError(t, err)
		require.Len(t, got, 1, "%v", h)
		assert.Equal(t, h, got[0].Holder)
	}
	none, err := s.ListStatus(ctx, connections.ParticipantHolder("support", "okta|carol"))
	require.NoError(t, err)
	assert.NotNil(t, none)
	assert.Empty(t, none)
	other, err := s.ListStatus(ctx, connections.ParticipantHolder("billing", "okta|alice"))
	require.NoError(t, err)
	assert.Empty(t, other, "another app's holder is another holder")
}

func testStatusDelete(t *testing.T, s connections.Store) {
	ctx := context.Background()
	for _, st := range []connections.Status{status(alice, "jira"), status(alice, "github"), status(bob, "jira")} {
		require.NoError(t, s.PutStatus(ctx, st))
	}
	ok, err := s.DeleteStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = s.DeleteStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.False(t, ok, "already gone")
	n, err := s.DeleteHolder(ctx, alice)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "github")
	left, err := s.ListStatus(ctx, bob)
	require.NoError(t, err)
	assert.Len(t, left, 1, "bob's is bob's")
}

func testRefreshLease(t *testing.T, s connections.Store) {
	ctx := context.Background()
	_, err := s.ClaimRefresh(ctx, alice, "jira", "n1", T0().Add(time.Minute), T0())
	assert.True(t, domain.HasCode(err, connections.CodeStatusNotFound), "%v", err)
	require.NoError(t, s.PutStatus(ctx, status(alice, "jira")))
	ok, err := s.ClaimRefresh(ctx, alice, "jira", "n1", T0().Add(time.Minute), T0())
	require.NoError(t, err)
	assert.True(t, ok)
	ok, err = s.ClaimRefresh(ctx, alice, "jira", "n2", T0().Add(time.Minute), T0().Add(30*time.Second))
	require.NoError(t, err)
	assert.False(t, ok, "n1's lease runs")
	ok, err = s.ClaimRefresh(ctx, alice, "jira", "n1", T0().Add(2*time.Minute), T0().Add(30*time.Second))
	require.NoError(t, err)
	assert.True(t, ok, "the holder renews its own")

	done := status(alice, "jira")
	done.ExpiresAt = T0().Add(2 * time.Hour)
	ok, err = s.FinishRefresh(ctx, done, "n2")
	require.NoError(t, err)
	assert.False(t, ok, "n2 holds no lease")
	got, err := s.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, got.ExpiresAt.Equal(T0().Add(time.Hour)), "unchanged")
	assert.Equal(t, "n1", got.Owner)

	ok, err = s.FinishRefresh(ctx, done, "n1")
	require.NoError(t, err)
	assert.True(t, ok)
	got, err = s.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.True(t, got.ExpiresAt.Equal(T0().Add(2*time.Hour)))
	assert.Empty(t, got.Owner, "the lease released")
	ok, err = s.ClaimRefresh(ctx, alice, "jira", "n2", T0().Add(3*time.Minute), T0().Add(time.Minute))
	require.NoError(t, err)
	assert.True(t, ok, "released: another node may take it")
	ok, err = s.ClaimRefresh(ctx, alice, "jira", "n1", T0().Add(10*time.Minute), T0().Add(3*time.Minute))
	require.NoError(t, err)
	assert.True(t, ok, "a lease that ran out is taken")
}

func testRefreshConcurrent(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutStatus(ctx, status(alice, "jira")))
	var wg sync.WaitGroup
	won := make([]bool, 8)
	errs := make([]error, 8)
	for i := range won {
		wg.Add(1)
		go func() {
			defer wg.Done()
			won[i], errs[i] = s.ClaimRefresh(ctx, alice, "jira", "n"+string(rune('a'+i)), T0().Add(time.Minute), T0())
		}()
	}
	wg.Wait()
	n := 0
	for i := range won {
		require.NoError(t, errs[i])
		if won[i] {
			n++
		}
	}
	assert.Equal(t, 1, n, "one node refreshes")
}

func testCancelled(t *testing.T, s connections.Store) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for name, err := range map[string]error{
		"PutState":  s.PutState(ctx, state("x")),
		"PutStatus": s.PutStatus(ctx, status(alice, "jira")),
	} {
		assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%s: %v", name, err)
	}
	_, err := s.TakeState(ctx, "x", T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.ListStatus(ctx, alice)
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
	_, err = s.ClaimRefresh(ctx, alice, "jira", "n1", T0(), T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable), "%v", err)
}

func wait(h connections.Holder, name, call string, at time.Duration) connections.Wait {
	return connections.Wait{Holder: h, Name: name, Session: "s1", Agent: "worker-" + call, CallID: call, CreatedAt: T0().Add(at), ExpiresAt: T0().Add(time.Hour)}
}

func normWait(w connections.Wait) connections.Wait {
	w.CreatedAt, w.ExpiresAt = w.CreatedAt.UTC(), w.ExpiresAt.UTC()
	return w
}

func testWaitsTaken(t *testing.T, s connections.Store) {
	ctx := context.Background()
	got, err := s.TakeWaits(ctx, alice, "jira", T0())
	require.NoError(t, err)
	assert.Empty(t, got, "none waits")
	require.NoError(t, s.PutWait(ctx, wait(alice, "jira", "c2", 2*time.Second)))
	require.NoError(t, s.PutWait(ctx, wait(alice, "jira", "c1", time.Second)))
	require.NoError(t, s.PutWait(ctx, wait(alice, "github", "c3", 0)))
	require.NoError(t, s.PutWait(ctx, wait(bob, "jira", "c4", 0)))
	got, err = s.TakeWaits(ctx, alice, "jira", T0().Add(time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 2, "alice's jira only")
	assert.Equal(t, wait(alice, "jira", "c1", time.Second), normWait(got[0]), "every field, oldest first")
	assert.Equal(t, "c2", got[1].CallID)
	got, err = s.TakeWaits(ctx, alice, "jira", T0().Add(time.Minute))
	require.NoError(t, err)
	assert.Empty(t, got, "taken once")
	for h, name := range map[connections.Holder]string{alice: "github", bob: "jira"} {
		got, err = s.TakeWaits(ctx, h, name, T0())
		require.NoError(t, err)
		assert.Len(t, got, 1, "the others are left: %v %s", h, name)
	}
}

func testWaitsReplace(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutWait(ctx, wait(alice, "jira", "c1", 0)))
	again := wait(alice, "jira", "c1", time.Minute)
	again.ExpiresAt = T0().Add(2 * time.Hour)
	require.NoError(t, s.PutWait(ctx, again), "a call held again")
	got, err := s.TakeWaits(ctx, alice, "jira", T0())
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, again, normWait(got[0]))
}

func testWaitsExpire(t *testing.T, s connections.Store) {
	ctx := context.Background()
	old := wait(alice, "jira", "c1", 0)
	old.ExpiresAt = T0().Add(time.Minute)
	require.NoError(t, s.PutWait(ctx, old))
	require.NoError(t, s.PutWait(ctx, wait(alice, "jira", "c2", 0)))
	require.NoError(t, s.PutWait(ctx, wait(bob, "jira", "c3", 0)))
	n, err := s.SweepWaits(ctx, T0().Add(30*time.Minute))
	require.NoError(t, err)
	assert.Equal(t, 1, n, "c1 expired")
	expired := wait(bob, "jira", "c4", 0)
	expired.ExpiresAt = T0().Add(time.Minute)
	require.NoError(t, s.PutWait(ctx, expired))
	got, err := s.TakeWaits(ctx, bob, "jira", T0().Add(30*time.Minute))
	require.NoError(t, err)
	require.Len(t, got, 1, "an expired wait is not answered")
	assert.Equal(t, "c3", got[0].CallID)
	got, err = s.TakeWaits(ctx, alice, "jira", T0())
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "c2", got[0].CallID)
	ctx2, cancel := context.WithCancel(ctx)
	cancel()
	assert.True(t, domain.HasCode(s.PutWait(ctx2, old), domain.CodeUnavailable))
	_, err = s.TakeWaits(ctx2, alice, "jira", T0())
	assert.True(t, domain.HasCode(err, domain.CodeUnavailable))
}

// RunDown runs the scenario of a store that cannot be reached, on every
// store: open gives a fresh store and what takes it down (the memory
// store's Unavailable, a closed database, a closed pool). A store that is
// down answers every call unavailable and retryable, never internal: the
// caller may try again, and the edge answers 503, not 500.
func RunDown(t *testing.T, open func(t *testing.T) (s connections.Store, down func())) {
	t.Run("DownIsUnavailable", func(t *testing.T) {
		s, down := open(t)
		ctx := context.Background()
		require.NoError(t, s.PutStatus(ctx, status(alice, "jira")))
		down()
		unavailable := func(op string, err error) {
			t.Helper()
			assert.True(t, domain.HasCode(err, "unavailable"), "%s: %v", op, err)
			assert.True(t, domain.IsRetryable(err), "%s is retryable: %v", op, err)
		}
		unavailable("PutWait", s.PutWait(ctx, wait(alice, "jira", "c1", 0)))
		_, err := s.TakeWaits(ctx, alice, "jira", T0())
		unavailable("TakeWaits", err)
		_, err = s.SweepWaits(ctx, T0())
		unavailable("SweepWaits", err)
		unavailable("PutState", s.PutState(ctx, state("x")))
		_, err = s.TakeState(ctx, "x", T0())
		unavailable("TakeState", err)
		_, err = s.SweepStates(ctx, T0())
		unavailable("SweepStates", err)
		unavailable("PutStatus", s.PutStatus(ctx, status(alice, "other")))
		_, err = s.GetStatus(ctx, alice, "jira")
		unavailable("GetStatus", err)
		_, err = s.ListStatus(ctx, alice)
		unavailable("ListStatus", err)
		_, err = s.DeleteStatus(ctx, alice, "jira")
		unavailable("DeleteStatus", err)
		_, err = s.DeleteHolder(ctx, alice)
		unavailable("DeleteHolder", err)
		_, err = s.ClaimRefresh(ctx, alice, "jira", "n1", T0(), T0())
		unavailable("ClaimRefresh", err)
		_, err = s.FinishRefresh(ctx, status(alice, "jira"), "n1")
		unavailable("FinishRefresh", err)
		_, err = s.SessionsAfter(ctx, connections.StateSessions, "", 10)
		unavailable("SessionsAfter", err)
		_, err = s.SessionRows(ctx, "s1")
		unavailable("SessionRows", err)
	})
}

// An instant with a sub-microsecond part is read back to the microsecond,
// the finest time Postgres keeps, by every store. The part is below half a
// microsecond, so cutting and rounding agree.
func testInstantsReadBackToTheMicrosecond(t *testing.T, s connections.Store) {
	ctx := context.Background()
	fine := T0().Add(1234*time.Microsecond + 400*time.Nanosecond)
	cut := T0().Add(1234 * time.Microsecond)
	st := status(alice, "jira")
	st.ObtainedAt, st.ExpiresAt, st.UpdatedAt = fine, fine.Add(time.Hour), fine.Add(time.Minute)
	require.NoError(t, s.PutStatus(ctx, st))
	got, err := s.GetStatus(ctx, alice, "jira")
	require.NoError(t, err)
	assert.Equal(t, cut, got.ObtainedAt.UTC(), "obtained_at")
	assert.Equal(t, cut.Add(time.Hour), got.ExpiresAt.UTC(), "expires_at")
	assert.Equal(t, cut.Add(time.Minute), got.UpdatedAt.UTC(), "updated_at")

	stt := state("st1")
	stt.CreatedAt, stt.ExpiresAt = fine, fine.Add(10*time.Minute)
	require.NoError(t, s.PutState(ctx, stt))
	back, err := s.TakeState(ctx, "st1", fine.Add(time.Minute))
	require.NoError(t, err)
	assert.Equal(t, cut, back.CreatedAt.UTC(), "state created_at")
	assert.Equal(t, cut.Add(10*time.Minute), back.ExpiresAt.UTC(), "state expires_at")
}

// A time a read is bounded by is cut the way a stored time is: a value
// written at an instant X with a sub-microsecond part is found by a bound
// equal to X uncut, as the contract's inclusive or exclusive answer says.
func testBoundsAreCutLikeStoredTimes(t *testing.T, s connections.Store) {
	ctx := context.Background()
	x := T0().Add(time.Hour + 400*time.Nanosecond)
	st := state("st1")
	st.CreatedAt, st.ExpiresAt = x.Add(-time.Minute), x
	require.NoError(t, s.PutState(ctx, st))
	n, err := s.SweepStates(ctx, x)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "a state expiring at X is swept at X")

	w := wait(alice, "jira", "c1", 0)
	w.ExpiresAt = x
	require.NoError(t, s.PutWait(ctx, w))
	n, err = s.SweepWaits(ctx, x)
	require.NoError(t, err)
	assert.Equal(t, 1, n, "a wait expiring at X is swept at X")

	require.NoError(t, s.PutStatus(ctx, status(alice, "jira")))
	ok, err := s.ClaimRefresh(ctx, alice, "jira", "n1", x, T0())
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = s.ClaimRefresh(ctx, alice, "jira", "n2", x.Add(time.Minute), x.Add(-time.Microsecond))
	require.NoError(t, err)
	assert.False(t, ok, "n1's lease to X holds a microsecond before it")
	ok, err = s.ClaimRefresh(ctx, alice, "jira", "n2", x.Add(time.Minute), x)
	require.NoError(t, err)
	assert.True(t, ok, "and is over at X")
}

// A holder's erase takes its statuses, its flows in progress and its held
// calls (they name sessions): nothing of the holder is left, another
// holder's is untouched, and the erase made again removes nothing.
func testDeleteHolderTakesEverything(t *testing.T, s connections.Store) {
	ctx := context.Background()
	require.NoError(t, s.PutStatus(ctx, status(acme, "jira")))
	require.NoError(t, s.PutStatus(ctx, status(bob, "jira")))
	st := state("st-acme")
	st.Holder = acme
	require.NoError(t, s.PutState(ctx, st))
	stb := state("st-bob")
	stb.Holder = bob
	require.NoError(t, s.PutState(ctx, stb))
	require.NoError(t, s.PutWait(ctx, wait(acme, "jira", "c1", 0)))
	require.NoError(t, s.PutWait(ctx, wait(bob, "jira", "c2", 0)))

	n, err := s.DeleteHolder(ctx, acme)
	require.NoError(t, err)
	assert.Equal(t, 3, n, "a status, a state and a wait")
	_, err = s.TakeState(ctx, "st-acme", T0())
	assert.True(t, domain.HasCode(err, connections.CodeStateNotFound), "the holder's flow is gone: %v", err)
	waits, err := s.TakeWaits(ctx, acme, "jira", T0())
	require.NoError(t, err)
	assert.Empty(t, waits, "the holder's held call is gone")
	got, err := s.ListStatus(ctx, acme)
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = s.TakeState(ctx, "st-bob", T0())
	assert.NoError(t, err, "another holder's flow is left")
	waits, err = s.TakeWaits(ctx, bob, "jira", T0())
	require.NoError(t, err)
	assert.Len(t, waits, 1, "another holder's wait is left")
	left, err := s.ListStatus(ctx, bob)
	require.NoError(t, err)
	assert.Len(t, left, 1)

	n, err = s.DeleteHolder(ctx, acme)
	require.NoError(t, err)
	assert.Zero(t, n, "idempotent")
}
