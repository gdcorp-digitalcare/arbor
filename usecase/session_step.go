package usecase

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
)

// view/ledger/{step} (docs/2026-11-08-design-console-views.md §5 "the step's drawer"): one
// step of the session whole, a ledger reader's as view/ledger is. The
// step's row as view/ledger gives it; what it consumed and what it sent
// with their payloads; the calls it recorded with their arguments and
// their results (a result a later step of the actor recorded, when the
// read after the step holds it); its model calls, each with the model,
// the provider record and the API, the tokens, the cost and, from the
// call's exchange, its latency and purpose; its state's hash, whether it
// changed it, and the document when it is still the actor's; its notes;
// what it recorded, raw. Every row is the ledger read's, under the
// caller's read filter.
//
// A step is numbered across the session, which no store answers: the
// view reads the ledger from its start, counting steps, to the one asked
// for, then the rows after it its calls' results may be among.

// StepResultReach is how many ledger rows after a step's write the step
// view reads for its calls' results.
const StepResultReach = 1000

// stepScanPage is the ledger rows each read of the step view's scan asks
// for.
const stepScanPage = 1000

// StepConsumed is a message the step consumed, whole.
type StepConsumed struct {
	LedgerConsumed
	Pos     int64           `json:"pos"`
	At      time.Time       `json:"at"`
	Payload json.RawMessage `json:"payload"`
}

// StepSent is a thing the step sent, whole.
type StepSent struct {
	LedgerSent
	At      time.Time       `json:"at"`
	Payload json.RawMessage `json:"payload"`
}

// StepCall is a tool call the step recorded: where it stands (as
// view/ledger's), its arguments, and its result with the session step
// that recorded it when the read holds it; its attempts when its retry
// made more than one.
type StepCall struct {
	Tool       string               `json:"tool"`
	CallID     string               `json:"call_id"`
	State      string               `json:"state"`
	Open       bool                 `json:"open,omitempty"`
	Arguments  json.RawMessage      `json:"arguments"`
	Result     json.RawMessage      `json:"result,omitempty"`
	ResultStep int64                `json:"result_step,omitempty"`
	Attempts   []domain.ToolAttempt `json:"attempts,omitempty"`
}

// StepModelCall is a model call the step recorded: the model as served,
// the fleet's provider record its config named (absent for a config that
// says everything itself) and the API that served it, its tokens and
// cost, its exchange's ref, and from the exchange its latency and purpose
// (absent when the exchange is not kept or not readable).
type StepModelCall struct {
	Model      string        `json:"model"`
	Provider   string        `json:"provider,omitempty"`
	API        string        `json:"api,omitempty"`
	Tokens     *domain.Usage `json:"tokens,omitempty"`
	CostMicros int64         `json:"cost_micros"`
	Priced     bool          `json:"priced"`
	Exchange   string        `json:"exchange,omitempty"`
	LatencyMS  *int64        `json:"latency_ms,omitempty"`
	Purpose    string        `json:"purpose,omitempty"`
}

// StepState is what the step did to its actor's state: whether it
// changed it, the hash it became (the step's arbor.state note) and the
// document (kept by its hash in the session's home, StateDocs; the actor
// row's when it is still that one, with the release that wrote it); the
// state before the step (the note's before, with its document) and the
// merge patch (RFC 7386) from it to the step's, when the step changed it.
// A diff is omitted past StateDiffMax on either side (DiffOmitted
// too_large) or when a side is not JSON (not_json); DiffExact is false
// when a merge patch cannot say the change (a member set to null).
type StepState struct {
	Changed     bool             `json:"changed"`
	SHA256      string           `json:"sha256,omitempty"`
	Document    json.RawMessage  `json:"document,omitempty"`
	Release     string           `json:"release,omitempty"`
	Before      *StepStateBefore `json:"before,omitempty"`
	Diff        json.RawMessage  `json:"diff,omitempty"`
	DiffExact   bool             `json:"diff_exact,omitempty"`
	DiffOmitted string           `json:"diff_omitted,omitempty"`
}

// StepStateBefore is the actor's state before a step: its hash and, when
// kept, its document.
type StepStateBefore struct {
	SHA256   string          `json:"sha256"`
	Document json.RawMessage `json:"document,omitempty"`
}

// StepNote is one of the step's notes: its type and body.
type StepNote struct {
	Type string          `json:"type"`
	Body json.RawMessage `json:"body"`
}

