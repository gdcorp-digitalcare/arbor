package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
	"github.com/loaapp/arbor/usecase"
)

// sseReadLimit bounds entries per stream per read.
const sseReadLimit = usecase.TailReadLimit

// Tail is an agent's tail as the caller reads it (usecase.Tail): who may
// tail it, and every entry as the caller reads it, are decided there.
type Tail interface {
	ByID(ctx context.Context, c domain.Caller, agentID string) (domain.Agent, error)
	May(c domain.Caller, a domain.Agent) error
	Gap(ctx context.Context, a domain.Agent, cursor domain.StreamID) (usecase.TailGap, error)
	Read(ctx context.Context, c *domain.Caller, a domain.Agent, cur *usecase.TailCursor, block bool) ([]usecase.TailFrame, error)
}

// tailEvents streams an agent's Gateway (its outbox entries, as the pump
// appended them) and its live stream (token deltas, tools' progress) as
// SSE. Outbox frames carry the stream id ({pos}-0, the entry's position) so
// a client can resume with ?cursor=; live frames ("delta", "tool_progress")
// carry no id because they are best-effort and never replayed.
func (s *Server) tailEvents(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	agent, err := s.deps.Tail.ByID(r.Context(), c, r.PathValue("agent"))
	if err != nil {
		return err
	}
	return s.streamAgent(w, r, c, agent)
}

// tailRoot is tailEvents on the row the caller reaches by a root's name
// (model.md §4 "Route modes"): a singleton's, or the caller's own instance
// (404 until it has one: posting opens it).
func (s *Server) tailRoot(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.Roots == nil {
		return domain.New("unavailable.roots", "this node does not address roots by name")
	}
	t, err := s.deps.Roots.FindRoot(r.Context(), c, r.PathValue("name"))
	if err != nil {
		return err
	}
	if t.Agent == nil {
		return domain.NotFound("instance", domain.InstanceName(t.Name, t.Key))
	}
	if err := s.deps.Tail.May(c, *t.Agent); err != nil {
		return err
	}
	return s.streamAgent(w, r, c, *t.Agent)
}

// streamAgent streams one agent's tail as SSE from ?cursor= when given, as
// the caller reads it (usecase.Tail.Read). A tail opened with a cursor is
// sent every durable entry after it, once and in order: what the stream
// does not hold past the cursor (a cursor below its first entry, a stream
// empty or gone) is healed from the store first, and a hole while
// connected (an entry whose prev is past the cursor) the same, a page at a
// time (usecase.TailHealPage). A tail opened with none is sent from now,
// and what the stream happens to hold; the outbox read is its history.
func (s *Server) streamAgent(w http.ResponseWriter, r *http.Request, c domain.Caller, agent domain.Agent) error {
	ctx := r.Context()
	var cur usecase.TailCursor
	if raw := r.URL.Query().Get("cursor"); raw != "" {
		var err error
		if cur.Outbox, err = domain.ParseStreamID(raw); err != nil {
			return err
		}
	}
	// Where the cursor stands against the stream is read before headers go
	// out so a store failure still maps to an envelope; it decides the
	// open's heal (none for a zero cursor).
	gap, err := s.deps.Tail.Gap(ctx, agent, cur.Outbox)
	if err != nil {
		return err
	}
	cur.HealFrom(gap)
	out := NewSSE(w, r)
	fl := s.follow(domain.FollowTail, agent.SessionID, agent.ID, cur.Outbox.String(), 0)
	defer fl.close()
	if err := out.Flush(); err != nil {
		return nil
	}

	// The reader goroutine owns the cursor and the caller: it ends when
	// ctx is done or a store fails. A heal's pages are reads like any
	// other, each handed to the writer before the next is read, so the
	// writer's pings and the client's going are seen between them.
	frames := make(chan tailBatch)
	go func() {
		defer close(frames)
		for ctx.Err() == nil {
			fl.read()
			fs, err := s.deps.Tail.Read(ctx, &c, agent, &cur, true)
			s.tailHealed(agent, &cur)
			if err != nil {
				s.deps.Logger.LogAttrs(ctx, slog.LevelError, "sse read failed", slog.Any("err", err))
				return
			}
			if len(fs) == 0 {
				continue // ctx is done, or only skipped entries; the loop condition decides
			}
			select {
			case frames <- tailBatch{frames: fs, cursor: cur.Outbox}:
			case <-ctx.Done():
				return
			}
		}
	}()

	ping := time.NewTicker(s.deps.PingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case b, ok := <-frames:
			if !ok {
				return nil
			}
			fl.sent(b.cursor.String())
			for _, f := range b.frames {
				if err := out.Frame(f.Event, f.ID, f.Data); err != nil {
					return nil
				}
			}
			if err := out.Flush(); err != nil {
				return nil
			}
		case <-ping.C:
			if err := out.Comment("ping"); err != nil {
				return nil
			}
			if err := out.Flush(); err != nil {
				return nil
			}
		}
	}
}

