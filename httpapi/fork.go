package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// forkSession is POST /v1/apps/{app}/sessions/{id}/fork {at, revision? | label?,
// replay?, overlay?: {prompts?: {<id>: text}, tools?: {<name>:
// {description?, params?}}, models?: {<agent>: {model?, api?,
// temperature?, top_p?, max_tokens?, reasoning?, options?}}}, until?:
// {steps}, intercepts?: [{cutpoint, mode, values?, tolerate?, through?,
// strict?, invalid?, fault?: {kind, retryable?, message?}, after?,
// every?}], seed?, scenario?} (model.md §2.12): 201 {session_id, status,
// forked_from: {session, at}, agents: {origin id: fork id}, revision,
// replay, intercepts}; status is running, or closed for a fork
// born closed (every actor it copies had closed by at). A plain fork on a
// node not in development mode answers 403 (the use case's refusal); a
// replay is admitted anywhere. A revision whose manifest no longer runs a
// copied actor answers 409 conflict.fork_incompatible.
func (s *Server) forkSession(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.ForkSession == nil {
		return domain.New("unavailable.fork", "this node does not serve forks")
	}
	var body struct {
		At         int64              `json:"at"`
		Revision   int                `json:"revision"`
		Label      string             `json:"label"`
		Replay     bool               `json:"replay"`
		Overlay    domain.Overlay     `json:"overlay"`
		Until      domain.Until       `json:"until"`
		Intercepts []domain.Intercept `json:"intercepts"`
		Seed       *int64             `json:"seed"`
		Scenario   string             `json:"scenario"`
	}
	if err := decodeJSON(w, r, &body, false); err != nil {
		return err
	}
	res, err := s.deps.ForkSession.Do(r.Context(), c, usecase.ForkSessionCmd{At: body.At,
		Revision: body.Revision, Label: body.Label, Replay: body.Replay, Overlay: body.Overlay, Until: body.Until,
		Intercepts: body.Intercepts, Seed: body.Seed, Scenario: body.Scenario})
	if err != nil {
		return err
	}
	agents := res.Agents
	if agents == nil {
		agents = map[string]string{}
	}
	mark, _ := domain.ForkOf(res.Session.Params)
	intercepts := domain.InterceptsOf(res.Session.Params)
	if intercepts == nil {
		intercepts = domain.Intercepts{}
	}
	writeJSON(w, http.StatusCreated, struct {
		SessionID  string               `json:"session_id"`
		Status     domain.SessionStatus `json:"status"`
		ForkedFrom *domain.ForkOrigin   `json:"forked_from"`
		Agents     map[string]string    `json:"agents"`
		Revision   int                  `json:"revision"`
		Replay     bool                 `json:"replay"`
		Intercepts domain.Intercepts    `json:"intercepts"`
	}{res.Session.ID, res.Session.Status, res.Session.ForkedFrom, agents, res.Session.Revision, mark.Replay, intercepts})
	return nil
}

// replayNext is POST /v1/apps/{app}/sessions/{id}/replay/next (model.md §2.12
// "Replay"): one look at a replay fork; when it is at rest, the next input
// its origin received after the fork point is posted to it. 200 {session_id,
// status, fed: {pos, agent, kind, payload} | null, left, at_rest, done,
// branch | null, stopped?, advanced_ms?, timers?}.
func (s *Server) replayNext(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.FeedReplay == nil {
		return domain.New("unavailable.replay", "this node does not replay")
	}
	res, err := s.deps.FeedReplay.Do(r.Context(), c)
	if err != nil {
		return err
	}
	type fed struct {
		Pos     int64           `json:"pos"`
		Entry   string          `json:"entry"`
		Agent   string          `json:"agent"`
		Kind    string          `json:"kind"`
		Payload json.RawMessage `json:"payload"`
	}
	var f *fed
	if res.Fed != nil {
		f = &fed{Pos: res.Fed.Pos, Entry: res.Fed.Entry, Agent: res.Fed.Agent, Kind: res.Fed.Kind, Payload: res.Fed.Payload}
	}
	writeJSON(w, http.StatusOK, struct {
		SessionID string               `json:"session_id"`
		Status    domain.SessionStatus `json:"status"`
		Fed       *fed                 `json:"fed"`
		Left      int                  `json:"left"`
		AtRest    bool                 `json:"at_rest"`
		Done      bool                 `json:"done"`
		Branch    *domain.ReplayBranch `json:"branch"`
		// Stopped is why the replay could not match the origin's next
		// input; AdvancedMS how far the replay has advanced the fork's
		// clock, and Timers how many of its messages that made due
		// (docs/model.md §2.12 "A replay's clock").
		Stopped    string `json:"stopped,omitempty"`
		AdvancedMS int64  `json:"advanced_ms,omitempty"`
		Timers     int    `json:"timers,omitempty"`
	}{res.Session.ID, res.Session.Status, f, res.Left, res.AtRest, res.Done, res.Branch, res.Stopped, res.Advanced.Milliseconds(), res.Timers})
	return nil
}

// compareSessions is GET /v1/admin/sessions/{id}/compare?with=<other>&from=<pos>&from_b=<pos>
// (model.md §2.12 "Compare"; from_b is B's own start when neither session is
// the other's fork, usecase.CompareQuery.FromB: two replays of one prefix,
// as an eval's cell compares them): 200, the two sides (each with its spend),
// the rows aligned by definition and order with the slots that differ, the
// first row that differs (-1: none) and a replay fork's branch point.
func (s *Server) compareSessions(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	if s.deps.CompareSessions == nil {
		return domain.New("unavailable.compare", "this node does not compare sessions")
	}
	q := usecase.CompareQuery{A: r.PathValue("id"), B: r.URL.Query().Get("with")}
	if raw := r.URL.Query().Get("from"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return domain.Invalid("from is not a position", domain.FieldDetail("from", "format", raw))
		}
		q.From = &n
	}
	if raw := r.URL.Query().Get("from_b"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return domain.Invalid("from_b is not a position", domain.FieldDetail("from_b", "format", raw))
		}
		q.FromB = &n
	}
	res, err := s.deps.CompareSessions.Do(r.Context(), c, q)
	if err != nil {
		return err
	}
	if res.Rows == nil {
		res.Rows = []usecase.CompareRow{}
	}
	writeJSON(w, http.StatusOK, res)
	return nil
}