// SessionStepView is view/ledger/{step}.
type SessionStepView struct {
	AsOf   time.Time      `json:"as_of"`
	Head   SessionHead    `json:"head"`
	Labels []SessionLabel `json:"labels"`
	Steps  SessionSteps   `json:"steps"`
	Row    LedgerRow      `json:"row"`
	// Names is every actor of the session by id (S3); Roster the actors in
	// tree order with their kinds (S4).
	Names    map[string]string `json:"names"`
	Roster   []RosterActor     `json:"roster"`
	Consumed []StepConsumed    `json:"consumed"`
	Sent     []StepSent        `json:"sent"`
	Calls    []StepCall        `json:"calls"`
	Model    []StepModelCall   `json:"model"`
	State    StepState         `json:"state"`
	Notes    []StepNote        `json:"notes"`
	// HTTP is the step's outbound HTTP calls (arbor:http), each with its
	// exchange's ref (GET …/http-exchanges/{ref}: the request and response
	// as recorded, redacted).
	HTTP     []StepHTTPCall  `json:"http"`
	Recorded json.RawMessage `json:"recorded"`
}

// StepHTTPCall is one outbound HTTP call a step recorded (arbor:http):
// its exchange's ref, the endpoint by name, the method and path, how long
// it took, the response's status or the failure, the mode of an intercept
// that answered it; In says where it was recorded: step (a host entry of
// the step's own, a receive's or a hook's call) or tool (an http.exchange
// event of the step's write, at Pos: a call a tool made).
type StepHTTPCall struct {
	Ref         string                `json:"ref,omitempty"`
	Endpoint    string                `json:"endpoint"`
	Method      string                `json:"method"`
	Path        string                `json:"path"`
	LatencyMS   int64                 `json:"latency_ms"`
	Status      int                   `json:"status,omitempty"`
	Error       *domain.ExchangeError `json:"error,omitempty"`
	Intercepted string                `json:"intercepted,omitempty"`
	In          string                `json:"in"`
	Pos         int64                 `json:"pos,omitempty"`
}

// httpExchangeEvent is the event kind a tool's arbor:http call is recorded
// as (script.HostCalls.Record: "<module name>.exchange").
var httpExchangeEvent = strings.TrimPrefix(domain.HTTPModule, domain.HostModulePrefix) + ".exchange"

