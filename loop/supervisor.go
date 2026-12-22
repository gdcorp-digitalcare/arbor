package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/loaapp/arbor/domain"
)

// supervisorTurn is the supervisor's turn state: noteMu serializes its note
// numbering, so two supervisor.note calls of one response never take the same
// number.
type supervisorTurn struct {
	noteMu sync.Mutex
}

// The supervisor's toolbelt (model.md §7.8). Offered only to an agent that is
// its session's supervisor (a root carrying the supervisor module) and whose tool
// selectors select supervisor.*; what is offered depends on the mode the
// session pinned (domain.SupervisorOf):
//
//	observe: supervisor.inspect, supervisor.note, supervisor.diagnosis
//	heal:    those, and supervisor.steer, supervisor.terminate, supervisor.reply
//
// supervisor.diagnosis ends the turn in both modes (like join): it is the
// turn's answer, so heal's actions and any note come before it.
//
// No tool unparks anything, ever: healing is replacement. Nothing the
// supervisor is shown carries a budget number (§10.3): an allowance is words.

// Supervisor tool names.
const (
	ToolSupervisorInspect   = "supervisor.inspect"
	ToolSupervisorNote      = "supervisor.note"
	ToolSupervisorDiagnosis = "supervisor.diagnosis"
	ToolSupervisorSteer     = "supervisor.steer"
	ToolSupervisorTerminate = "supervisor.terminate"
	ToolSupervisorReply     = "supervisor.reply"
)

// The supervisor's mode line in the dynamic tail: a directive, in words.
const (
	SupervisorObserveLine = "Your mode is observe. You observe and diagnose; you do not act."
	SupervisorHealLine    = "Your mode is heal. You may steer, terminate a parked agent, or answer for a parked root."
)

// Inspect bounds.
const (
	supervisorRecentRows   = 20
	supervisorPreviewChars = 200
	supervisorExchangeScan = 50
	// MaxSupervisorNotesPerCause bounds supervisor:<cause>:<n>: past it the oldest
	// of that cause is replaced.
	MaxSupervisorNotesPerCause = 20
)

// isSupervisorRun says whether this activation gets the supervisor's tools.
func (r *run) isSupervisorRun() bool {
	return r.agent.IsSupervisor() && domain.MatchAnySelector(r.req.ToolSelectors, ToolSupervisorInspect)
}

// supervisorMode is the session's pinned supervisor mode.
func (r *run) supervisorMode() domain.SupervisorMode {
	return domain.SupervisorOf(r.req.Turn.Session).Mode
}

