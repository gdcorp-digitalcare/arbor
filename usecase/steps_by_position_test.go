package usecase_test

import (
	"context"
	"encoding/json"
	"github.com/loaapp/arbor/domain/coordtest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// A ledger read has one cursor, a position, and the steps of a page are
// the steps whose positions the page's rows hold (docs/read-write.md W8).
// A step's commit time is the turn's clock read before the store call, so
// a commit that waited lands after a later-begun one with an earlier
// time, and two steps may carry one time; a follower that paged steps by
// time lost both kinds for good.

// commitAt commits one step of agentID stamped at: a message for it, its
// claim, the step consuming it, the lease released. The time is the
// caller's, whatever the store's own order of commits.
func commitAt(t *testing.T, coord domain.CoordinationStore, sid, agentID string, at time.Time) {
	t.Helper()
	ctx := context.Background()
	_, _, err := coord.InsertMessage(ctx, domain.Message{ID: "late-" + at.Format(time.RFC3339Nano) + "-" + agentID, SessionID: sid, ToAgent: agentID, Kind: domain.KindUserMsg,
		Payload: json.RawMessage(`{"text":"again"}`), DeliverAt: at, CreatedAt: at}, at)
	require.NoError(t, err)
	c, ok, err := coord.ClaimAgent(ctx, agentID, "node-a", 30*time.Second, at)
	require.NoError(t, err)
	require.True(t, ok)
	var seqs []int64
	for _, m := range c.Due {
		seqs = append(seqs, m.Seq)
	}
	require.NoError(t, coordtest.CommitStamped(ctx, coord, c.Due, domain.StepCommit{AgentID: agentID, Epoch: c.Agent.Epoch, Step: 1, Node: "node-a",
		Out: domain.Step{Recorded: json.RawMessage(`[]`), Consumed: seqs, Done: true}}, at))
	require.NoError(t, coord.ReleaseLease(ctx, agentID, c.Agent.Epoch))
}

// ledgerSteps is every step of the session, in position order, as the
// session's ledger holds them (each step's own row).
func ledgerSteps(t *testing.T, coord domain.CoordinationStore, sid string) []domain.TurnStep {
	t.Helper()
	rows, err := coord.LedgerSince(context.Background(), sid, 0, 0)
	require.NoError(t, err)
	var out []domain.TurnStep
	for _, e := range rows {
		if e.Entry == domain.EntryStep && e.Step != nil {
			out = append(out, *e.Step)
		}
	}
	return out
}

func stepPositions(steps []domain.TurnStep) []int64 {
	out := make([]int64, 0, len(steps))
	for _, st := range steps {
		out = append(out, st.Pos)
	}
	return out
}

// lateCommits is a follower's After that, at the tip, commits a step of
// first stamped ten seconds on, then one of second stamped nine seconds
// on (committed later, stamped earlier), then reads once more.
func lateCommits(t *testing.T, coord domain.CoordinationStore, sid, first, second string, from time.Time, waits *int) func(time.Duration) <-chan time.Time {
	tick := make(chan time.Time)
	close(tick)
	return func(time.Duration) <-chan time.Time {
		*waits++
		switch *waits {
		case 1:
			commitAt(t, coord, sid, first, from.Add(10*time.Second))
		case 2:
			commitAt(t, coord, sid, second, from.Add(9*time.Second))
		}
		return tick
	}
}

// FollowLedger, a page of one row at a time, sends every step once and in
// position order: two boot steps of one time, and a step committed after
// another but stamped before it, landing while the follower waits at the
// tip.
func TestFollowLedgerSendsEveryStepOnce(t *testing.T) {
	e := newEnv(t)
	created := e.createCare(t, customer)
	sid, one, two := created.Session.ID, created.Roots["one"], created.Roots["two"]
	e.bootAgent(t, one) // one time: the clock does not move between them
	e.bootAgent(t, two)

	waits := 0
	f := usecase.FollowLedger{Ledger: usecase.ReadLedger{Coord: e.coord}, After: lateCommits(t, e.coord, sid, one, two, e.clock.Now(), &waits)}
	var got []domain.TurnStep
	err := follow(as(employee), e.coord, f, sid, usecase.ReadLedgerQuery{Limit: 1}, func(res usecase.ReadLedgerResult) error {
		got = append(got, res.Steps...)
		if waits >= 3 {
			return usecase.StopFollowing
		}
		require.Less(t, len(got), 50, "the follower ran away")
		return nil
	})
	require.NoError(t, err)
	want := ledgerSteps(t, e.coord, sid)
	require.Len(t, want, 4, "two boots and two turns")
	assert.Equal(t, stepPositions(want), stepPositions(got), "every step once, in position order")
}

// The one cursor rests on a property of the readers, pinned here for each
// kind of caller the access model lets read the ledger
// (domain.Caller.ReadsLedger: an operator, a service, a participant whose
// role is granted ledger.read, and a service acting for that participant):
// a ledger reader is given every row of the session, so the steps of a
// page, those with positions in (after, the page's last position], are
// every step it may be sent, and a follow receives each of them exactly
// once. A caller filter on the entries (a reader shown some rows and not
// others) would break it: a step whose row was hidden would still be sent,
// or the page's last position would no longer be a row the reader was
// given. The day someone adds one, this test says what it broke.
func TestEveryLedgerReaderIsSentEveryStepOnce(t *testing.T) {
	readers := []struct {
		name string
		who  domain.Identity
		asP  string // the participant a service acts for, by subject
	}{
		{"an operator", employee, ""},
		{"a service", service, ""},
		{"a participant whose role is granted ledger.read", taleSam, ""},
		{"a service acting for that participant", service, "sam"},
	}
	for _, rd := range readers {
		t.Run(rd.name, func(t *testing.T) {
			r := newTale(t)
			ctx := as(rd.who)
			asP := ""
			if rd.asP != "" {
				s, err := r.coord.GetSession(context.Background(), r.sid)
				require.NoError(t, err)
				for _, p := range s.Participants {
					if p.Subject == rd.asP {
						asP = p.ID
					}
				}
				require.NotEmpty(t, asP)
			}
			c, err := sessionCaller(ctx, r.coord, r.sid, asP)
			require.NoError(t, err)
			require.True(t, c.ReadsLedger(), "a ledger reader")

			waits := 0
			f := usecase.FollowLedger{Ledger: usecase.ReadLedger{Coord: r.coord}, After: lateCommits(t, r.coord, r.sid, r.table, r.table, r.clock.Now(), &waits)}
			var got []domain.TurnStep
			var after int64
			err = f.Do(ctx, c, usecase.ReadLedgerQuery{Limit: 1}, func(res usecase.ReadLedgerResult) error {
				var page []domain.TurnStep
				for _, st := range ledgerSteps(t, r.coord, r.sid) {
					if st.Pos > after && st.Pos <= res.LastPos {
						page = append(page, st)
					}
				}
				assert.Equal(t, stepPositions(page), stepPositions(res.Steps), "the page's steps are those in (%d, %d]", after, res.LastPos)
				// no reader is sent a step without its own row: every
				// admitted reader is given every row of the page (the
				// ledger read hides none), so the edge can send a step's
				// frame just before its row's and a cursor never passes one
				for _, st := range res.Steps {
					found := false
					for _, e := range res.Entries {
						found = found || (e.Entry == domain.EntryStep && e.Pos == st.Pos)
					}
					assert.True(t, found, "the step at %d came without its row", st.Pos)
				}
				after = max(after, res.LastPos)
				got = append(got, res.Steps...)
				if waits >= 3 {
					return usecase.StopFollowing
				}
				require.Less(t, len(got), 50, "the follower ran away")
				return nil
			})
			require.NoError(t, err)
			assert.Equal(t, stepPositions(ledgerSteps(t, r.coord, r.sid)), stepPositions(got), "every step once, in position order")
		})
	}
}

// An archived session's ledger is read from its archive file in the same
// shape: paged a row at a time, every step once, in position order,
// whatever their times.
func TestAnArchivedLedgerPagesEveryStepOnce(t *testing.T) {
	ctx := context.Background()
	e := newEndEnv(t)
	created := e.createCare(t, customer)
	sid, one, two := created.Session.ID, created.Roots["one"], created.Roots["two"]
	e.bootAgent(t, one)
	e.bootAgent(t, two)
	commitAt(t, e.coord, sid, one, e.clock.Now().Add(10*time.Second))
	commitAt(t, e.coord, sid, two, e.clock.Now().Add(9*time.Second))
	commitAt(t, e.coord, sid, one, e.clock.Now().Add(11*time.Second))
	want := ledgerSteps(t, e.coord, sid)
	require.Len(t, want, 5)
	for _, root := range []string{one, two} {
		_, err := e.coord.KillSubtree(ctx, root, e.clock.Now())
		require.NoError(t, err)
	}
	_, err := e.archive.Do(ctx, operatorOn(t, e.coord, sid), sid)
	require.NoError(t, err)

	read := usecase.ReadLedger{Coord: e.coord, Archives: e.archives}
	var got []domain.TurnStep
	q := usecase.ReadLedgerQuery{Limit: 1}
	for range 100 {
		res, err := call(as(employee), e.coord, sid, "", read.Do, q)
		require.NoError(t, err)
		got = append(got, res.Steps...)
		if !res.More(q) {
			break
		}
		q = res.Next(q)
	}
	assert.Equal(t, stepPositions(want), stepPositions(got), "every step once, in position order")
}
