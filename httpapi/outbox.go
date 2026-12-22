package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The outbox read (docs/2026-10-04-design-access.md §4 "Decided" 1): GET
// /v1/apps/{app}/sessions/{id}/outbox is what a participant reads of a session, from
// the first entry to the latest (a reloaded browser rebuilds the
// conversation from it), never the ledger. One read answers a page
// ({entries, next: {after}, more}); with follow=true it stays open and
// streams what comes next as SSE frames: `entry` (one entry, id = its
// position: a client resumes with ?after=) and `delta` / `tool_progress`
// (the streamed text of the exposed actors the caller may tail, from now
// on, never replayed). A root's tail (/roots/{name}/events) is the same
// Gateway entries continuing: its stream ids are {pos}-0.

type outsideEntryJSON struct {
	Pos     int64           `json:"pos"`
	Entry   string          `json:"entry"` // emitted | posted | fact
	Agent   string          `json:"agent,omitempty"`
	Kind    string          `json:"kind"`
	Payload json.RawMessage `json:"payload"`
	For     domain.EntryFor `json:"for,omitempty"`
	At      time.Time       `json:"at"`
	// Speaker is a post's speaker (domain.OutsideEntry.Speaker): who spoke,
	// the platform's; the payload carries no copy (defect pass P5).
	Speaker *domain.Speaker `json:"speaker,omitempty"`
	// MessageID is a post's message id (domain.OutsideEntry.MessageID): the
	// id GET …/messages/{mid} reads it by.
	MessageID string `json:"message_id,omitempty"`
}

func toOutsideEntryJSON(e domain.OutsideEntry) outsideEntryJSON {
	return outsideEntryJSON{Pos: e.Pos, Entry: e.Entry, Agent: e.Agent, Kind: e.Kind, Payload: rawOrNull(e.Payload), For: e.For, At: e.At, Speaker: e.Speaker, MessageID: e.MessageID}
}

type outboxCursor struct {
	After int64 `json:"after"`
}

func (s *Server) readOutbox(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	q := r.URL.Query()
	query := usecase.ReadOutboxQuery{Agent: q.Get("agent")}
	if raw := q.Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return domain.Invalid("after is not a position", domain.FieldDetail("after", "format", raw))
		}
		query.After = n
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			return domain.Invalid("limit is not a number", domain.FieldDetail("limit", "format", raw))
		}
		query.Limit = n
	}
	follow := false
	if raw := q.Get("follow"); raw != "" {
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return domain.Invalid("follow is not a boolean", domain.FieldDetail("follow", "format", raw))
		}
		follow = b
	}
	poll := s.deps.LedgerPoll
	if raw := q.Get("poll"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < minLedgerPoll || d > maxLedgerPoll {
			return domain.Invalid("poll is not a duration between 50ms and 5s", domain.FieldDetail("poll", "range", raw))
		}
		poll = d
	}
	res, err := s.deps.ReadOutbox.Do(r.Context(), c, query)
	if err != nil {
		return err
	}
	if !follow {
		entries := make([]outsideEntryJSON, 0, len(res.Entries))
		for _, e := range res.Entries {
			entries = append(entries, toOutsideEntryJSON(e))
		}
		writeJSON(w, http.StatusOK, struct {
			Entries []outsideEntryJSON `json:"entries"`
			Next    outboxCursor       `json:"next"`
			More    bool               `json:"more"`
		}{entries, outboxCursor{After: res.Next}, res.More})
		return nil
	}
	return s.followOutbox(w, r, c, query, res, poll)
}