// supervisorTail is the supervisor's mode line, or "".
func (r *run) supervisorTail() string {
	if !r.isSupervisorRun() {
		return ""
	}
	if r.supervisorMode() == domain.SupervisorHeal {
		return SupervisorHealLine
	}
	return SupervisorObserveLine
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

// supervisorTools is the toolbelt for the session's mode; nil for any other
// agent.
func (r *run) supervisorTools() []domain.LoopTool {
	if !r.isSupervisorRun() {
		return nil
	}
	tools := []domain.LoopTool{
		{Name: ToolSupervisorInspect,
			Description: "Inspects one agent of this session: its status and why it parked, its recent ledger rows, the error of its last model call, its inbox control (the roles its door refuses, since when and why, and how many posts it turned away) and its children. Call it once per event.",
			Parameters:  schema(map[string]any{"agent_id": strProp("the agent's id, as the event names it")}, "agent_id"),
			Annotations: domain.ToolAnnotations{ReadOnly: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					AgentID string `json:"agent_id"`
				}
				_ = json.Unmarshal(args, &in)
				return r.supervisorInspect(ctx, strings.TrimSpace(in.AgentID))
			}},
		{Name: ToolSupervisorDiagnosis,
			Description: "Records your diagnosis of one event on the session's record and tells the operator: a one-line summary, the cause, and the action taken or recommended. " +
				"The diagnosis is your answer and ends your turn: act first (and leave any note), then write the diagnosis; with several events, write every diagnosis in one response.",
			Parameters: schema(map[string]any{
				"agent_id": strProp("the agent diagnosed"),
				"summary":  strProp("one line: what happened and the evidence for it"),
				"cause":    map[string]any{"type": "string", "enum": domain.SupervisorCauses()},
				"action":   strProp("what you did, or recommend the operator does"),
			}, "summary", "cause", "action"),
			// the turn's answer (found by the soak rerun: an observe supervisor
			// spent a third call on closing text that reached nobody)
			Annotations: domain.ToolAnnotations{EndsTurn: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in domain.SupervisorDiagnosisPayload
				_ = json.Unmarshal(args, &in)
				return r.supervisorDiagnosis(ctx, call, in)
			}},
		{Name: ToolSupervisorNote,
			Description: "Leaves a durable note for every future session of this app: a pattern worth knowing (a template that parks on a kind of input, a tool that fails a certain way), in one or two sentences.",
			Parameters: schema(map[string]any{
				"cause": map[string]any{"type": "string", "enum": domain.SupervisorCauses()},
				"text":  strProp("the pattern, in one or two sentences"),
			}, "cause", "text"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					Cause string `json:"cause"`
					Text  string `json:"text"`
				}
				_ = json.Unmarshal(args, &in)
				return r.supervisorNote(ctx, call, in.Cause, in.Text)
			}},
	}
	if r.supervisorMode() != domain.SupervisorHeal {
		return tools
	}
	return append(tools,
		domain.LoopTool{Name: ToolSupervisorSteer,
			Description: "Sends steering to any agent of this session (typically the parent of a parked agent: re-spawn the work with a corrected task). It arrives as a message at the agent's next turn.",
			Parameters:  schema(map[string]any{"agent_id": strProp("the agent to steer"), "text": strProp("the steering")}, "agent_id", "text"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					AgentID string `json:"agent_id"`
					Text    string `json:"text"`
				}
				_ = json.Unmarshal(args, &in)
				return r.supervisorSteer(ctx, call, strings.TrimSpace(in.AgentID), strings.TrimSpace(in.Text))
			}},
		domain.LoopTool{Name: ToolSupervisorTerminate,
			Description: "Terminates a parked agent and everything under it, when its work is done or cannot be recovered. It never resumes anything.",
			Parameters:  schema(map[string]any{"agent_id": strProp("the parked agent"), "reason": strProp("why, in one line")}, "agent_id", "reason"),
			Annotations: domain.ToolAnnotations{Idempotent: true},
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					AgentID string `json:"agent_id"`
					Reason  string `json:"reason"`
				}
				_ = json.Unmarshal(args, &in)
				return r.supervisorTerminate(ctx, call, strings.TrimSpace(in.AgentID), strings.TrimSpace(in.Reason))
			}},
		domain.LoopTool{Name: ToolSupervisorReply,
			Description: "Answers the user on behalf of a parked root agent, so they are not left in silence: say honestly what went wrong and what happens next; never present results that were not produced.",
			Parameters:  schema(map[string]any{"agent_id": strProp("the parked root"), "text": strProp("what the user reads")}, "agent_id", "text"),
			Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
				var in struct {
					AgentID string `json:"agent_id"`
					Text    string `json:"text"`
				}
				_ = json.Unmarshal(args, &in)
				return r.supervisorReply(ctx, call, strings.TrimSpace(in.AgentID), strings.TrimSpace(in.Text))
			}},
	)
}

// target reads an agent of the supervisor's own session.
func (r *run) supervisorTarget(ctx context.Context, id string) (domain.Agent, error) {
	if id == "" {
		return domain.Agent{}, fmt.Errorf("agent_id is required")
	}
	if r.e.cfg.Agents == nil {
		return domain.Agent{}, fmt.Errorf("the engine has no Agents; the supervisor needs them")
	}
	a, err := r.e.cfg.Agents.GetAgent(ctx, id)
	if err != nil || a.SessionID != r.agent.SessionID {
		return domain.Agent{}, fmt.Errorf("%q is not an agent of this session", id)
	}
	return a, nil
}

