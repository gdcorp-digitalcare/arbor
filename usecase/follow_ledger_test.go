package usecase_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// FollowLedger is the one follower: it reads as the caller (a ledger
// reader: an operator here), pages through full reads at once, waits on
// the injected timer only at the tip, and moves its cursor by LastPos.
func TestFollowLedgerPagesAndWaitsAtTheTip(t *testing.T) {
	r := newRPG(t)
	mine := r.open(t, customer, "whisper").Agent
	theirs := r.open(t, stranger, "whisper").Agent
	post := func(who domain.Identity, agentID, text string) {
		t.Helper()
		_, err := call(as(who), r.post.Coord, r.sid, "", r.post.Do, usecase.PostMessageCmd{AgentID: agentID, Payload: json.RawMessage(`{"text":"` + text + `"}`)})
		require.NoError(t, err)
	}
	post(customer, mine.ID, "first")
	for i := 0; i < 6; i++ {
		post(stranger, theirs.ID, "theirs") // three whole pages of another player's
	}

	waits := 0
	tick := make(chan time.Time)
	close(tick)
	f := usecase.FollowLedger{
		Ledger: usecase.ReadLedger{Coord: r.coord},
		After: func(d time.Duration) <-chan time.Time {
			assert.Equal(t, 7*time.Second, d, "the configured poll")
			waits++
			if waits == 1 {
				post(customer, mine.ID, "later") // lands while the follower waits at the tip
			}
			return tick
		},
		Poll: 7 * time.Second,
	}
	var texts []string
	reads := 0
	err := follow(as(employee), r.coord, f, r.sid, usecase.ReadLedgerQuery{Limit: 2}, func(res usecase.ReadLedgerResult) error {
		reads++
		for _, e := range res.Entries {
			if e.Entry == "message" && (e.ToAgent == mine.ID || e.ToAgent == theirs.ID) {
				var p struct{ Text string }
				require.NoError(t, json.Unmarshal(e.Payload, &p))
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
		}
		if len(texts) == 8 {
			return usecase.StopFollowing
		}
		require.Less(t, reads, 50, "the cursor stalled")
		return nil
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "theirs", "theirs", "theirs", "theirs", "theirs", "theirs", "later"}, texts, "the ledger reader reads every row, in order")
	assert.Equal(t, 1, waits, "full pages are read at once; only the tip waits")
}

// A refused read is the caller's to answer (the first one before any byte
// of a stream): a stranger's, and a participant's (the ledger is not
// theirs); a callback's own error ends the follow as is, and a done
// context ends it quietly.
func TestFollowLedgerErrorsAndCancellation(t *testing.T) {
	r := newRPG(t)
	f := usecase.FollowLedger{Ledger: usecase.ReadLedger{Coord: r.coord}}
	called := false
	for _, who := range []domain.Identity{{Subject: "nobody", Audience: domain.AudienceCustomer}, customer} {
		err := follow(as(who), r.coord, f, r.sid, usecase.ReadLedgerQuery{}, func(usecase.ReadLedgerResult) error {
			called = true
			return nil
		})
		assert.True(t, domain.HasCode(err, "auth.forbidden"), "%s: %v", who.Subject, err)
		assert.False(t, called)
	}

	boom := errors.New("boom")
	err := follow(as(employee), r.coord, f, r.sid, usecase.ReadLedgerQuery{}, func(usecase.ReadLedgerResult) error { return boom })
	assert.ErrorIs(t, err, boom)

	ctx, cancel := context.WithCancel(as(employee))
	err = follow(ctx, r.coord, usecase.FollowLedger{Ledger: usecase.ReadLedger{Coord: r.coord}, After: func(time.Duration) <-chan time.Time {
		cancel()
		return make(chan time.Time) // never fires: only the context ends the wait
	}}, r.sid, usecase.ReadLedgerQuery{}, func(usecase.ReadLedgerResult) error { return nil })
	assert.NoError(t, err)
}
