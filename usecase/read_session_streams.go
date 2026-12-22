package usecase

import (
	"context"
	"time"

	"github.com/loaapp/arbor/domain"
)

// ReadSessionStreams is an operator's read of a session's streams
// (docs/read-write.md §8): per stream binding, the stream as the ephemeral
// store holds it (its first and last ids, its length, its expiry) beside
// what the ledger holds for it (the position the binding has delivered
// through, the rows it has yet to append, the highest position it carries),
// so a stream behind its ledger shows; and the follows of the session open
// on this node. It reads and reports; it changes nothing. The edge admits
// operators only (GET /v1/admin/sessions/{id}/streams).
type ReadSessionStreams struct {
	Coord     SessionStreamsStore
	Ephemeral StreamInfoReader
	Clock     domain.Clock
	// Followers is the follows open on this node on a session (the edge's
	// registry, httpapi.Follows.Of); nil lists none.
	Followers func(session string) []domain.Follow
}

// SessionStreamsStore is what the read needs of the kernel's store: the
// session's bindings, its stream backlog, and its exchange with the
// outside (whether the row at a binding's position is one of its own).
type SessionStreamsStore interface {
	ListBindings(ctx context.Context, sessionID string) ([]domain.Binding, error)
	StreamBacklog(ctx context.Context, q domain.StreamQuery) ([]domain.StreamEntry, error)
	OutsideSince(ctx context.Context, sessionID string, afterPos int64, limit int) ([]domain.OutsideEntry, error)
}

// StreamInfoReader is what the read needs of the ephemeral store: a
// stream's window, and when it expires (a read of its own, which only this
// read makes: a tail's open never pays for it).
type StreamInfoReader interface {
	StreamInfo(ctx context.Context, key domain.Key, now time.Time) (domain.StreamInfo, error)
	StreamExpiry(ctx context.Context, key domain.Key, now time.Time) (time.Time, error)
}

// ReadSessionStreamsResult is the read as of At (the node's clock).
type ReadSessionStreamsResult struct {
	Session   string          `json:"session"`
	At        time.Time       `json:"at"`
	Streams   []SessionStream `json:"streams"`
	Followers []domain.Follow `json:"followers"`
}

// SessionStream is one stream binding's stream beside its ledger: the
// stream's actor and binding; the stream as the ephemeral store holds it;
// Position, the binding's as the store keeps it (the highest row appended
// to the stream, or where the binding started when it has appended none);
// Delivered, the highest position appended to the stream (Position when
// the row there is one the stream carries, else 0); Backlog, the rows it
// has yet to append; Highest, the highest position of the ledger the
// binding carries (the larger of Delivered and the backlog's highest); and
// Behind, the stream's last entry below Highest (rows not yet appended, or
// a stream that lost what it was given: expired, or the memory ephemeral
// store's restart, which nothing re-pumps).
type SessionStream struct {
	Actor     string          `json:"actor_id"`
	Binding   string          `json:"binding"`
	Stream    StreamWindow    `json:"stream"`
	Position  int64           `json:"position"`
	Delivered int64           `json:"delivered"`
	Backlog   StreamBacklogOf `json:"backlog"`
	Highest   int64           `json:"ledger_highest"`
	Behind    bool            `json:"behind"`
}

// StreamWindow is a stream as the ephemeral store holds it: its length,
// its first and last ids ({pos}-0; absent when it holds nothing) and when
// it expires (absent with no TTL, with no stream, and when the expiry's
// read failed: not known).
type StreamWindow struct {
	Length    int       `json:"length"`
	First     string    `json:"first,omitempty"`
	Last      string    `json:"last,omitempty"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

// StreamBacklogOf is a binding's share of the stream backlog: its rows, the
// creation of its oldest and its highest position (absent with none).
type StreamBacklogOf struct {
	Rows     int       `json:"rows"`
	OldestAt time.Time `json:"oldest_at,omitzero"`
	Highest  int64     `json:"highest,omitempty"`
}

// Do reads the streams of the session c was resolved against.
func (u ReadSessionStreams) Do(ctx context.Context, c domain.Caller) (ReadSessionStreamsResult, error) {
	s, err := callerSession(c)
	if err != nil {
		return ReadSessionStreamsResult{}, err
	}
	return u.Of(ctx, s.ID)
}

// Of reads the streams of session (the harness's dump calls it directly).
func (u ReadSessionStreams) Of(ctx context.Context, session string) (ReadSessionStreamsResult, error) {
	now := u.Clock.Now()
	out := ReadSessionStreamsResult{Session: session, At: now, Streams: []SessionStream{}, Followers: []domain.Follow{}}
	bindings, err := u.Coord.ListBindings(ctx, session)
	if err != nil {
		return ReadSessionStreamsResult{}, err
	}
	backlog, err := u.Coord.StreamBacklog(ctx, domain.StreamQuery{Session: session})
	if err != nil {
		return ReadSessionStreamsResult{}, err
	}
	waiting := map[string]*StreamBacklogOf{}
	for _, e := range backlog {
		b := waiting[e.Binding]
		if b == nil {
			b = &StreamBacklogOf{OldestAt: e.CreatedAt}
			waiting[e.Binding] = b
		}
		b.Rows++
		if e.CreatedAt.Before(b.OldestAt) {
			b.OldestAt = e.CreatedAt
		}
		b.Highest = max(b.Highest, e.Pos)
	}
	for _, b := range bindings {
		if !b.IsStream() {
			continue
		}
		info, err := u.Ephemeral.StreamInfo(ctx, domain.OutboxStreamKey(session, b.Target.Stream), now)
		if err != nil {
			return ReadSessionStreamsResult{}, err
		}
		st := SessionStream{Actor: b.Target.Stream, Binding: b.ID, Position: b.Position,
			Stream: StreamWindow{Length: info.Length}}
		// the expiry is its own read; its failure alone leaves it not known
		if exp, err := u.Ephemeral.StreamExpiry(ctx, domain.OutboxStreamKey(session, b.Target.Stream), now); err == nil {
			st.Stream.ExpiresAt = exp
		}
		if b.Position > 0 {
			// a binding made StartNow begins at the ledger's position then,
			// which is no row of its own
			at, err := u.Coord.OutsideSince(ctx, session, b.Position-1, 1)
			if err != nil {
				return ReadSessionStreamsResult{}, err
			}
			if len(at) == 1 && at[0].Pos == b.Position && at[0].Entry == domain.OutsideEmitted && at[0].Agent == b.Target.Stream {
				st.Delivered = b.Position
			}
		}
		if info.Length > 0 {
			st.Stream.First, st.Stream.Last = info.First.String(), info.Last.String()
		}
		if w := waiting[b.ID]; w != nil {
			st.Backlog = *w
		}
		st.Highest = max(st.Delivered, st.Backlog.Highest)
		st.Behind = st.Highest > 0 && info.Last.Less(domain.StreamEntryID(st.Highest))
		out.Streams = append(out.Streams, st)
	}
	if u.Followers != nil {
		if fs := u.Followers(session); fs != nil {
			out.Followers = fs
		}
	}
	return out, nil
}
