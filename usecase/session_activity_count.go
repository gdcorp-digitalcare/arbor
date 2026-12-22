package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// The count of the forward read of view/activity (S19,
// ?after=<pos>&count=true): how much the same forward read would send, and
// no rows. It is that read made (Activity with After), then counted, so
// what it counts is what the read holds at that moment, by the same cut
// (limit, newer.more) and the same resent rule; it costs what that read
// costs (docs/console-handoff/ the entry of its day).

// ActivityCountQuery is a forward read to count: the view's own query with
// After required (a count of the whole view is not asked for).
type ActivityCountQuery = ActivityViewQuery

// ActivityCounted is what a forward read holds: Activities the activities
// it sends (a resent one counted as one); Acts the acts of those that are
// past the position (Act.Pos > after), bookkeeping acts (Act.Mechanical)
// apart in Mechanical, never inside Acts.
type ActivityCounted struct {
	Acts       int `json:"acts"`
	Activities int `json:"activities"`
	Mechanical int `json:"mechanical"`
}

// SessionActivityCount is view/activity?after=&count=true: the counts and
// the cursor the forward read returns (to send back unchanged), no rows.
type SessionActivityCount struct {
	AsOf  time.Time       `json:"as_of"`
	Count ActivityCounted `json:"count"`
	Newer *LedgerNewer    `json:"newer"`
}

// ActivityCount answers a count of the forward read q names.
func (u SessionViews) ActivityCount(ctx context.Context, c domain.Caller, q ActivityCountQuery) (SessionActivityCount, error) {
	if q.After == nil {
		return SessionActivityCount{}, domain.Invalid("count is of a forward read: send it with after", domain.FieldDetail("count", "requires", "after"))
	}
	fwd, err := u.Activity(ctx, c, q)
	if err != nil {
		return SessionActivityCount{}, err
	}
	out := SessionActivityCount{AsOf: fwd.AsOf, Newer: fwd.Newer}
	out.Count.Activities = len(fwd.Activities)
	for _, a := range fwd.Activities {
		for _, act := range a.Acts {
			if act.Pos <= *q.After {
				continue
			}
			if act.Mechanical {
				out.Count.Mechanical++
			} else {
				out.Count.Acts++
			}
		}
	}
	return out, nil
}