// httpCallOf reads one arbor:http record (a host entry, or an
// http.exchange event's payload); false for anything else.
func httpCallOf(raw json.RawMessage) (StepHTTPCall, bool) {
	var e struct {
		Role        string                `json:"role"`
		Module      string                `json:"module"`
		Endpoint    string                `json:"endpoint"`
		Method      string                `json:"method"`
		Path        string                `json:"path"`
		MS          int64                 `json:"ms"`
		Exchange    string                `json:"exchange"`
		Error       *domain.ExchangeError `json:"error"`
		Intercepted string                `json:"intercepted"`
		Result      *struct {
			Status int `json:"status"`
		} `json:"result"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Role != "host" || e.Module != domain.HTTPModule {
		return StepHTTPCall{}, false
	}
	out := StepHTTPCall{Ref: e.Exchange, Endpoint: e.Endpoint, Method: e.Method, Path: e.Path, LatencyMS: e.MS, Error: e.Error, Intercepted: e.Intercepted, In: "step"}
	if e.Result != nil {
		out.Status = e.Result.Status
	}
	return out, true
}

// httpCallsOf is the arbor:http calls of a step's entries (its host
// entries), in order.
func httpCallsOf(entries json.RawMessage) []StepHTTPCall {
	var raws []json.RawMessage
	if json.Unmarshal(entries, &raws) != nil {
		return nil
	}
	var out []StepHTTPCall
	for _, raw := range raws {
		if c, ok := httpCallOf(raw); ok {
			out = append(out, c)
		}
	}
	return out
}

// httpEventCall is a tool's arbor:http call, an http.exchange event row;
// false for any other row.
func httpEventCall(e domain.LedgerEntry) (StepHTTPCall, bool) {
	if e.Entry != domain.EntryEvent || e.Kind != httpExchangeEvent {
		return StepHTTPCall{}, false
	}
	c, ok := httpCallOf(e.Payload)
	c.In, c.Pos = "tool", e.Pos
	return c, ok
}

// Step runs view/ledger/{step} for the caller: step is the session step,
// counted from 1.
func (u SessionViews) Step(ctx context.Context, c domain.Caller, step int64) (SessionStepView, error) {
	if step < 1 {
		return SessionStepView{}, domain.Invalid("step is a session step", domain.FieldDetail("step", "range", "1.."))
	}
	if u.Get == nil || u.ReadLedger == nil {
		return SessionStepView{}, domain.New("unavailable.views", "this node serves no session views")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionStepView{}, err
	}
	count := r.get.Session.Meter.Get(domain.CounterSteps)
	if step > count {
		return SessionStepView{}, domain.NotFound("step", strconv.FormatInt(step, 10))
	}
	// never lagging: the drawer of a step the session just made is there
	all, book, _, err := u.ledgerBook(ctx, c, r, false, 0, nil)
	if err != nil {
		return SessionStepView{}, err
	}
	write, after, sentBy, err := u.inMemory(all).stepWrite(ctx, c, step)
	if err != nil {
		return SessionStepView{}, err
	}
	var at domain.LedgerEntry
	for _, e := range write {
		if e.Entry == domain.EntryStep && e.Step != nil {
			at = e // the write's step is the one asked for: the scan cut the write at it
		}
	}
	if at.Step == nil {
		return SessionStepView{}, domain.NotFound("step", strconv.FormatInt(step, 10))
	}
	out := SessionStepView{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: count},
		Names: map[string]string{}, Roster: []RosterActor{}, Consumed: []StepConsumed{}, Sent: []StepSent{}, Calls: []StepCall{}, Model: []StepModelCall{}, Notes: []StepNote{}, HTTP: []StepHTTPCall{}, Recorded: at.Step.Entries}
	out.HTTP = append(out.HTTP, httpCallsOf(at.Step.Entries)...)
	for _, e := range write {
		if e.Pos > at.Pos && e.FromAgent == at.Step.AgentID {
			if c, ok := httpEventCall(e); ok {
				out.HTTP = append(out.HTTP, c)
			}
		}
	}
	if len(out.Recorded) == 0 {
		out.Recorded = json.RawMessage(`null`)
	}
	rows := r.ledgerRows(write, map[int64]int64{at.Pos: step})
	for _, row := range rows {
		if row.Pos == at.Pos {
			out.Row = row
		}
	}
	if l, ok := book.linkOf(step); ok {
		out.Row.Activity = &l
	}
	fillSpeakers([]LedgerRow{out.Row}, all, r.get.Session.Participants)
	for _, a := range r.get.Agents {
		out.Names[a.ID] = a.DisplayName()
	}
	out.Roster = r.roster()
	for i, c := range out.Row.Consumed {
		if c.FromStep == 0 {
			out.Row.Consumed[i].FromStep = sentBy[c.Seq]
		}
	}

	// what it consumed and sent, whole, as the journal shows them to the
	// caller (shownPayload: the ledger's previews read the same)
	byPos := map[int64]domain.LedgerEntry{}
	bySeq := map[int64]domain.LedgerEntry{}
	for _, e := range write {
		byPos[e.Pos] = e
		if e.Entry == "processed" {
			bySeq[e.Seq] = e
		}
	}
	for _, x := range out.Row.Consumed {
		e := bySeq[x.Seq]
		out.Consumed = append(out.Consumed, StepConsumed{LedgerConsumed: x, Pos: e.Pos, At: e.At, Payload: shownPayload(r.c, e)})
	}
	for _, x := range out.Row.Sent {
		e := byPos[x.Pos]
		out.Sent = append(out.Sent, StepSent{LedgerSent: x, At: e.At, Payload: shownPayload(r.c, e)})
	}

	// the calls, with their results here or in a later step of the actor's
	var items []domain.Item
	_ = json.Unmarshal(at.Step.Entries, &items)
	results := map[string]domain.Item{}
	resultStep := map[string]int64{}
	for _, it := range items {
		if it.Type == domain.ItemFunctionCallResult {
			results[it.CallID], resultStep[it.CallID] = it, step
		}
	}
	n := step
	for _, e := range after {
		if e.Entry != domain.EntryStep || e.Step == nil {
			continue
		}
		n++
		if e.Step.AgentID != at.Step.AgentID {
			continue
		}
		var later []domain.Item
		_ = json.Unmarshal(e.Step.Entries, &later)
		for _, it := range later {
			if _, ok := results[it.CallID]; it.Type == domain.ItemFunctionCallResult && !ok {
				results[it.CallID], resultStep[it.CallID] = it, n
			}
		}
	}
	states := map[string]LedgerCall{}
	for _, lc := range out.Row.Calls {
		states[lc.CallID] = lc
	}
	for _, it := range items {
		if it.Type != domain.ItemFunctionCall {
			continue
		}
		lc := states[it.CallID]
		call := StepCall{Tool: it.Name, CallID: it.CallID, State: lc.State, Open: lc.Open, Arguments: json.RawMessage(nonEmpty(it.Arguments))}
		if res, ok := results[it.CallID]; ok {
			call.Result, call.ResultStep = rawOrNull(res.Output), resultStep[it.CallID]
			if call.State == "held" && !call.Open {
				call.State = "done" // answered in a later step (S5)
			}
			if res.Arbor != nil {
				call.Attempts = res.Arbor.Attempts
			}
		}
		out.Calls = append(out.Calls, call)
	}

	// the model calls
	served := providersOf(at.Step.Entries)
	for _, mc := range domain.StepCallsOf(at.Step.Entries, at.Step.Notes) {
		if mc.Kind != domain.CostKindLLM {
			continue
		}
		s := served[mc.Name]
		m := StepModelCall{Model: mc.Name, Provider: s.Record, API: s.Provider, Tokens: mc.Usage, CostMicros: mc.Cost.Total, Priced: mc.Cost.Priced, Exchange: mc.Exchange}
		if mc.Exchange != "" && u.Exchange != nil {
			if x, err := u.Exchange(ctx, c, mc.Exchange); err == nil {
				ms := x.LatencyMS
				m.LatencyMS, m.Purpose = &ms, x.Purpose
			}
		}
		out.Model = append(out.Model, m)
	}

	// the state, the notes
	if ch, ok := domain.StateChangeOf(at.Step.Notes); ok {
		if out.State, err = u.stepState(ctx, r, at.Step.AgentID, ch); err != nil {
			return SessionStepView{}, err
		}
	}
	for _, note := range at.Step.Notes {
		out.Notes = append(out.Notes, StepNote{Type: note.Type, Body: rawOrNull(note.Body)})
	}
	return out, nil
}

// stepState is the drawer's state part of a step whose note says ch: the
// documents by their hashes (StateDocs), the actor row's when the step's
// is the actor's still, and the diff from before.
func (u SessionViews) stepState(ctx context.Context, r sessionRead, agent string, ch domain.StateChange) (StepState, error) {
	out := StepState{Changed: ch.Changed, SHA256: ch.SHA256}
	doc := func(sha string) (json.RawMessage, error) {
		if a, ok := r.byID[agent]; ok && len(a.State) > 0 && domain.StateHash(a.State) == sha {
			return a.State, nil
		}
		if u.States == nil {
			return nil, nil
		}
		d, _, err := u.States(ctx, r.get.Session, sha)
		return d, err
	}
	var err error
	if out.Document, err = doc(ch.SHA256); err != nil {
		return StepState{}, err
	}
	if a, ok := r.byID[agent]; ok && len(a.State) > 0 && domain.StateHash(a.State) == ch.SHA256 {
		out.Release = a.StateRelease
	}
	if !ch.Changed || ch.Before == "" {
		return out, nil
	}
	out.Before = &StepStateBefore{SHA256: ch.Before}
	if out.Before.Document, err = doc(ch.Before); err != nil {
		return StepState{}, err
	}
	if len(out.Before.Document) > 0 && len(out.Document) > 0 {
		out.Diff, out.DiffExact, out.DiffOmitted = stateDiff(out.Before.Document, out.Document)
	}
	return out, nil
}

// stepWrite is the write that holds the session's step-th step (the rows
// from the write before it to its step's write end), the rows after it
// up to StepResultReach, and the session step that sent each message the
// scan passed (by its seq).
func (u SessionViews) stepWrite(ctx context.Context, c domain.Caller, step int64) (write, after []domain.LedgerEntry, sentBy map[int64]int64, err error) {
	sentBy = map[int64]int64{}
	var n, cur int64
	var curAgent string
	var pos int64
	found := false
	for {
		page, err := u.ReadLedger(ctx, c, ReadLedgerQuery{AfterPos: pos, Limit: stepScanPage})
		if err != nil {
			return nil, nil, nil, err
		}
		for _, e := range page.Entries {
			pos = e.Pos
			switch {
			case found && write != nil && len(after) < StepResultReach && writeEnded(write):
				after = append(after, e)
				continue
			case found && !writeEnded(write):
				write = append(write, e)
				continue
			case found:
				continue
			}
			write = append(write, e)
			switch {
			case e.Entry == domain.EntryStep && e.Step != nil:
				n++
				cur, curAgent = n, e.Step.AgentID
				found = n == step
			case e.Entry == "message" && e.FromAgent != "" && e.FromAgent == curAgent && cur > 0:
				sentBy[e.Seq] = cur
			}
			if e.ForkPoint && !found {
				write, cur, curAgent = nil, 0, ""
			}
		}
		if len(page.Entries) < stepScanPage || (found && (len(after) >= StepResultReach)) {
			break
		}
	}
	if !found {
		return nil, nil, sentBy, domain.NotFound("step", strconv.FormatInt(step, 10))
	}
	return write, after, sentBy, nil
}

// writeEnded says rows end at a write's end.
func writeEnded(rows []domain.LedgerEntry) bool {
	return len(rows) > 0 && rows[len(rows)-1].ForkPoint
}

func rawOrNull(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return json.RawMessage(`null`)
	}
	return raw
}
