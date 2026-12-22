package runtime

import (
	"context"
	"slices"

	"github.com/loaapp/arbor/domain"
)

// K-13 (docs/tasks.md; docs/flakes.md, TestAResumedCutTurnThatCrashesCarriesTheUnparkWithItsMarker):
// the unpark carried across a crash. wpStoppedCrash is wpStopped's setup (a
// cap's stop at the first step's commit, the actor held once forgotten and
// released) with the resumed turn's Receive failing before it commits
// anything. Its oracle, beyond the messages' bounds the table gives:
//
//   - the first resume is claimed by the unpark's notice or by a poll, and
//     each claims at most one epoch per release: the setup's Receive, the
//     resume's, and no third before the next poll;
//   - the resume's crash marker (its one step, not final) carries every
//     unpark delivered, and no other step consumes one: the marker carries
//     the unpark exactly once;
//   - the actor is left running and unfinished with nothing due (the crash
//     schedules no retry message and no backoff; docs/wake-path.md §4 T e10
//     crash, "the poll (or a notice)"), so the next claim is a poll's: the
//     second resume, which counts the failed turn (FailedTurns 1), ends
//     final, and leaves nothing for a third;
//   - with no unpark in the ordering nothing resumes at all (the kernel
//     holds a stopped actor until its unpark; §4 N/e3 "a parked actor with
//     no unpark is handed back or skipped").

// wpUnparkClaim is the first resume's claim: whether it happens while the
// previous host is held, and how many of the ordering's unparks (in the
// order delivered) its batch reads. The batch is read at the claim: an
// unpark inserted after it is not in it (§4 W "read when it first asks after
// its turn", which a crashed turn never does), and is the next claim's.
func wpUnparkClaim(events []string) (inTheHold bool, inBatch int) {
	delivered, lost := 0, false
	for _, ev := range events {
		switch ev {
		case wpUnpark:
			return true, delivered + 1
		case wpUnparkDropped:
			delivered++
			lost = true
		case wpPollTick:
			if lost {
				return true, delivered
			}
		}
	}
	return false, delivered
}