// supervisorInspect is one agent as an operator would read it.
func (r *run) supervisorInspect(ctx context.Context, id string) (json.RawMessage, error) {
	a, err := r.supervisorTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	now := r.e.cfg.Clock.Now()
	out := map[string]any{
		"agent_id":     a.ID,
		"template":     templateName(a.DefinitionURN),
		"status":       string(a.Status),
		"turns":        a.TurnCount,
		"failed_turns": a.FailedTurns,
		"last_turn":    ago(a.LastTurnAt, now),
		"allowance":    allowanceWords(a),
		"session":      "budget mode " + string(domain.BudgetOf(r.req.Turn.Session).SessionMode(r.req.Turn.Session)),
	}
	if a.ParentID != "" {
		out["parent_id"] = a.ParentID
	} else {
		out["root"] = true
	}
	shown := domain.Shown(a) // what it shows of itself: its projection
	if phase := shown.Phase; phase != "" {
		out["phase"] = phase
	}
	// what it was for and what it is doing now (§7.3a)
	if a.Name != "" {
		out["name"] = a.Name
	}
	if summary := shown.Summary; summary != "" {
		out["summary"] = summary
	}
	if ts := shown.StatusShown(); !ts.IsZero() {
		out["task_status"] = map[string]any{"text": ts.Text, "by": ts.By, "since": ago(&ts.At, now)}
	}
	// its inbox control, as the door reads it (domain.InboxOf); no block
	// for the default, an open inbox
	if ic := domain.InboxOf(a); ic != nil && len(ic.Refuse) > 0 {
		out["inbox_control"] = inboxControlWords(ic, now)
	}
	out["parked"] = nil
	if rows, st, err := r.recentRows(ctx, a.ID); err == nil {
		out["recent"] = rows
		// the park's facts are its ledger event's; parked is the status
		// (model.md §7.2), and a retry is a wake not yet consumed
		if a.Status == domain.AgentParked {
			p := st.park
			out["parked"] = map[string]any{"reason": p.Reason, "error": p.Error, "step": p.Step, "since": ago(&p.At, now)}
		} else if st.retrying && a.Status.Live() {
			out["retrying"] = map[string]any{"attempt": st.park.RetryAttempt, "reason": st.park.Reason}
		}
	} else {
		out["recent_error"] = err.Error()
		if a.Status == domain.AgentParked {
			out["parked"] = map[string]any{}
		}
	}
	if x, ok := r.lastExchange(ctx, a.ID); ok {
		out["last_exchange"] = x
	}
	out["children"] = r.childrenOf(ctx, a)
	return mustJSON(out), nil
}

// inboxControlWords is an inbox control the supervisor reads: the roles the door
// turns away, why and since when, and what it has turned away (the tally
// the actor's state keeps; no store read).
func inboxControlWords(ic *domain.InboxState, now time.Time) map[string]any {
	m := map[string]any{"refuses": ic.Refuse, "by": ic.By}
	if ic.Reason != "" {
		m["reason"] = ic.Reason
	}
	if !ic.At.IsZero() {
		m["since"] = ago(&ic.At, now)
	}
	if r := ic.Refused; r != nil && r.Count > 0 {
		m["refused"] = map[string]any{"count": r.Count, "last_role": r.Role, "last": ago(&r.At, now)}
	}
	return m
}

// ago is "3m0s ago", or "never".
func ago(t *time.Time, now time.Time) string {
	if t == nil || t.IsZero() {
		return "never"
	}
	return now.Sub(*t).Truncate(time.Second).String() + " ago"
}

func templateName(urn string) string {
	if _, name, _, err := domain.ParseDefinitionURN(urn); err == nil {
		return name
	}
	return urn
}

