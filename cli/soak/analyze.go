package soak

import (
	"encoding/json"
	"fmt"
	"sort"
)

// Thresholds for the findings.
const (
	SlowReplyMS        = 60_000 // a reply slower than this is flagged
	MaxLLMCallsPerTurn = 10     // a turn with more model calls than this is flagged
	CostOutlierFactor  = 3      // a turn costing more than the median × this is flagged
	PrefixBreakRatio   = 0.9    // a call keeping less of the previous request's items than this broke the prefix
)

// notableEvents are the event kinds whose presence is a finding.
var notableEvents = map[string]string{
	"turn_crashed":    "a turn crashed",
	"park":            "an agent parked",
	"cap_reached":     "a cap on the meter was reached (a budget line, an allowance, a step limit)",
	"budget_denied":   "a call was denied by the budget",
	"guardrail_halt":  "a guardrail halted a turn",
	"guardrail_cycle": "a turn kept repeating the same tool calls",
	"max_steps":       "a turn hit the step limit",
	"model_failure":   "a model call failed for good",
	"stalled":         "the watchdog found a stalled turn",
}

// Input is what one session's analysis reads: the snapshot, nothing live.
type Input struct {
	SessionID    string
	EntryAgent   string
	Rows         []Entry
	Turns        []TurnRecord // the driver's records (latency, outcome); may be empty
	Exchanges    []*Exchange  // the entry agent's model calls, in ledger order
	SpentMicros  int64
	BudgetMicros int64
	Stopped      string
}

// TurnMetrics is one user turn: everything in the ledger from its user
// message up to the next one, across every agent of the session.
type TurnMetrics struct {
	N             int    `json:"n"`
	Pos           int64  `json:"pos"`
	Outcome       string `json:"outcome,omitempty"`
	LatencyMS     int64  `json:"latency_ms"`
	CostMicros    int64  `json:"cost_micros"`
	SpentMicros   int64  `json:"spent_micros"`
	LLMCalls      int    `json:"llm_calls"`
	EntryLLMCalls int    `json:"entry_llm_calls"`
	ToolCalls     int    `json:"tool_calls"`
	Steps         int    `json:"steps"`
}

// ExchangeMetrics is one of the entry agent's model calls, compared with
// the previous call of the same purpose.
type ExchangeMetrics struct {
	Ref                 string  `json:"ref"`
	Turn                int     `json:"turn"`
	Epoch               int64   `json:"epoch"`
	Step                int     `json:"step"`
	Purpose             string  `json:"purpose"`
	RequestBytes        int     `json:"request_bytes"`
	ItemsBytes          int     `json:"items_bytes"`
	SharedPrefix        int     `json:"shared_prefix"`        // leading bytes of items shared with the previous call
	Stability           float64 `json:"stability"`            // SharedPrefix / previous call's items bytes (1 = the previous request was kept whole)
	InstructionsChanged bool    `json:"instructions_changed"` // differs from the previous call's
	LatencyMS           int64   `json:"latency_ms"`
}

// Finding is one anomaly flagged automatically.
type Finding struct {
	Kind    string `json:"kind"`
	Turn    int    `json:"turn,omitempty"`
	Message string `json:"message"`
}

// SessionReport is one session's analysis.
type SessionReport struct {
	SessionID    string            `json:"session_id"`
	EntryAgent   string            `json:"entry_agent"`
	Turns        int               `json:"turns"`
	Replies      int               `json:"replies"`
	SpentMicros  int64             `json:"spent_micros"`
	BudgetMicros int64             `json:"budget_micros"`
	Stopped      string            `json:"stopped,omitempty"`
	PerTurn      []TurnMetrics     `json:"per_turn"`
	Events       map[string]int    `json:"events"`
	Messages     map[string]int    `json:"messages"`
	Exchanges    []ExchangeMetrics `json:"exchanges"`
	Largest      *ExchangeMetrics  `json:"largest_exchange,omitempty"`
	MeanStab     float64           `json:"mean_prefix_stability"`
	PrefixBreaks int               `json:"prefix_breaks"`
	LatencyP50MS int64             `json:"latency_p50_ms"`
	LatencyMaxMS int64             `json:"latency_max_ms"`
	Findings     []Finding         `json:"findings"`
}