func (e *explorer) checkUnparkAcrossACrash(taken []int) {
	if e.o.config != wpStoppedCrash {
		return
	}
	ctx := context.Background()
	id := e.f.root.ID
	unparks := slices.Clone(e.seqs)
	slices.Sort(unparks) // delivery order
	rs := e.receivesOf(id)
	if len(rs) == 0 {
		e.failf("K-13: the setup's turn never ran")
		return
	}
	e0 := rs[0].epoch

	if len(unparks) == 0 {
		// nothing to resume: a poll finds the stopped actor's inbox empty
		before := e.h.agent(id).Status
		e.firePoll("K-13: a poll with no unpark")
		if got := len(e.receivesOf(id)); got != 1 {
			e.failf("K-13: no unpark, yet the behavior ran %d turns (want only the setup's)", got)
		}
		if after := e.h.agent(id).Status; after != before {
			e.failf("K-13: no unpark, yet the actor went from %s to %s", before, after)
		}
		return
	}

	// the first resume: claimed in the hold (a notice or a poll) or by the
	// liveness poll; its batch the unparks inserted by then, the rest late
	inHold, inBatch := wpUnparkClaim(e.o.events)
	if !inHold {
		inBatch = len(unparks)
	}
	batch, late := unparks[:inBatch], unparks[inBatch:]
	wantAtRelease := 1
	if inHold {
		wantAtRelease = 2
	}
	if e.atRelease != wantAtRelease {
		e.failf("K-13: %d Receives once the host was let go, want %d (the first resume claimed in the hold: %v)", e.atRelease, wantAtRelease, inHold)
	}
	// each release claims at most one epoch; an unpark inserted after the
	// first claim's read is the next claim's, the poll's of the liveness
	// stages, which is the second resume
	wantReceives := 2
	if len(late) > 0 {
		wantReceives = 3
	}
	if len(rs) != wantReceives {
		e.failf("K-13: %d Receives before the next poll, want %d (the setup's, one resume, and a second only for the unparks after the first claim's read: %d)", len(rs), wantReceives, len(late))
		return
	}
	resume := rs[1]
	if resume.epoch != e0+1 || resume.status != domain.AgentRunning || resume.failed != 0 {
		e.failf("K-13: the first resume was epoch %d, %s, %d failed turns; want epoch %d, running, none", resume.epoch, resume.status, resume.failed, e0+1)
	}

	// the marker carries the batch's unparks, once
	st := e.h.steps(id, resume.epoch)
	switch {
	case len(st) != 1:
		e.failf("K-13: the failed resume wrote %d steps, want only its crash marker", len(st))
	case st[0].Final:
		e.failf("K-13: the crash marker is final")
	default:
		got := slices.Clone(st[0].Processed)
		slices.Sort(got)
		if !slices.Equal(got, batch) {
			e.failf("K-13: the marker consumed %v, want the unparks the claim read, %v", got, batch)
		}
		types := e.h.sentTypes(st[0])
		crashed := 0
		for _, ty := range types {
			if ty == domain.LedgerEventTurnCrashed {
				crashed++
			}
		}
		if crashed != 1 {
			e.failf("K-13: the marker sent %v, want one %s", types, domain.LedgerEventTurnCrashed)
		}
	}
	for _, seq := range unparks {
		if n := e.processed()[seq]; n != 1 {
			e.failf("K-13: unpark %d was consumed %d times, want once", seq, n)
		}
	}

	next := rs[len(rs)-1]
	if len(late) == 0 {
		// left running and unfinished with nothing due
		a := e.h.agent(id)
		if a.Status != domain.AgentRunning {
			e.failf("K-13: the actor is %s after the crash, want running", a.Status)
		}
		if a.Epoch != resume.epoch {
			e.failf("K-13: the actor is at epoch %d after the crash, want %d", a.Epoch, resume.epoch)
		}
		cut, err := domain.UnfinishedTurn(ctx, domain.NewLedgerReader(e.h.store, a.SessionID, a.ID), id, a.Epoch)
		if err != nil || len(cut) != 1 {
			e.failf("K-13: the crashed turn is not left unfinished (%d steps, err %v)", len(cut), err)
		}
		if due, err := e.h.store.PeekDue(ctx, id, e.h.clock.Now()); err != nil || len(due) != 0 {
			e.failf("K-13: %d messages due after the crash (err %v), want none", len(due), err)
		}
		// the next claim is the poll's, and counts the failed turn
		e.firePoll("K-13: the next claim, the poll's")
		rs = e.receivesOf(id)
		if len(rs) != 3 {
			e.failf("K-13: %d Receives after the poll, want 3 (the second resume)", len(rs))
			return
		}
		next = rs[2]
	}
	if next.epoch != e0+2 || next.status != domain.AgentRunning || next.failed != 1 {
		e.failf("K-13: the second resume was epoch %d, %s, %d failed turns; want epoch %d, running, 1", next.epoch, next.status, next.failed, e0+2)
	}
	if st := e.h.steps(id, next.epoch); len(st) != 1 || !st[0].Final {
		e.failf("K-13: the second resume's steps %v, want one final step", st)
	} else if p := slices.Clone(st[0].Processed); !slices.Equal(p, late) {
		e.failf("K-13: the second resume consumed %v, want %v", p, late)
	}
	if f := e.h.agent(id).FailedTurns; f != 0 {
		e.failf("K-13: %d failed turns after the second resume ended final, want 0", f)
	}
	e.firePoll("K-13: one more poll")
	if got := len(e.receivesOf(id)); got != 3 {
		e.failf("K-13: %d Receives after one more poll, want 3: nothing is left to claim", got)
	}
}