// allowanceWords is an agent's spend against its allowance, in words, never
// numbers (§10.3).
func allowanceWords(a domain.Agent) string {
	allowance, spent := domain.Allowance(a), domain.Spent(a)
	switch {
	case allowance <= 0 && spent <= 0:
		return "no allowance of its own; has spent nothing"
	case allowance <= 0:
		return "no allowance of its own; spends from the session's budget"
	case spent >= allowance:
		return "spent its allowance"
	case spent*10 >= allowance*8:
		return "spent most of its allowance"
	case spent > 0:
		return "within its allowance"
	}
	return "has spent nothing"
}

// agentStuck is what the ledger walk of recentRows says about a stuck
// agent: its last park event, and whether a retry wake to it is not yet
// consumed (its message row has no processed row).
type agentStuck struct {
	park     domain.Park
	retrying bool
}

// recentRows is the agent's last supervisorRecentRows ledger rows (what it
// received, processed, sent, emitted, the steps it committed and the events
// about it), oldest first, with previews scrubbed of budget numbers, and
// from the same walk its last park and pending retry.
func (r *run) recentRows(ctx context.Context, id string) ([]map[string]any, agentStuck, error) {
	var st agentStuck
	if r.e.cfg.Ledger == nil {
		return nil, st, fmt.Errorf("no ledger reader")
	}
	var ring []domain.LedgerEntry
	var after int64
	wakes := map[int64]bool{} // retry wakes to the agent not yet consumed, by seq
	for {
		page, err := r.e.cfg.Ledger.LedgerSince(ctx, r.agent.SessionID, after, 1000)
		if err != nil {
			return nil, st, err
		}
		for _, e := range page {
			if e.FromAgent != id && e.ToAgent != id {
				continue
			}
			if p, ok := domain.ParkFromEvent(e); ok && e.FromAgent == id {
				st.park = p
			}
			if e.ToAgent == id {
				switch e.Entry {
				case "message":
					if _, ok := domain.IsRetryWake(domain.Message{Kind: domain.MessageKind(e.Kind), Payload: e.Payload}); ok {
						wakes[e.Seq] = true
					}
				case "processed", domain.EntryWithdrawn:
					delete(wakes, e.Seq)
				}
			}
			ring = append(ring, e)
			if len(ring) > supervisorRecentRows {
				ring = ring[1:]
			}
		}
		if len(page) < 1000 || page[len(page)-1].Pos <= after {
			break
		}
		after = page[len(page)-1].Pos
	}
	out := make([]map[string]any, 0, len(ring))
	for _, e := range ring {
		row := map[string]any{"pos": e.Pos, "entry": e.Entry, "at": e.At.UTC().Format(time.RFC3339)}
		if e.Kind != "" {
			row["kind"] = e.Kind
		}
		switch {
		case e.Entry == domain.EntryStep && e.Step != nil:
			row["step"] = e.Step.Step
			row["final"] = e.Step.Final
			row["preview"] = preview(scrubBudget(domain.ModelFacingEntries(e.Step.Entries)))
			// the loop's notes of the step (a compaction, a model failure,
			// a guardrail's act): recorded entries, read here by type
			if len(e.Step.Notes) > 0 {
				notes := make([]map[string]any, 0, len(e.Step.Notes))
				for _, n := range e.Step.Notes {
					notes = append(notes, map[string]any{"type": n.Type, "preview": preview(scrubBudget(n.Body))})
				}
				row["notes"] = notes
			}
		case e.Kind == domain.TypeCapReached:
			row["preview"] = capReachedWords(e.Payload)
		default:
			if e.FromAgent != "" && e.FromAgent != id {
				row["from"] = e.FromAgent
			}
			if e.ToAgent != "" && e.ToAgent != id {
				row["to"] = e.ToAgent
			}
			if sentence, ok := domain.ParticipantFactSentenceOf(e.Kind, e.Payload); ok {
				row["preview"] = sentence
			} else {
				row["preview"] = preview(scrubBudget(e.Payload))
			}
		}
		out = append(out, row)
	}
	st.retrying = !st.park.Final() && len(wakes) > 0
	return out, st, nil
}

