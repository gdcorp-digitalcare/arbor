package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// ReadNodeEvents reads a node's rolling window of events.
type ReadNodeEvents interface {
	Do(ctx context.Context, q usecase.ReadNodeEventsQuery) (usecase.ReadNodeEventsResult, error)
}

// followNodeEventsTail is how many of the newest events a follower without
// a cursor starts with.
const followNodeEventsTail = 50

// nodeEventJSON is one event on the wire, in a read and in a node_event
// SSE frame alike.
type nodeEventJSON struct {
	ID     string            `json:"id"`
	At     time.Time         `json:"at"`
	Kind   string            `json:"kind"`
	Fields map[string]string `json:"fields"`
}

func toNodeEventJSON(e usecase.NodeEventEntry) nodeEventJSON {
	fields := e.Fields
	if fields == nil {
		fields = map[string]string{}
	}
	return nodeEventJSON{ID: e.ID.String(), At: e.At, Kind: e.Kind, Fields: fields}
}

// readNodeEvents answers GET /v1/admin/nodes/{id}/events: the node's
// window, oldest first, the newest ?limit (default 200) or what came after
// ?after=<stream id>. ?window=notices reads its notices' window instead
// (the use case checks the name). With ?follow=true it is an SSE stream of
// node_event frames (id = the stream id) starting after ?after, or with the
// newest 50.
func (s *Server) readNodeEvents(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadNodeEvents == nil {
		return domain.New("unavailable.node_events", "this node has no node event window")
	}
	q := r.URL.Query()
	query := usecase.ReadNodeEventsQuery{Node: r.PathValue("id"), Window: q.Get("window"), After: q.Get("after")}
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
	if follow && query.After == "" && query.Limit == 0 {
		query.Limit = followNodeEventsTail
	}
	res, err := s.deps.ReadNodeEvents.Do(r.Context(), query)
	if err != nil {
		return err
	}
	if !follow {
		events := make([]nodeEventJSON, 0, len(res.Events))
		for _, e := range res.Events {
			events = append(events, toNodeEventJSON(e))
		}
		writeJSON(w, http.StatusOK, struct {
			Node   string          `json:"node"`
			Events []nodeEventJSON `json:"events"`
			Next   string          `json:"next"`
		}{query.Node, events, res.Next})
		return nil
	}
	return s.followNodeEvents(w, r, query, res)
}

// followNodeEvents streams the first read, then every event as it lands,
// through the store's blocking read.
func (s *Server) followNodeEvents(w http.ResponseWriter, r *http.Request, query usecase.ReadNodeEventsQuery, first usecase.ReadNodeEventsResult) error {
	ctx := r.Context()
	out := NewSSE(w, r)

	send := func(res usecase.ReadNodeEventsResult) error {
		for _, e := range res.Events {
			if err := out.Frame("node_event", e.ID.String(), jsonString(toNodeEventJSON(e))); err != nil {
				return err
			}
		}
		return out.Flush()
	}
	if err := send(first); err != nil {
		return nil
	}

	// The reader goroutine owns the cursor; it ends when ctx is done or the
	// store fails.
	reads := make(chan usecase.ReadNodeEventsResult)
	go func() {
		defer close(reads)
		next := first.Next
		for ctx.Err() == nil {
			res, err := s.deps.ReadNodeEvents.Do(ctx, usecase.ReadNodeEventsQuery{Node: query.Node, Window: query.Window, After: next, Wait: true})
			if err != nil {
				if ctx.Err() == nil {
					s.deps.Logger.LogAttrs(ctx, slog.LevelError, "node events follow: read", slog.Any("err", err))
				}
				return
			}
			if len(res.Events) == 0 {
				continue // ctx is done; the loop condition ends us
			}
			next = res.Next
			select {
			case reads <- res:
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
		case res, ok := <-reads:
			if !ok {
				return nil
			}
			if err := send(res); err != nil {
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