// tailBatch is what a tail's reader hands its writer: the frames of one
// read and the cursor after it.
type tailBatch struct {
	frames []usecase.TailFrame
	cursor domain.StreamID
}

// tailHealed hands the node's event window the heals the tail's last read
// finished (cur.Healed, emptied): a tail_healed for each (the cursor it
// began at, the rows it read from the store, its cause) and a tail_gap for
// one the store could not supply (the cursor it stopped at, and the entry
// the stream holds after the hole). The stream's session and actor, never
// who follows.
func (s *Server) tailHealed(agent domain.Agent, cur *usecase.TailCursor) {
	healed := cur.Healed
	cur.Healed = nil
	if s.deps.NodeEvent == nil {
		return
	}
	for _, h := range healed {
		f := tailFields(agent, h.From)
		f[domain.NodeFieldCount] = strconv.Itoa(h.Count)
		f[domain.NodeFieldCause] = h.Cause
		s.deps.NodeEvent(domain.NodeEventTailHealed, f)
		if h.Gap != nil {
			g := tailFields(agent, h.To)
			g[domain.NodeFieldStreamFirst] = h.Gap.String()
			s.deps.NodeEvent(domain.NodeEventTailGap, g)
		}
	}
}

// tailFields are a tail event's fields: the stream's session and actor,
// and the follow's cursor.
func tailFields(agent domain.Agent, cursor domain.StreamID) map[string]string {
	return map[string]string{
		string(telemetry.KeySessionID): agent.SessionID, string(telemetry.KeyAgentID): agent.ID,
		domain.NodeFieldCursor: cursor.String(),
	}
}

// SSE writes a server-sent event stream: the edge's own streams (an
// agent's events, the ledger follower, logs, node events) write through it, so every stream frames,
// pings and flushes the same way.
type SSE struct {
	w  io.Writer
	rc *http.ResponseController
}

// NewSSE starts an event stream on w: the text/event-stream headers (no
// caching, no proxy buffering) and a 200. Write any error envelope before
// it (a refused first read): once it is called the status is sent.
func NewSSE(w http.ResponseWriter, _ *http.Request) *SSE {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	return &SSE{w: w, rc: http.NewResponseController(w)}
}

// Frame writes one event: its name, its id when given (what a client
// resumes from with Last-Event-ID or a cursor), and data split into one
// data: line per line, as the protocol requires. It does not flush.
func (s *SSE) Frame(event, id, data string) error {
	var b strings.Builder
	b.WriteString("event: ")
	b.WriteString(event)
	b.WriteByte('\n')
	if id != "" {
		b.WriteString("id: ")
		b.WriteString(id)
		b.WriteByte('\n')
	}
	for _, line := range strings.Split(data, "\n") {
		b.WriteString("data: ")
		b.WriteString(line)
		b.WriteByte('\n')
	}
	b.WriteByte('\n')
	_, err := io.WriteString(s.w, b.String())
	return err
}

// JSON is Frame with v marshalled as its data.
func (s *SSE) JSON(event, id string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.Frame(event, id, string(raw))
}

// Comment writes a comment line (": text"), which a client ignores.
func (s *SSE) Comment(text string) error {
	_, err := io.WriteString(s.w, ": "+text+"\n\n")
	return err
}

// Ping is the keep-alive: a "ping" comment, flushed. A failed write means
// the client is gone.
func (s *SSE) Ping() error {
	if err := s.Comment("ping"); err != nil {
		return err
	}
	return s.Flush()
}

// Flush sends what was written. A writer that cannot flush is not an
// error (the bytes go out when it buffers them out).
func (s *SSE) Flush() error {
	err := s.rc.Flush()
	if err == http.ErrNotSupported {
		return nil
	}
	return err
}
