package usecase

import (
	"context"
	"errors"
	"time"

	"github.com/loaapp/arbor/domain"
)

// StopFollowing ends FollowLedger without an error when a callback
// returns it.
var StopFollowing = errors.New("stop following the ledger")

// DefaultLedgerPoll is how often FollowLedger reads again when its last
// read reached the tip.
const DefaultLedgerPoll = 500 * time.Millisecond

// Next is the query that reads on from this result: q with its cursor
// moved to LastPos, the last row this read fetched (left where it was when
// the read fetched none). A ledger reader is given every row it fetched
// (ReadLedger admits only a caller that reads the ledger whole), so
// LastPos is the last of Entries when there are any. The steps need no
// cursor of their own: they are those of the rows read.
func (r ReadLedgerResult) Next(q ReadLedgerQuery) ReadLedgerQuery {
	if r.LastPos > q.AfterPos {
		q.AfterPos = r.LastPos
	}
	return q
}

// More reports whether the read filled its page of ledger rows (Fetched):
// more may follow at once, without waiting.
func (r ReadLedgerResult) More(q ReadLedgerQuery) bool {
	limit := q.Limit
	if limit == 0 {
		limit = DefaultLedgerLimit
	}
	return r.Fetched >= limit
}

// LedgerReader is the read FollowLedger repeats (ReadLedger).
type LedgerReader interface {
	Do(ctx context.Context, c domain.Caller, q ReadLedgerQuery) (ReadLedgerResult, error)
}

// FollowLedger follows one session's ledger as the caller: ReadLedger (a
// ledger reader's read, every row whole; anyone else is refused) from the
// query's cursor, again and again, handing every read to a callback. The polling and cursor
// rules live here once, for the edge's follower and any in-process feed alike.
type FollowLedger struct {
	Ledger LedgerReader
	// After is the wait between reads, on the injected clock's terms
	// (tests never sleep); nil = time.After.
	After func(time.Duration) <-chan time.Time
	Poll  time.Duration // between reads at the tip; 0 = DefaultLedgerPoll
}

// Do reads from q and calls fn with each read, the first included and an
// empty one too (the session row and agents are current on every read),
// then reads on from the result's cursor (ReadLedgerResult.Next): at once
// while reads fill their page (More), after Poll once one does not. It
// returns nil when ctx is done or fn returns StopFollowing, fn's other
// errors as they are, and a read's error (the first read's included, so a
// caller streaming HTTP writes its headers in fn and still answers a
// refused first read with an error envelope).
func (u FollowLedger) Do(ctx context.Context, c domain.Caller, q ReadLedgerQuery, fn func(ReadLedgerResult) error) error {
	after, poll := u.After, u.Poll
	if after == nil {
		after = time.After
	}
	if poll <= 0 {
		poll = DefaultLedgerPoll
	}
	for {
		res, err := u.Ledger.Do(ctx, c, q)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if err := fn(res); err != nil {
			if errors.Is(err, StopFollowing) {
				return nil
			}
			return err
		}
		more := res.More(q)
		q = res.Next(q)
		if more {
			if ctx.Err() != nil {
				return nil
			}
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-after(poll):
		}
	}
}
