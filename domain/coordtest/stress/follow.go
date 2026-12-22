package stress

import (
	"context"
	"fmt"
	"math/rand"
	"sync"

	"github.com/loaapp/arbor/domain"
)

// The follower: a reader that follows every session's ledger by position
// while the nodes and clients write it, the way a console or `arbor admin
// session watch` does, one page at a time, each page one SessionSnapshot. Two
// invariants hold whatever the interleaving:
//
//   - SnapshotIsWhole: a page that holds a step holds the consumptions its
//     commit wrote below it (or an earlier page did); a commit is in a read
//     whole or not at all.
//   - FollowerMissesNothing: what the follower accumulated, page after
//     page, is the ledger one read returns at the end. A row that commits
//     after a reader passed its position would be missed: every write that
//     allocates a position for a session takes the session's row first, so
//     the session's positions commit in order.

// follower is one follower's state: per session, the rows read so far.
type follower struct {
	mu   sync.Mutex
	got  map[string][]domain.LedgerEntry
	last map[string]int64
	errs []string
	// archiveReads is the archived sessions whose archive the follower's
	// rows were compared with, the follower having read some (checks)
	archiveReads int
}

func newFollower() *follower {
	return &follower{got: map[string][]domain.LedgerEntry{}, last: map[string]int64{}}
}

// page reads the next page of session sid and checks it is whole.
func (f *follower) page(ctx context.Context, s Store, sid string, limit int) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	after := f.last[sid]
	snap, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true, AfterPos: after, Limit: limit})
	if err != nil {
		return 0, err
	}
	consumed := map[int64]bool{}
	for _, e := range f.got[sid] {
		if e.Entry == "processed" {
			consumed[e.Seq] = true
		}
	}
	for _, e := range snap.Entries {
		if e.Pos > snap.Head {
			f.errs = append(f.errs, fmt.Sprintf("SnapshotIsWhole: %s: row %d is past the head %d its read was taken at", sid, e.Pos, snap.Head))
		}
		if e.Entry == "processed" {
			consumed[e.Seq] = true
		}
		if e.Entry == domain.EntryStep && e.Step != nil {
			for _, seq := range e.Step.Processed {
				if !consumed[seq] {
					f.errs = append(f.errs, fmt.Sprintf("SnapshotIsWhole: %s: step %s e%d s%d (pos %d) is read without its consumption of %d",
						sid, e.Step.AgentID, e.Step.Epoch, e.Step.Step, e.Pos, seq))
				}
			}
		}
	}
	f.got[sid] = append(f.got[sid], snap.Entries...)
	if n := len(snap.Entries); n > 0 {
		f.last[sid] = snap.Entries[n-1].Pos
	}
	return len(snap.Entries), nil
}

// run follows the sessions until stop is closed; a session purged (by
// then) reads not_found.
func (f *follower) run(ctx context.Context, s Store, sessions []string, purged func(string) bool, r *rand.Rand, stop <-chan struct{}) {
	// a first page of every session, before the loop's draws: what the
	// archive of a session ended and archived early is then compared with
	// holds rows the follower read (SitConcFollowedArchived)
	for _, sid := range sessions {
		f.page(ctx, s, sid, 1+r.Intn(20)) //nolint:errcheck // a refusal is the loop's to tell: the session may be archived already
	}
	for {
		select {
		case <-stop:
			return
		default:
		}
		sid := sessions[r.Intn(len(sessions))]
		if _, err := f.page(ctx, s, sid, 1+r.Intn(20)); err != nil && !domain.HasCode(err, "conflict") && !domain.HasCode(err, "unavailable") &&
			!(domain.HasCode(err, "not_found.session") && purged(sid)) {
			f.mu.Lock()
			f.errs = append(f.errs, fmt.Sprintf("follow %s: %v", sid, err))
			f.mu.Unlock()
		}
	}
}

// checks catch the follower up at quiescence and compare what it read, by
// position, with one read of each session's whole ledger; for a session
// archived (and perhaps purged since), with what its archive holds
// (ArchiveIsWhatAFollowerRead: what the follower read is a prefix of it).
func (f *follower) checks(ctx context.Context, s Store, sessions []string, e *ends) []string {
	key := func(e domain.LedgerEntry) string {
		return fmt.Sprintf("%d %s %s %d", e.Pos, e.Entry, e.Kind, e.Seq)
	}
	var live []string
	var out []string
	for _, sid := range sessions {
		if e.of(sid) < endArchived {
			live = append(live, sid)
			continue
		}
		a := e.archives[sid]
		if a == nil {
			continue // purged without an archive
		}
		got := f.got[sid]
		if len(got) > 0 {
			f.archiveReads++
		}
		for i, g := range got {
			if i >= len(a.entries) {
				out = append(out, fmt.Sprintf("ArchiveIsWhatAFollowerRead: %s: the follower read %s, which the archive at head %d does not hold", sid, key(g), a.rec.Head))
				break
			}
			if key(g) != key(a.entries[i]) {
				out = append(out, fmt.Sprintf("ArchiveIsWhatAFollowerRead: %s: row %d: the follower read %s, the archive at head %d holds %s", sid, i, key(g), a.rec.Head, key(a.entries[i])))
				break
			}
		}
	}
	sessions = live
	for _, sid := range sessions {
		for {
			n, err := f.page(ctx, s, sid, 50)
			if err != nil {
				return append(append(out, f.errs...), fmt.Sprintf("follow %s: %v", sid, err))
			}
			if n == 0 {
				break
			}
		}
	}
	out = append(out, f.errs...)
	for _, sid := range sessions {
		whole, err := domain.SessionSnapshotOf(ctx, s, domain.SnapshotQuery{SessionIDs: []string{sid}, Ledger: true})
		if err != nil {
			return append(out, fmt.Sprintf("read %s: %v", sid, err))
		}
		got := f.got[sid]
		for i := 0; i < max(len(got), len(whole.Entries)); i++ {
			switch {
			case i >= len(got):
				out = append(out, fmt.Sprintf("FollowerMissesNothing: %s: the follower never read %s", sid, key(whole.Entries[i])))
			case i >= len(whole.Entries):
				out = append(out, fmt.Sprintf("FollowerMissesNothing: %s: the follower read %s, which the ledger does not hold", sid, key(got[i])))
			case key(got[i]) != key(whole.Entries[i]):
				out = append(out, fmt.Sprintf("FollowerMissesNothing: %s: row %d: the follower read %s, the ledger holds %s", sid, i, key(got[i]), key(whole.Entries[i])))
			default:
				continue
			}
			break
		}
	}
	return out
}