// lastExchange is the error (or the model) of the agent's newest recorded
// model call: the rejected request is the evidence of most parks.
func (r *run) lastExchange(ctx context.Context, id string) (map[string]any, bool) {
	if r.e.cfg.Artifacts == nil {
		return nil, false
	}
	arts, err := r.e.cfg.Artifacts.List(ctx, r.agent.SessionID)
	if err != nil {
		return nil, false
	}
	var xs []domain.Artifact
	for _, a := range arts {
		if a.Mime == domain.ExchangeMIME {
			xs = append(xs, a)
		}
	}
	sort.SliceStable(xs, func(i, j int) bool { return xs[i].CreatedAt.After(xs[j].CreatedAt) })
	if len(xs) > supervisorExchangeScan {
		xs = xs[:supervisorExchangeScan]
	}
	var newest *domain.Exchange
	for _, a := range xs {
		art, data, err := r.e.cfg.Artifacts.Get(ctx, r.agent.SessionID, a.Ref)
		if err != nil {
			continue
		}
		x, err := domain.DecodeExchange(art, data)
		if err != nil || x.AgentID != id {
			continue
		}
		if newest == nil || x.At.After(newest.At) {
			c := x
			newest = &c
		}
	}
	if newest == nil {
		return nil, false
	}
	out := map[string]any{"ref": newest.Ref, "purpose": newest.Purpose, "epoch": newest.Epoch}
	if newest.Served != nil {
		out["model"] = newest.Served.Model
	}
	if newest.Error != nil {
		out["error"] = map[string]any{"code": newest.Error.Code, "reason": newest.Error.Reason}
	} else {
		out["error"] = nil
	}
	return out, true
}

// childrenOf is the inspected agent's children block: one entry each.
func (r *run) childrenOf(ctx context.Context, a domain.Agent) []map[string]any {
	out := []map[string]any{}
	if r.e.cfg.Agents == nil {
		return out
	}
	rows, err := r.e.cfg.Agents.ListAgents(ctx, a.SessionID)
	if err != nil {
		return out
	}
	for _, c := range rows {
		if c.ParentID != a.ID {
			continue
		}
		out = append(out, map[string]any{"agent_id": c.ID, "template": templateName(c.DefinitionURN), "status": string(c.Status), "parked": c.Status == domain.AgentParked, "turns": c.TurnCount})
	}
	return out
}

// budgetKey says whether a payload key carries a budget number.
func budgetKey(k string) bool {
	return strings.HasSuffix(k, "_micros") || k == "micros" || k == "overage_pct" || k == "cost" || k == "costs"
}

// scrubBudget removes every budget number from a JSON document (§10.3);
// a document that is not JSON is returned as is.
func scrubBudget(raw json.RawMessage) json.RawMessage {
	var v any
	if len(raw) == 0 || json.Unmarshal(raw, &v) != nil {
		return raw
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case map[string]any:
			for k, vv := range t {
				if budgetKey(k) {
					delete(t, k)
					continue
				}
				t[k] = walk(vv)
			}
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
		}
		return x
	}
	out, err := json.Marshal(walk(v))
	if err != nil {
		return raw
	}
	return out
}

// preview is a payload's first supervisorPreviewChars characters.
func preview(raw json.RawMessage) string {
	s := payloadText(raw)
	if utf8.RuneCountInString(s) <= supervisorPreviewChars {
		return s
	}
	runes := []rune(s)
	return string(runes[:supervisorPreviewChars]) + "…"
}

// supervisorDiagnosis stages the supervisor.diagnosis event with the call.
func (r *run) supervisorDiagnosis(ctx context.Context, call domain.ToolCall, in domain.SupervisorDiagnosisPayload) (json.RawMessage, error) {
	in.Summary, in.Action, in.AgentID = strings.TrimSpace(in.Summary), strings.TrimSpace(in.Action), strings.TrimSpace(in.AgentID)
	if in.Summary == "" {
		return nil, fmt.Errorf("summary is required")
	}
	if !contains(domain.SupervisorCauses(), in.Cause) {
		in.Cause = "unknown"
	}
	in.By = r.agent.ID
	r.b.stageCallEvent(call, domain.LedgerEventSupervisorDiagnosis, in)
	return mustJSON(map[string]any{"recorded": true, "cause": in.Cause}), nil
}

