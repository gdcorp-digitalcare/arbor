package usecase

import (
	"context"
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// view/diagnostics (docs/2026-11-08-design-console-views.md §6.1 "Session Diagnostics"): the
// session's turns as traces, its log lines, its model exchanges and its
// outbound deliveries, a ledger reader's. The turns and their spans are
// the trace read's (telemetry.TraceReader: this node's store alone, or a
// fleet's shared one, where a turn another node ran reads the same);
// the session steps, costs and exchanges are the ledger's tail
// (SessionViewTail rows); the lines page by the log reader's cursor.

// DiagnosticsQuery selects the log lines: after the cursor After, Limit
// of them (0: the log reader's default).
type DiagnosticsQuery struct {
	After string
	Limit int
}

// DiagActor is an actor for the rows and the logs' filter.
type DiagActor struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	Instanced bool   `json:"instanced"`
	// ParentID is the actor that spawned it; omitted on a root
	ParentID string `json:"parent_id,omitempty"`
}

// DiagCounts is the card's counts.
type DiagCounts struct {
	Turns       int   `json:"turns"`
	FailedTurns int   `json:"failed_turns"`
	P95MS       int64 `json:"p95_ms"`
	Logs        int   `json:"logs"`
	Warnings    int   `json:"warnings"`
	Errors      int   `json:"errors"`
	Exchanges   int   `json:"exchanges"`
}

// DiagTurn is one turn as its trace: its actor and epoch, when it began
// and how long it took, the session steps it committed and their cost,
// how it ended, the node that ran it. A turn the ledger says ended
// without its final step and that this node's store holds no span of (the
// node lost it, or another node ran it) is a row too, without a trace or
// a duration.
type DiagTurn struct {
	TraceID      string    `json:"trace_id,omitempty"`
	Agent        string    `json:"agent"`
	Actor        string    `json:"actor"`
	Epoch        int64     `json:"epoch"`
	StartedAt    time.Time `json:"started_at"`
	DurationMS   *int64    `json:"duration_ms,omitempty"`
	SessionSteps []int64   `json:"session_steps"`
	CostMicros   int64     `json:"cost_micros"`
	// Status is how the turn ended: ok (its final step, or a turn still
	// open at its last commit), the reason its turn_crashed row records
	// or its span's exit (crash, watchdog, lease_lost, stale, shutdown,
	// stopped), error (its span ended in error with no other word: a park
	// at max_retries), lost (the turn never ended: the turn that resumed
	// it wrote its record, and no span of it is here).
	Status string `json:"status"`
	// Error is a turn that did not end ok's words: its turn_crashed row's
	// error, else its span's status message.
	Error string `json:"error,omitempty"`
	Node  string `json:"node,omitempty"`
	Spans int    `json:"spans"`
	// TraceURL is the turn's trace in the exporter's tool (the node's
	// template with its trace id), when both are known.
	TraceURL string `json:"trace_url,omitempty"`
}

// The statuses of a turn that failed (DiagCounts.FailedTurns).
var failedTurnStatuses = map[string]bool{
	domain.TurnEndCrash: true, domain.TurnEndWatchdog: true, domain.TurnEndLeaseLost: true, domain.TurnEndStale: true,
	TurnStatusError: true, TurnStatusLost: true,
}

// A turn's statuses beside the TurnEnd reasons.
const (
	TurnStatusOK    = "ok"
	TurnStatusError = "error"
	TurnStatusLost  = "lost"
)

// turnStatus is how a turn this node ran ended: what its turn_crashed row
// says (crashed, when the tail holds one), else its span's exit, else
// error when its span ended in error, else ok.
func turnStatus(sp telemetry.Span, crashed *domain.TurnCrashedPayload) string {
	exit := sp.Attr(telemetry.KeyTurnExit)
	switch {
	case crashed != nil && crashed.Reason != "":
		return crashed.Reason
	case exit != "" && exit != "final":
		return exit
	case strings.EqualFold(sp.Status, "error"):
		return TurnStatusError
	}
	return TurnStatusOK
}

