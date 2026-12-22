package httpapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// The session ledger as the operator's read model (model.md §2, §11):
// GET /v1/apps/{app}/sessions/{id}/ledger answers one read; with follow=true it stays
// open and streams what happens next as SSE frames: `session` and `agent`
// (the rows as they are, again whenever they change), `ledger` (one row,
// id = its position; a committed step is the `step` field of its "step"
// row, never a frame of its own), and `delta` (streamed text of an exposed
// agent, from now on). The admin UI and `arbor admin
// session watch` sit on this; neither opens a store.

type ledgerEntryJSON struct {
	Pos       int64           `json:"pos"`
	Entry     string          `json:"entry"`
	Kind      string          `json:"kind"`
	FromAgent string          `json:"from_agent,omitempty"`
	ToAgent   string          `json:"to_agent,omitempty"`
	Seq       int64           `json:"seq,omitempty"`
	Payload   json.RawMessage `json:"payload"`
	At        time.Time       `json:"at"`
	Epoch     int64           `json:"epoch,omitempty"`
	// Step is set when Entry is "step": the committed step itself, at this
	// row's position: how a follow's reader reads a step.
	Step *stepJSON `json:"step,omitempty"`
	// OriginPos is, in a fork, the row's position in the origin's ledger
	// (model.md §20); absent elsewhere.
	OriginPos int64 `json:"origin_pos,omitempty"`
	// ForkPoint marks the end of a write (domain.LedgerEntry.ForkPoint): a
	// fork may be taken here; absent elsewhere.
	ForkPoint bool `json:"fork_point,omitempty"`
	// Speaker is a message or an outbox row's speaker
	// (domain.LedgerEntry.Speaker): who spoke, the platform's; the payload
	// carries no copy (defect pass P5).
	Speaker *domain.Speaker `json:"speaker,omitempty"`
}

func toLedgerEntryJSON(e domain.LedgerEntry) ledgerEntryJSON {
	j := ledgerEntryJSON{Pos: e.Pos, Entry: e.Entry, Kind: e.Kind, FromAgent: e.FromAgent, ToAgent: e.ToAgent, Seq: e.Seq,
		Payload: rawOrNull(e.Payload), At: e.At, Epoch: e.Epoch, OriginPos: e.OriginPos, ForkPoint: e.ForkPoint, Speaker: e.Speaker}
	if e.Step != nil {
		st := toStepJSON(*e.Step)
		j.Step = &st
	}
	return j
}

type stepJSON struct {
	AgentID string `json:"agent_id"`
	Epoch   int64  `json:"epoch"`
	Step    int    `json:"step"`
	// Pos is the step's position in the session ledger, the position of
	// its own "step" row: a ledger read's steps are the steps of its rows
	// (docs/read-write.md W8).
	Pos       int64              `json:"pos"`
	Entries   json.RawMessage    `json:"entries"`
	Processed []int64            `json:"processed"`
	Meter     domain.Meter       `json:"meter,omitempty"`  // what the step added to the counters
	Cost      *stepCostJSON      `json:"cost,omitempty"`   // the cost counters and the calls, read from the meter and the entries
	Digest    *domain.StepDigest `json:"digest,omitempty"` // read from the entries (domain.DigestOf)
	Final     bool               `json:"final"`
	// Notes are the behavior's typed records of the step, beside its
	// entries (the loop's: loop.<kind>, docs/2026-10-04-design-agent.md decision 3).
	Notes []domain.Note `json:"notes,omitempty"`
	// ActedFor is the subjects of the participants the step's calls acted
	// for (docs/2026-11-10-design-connections.md §1), read from its entries
	// (domain.ActedForOf); absent when none did.
	ActedFor    []string  `json:"acted_for,omitempty"`
	CommittedAt time.Time `json:"committed_at"`
}

func toStepJSON(st domain.TurnStep) stepJSON {
	processed := st.Processed
	if processed == nil {
		processed = []int64{}
	}
	return stepJSON{AgentID: st.AgentID, Epoch: st.Epoch, Step: st.Step, Pos: st.Pos, Entries: rawOrNull(st.Entries),
		Processed: processed, Meter: st.Meter, Cost: stepCostOf(st), Digest: domain.DigestOf(st.Entries), Final: st.Final, Notes: st.Notes, ActedFor: domain.ActedForOf(st.Entries), CommittedAt: st.CommittedAt}
}