// supervisorNote writes supervisor:<cause>:<n> as an app note through the memory
// module (the app must declare uses.memory with the scope app/all): the
// next number of that cause, or, past MaxSupervisorNotesPerCause, the oldest
// one's key. The write is idempotent on the call's id.
func (r *run) supervisorNote(ctx context.Context, call domain.ToolCall, cause, text string) (json.RawMessage, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("text is required")
	}
	if !contains(domain.SupervisorCauses(), cause) {
		cause = "unknown"
	}
	if r.e.cfg.Modules == nil {
		return nil, fmt.Errorf("notes are not available on this node")
	}
	r.supervisor.noteMu.Lock()
	defer r.supervisor.noteMu.Unlock()
	raw, err := r.e.cfg.Modules.CallMethod(ctx, r.agent, "memory", "list", "", mustJSON(map[string]string{"scope": supervisorNoteScope}))
	if err != nil {
		return nil, toolErr(err)
	}
	var listed struct {
		Notes []struct {
			Key       string    `json:"key"`
			UpdatedAt time.Time `json:"updated_at"`
		} `json:"notes"`
	}
	if err := json.Unmarshal(raw, &listed); err != nil {
		return nil, err
	}
	prefix := domain.SupervisorNotePrefix + cause + ":"
	type note struct {
		key string
		at  time.Time
	}
	var mine []note
	next := 1
	for _, n := range listed.Notes {
		rest, found := strings.CutPrefix(n.Key, prefix)
		if !found {
			continue
		}
		mine = append(mine, note{n.Key, n.UpdatedAt})
		if k, err := strconv.Atoi(rest); err == nil && k >= next {
			next = k + 1
		}
	}
	key := prefix + strconv.Itoa(next)
	if len(mine) >= MaxSupervisorNotesPerCause {
		sort.SliceStable(mine, func(i, j int) bool { return mine[i].at.Before(mine[j].at) })
		key = mine[0].key
	}
	if _, err := r.e.cfg.Modules.CallMethod(ctx, r.agent, "memory", "write", call.ID(), mustJSON(map[string]string{"key": key, "text": text, "scope": supervisorNoteScope})); err != nil {
		return nil, toolErr(err)
	}
	return mustJSON(map[string]any{"key": key, "written": true}), nil
}

// supervisorNoteScope is where the supervisor's notes live: every session of the
// app reads them.
const supervisorNoteScope = domain.SupervisorNoteScope

// supervisorAction stages the supervisor.action event with the call.
func (r *run) supervisorAction(ctx context.Context, call domain.ToolCall, p domain.SupervisorActionPayload) {
	p.By = r.agent.ID
	r.b.stageCallEvent(call, domain.LedgerEventSupervisorAction, p)
}

// supervisorSteer stages a peer message from the supervisor to any open agent of
// its session (the supervisor holds domain.AddressSession, which reaches anyone).
func (r *run) supervisorSteer(ctx context.Context, call domain.ToolCall, id, text string) (json.RawMessage, error) {
	if text == "" {
		return nil, fmt.Errorf("text is required")
	}
	a, err := r.supervisorTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.ID == r.agent.ID {
		return nil, fmt.Errorf("that is your own id")
	}
	if a.Status == domain.AgentClosed || a.Status == domain.AgentClosing {
		return nil, fmt.Errorf("%s is %s: it will not read steering", a.ID, a.Status)
	}
	now := r.e.cfg.Clock.Now()
	m := domain.Message{ID: r.e.cfg.IDs.NewID(), SessionID: r.agent.SessionID, ToAgent: a.ID, FromAgent: r.agent.ID, Kind: domain.KindPeerMsg,
		Payload: mustJSON(map[string]string{"text": text, "from": "supervisor"}), DeliverAt: now, CreatedAt: now}
	r.b.stageWith(call, func(s *effects) { s.sends = append(s.sends, domain.MessageSend(m)) })
	r.supervisorAction(ctx, call, domain.SupervisorActionPayload{Action: domain.SupervisorActionSteer, AgentID: a.ID, Text: text})
	out := map[string]any{"sent": true, "to": a.ID}
	if a.Status == domain.AgentParked {
		out["note"] = "this agent is parked and will not run again; steer its parent instead"
	}
	return mustJSON(out), nil
}