// Analyze computes one session's metrics and findings from its snapshot.
func Analyze(in Input) *SessionReport {
	r := &SessionReport{SessionID: in.SessionID, EntryAgent: in.EntryAgent, SpentMicros: in.SpentMicros, BudgetMicros: in.BudgetMicros,
		Stopped: in.Stopped, Events: map[string]int{}, Messages: map[string]int{}, PerTurn: []TurnMetrics{}, Exchanges: []ExchangeMetrics{},
		Findings: []Finding{}}
	bySeq := map[int64]TurnRecord{}
	for _, t := range in.Turns {
		bySeq[t.Seq] = t
	}

	// Turns are the user messages to the entry agent; each owns the rows up
	// to the next one. Rows before the first belong to no turn (boot).
	var starts []int64
	for _, e := range in.Rows {
		if e.Entry == "message" && e.Kind == "user_msg" && e.ToAgent == in.EntryAgent {
			starts = append(starts, e.Pos)
		}
	}
	turnAt := func(pos int64) int { return sort.Search(len(starts), func(i int) bool { return starts[i] > pos }) }
	for i, p := range starts {
		tm := TurnMetrics{N: i + 1, Pos: p}
		if rec, ok := bySeq[p]; ok {
			tm.Outcome, tm.LatencyMS, tm.SpentMicros = rec.Outcome, rec.LatencyMS, rec.SpentMicros
			if rec.Outcome == OutcomeReply {
				r.Replies++
			}
		}
		r.PerTurn = append(r.PerTurn, tm)
	}
	r.Turns = len(r.PerTurn)
	if len(in.Turns) == 0 { // no driver records: count reply rows instead
		for _, e := range in.Rows {
			if e.Entry == "outbox" && e.Kind == "reply" && e.FromAgent == in.EntryAgent && turnAt(e.Pos) > 0 {
				r.Replies++
			}
		}
	}

	var eventFindings []Finding
	for _, e := range in.Rows {
		n := turnAt(e.Pos)
		var tm *TurnMetrics
		if n > 0 {
			tm = &r.PerTurn[n-1]
		}
		switch e.Entry {
		case "event":
			r.Events[e.Kind]++
			if what, ok := notableEvents[e.Kind]; ok {
				eventFindings = append(eventFindings, Finding{Kind: e.Kind, Turn: n,
					Message: fmt.Sprintf("%s (ledger pos %d, agent %s): %s", what, e.Pos, short(eventAgent(e)), clip(string(e.Payload), 200))})
			}
		case "message":
			r.Messages[e.Kind]++
		case "step":
			if tm == nil || e.Step == nil {
				continue
			}
			tm.Steps++
			tm.ToolCalls += countFunctionCalls(e.Step.Entries)
			if c := e.Step.Cost; c != nil {
				tm.CostMicros += c.LLMMicros + c.ToolMicros
				for _, call := range c.Calls {
					if call.Kind == "llm" {
						tm.LLMCalls++
						if e.Step.AgentID == in.EntryAgent {
							tm.EntryLLMCalls++
						}
					}
				}
			}
		}
	}

	// Exchanges: the turn each belongs to (by the step that recorded it),
	// size, and the prefix kept from the previous call of the same purpose.
	refTurn := map[string]int{}
	for _, e := range in.Rows {
		if e.Step != nil && e.Step.Cost != nil {
			for _, c := range e.Step.Cost.Calls {
				if c.Exchange != "" {
					refTurn[c.Exchange] = turnAt(e.Pos)
				}
			}
		}
	}
	prev := map[string]*Exchange{}
	var stabSum float64
	var stabN int
	var instrFindings []Finding
	for _, x := range in.Exchanges {
		m := ExchangeMetrics{Ref: x.Ref, Turn: refTurn[x.Ref], Epoch: x.Epoch, Step: x.Step, Purpose: x.Purpose,
			RequestBytes: x.Bytes, ItemsBytes: len(x.Request.Items), LatencyMS: x.LatencyMS}
		if p := prev[x.Purpose]; p != nil {
			m.SharedPrefix = commonPrefix(p.Request.Items, x.Request.Items)
			if len(p.Request.Items) > 0 {
				m.Stability = float64(m.SharedPrefix) / float64(len(p.Request.Items))
			}
			stabSum += m.Stability
			stabN++
			if m.Stability < PrefixBreakRatio {
				r.PrefixBreaks++
			}
			if p.Request.Instructions != x.Request.Instructions {
				m.InstructionsChanged = true
				instrFindings = append(instrFindings, Finding{Kind: "instructions_changed", Turn: m.Turn,
					Message: fmt.Sprintf("the %s instructions changed between exchanges %s and %s (%d → %d chars): every cached prefix is lost",
						x.Purpose, shortRef(p.Ref), shortRef(x.Ref), len(p.Request.Instructions), len(x.Request.Instructions))})
			}
		}
		prev[x.Purpose] = x
		r.Exchanges = append(r.Exchanges, m)
		if r.Largest == nil || m.RequestBytes > r.Largest.RequestBytes {
			mm := m
			r.Largest = &mm
		}
	}
	if stabN > 0 {
		r.MeanStab = stabSum / float64(stabN)
	}

	// Latency summary over answered turns.
	var lats []int64
	for _, t := range r.PerTurn {
		if t.Outcome != "" {
			lats = append(lats, t.LatencyMS)
		}
	}
	if len(lats) > 0 {
		sort.Slice(lats, func(i, j int) bool { return lats[i] < lats[j] })
		r.LatencyP50MS, r.LatencyMaxMS = lats[len(lats)/2], lats[len(lats)-1]
	}

	// Findings, in a stable order: events, per turn, exchanges.
	r.Findings = append(r.Findings, eventFindings...)
	med := medianCost(r.PerTurn)
	for _, t := range r.PerTurn {
		switch t.Outcome {
		case OutcomeTimeout:
			r.Findings = append(r.Findings, Finding{Kind: "no_reply", Turn: t.N, Message: fmt.Sprintf("turn %d got no reply within %.0fs", t.N, float64(t.LatencyMS)/1000)})
		case OutcomeParked:
			r.Findings = append(r.Findings, Finding{Kind: "parked", Turn: t.N, Message: fmt.Sprintf("the entry agent parked during turn %d", t.N)})
		}
		if t.Outcome == OutcomeReply && t.LatencyMS > SlowReplyMS {
			r.Findings = append(r.Findings, Finding{Kind: "slow_reply", Turn: t.N, Message: fmt.Sprintf("turn %d's reply took %.1fs (> %ds)", t.N, float64(t.LatencyMS)/1000, SlowReplyMS/1000)})
		}
		if t.LLMCalls > MaxLLMCallsPerTurn {
			r.Findings = append(r.Findings, Finding{Kind: "many_llm_calls", Turn: t.N, Message: fmt.Sprintf("turn %d made %d model calls (> %d)", t.N, t.LLMCalls, MaxLLMCallsPerTurn)})
		}
		if med > 0 && t.CostMicros > med*CostOutlierFactor {
			r.Findings = append(r.Findings, Finding{Kind: "cost_outlier", Turn: t.N, Message: fmt.Sprintf("turn %d cost %d micros, more than %d× the median (%d)", t.N, t.CostMicros, CostOutlierFactor, med)})
		}
	}
	r.Findings = append(r.Findings, instrFindings...)
	return r
}

// medianCost is the median cost of the turns that cost anything; 0 with
// fewer than three such turns (too few to call one an outlier).
func medianCost(turns []TurnMetrics) int64 {
	var cs []int64
	for _, t := range turns {
		if t.CostMicros > 0 {
			cs = append(cs, t.CostMicros)
		}
	}
	if len(cs) < 3 {
		return 0
	}
	sort.Slice(cs, func(i, j int) bool { return cs[i] < cs[j] })
	if len(cs)%2 == 1 {
		return cs[len(cs)/2]
	}
	return (cs[len(cs)/2-1] + cs[len(cs)/2]) / 2
}

// countFunctionCalls counts the function_call items in a step's entries.
func countFunctionCalls(raw json.RawMessage) int {
	var items []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &items) != nil {
		return 0
	}
	n := 0
	for _, it := range items {
		if it.Type == "function_call" {
			n++
		}
	}
	return n
}

// commonPrefix is the number of leading bytes a and b share.
func commonPrefix(a, b []byte) int {
	n := min(len(a), len(b))
	for i := 0; i < n; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return n
}

func shortRef(ref string) string {
	if len(ref) > 14 {
		return ref[:14]
	}
	return ref
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