// turnError is a turn's error words: its turn_crashed row's error, else
// its span's status message, when it did not end ok.
func turnError(status string, sp telemetry.Span, crashed *domain.TurnCrashedPayload) string {
	switch {
	case status == TurnStatusOK:
		return ""
	case crashed != nil && crashed.Error != "":
		return crashed.Error
	}
	return sp.StatusMessage
}

// DiagLog is one log line with its session step.
type DiagLog struct {
	ID          string            `json:"id"`
	At          time.Time         `json:"at"`
	Level       string            `json:"level"`
	Agent       string            `json:"agent,omitempty"`
	Actor       string            `json:"actor,omitempty"`
	Msg         string            `json:"msg"`
	Epoch       int64             `json:"epoch,omitempty"`
	Step        int64             `json:"step,omitempty"`         // the step in its turn, as the line carries it
	SessionStep int64             `json:"session_step,omitempty"` // across the session, when the tail holds it
	Source      string            `json:"source,omitempty"`
	TraceID     string            `json:"trace_id,omitempty"`
	Attrs       map[string]string `json:"attrs"`
}

// DiagExchange is one model call a step recorded with its exchange ref
// (GET …/exchanges/{ref} reads it whole).
type DiagExchange struct {
	Ref         string        `json:"ref"`
	Kind        string        `json:"kind"` // model | http
	At          time.Time     `json:"at"`
	Agent       string        `json:"agent"`
	Actor       string        `json:"actor"`
	Epoch       int64         `json:"epoch"`
	SessionStep int64         `json:"session_step"`
	Model       string        `json:"model,omitempty"`
	Tokens      *domain.Usage `json:"tokens,omitempty"`
	CostMicros  int64         `json:"cost_micros"`
	// The exchange's outcome and address (S6): ok or error with its code
	// (an HTTP status, or the failure's code), its latency (an HTTP call's
	// as recorded, a model call's from its exchange when kept), an HTTP
	// call's method, endpoint and path, a model call's provider.
	Status    string `json:"status"`
	Code      string `json:"code,omitempty"`
	LatencyMS *int64 `json:"latency_ms,omitempty"`
	Method    string `json:"method,omitempty"`
	Endpoint  string `json:"endpoint,omitempty"`
	Path      string `json:"path,omitempty"`
	Provider  string `json:"provider,omitempty"`
}

// httpExchange is an HTTP call as a diagnostics exchange row.
func httpExchange(c StepHTTPCall, x DiagExchange) DiagExchange {
	x.Kind, x.Ref, x.Method, x.Endpoint, x.Path, x.Status = "http", c.Ref, c.Method, c.Endpoint, c.Path, "ok"
	ms := c.LatencyMS
	x.LatencyMS = &ms
	switch {
	case c.Error != nil:
		x.Status, x.Code = "error", c.Error.Code
	case c.Status >= 400:
		x.Status, x.Code = "error", strconv.Itoa(c.Status)
	case c.Status > 0:
		x.Code = strconv.Itoa(c.Status)
	}
	return x
}

