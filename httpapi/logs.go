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

// ReadLogs reads a session's log lines.
type ReadLogs interface {
	Do(ctx context.Context, c domain.Caller, q domain.LogQuery) (usecase.ReadLogsResult, error)
}

// DefaultLogPoll is how often a logs follower polls the store, which has no
// blocking read.
const DefaultLogPoll = 500 * time.Millisecond

// sessionLogJSON is one line on the wire, in a read and in a log SSE frame alike.
type sessionLogJSON struct {
	ID      string            `json:"id"`
	At      time.Time         `json:"at"`
	Level   string            `json:"level"`
	Msg     string            `json:"msg"`
	AgentID string            `json:"agent_id,omitempty"`
	Epoch   int64             `json:"epoch,omitempty"`
	Step    int64             `json:"step,omitempty"`
	TraceID string            `json:"trace_id,omitempty"`
	SpanID  string            `json:"span_id,omitempty"`
	Source  string            `json:"source"`
	Attrs   map[string]string `json:"attrs"`
}

func toSessionLogJSON(l domain.LogLine) sessionLogJSON {
	attrs := l.Attrs
	if attrs == nil {
		attrs = map[string]string{}
	}
	return sessionLogJSON{ID: l.ID, At: l.At.UTC(), Level: l.Level, Msg: l.Msg, AgentID: l.AgentID, Epoch: l.Epoch, Step: l.Step,
		TraceID: l.TraceID, SpanID: l.SpanID, Source: l.Source, Attrs: attrs}
}

// readLogs answers GET /v1/apps/{app}/sessions/{id}/logs: the session's lines, newest
// last, filtered by ?agent= and ?level= (that level and above), the newest
// ?limit or the ones after ?after=<cursor>. With ?follow=true it is an SSE
// stream of log frames (id = the cursor), polled every 500 ms, with the
// usual ping.
func (s *Server) readLogs(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ReadLogs == nil {
		return domain.New("unavailable.logs", "this node does not serve session logs")
	}
	q := r.URL.Query()
	query := domain.LogQuery{SessionID: r.PathValue("id"), AgentID: q.Get("agent"), MinLevel: q.Get("level"), After: q.Get("after")}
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
	res, err := s.deps.ReadLogs.Do(r.Context(), c, query)
	if err != nil {
		return err
	}
	if !follow {
		logs := make([]sessionLogJSON, 0, len(res.Logs))
		for _, l := range res.Logs {
			logs = append(logs, toSessionLogJSON(l))
		}
		writeJSON(w, http.StatusOK, struct {
			Logs []sessionLogJSON `json:"logs"`
			Next string           `json:"next"`
		}{logs, res.Next})
		return nil
	}
	return s.followLogs(w, r, c, query, res)
}

// followLogs streams the first read, then polls for what came after it.
func (s *Server) followLogs(w http.ResponseWriter, r *http.Request, c domain.Caller, query domain.LogQuery, first usecase.ReadLogsResult) error {
	ctx := r.Context()
	out := NewSSE(w, r)

	send := func(res usecase.ReadLogsResult) error {
		for _, l := range res.Logs {
			if err := out.Frame("log", l.ID, jsonString(toSessionLogJSON(l))); err != nil {
				return err
			}
		}
		return out.Flush()
	}
	if err := send(first); err != nil {
		return nil
	}
	query.After = first.Next
	query.Limit = domain.MaxLogLimit // a follower takes everything new, oldest first
	ping := time.NewTicker(s.deps.PingInterval)
	defer ping.Stop()
	for {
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
		case <-s.deps.Timers.After(s.deps.LogPoll):
			res, err := s.deps.ReadLogs.Do(ctx, c, query)
			if err != nil {
				if ctx.Err() == nil {
					s.deps.Logger.LogAttrs(ctx, slog.LevelError, "logs follow: read", slog.Any("err", err))
				}
				return nil
			}
			if len(res.Logs) == 0 {
				continue
			}
			query.After = res.Next
			if err := send(res); err != nil {
				return nil
			}
		}
	}
}
