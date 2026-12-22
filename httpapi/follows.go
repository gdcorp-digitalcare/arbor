package httpapi

import (
	"sort"
	"sync"
	"time"

	"github.com/loaapp/arbor/domain"
)

// Follows is the registry of the follows open on this node's edge
// (docs/read-write.md §8): an outbox's, a ledger's, a tail, each from the
// moment its stream starts to the moment its handler returns. It holds
// counts and cursors only (domain.Follow), never who follows. The root
// makes one and hands it to the edge (Deps.Follows), the node's reflection
// (Counts) and the per-stream read (Of); a follow takes its lock only to
// record a read or the cursor it sent, never while it reads a store or
// writes to its client.
type Follows struct {
	mu   sync.Mutex
	next uint64
	open map[uint64]*domain.Follow
}

// NewFollows is an empty registry.
func NewFollows() *Follows { return &Follows{open: map[uint64]*domain.Follow{}} }

// openFollow is one registered follow's handle: what its handler records
// through, and closes when it returns.
type openFollow struct {
	f  *Follows
	id uint64
}

// add registers f and returns its handle.
func (r *Follows) add(f domain.Follow) *openFollow {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	r.open[r.next] = &f
	return &openFollow{f: r, id: r.next}
}

// update applies fn to the follow's record under the registry's lock.
func (o *openFollow) update(fn func(*domain.Follow)) {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	if f := o.f.open[o.id]; f != nil {
		fn(f)
	}
}

// read counts one read the follow makes, as it begins (a tail's blocking
// read counts while it waits).
func (o *openFollow) read() { o.update(func(f *domain.Follow) { f.Reads++ }) }

// sent records the cursor of the frames the follow is about to flush.
func (o *openFollow) sent(cursor string) {
	o.update(func(f *domain.Follow) { f.Cursor = cursor })
}

// close takes the follow out of the registry.
func (o *openFollow) close() {
	o.f.mu.Lock()
	defer o.f.mu.Unlock()
	delete(o.f.open, o.id)
}

// Counts is how many follows of each kind are open now.
func (r *Follows) Counts() *domain.NodeFollowers {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := &domain.NodeFollowers{}
	for _, f := range r.open {
		switch f.Kind {
		case domain.FollowOutbox:
			out.Outbox++
		case domain.FollowLedger:
			out.Ledger++
		case domain.FollowTail:
			out.Tail++
		}
	}
	return out
}

// Of is the follows open now on session, the oldest first (then by kind
// and actor).
func (r *Follows) Of(session string) []domain.Follow {
	r.mu.Lock()
	out := []domain.Follow{}
	for _, f := range r.open {
		if f.Session == session {
			out = append(out, *f)
		}
	}
	r.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].OpenedAt.Equal(out[j].OpenedAt) {
			return out[i].OpenedAt.Before(out[j].OpenedAt)
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		if out[i].Actor != out[j].Actor {
			return out[i].Actor < out[j].Actor
		}
		return out[i].Cursor < out[j].Cursor
	})
	return out
}

// follow registers a follow of kind on session (actor, poll where it has
// them) opened now by the server's clock, its cursor as it opened.
func (s *Server) follow(kind, session, actor, cursor string, poll time.Duration) *openFollow {
	return s.deps.Follows.add(domain.Follow{Kind: kind, Session: session, Actor: actor, Cursor: cursor,
		PollMS: float64(poll) / float64(time.Millisecond), OpenedAt: s.deps.Clock.Now()})
}