// stepCostJSON is a step's cost as the console has read it: model and tool
// micro-dollars from the meter, and the calls from what the loop's items
// recorded and the cost records among its notes (domain.StepCallsOf). Nil
// for a step that made no call.
type stepCostJSON struct {
	LLMMicros  int64             `json:"llm_micros"`
	ToolMicros int64             `json:"tool_micros"`
	Calls      []domain.CostCall `json:"calls"`
}

func stepCostOf(st domain.TurnStep) *stepCostJSON {
	sp := domain.SpendOf(st.Meter)
	calls := domain.StepCallsOf(st.Entries, st.Notes)
	if sp.Calls == 0 && len(calls) == 0 {
		return nil
	}
	if calls == nil {
		calls = []domain.CostCall{}
	}
	return &stepCostJSON{LLMMicros: sp.LLMMicros, ToolMicros: sp.ToolMicros, Calls: calls}
}

func rawOrNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`null`)
	}
	return raw
}

// ledgerCursor is where a read left off: what the next read asks after.
// It is one position: a read's steps are the steps of its rows.
type ledgerCursor struct {
	After int64 `json:"after"`
}

// advance moves the cursor by the use case's rule (ReadLedgerResult.Next):
// to the last row the read fetched, or where it was when the read fetched
// none.
func (c *ledgerCursor) advance(res usecase.ReadLedgerResult) {
	c.After = res.Next(usecase.ReadLedgerQuery{AfterPos: c.After}).AfterPos
}

func (s *Server) readLedger(w http.ResponseWriter, r *http.Request, c domain.Caller) error {
	q := r.URL.Query()
	query := usecase.ReadLedgerQuery{}
	if raw := q.Get("after"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return domain.Invalid("after is not a position", domain.FieldDetail("after", "format", raw))
		}
		query.AfterPos = n
	}
	if q.Has("after_step") {
		return domain.Invalid("the ledger read has one cursor, after (a position): a read's steps are the steps of its rows, and after_step is no longer read",
			domain.FieldDetail("after_step", "unknown", "the ledger read has one cursor, after"))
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

	res, err := s.deps.ReadLedger.Do(r.Context(), c, query)
	if err != nil {
		return err
	}
	if !follow {
		writeJSON(w, http.StatusOK, LedgerView(res, query, c, s.deps.Clock.Now()))
		return nil
	}
	return s.followLedger(w, r, c, query, res, poll)
}

// Bounds on a follower's poll interval.
const (
	minLedgerPoll = 50 * time.Millisecond
	maxLedgerPoll = 5 * time.Second
)