// followOutbox streams the outbox read from the first page on.
func (s *Server) followOutbox(w http.ResponseWriter, r *http.Request, c domain.Caller, query usecase.ReadOutboxQuery, first usecase.ReadOutboxResult, poll time.Duration) error {
	ctx := r.Context()
	out := NewSSE(w, r)
	fl := s.follow(domain.FollowOutbox, c.Scope.Session, query.Agent, strconv.FormatInt(query.After, 10), poll)
	defer fl.close()
	fl.read() // the first page, read before the stream began
	deltas := s.newDeltaTail(c.Scope.Session)
	emit := func(res usecase.ReadOutboxResult) error {
		for _, id := range res.Live {
			deltas.watch(ctx, id)
		}
		for _, e := range res.Entries {
			if err := out.Frame("entry", strconv.FormatInt(e.Pos, 10), jsonString(toOutsideEntryJSON(e))); err != nil {
				return err
			}
		}
		query.After = res.Next
		fl.sent(strconv.FormatInt(query.After, 10))
		return out.Flush()
	}
	if err := emit(first); err != nil {
		return nil
	}
	more := first.More
	ping := time.NewTicker(s.deps.PingInterval)
	defer ping.Stop()
	for {
		wait := s.deps.Timers.After(poll)
		if more {
			wait = s.deps.Timers.After(0) // a full page: read on at once
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ping.C:
			if err := out.Comment("ping"); err != nil {
				return nil
			}
			if err := out.Flush(); err != nil {
				return nil
			}
		case <-wait:
			if err := deltas.pump(ctx, out); err != nil {
				if ctx.Err() == nil {
					s.deps.Logger.LogAttrs(ctx, slog.LevelError, "outbox follow: deltas", slog.Any("err", err))
				}
				return nil
			}
			fl.read()
			res, err := s.deps.ReadOutbox.Do(ctx, c, query)
			if err != nil {
				if ctx.Err() == nil {
					s.deps.Logger.LogAttrs(ctx, slog.LevelError, "outbox follow: read", slog.Any("err", err))
				}
				return nil
			}
			more = res.More
			if err := emit(res); err != nil {
				return nil
			}
		}
	}
}

// deltaTail tails the live streams (token deltas, tools' progress) of a
// session's agents from the moment each is watched: a follower's live
// text, never replayed.
type deltaTail struct {
	s       *Server
	session string
	cursor  map[string]domain.StreamID
}

func (s *Server) newDeltaTail(session string) *deltaTail {
	return &deltaTail{s: s, session: session, cursor: map[string]domain.StreamID{}}
}

// watch starts tailing agentID's live stream from now (once).
func (d *deltaTail) watch(ctx context.Context, agentID string) {
	if _, ok := d.cursor[agentID]; ok {
		return
	}
	// tail from now: what streamed before the follower arrived is theirs to read as a reply
	info, err := d.s.deps.Ephemeral.StreamInfo(ctx, domain.DeltaStreamKey(d.session, agentID), d.s.deps.Clock.Now())
	if err == nil {
		d.cursor[agentID] = info.Last
	} else {
		d.cursor[agentID] = domain.StreamID{}
	}
}

// pump writes what the watched streams hold past their cursors.
func (d *deltaTail) pump(ctx context.Context, out *SSE) error {
	if len(d.cursor) == 0 {
		return nil
	}
	reads := make([]domain.StreamRead, 0, len(d.cursor))
	ids := map[domain.Key]string{}
	for id, after := range d.cursor {
		key := domain.DeltaStreamKey(d.session, id)
		reads = append(reads, domain.StreamRead{Key: key, After: after})
		ids[key] = id
	}
	batches, err := d.s.deps.Ephemeral.ReadStreams(ctx, reads, sseReadLimit, false, d.s.deps.Clock.Now())
	if err != nil {
		return err
	}
	for _, b := range batches {
		for _, e := range b.Entries {
			epoch, _ := strconv.ParseInt(e.Fields[domain.StreamFieldEpoch], 10, 64)
			if k := e.Fields[domain.StreamFieldKind]; k != "" {
				// a tool's progress: its payload, named by its agent and turn
				var p domain.ToolProgress
				_ = json.Unmarshal([]byte(e.Fields[domain.StreamFieldPayload]), &p)
				data, _ := json.Marshal(struct {
					Agent string `json:"agent_id"`
					Epoch int64  `json:"epoch,omitempty"`
					domain.ToolProgress
				}{ids[b.Key], epoch, p})
				if err := out.Frame(k, "", string(data)); err != nil {
					return err
				}
				d.cursor[ids[b.Key]] = e.ID
				continue
			}
			data, _ := json.Marshal(struct {
				Agent string `json:"agent_id"`
				Epoch int64  `json:"epoch,omitempty"` // the turn the text belongs to: a viewer keys its live bubble by it
				Text  string `json:"text"`
			}{ids[b.Key], epoch, e.Fields[domain.StreamFieldText]})
			if err := out.Frame("delta", "", string(data)); err != nil {
				return err
			}
			d.cursor[ids[b.Key]] = e.ID
		}
	}
	return out.Flush()
}