// supervisorTerminate closes a parked agent's subtree with the call's result.
func (r *run) supervisorTerminate(ctx context.Context, call domain.ToolCall, id, reason string) (json.RawMessage, error) {
	a, err := r.supervisorTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.ID == r.agent.ID {
		return nil, fmt.Errorf("that is your own id")
	}
	if a.Status == domain.AgentClosed || a.Status == domain.AgentClosing {
		return mustJSON(map[string]any{"already": string(a.Status), "agent_id": a.ID}), nil
	}
	if a.Status != domain.AgentParked {
		return nil, fmt.Errorf("%s is not parked; the supervisor terminates only parked agents", a.ID)
	}
	r.b.stageWith(call, func(s *effects) { s.sends = append(s.sends, domain.TerminateSend(a.ID)) })
	r.supervisorAction(ctx, call, domain.SupervisorActionPayload{Action: domain.SupervisorActionTerminate, AgentID: a.ID, Reason: reason})
	return mustJSON(map[string]any{"terminated": a.ID}), nil
}

// supervisorReply writes a reply on a parked root's stream, attributed to the
// supervisor: at the root's epoch, under an idx above the root's own
// (domain.SupervisorOutboxIdxBase plus the supervisor replies already there).
func (r *run) supervisorReply(ctx context.Context, call domain.ToolCall, id, text string) (json.RawMessage, error) {
	if text == "" {
		return nil, fmt.Errorf("text is required")
	}
	a, err := r.supervisorTarget(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.ParentID != "" || a.ID == r.agent.ID {
		return nil, fmt.Errorf("%s is not a root of this session: the supervisor answers only for a parked root", a.ID)
	}
	if a.Status != domain.AgentParked {
		return nil, fmt.Errorf("%s is not parked: it answers for itself", a.ID)
	}
	// An entry of the root's outbox: its Gateway delivers it, at its position.
	e := domain.OutboxEvent{AgentID: a.ID, Kind: "reply",
		Payload: mustJSON(map[string]string{"text": text, "by": "supervisor"})}
	r.b.stageWith(call, func(s *effects) { s.foreign = append(s.foreign, domain.OutboxSend(e)) })
	r.supervisorAction(ctx, call, domain.SupervisorActionPayload{Action: domain.SupervisorActionReply, AgentID: a.ID, Text: text})
	return mustJSON(map[string]any{"replied": true, "agent_id": a.ID}), nil
}

// capReachedWords is a cap_reached entry in words, never numbers (§10.3):
// which counter, whose cap, and what it does.
func capReachedWords(raw json.RawMessage) string {
	r, ok := domain.CapReachedOf(raw)
	if !ok {
		return "a cap was reached"
	}
	whose := "the session's"
	if r.Actor != "" {
		whose = fmt.Sprintf("%s's %s", r.Actor, r.Scope)
	}
	if r.Turn {
		return fmt.Sprintf("the turn reached its %s limit and was ended", r.Counter)
	}
	if r.Counter == domain.CounterSteps && r.Scope == domain.CapSession && r.Action == domain.CapTell {
		// the steps cap's notice to the entry root (model.md §2.7)
		return "the session has reached its step limit: save what matters, wrap up and end the session now (end_session, naming a successor to go on in a new session); a little later it is paused"
	}
	return fmt.Sprintf("%s cap on %s was reached (%s)", whose, r.Counter, r.Action)
}

// windowSupervisor is the supervisor's mode (§7.8), in words (a window source).
func windowSupervisor(_ context.Context, r *run, w *window) {
	if line := r.supervisorTail(); line != "" {
		w.items = append(w.items, domain.SystemText(line))
	}
}