// followLedger streams the session from the first read on. Agent and
// session frames are sent when the row changes in what an observer cares
// about; deltas of exposed agents are tailed from the moment the stream
// opens, never replayed.
func (s *Server) followLedger(w http.ResponseWriter, r *http.Request, c domain.Caller, query usecase.ReadLedgerQuery, first usecase.ReadLedgerResult, poll time.Duration) error {
	ctx := r.Context()
	out := NewSSE(w, r)
	fl := s.follow(domain.FollowLedger, c.Scope.Session, "", strconv.FormatInt(query.AfterPos, 10), poll)
	defer fl.close()
	fl.read() // the first read, made before the stream began

	cursor := ledgerCursor{After: query.AfterPos}
	seen := map[string]agentJSON{}
	deltas := s.newDeltaTail(c.Scope.Session)
	var lastSession sessionJSON
	spend := c.ReadsLedger() // the stream's caller: judged once

	emit := func(res usecase.ReadLedgerResult, initial bool) error {
		now := s.deps.Clock.Now()
		ses := toSessionJSON(seenBy(c, res.Session), spend)
		ses.Params = nil
		if initial || ses.Status != lastSession.Status || participantsChanged(res.Entries) {
			lastSession = ses
			if err := out.Frame("session", "", jsonString(ses)); err != nil {
				return err
			}
		}
		relays := relayDefinitions(res.Session)
		for _, a := range res.Agents {
			j := toAgentJSON(a, res.Stuck, now, spend)
			j.Relay = relays[a.Template()]
			if prev, ok := seen[a.ID]; !ok || agentChanged(prev, j) {
				seen[a.ID] = j
				if err := out.Frame("agent", "", jsonString(j)); err != nil {
					return err
				}
			}
			if domain.IsExposed(a) {
				deltas.watch(ctx, a.ID)
			}
		}
		// Rows alone: a step is its "step" row's `step` field (no `step`
		// frame beside it), so the cursor, the id of the last `ledger`
		// frame, is all a client keeps, and a resume repeats nothing.
		for _, e := range res.Entries {
			if err := out.Frame("ledger", strconv.FormatInt(e.Pos, 10), jsonString(toLedgerEntryJSON(e))); err != nil {
				return err
			}
		}
		cursor.advance(res)
		fl.sent(strconv.FormatInt(cursor.After, 10))
		return out.Flush()
	}
	pumpDeltas := func() error { return deltas.pump(ctx, out) }

	if err := emit(first, true); err != nil {
		return nil
	}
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
		case <-s.deps.Timers.After(poll):
			if err := pumpDeltas(); err != nil {
				if ctx.Err() == nil {
					s.deps.Logger.LogAttrs(ctx, slog.LevelError, "ledger follow: deltas", slog.Any("err", err))
				}
				return nil
			}
			q := query
			q.AfterPos = cursor.After
			fl.read()
			res, err := s.deps.ReadLedger.Do(ctx, c, q)
			if err != nil {
				if ctx.Err() == nil {
					s.deps.Logger.LogAttrs(ctx, slog.LevelError, "ledger follow: read", slog.Any("err", err))
				}
				return nil
			}
			if err := emit(res, false); err != nil {
				return nil
			}
		}
	}
}

// participantsChanged says whether this batch of ledger rows carries a
// join, leave or identify: the session frame carries Participants, so a
// follower needs it resent for any of the three, not only a status change
// (the admin UI and `arbor admin session watch` otherwise never see a participant
// change made elsewhere; they only see their own mutation's response).
func participantsChanged(entries []domain.LedgerEntry) bool {
	for _, e := range entries {
		switch e.Kind {
		case domain.LedgerEventParticipantJoined, domain.LedgerEventParticipantLeft, domain.LedgerEventParticipantIdentified:
			return true
		}
	}
	return false
}

// agentChanged says whether an observer would want the agent frame again.
func agentChanged(a, b agentJSON) bool {
	return a.Status != b.Status || a.Phase != b.Phase || a.Epoch != b.Epoch || a.LeaseHolder != b.LeaseHolder || a.TurnCount != b.TurnCount ||
		taskStatusChanged(a.TaskStatus, b.TaskStatus) || (a.Retry == nil) != (b.Retry == nil) || (a.Parked == nil) != (b.Parked == nil) ||
		heldChanged(a.Held, b.Held) ||
		// receiving reads the lease against the clock (domain.Receiving), so it flips with no
		// commit: at a claim, at a release, and as the clock passes a lease's expiry; the
		// frame comes at the poll that notices, not at the instant.
		a.Receiving != b.Receiving
}

// heldChanged says whether what the agent holds is another set of calls: one
// held, one answered or taken out, one interrupted at a restart (S20). The
// held list comes from the projection a committed step wrote, so it moves
// only at a step.
func heldChanged(a, b []heldJSON) bool {
	if len(a) != len(b) {
		return true
	}
	for i := range a {
		if a[i].CallID != b[i].CallID || a[i].Reason != b[i].Reason || a[i].Interrupted != b[i].Interrupted {
			return true
		}
	}
	return false
}

func taskStatusChanged(a, b *taskStatusJSON) bool {
	if a == nil || b == nil {
		return a != b
	}
	return a.Text != b.Text || !a.At.Equal(b.At) || a.By != b.By
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