// DiagDelivery is one outbound target's delivery of the session's stream.
type DiagDelivery struct {
	Ingress     string     `json:"ingress"`
	Target      string     `json:"target,omitempty"` // the URL as pinned (a reference stays one)
	Agent       string     `json:"agent"`
	Position    int64      `json:"position"`
	Delivered   int64      `json:"delivered"`
	Attempts    int        `json:"attempts"`
	DeadLetters int64      `json:"dead_letters"`
	LastAt      *time.Time `json:"last_at,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// DiagNext is the log lines' cursor to read on from.
type DiagNext struct {
	After string `json:"after"`
}

// SessionDiagnostics is view/diagnostics.
type SessionDiagnostics struct {
	AsOf       time.Time      `json:"as_of"`
	Head       SessionHead    `json:"head"`
	Labels     []SessionLabel `json:"labels"`
	Steps      SessionSteps   `json:"steps"`
	Actors     []DiagActor    `json:"actors"`
	Counts     DiagCounts     `json:"counts"`
	Turns      []DiagTurn     `json:"turns"`
	Logs       []DiagLog      `json:"logs"`
	Exchanges  []DiagExchange `json:"exchanges"`
	Deliveries []DiagDelivery `json:"deliveries"`
	// Exporter is the trace tool the node's spans are exported to, when
	// the node names one (--trace-url-template): Open in trace tool.
	Exporter *DiagExporter `json:"exporter,omitempty"`
	Next     *DiagNext     `json:"next,omitempty"`
}

// DiagExporter is the node's trace link: TraceURL a template with
// {trace_id} where a trace's id goes, as the node's config says it.
type DiagExporter struct {
	TraceURL string `json:"trace_url"`
}

// TraceIDPlaceholder is where a trace's id goes in the node's trace URL
// template (--trace-url-template).
const TraceIDPlaceholder = "{trace_id}"

// DiagSpan is one span of a turn's trace: its subject (the tool, the
// model, the message kind), its start from the trace's first span and its
// length, its status, the session step a step span committed.
type DiagSpan struct {
	SpanID      string            `json:"span_id"`
	ParentID    string            `json:"parent_id,omitempty"`
	Name        string            `json:"name"`
	Subject     string            `json:"subject,omitempty"`
	StartMS     int64             `json:"start_ms"`
	DurationMS  int64             `json:"duration_ms"`
	Status      string            `json:"status"`
	Error       string            `json:"error,omitempty"` // the status's message, a span in error's words
	SessionStep int64             `json:"session_step,omitempty"`
	Attributes  map[string]string `json:"attributes"`
}

// DiagTrace is view/diagnostics/turns/{trace_id}.
type DiagTrace struct {
	TraceID string     `json:"trace_id"`
	Spans   []DiagSpan `json:"spans"`
}

// stepKey is a step by its actor, turn and step in the turn.
type stepKey struct {
	agent string
	epoch int64
	step  int
}

// diagTail is the tail's steps indexed for the telemetry's facets.
type diagTail struct {
	byStep  map[stepKey]int64     // -> session step
	byTurn  map[[2]string][]int64 // agent, epoch -> session steps
	costs   map[[2]string]int64   // agent, epoch -> cost
	firstAt map[[2]string]time.Time
	// crashes is the turn_crashed rows by the turn they record (agent,
	// epoch), with when they were written
	crashes map[[2]string]domain.TurnCrashedPayload
	crashAt map[[2]string]time.Time
	entries []domain.LedgerEntry
	steps   map[int64]int64
}

func (u SessionViews) diagTail(ctx context.Context, c domain.Caller, r sessionRead) (diagTail, error) {
	t := diagTail{byStep: map[stepKey]int64{}, byTurn: map[[2]string][]int64{}, costs: map[[2]string]int64{}, firstAt: map[[2]string]time.Time{},
		crashes: map[[2]string]domain.TurnCrashedPayload{}, crashAt: map[[2]string]time.Time{}}
	rows, err := u.window(ctx, c, r.get.Head+1, SessionViewTail)
	if err != nil {
		return t, err
	}
	t.entries, t.steps = rows, numberSteps(rows, r.get.Session.Meter.Get(domain.CounterSteps))
	for _, e := range rows {
		if e.Entry == domain.EntryEvent && e.Kind == domain.LedgerEventTurnCrashed {
			var p domain.TurnCrashedPayload
			if json.Unmarshal(e.Payload, &p) == nil && e.FromAgent != "" {
				k := [2]string{e.FromAgent, strconv.FormatInt(p.Epoch, 10)}
				t.crashes[k], t.crashAt[k] = p, e.At
			}
		}
		if e.Entry != domain.EntryStep || e.Step == nil {
			continue
		}
		n := t.steps[e.Pos]
		t.byStep[stepKey{e.Step.AgentID, e.Step.Epoch, e.Step.Step}] = n
		k := [2]string{e.Step.AgentID, strconv.FormatInt(e.Step.Epoch, 10)}
		if _, ok := t.firstAt[k]; !ok {
			t.firstAt[k] = e.At
		}
		t.byTurn[k] = append(t.byTurn[k], n)
		t.costs[k] += e.Step.Meter.Get(domain.CounterCostMicros)
	}
	return t, nil
}

// Diagnostics runs view/diagnostics for the caller, resolved against the
// session.
func (u SessionViews) Diagnostics(ctx context.Context, c domain.Caller, q DiagnosticsQuery) (SessionDiagnostics, error) {
	if u.Get == nil || u.ReadLedger == nil {
		return SessionDiagnostics{}, domain.New("unavailable.views", "this node serves no session views")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return SessionDiagnostics{}, err
	}
	tail, err := u.diagTail(ctx, c, r)
	if err != nil {
		return SessionDiagnostics{}, err
	}
	r.tail = tail.entries
	out := SessionDiagnostics{AsOf: r.now, Head: r.head(), Labels: r.labels(), Steps: SessionSteps{Count: r.get.Session.Meter.Get(domain.CounterSteps)},
		Actors: []DiagActor{}, Turns: []DiagTurn{}, Logs: []DiagLog{}, Exchanges: []DiagExchange{}, Deliveries: []DiagDelivery{}}
	for _, a := range r.actors(false) {
		out.Actors = append(out.Actors, DiagActor{ID: a.ID, Name: a.Name, Kind: a.Kind, Instanced: a.Instanced, ParentID: a.ParentID})
	}
	name := func(id string) string {
		if a, ok := r.byID[id]; ok {
			return a.DisplayName()
		}
		return ""
	}

	if u.Spans != nil {
		spans, err := u.Spans(ctx, telemetry.TraceQuery{SessionID: r.get.Session.ID})
		if err != nil {
			return SessionDiagnostics{}, err
		}
		count := map[string]int{}
		for _, sp := range spans {
			count[sp.TraceID]++
		}
		var durations []int64
		seen := map[[2]string]bool{}
		for _, sp := range spans {
			if sp.Name != "arbor.turn" {
				continue
			}
			agent := sp.Attr(telemetry.KeyAgentID)
			epoch, _ := strconv.ParseInt(sp.Attr(telemetry.KeyTurnEpoch), 10, 64)
			k := [2]string{agent, strconv.FormatInt(epoch, 10)}
			d := max(sp.End.Sub(sp.Start).Milliseconds(), 0)
			var crashed *domain.TurnCrashedPayload
			if p, ok := tail.crashes[k]; ok && !seen[k] {
				crashed = &p // the turn the row records; a resumed epoch's later claims ended on their own
			}
			seen[k] = true
			t := DiagTurn{TraceID: sp.TraceID, Agent: agent, Actor: name(agent), Epoch: epoch, StartedAt: sp.Start, DurationMS: &d,
				SessionSteps: tail.byTurn[k], CostMicros: tail.costs[k], Status: turnStatus(sp, crashed), Node: sp.Attr(telemetry.KeyNodeID), Spans: count[sp.TraceID]}
			t.Error = turnError(t.Status, sp, crashed)
			if t.SessionSteps == nil {
				t.SessionSteps = []int64{}
			}
			durations = append(durations, d)
			out.Turns = append(out.Turns, t)
		}
		// the turns the ledger says ended without their final step that no
		// span here shows: lost (the turn that resumed it wrote its record),
		// or ended on another node as its row says
		for k, p := range tail.crashes {
			if seen[k] {
				continue
			}
			at, ok := tail.firstAt[k]
			if !ok {
				at = tail.crashAt[k]
			}
			t := DiagTurn{Agent: k[0], Actor: name(k[0]), Epoch: p.Epoch, StartedAt: at, SessionSteps: tail.byTurn[k], CostMicros: tail.costs[k], Status: p.Reason, Error: p.Error}
			if p.Recorded != domain.TurnCrashedMarked {
				t.Status = TurnStatusLost
			}
			if t.SessionSteps == nil {
				t.SessionSteps = []int64{}
			}
			out.Turns = append(out.Turns, t)
		}
		for _, t := range out.Turns {
			if failedTurnStatuses[t.Status] {
				out.Counts.FailedTurns++
			}
		}
		sort.SliceStable(out.Turns, func(i, j int) bool {
			if !out.Turns[i].StartedAt.Equal(out.Turns[j].StartedAt) {
				return out.Turns[i].StartedAt.Before(out.Turns[j].StartedAt)
			}
			return out.Turns[i].Agent+"/"+strconv.FormatInt(out.Turns[i].Epoch, 10) < out.Turns[j].Agent+"/"+strconv.FormatInt(out.Turns[j].Epoch, 10)
		})
		out.Counts.Turns = len(out.Turns)
		out.Counts.P95MS = p95(durations)
	}

	if u.Logs != nil {
		res, err := u.Logs(ctx, c, domain.LogQuery{SessionID: r.get.Session.ID, After: q.After, Limit: q.Limit})
		if err != nil {
			return SessionDiagnostics{}, err
		}
		for _, l := range res.Logs {
			dl := DiagLog{ID: l.ID, At: l.At, Level: l.Level, Agent: l.AgentID, Actor: name(l.AgentID), Msg: l.Msg, Epoch: l.Epoch, Step: l.Step,
				SessionStep: tail.byStep[stepKey{l.AgentID, l.Epoch, int(l.Step)}], Source: l.Source, TraceID: l.TraceID, Attrs: l.Attrs}
			if dl.Attrs == nil {
				dl.Attrs = map[string]string{}
			}
			switch l.Level {
			case "warn":
				out.Counts.Warnings++
			case "error":
				out.Counts.Errors++
			}
			out.Logs = append(out.Logs, dl)
		}
		out.Counts.Logs = len(out.Logs)
		// the lines follow on: the cursor to read on from, whenever a line
		// came (a log is a tail that grows)
		if len(res.Logs) > 0 && res.Next != "" {
			out.Next = &DiagNext{After: res.Next}
		}
	}

	var cur int64 // the session step of the write's step so far
	ended := false
	for _, e := range tail.entries {
		if ended {
			cur, ended = 0, false // a write ended at the row before
		}
		ended = e.ForkPoint
		if c, ok := httpEventCall(e); ok && c.Ref != "" {
			out.Exchanges = append(out.Exchanges, httpExchange(c, DiagExchange{At: e.At, Agent: e.FromAgent, Actor: name(e.FromAgent), Epoch: e.Epoch, SessionStep: cur}))
		}
		if e.Entry != domain.EntryStep || e.Step == nil {
			continue
		}
		cur = tail.steps[e.Pos]
		for _, c := range httpCallsOf(e.Step.Entries) {
			if c.Ref != "" {
				out.Exchanges = append(out.Exchanges, httpExchange(c, DiagExchange{At: e.At, Agent: e.Step.AgentID, Actor: name(e.Step.AgentID), Epoch: e.Step.Epoch, SessionStep: cur}))
			}
		}
		served := providersOf(e.Step.Entries)
		for _, call := range domain.StepCallsOf(e.Step.Entries, e.Step.Notes) {
			if call.Exchange == "" {
				continue
			}
			x := DiagExchange{Ref: call.Exchange, Kind: "model", At: e.At, Agent: e.Step.AgentID, Actor: name(e.Step.AgentID),
				Epoch: e.Step.Epoch, SessionStep: tail.steps[e.Pos], Model: call.Name, Tokens: call.Usage, CostMicros: call.Cost.Total, Status: "ok"}
			if s := served[call.Name]; s.Record != "" {
				x.Provider = s.Record
			} else {
				x.Provider = s.Provider
			}
			if u.Exchange != nil {
				if ex, err := u.Exchange(ctx, c, call.Exchange); err == nil {
					ms := ex.LatencyMS
					x.LatencyMS = &ms
				}
			}
			out.Exchanges = append(out.Exchanges, x)
		}
	}
	out.Counts.Exchanges = len(out.Exchanges)

	// the deliveries are an operator's (the outbound read's route is), so a
	// participant granted ledger.read reads the rest without them
	if u.Outbound != nil && c.Privileged() {
		res, err := u.Outbound(ctx, c)
		if err != nil && !domain.HasCode(err, "unavailable") {
			return SessionDiagnostics{}, err
		}
		for _, o := range res.Ingresses {
			out.Deliveries = append(out.Deliveries, DiagDelivery{Ingress: o.Ingress, Target: o.URL, Agent: o.Agent, Position: o.Position, Delivered: o.Delivered,
				Attempts: o.Attempts, DeadLetters: o.DeadLetters, LastAt: o.LastAttemptAt, LastError: o.LastError})
		}
	}
	if tpl := u.TraceURLTemplate; tpl != "" {
		out.Exporter = &DiagExporter{TraceURL: tpl}
		for i := range out.Turns {
			if id := out.Turns[i].TraceID; id != "" {
				out.Turns[i].TraceURL = strings.ReplaceAll(tpl, TraceIDPlaceholder, url.QueryEscape(id))
			}
		}
	}
	return out, nil
}

// p95 is the 95th percentile of xs by nearest rank (0 for none).
func p95(xs []int64) int64 {
	if len(xs) == 0 {
		return 0
	}
	s := append([]int64(nil), xs...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	i := (95*len(s)+99)/100 - 1
	return s[max(i, 0)]
}

// spanSubjects are the attributes that say what a span is about, in the
// order a subject is taken from.
var spanSubjects = []string{string(telemetry.KeyToolName), string(telemetry.KeyLLMModel), string(telemetry.KeyMessageKind)}

// Trace runs view/diagnostics/turns/{trace_id}: the spans of one of the
// session's turns, each with its subject and, for a step span, its session
// step. A trace that is not the session's is not found.
func (u SessionViews) Trace(ctx context.Context, c domain.Caller, traceID string) (DiagTrace, error) {
	if u.Get == nil || u.ReadLedger == nil || u.Spans == nil {
		return DiagTrace{}, domain.New("unavailable.views", "this node serves no session views")
	}
	r, err := u.journal(ctx, c)
	if err != nil {
		return DiagTrace{}, err
	}
	spans, err := u.Spans(ctx, telemetry.TraceQuery{TraceID: traceID})
	if err != nil {
		return DiagTrace{}, err
	}
	ours := false
	for _, sp := range spans {
		if sp.Attr(telemetry.KeySessionID) == r.get.Session.ID {
			ours = true
		}
	}
	if !ours {
		return DiagTrace{}, domain.NotFound("trace", traceID)
	}
	tail, err := u.diagTail(ctx, c, r)
	if err != nil {
		return DiagTrace{}, err
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].Start.Before(spans[j].Start) })
	t0 := spans[0].Start
	out := DiagTrace{TraceID: traceID, Spans: []DiagSpan{}}
	for _, sp := range spans {
		ds := DiagSpan{SpanID: sp.SpanID, ParentID: sp.ParentID, Name: sp.Name, StartMS: sp.Start.Sub(t0).Milliseconds(),
			DurationMS: max(sp.End.Sub(sp.Start).Milliseconds(), 0), Status: strings.ToLower(sp.Status), Error: sp.StatusMessage, Attributes: map[string]string{}}
		for k, v := range sp.Attributes {
			ds.Attributes[string(k)] = v
		}
		for _, k := range spanSubjects {
			if v := ds.Attributes[k]; v != "" {
				ds.Subject = v
				break
			}
		}
		if sp.Name == "arbor.turn.step" {
			epoch, _ := strconv.ParseInt(sp.Attr(telemetry.KeyTurnEpoch), 10, 64)
			step, _ := strconv.Atoi(sp.Attr(telemetry.KeyTurnStep))
			ds.SessionStep = tail.byStep[stepKey{sp.Attr(telemetry.KeyAgentID), epoch, step}]
		}
		out.Spans = append(out.Spans, ds)
	}
	return out, nil
}
