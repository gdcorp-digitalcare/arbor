package domain

import "encoding/json"

// The cost counters (model.md §10.5): what a model call and a tool call add
// to the meter (Step.Meter). The kernel sums them without knowing what
// they mean; these names are the cost record's, which the model gateway,
// the pricers and the hosts produce. They live here, beside Cost and
// Usage, because both hosts (the loop and the script host) and the budget
// policy's translation into caps (BudgetConfig.Caps) name them, and domain
// is the one package all of them may import.
const (
	// CounterCostMicros is every priced call's micro-dollars: model and
	// tool calls together. An unpriced call adds nothing here and one to
	// CounterUnpricedCalls (unknown, not free).
	CounterCostMicros  = "cost_micros"
	CounterModelMicros = "model_micros" // the model calls' share
	CounterToolMicros  = "tool_micros"  // the tool calls' share (a hook's or a host module's ctx.cost included)
	CounterModelCalls  = "model_calls"
	CounterToolCalls   = "tool_calls"
	// CounterUnpricedCalls counts the calls nothing could price.
	CounterUnpricedCalls = "unpriced_calls"
	// Token usage (Usage): input excludes cache reads and writes; output
	// includes reasoning.
	CounterTokensIn         = "tokens_in"
	CounterTokensOut        = "tokens_out"
	CounterTokensCacheRead  = "tokens_cache_read"
	CounterTokensCacheWrite = "tokens_cache_write"
	// CounterServerToolPrefix and the tool's versionless name make a
	// server tool's counter (server_tool_web_search): its uses in the call.
	CounterServerToolPrefix = "server_tool_"
)

// ServerToolCounter is the counter of a provider's own tool's uses.
func ServerToolCounter(tool string) string { return CounterServerToolPrefix + tool }

// ModelCounters are the counters a model call declares: what Allows checks
// before the call runs.
func ModelCounters() []string {
	return []string{CounterCostMicros, CounterModelMicros, CounterModelCalls, CounterTokensIn, CounterTokensOut}
}

// ToolCounters are the counters a tool call declares.
func ToolCounters() []string { return []string{CounterCostMicros, CounterToolMicros, CounterToolCalls} }

// ModelMeter is what one model call adds: a call, its tokens, and its
// micro-dollars when it was priced (one unpriced call otherwise).
func ModelMeter(usage Usage, cost Cost) Meter {
	m := Meter{CounterModelCalls: 1, CounterTokensIn: usage.Input, CounterTokensOut: usage.Output,
		CounterTokensCacheRead: usage.CacheRead, CounterTokensCacheWrite: usage.CacheWrite}
	for tool, n := range usage.ServerTools {
		m[ServerToolCounter(tool)] = n
	}
	if cost.Priced {
		m[CounterCostMicros], m[CounterModelMicros] = cost.Total, cost.Total
	} else {
		m[CounterUnpricedCalls] = 1
	}
	return m.Clone()
}

// ToolMeter is what one tool call adds (or one ctx.cost report outside a
// tool call: a hook's, a host module's): a call, and its micro-dollars when
// it was priced (one unpriced call otherwise).
func ToolMeter(cost Cost) Meter {
	m := Meter{CounterToolCalls: 1}
	if cost.Priced {
		m[CounterCostMicros], m[CounterToolMicros] = cost.Total, cost.Total
	} else {
		m[CounterUnpricedCalls] = 1
	}
	return m.Clone()
}

// CostCall is one priced (or unpriced) call as a reader sees it: read back
// from what a step recorded (CallsOf), never stored by the kernel.
type CostCall struct {
	Kind  string `json:"kind"`            // llm | tool
	Name  string `json:"name"`            // the model as served, or the tool's name
	Usage *Usage `json:"usage,omitempty"` // a model call's token usage
	Cost  Cost   `json:"cost"`
	// Exchange is the artifact ref of a model call's Exchange (what was
	// sent and what came back); empty when exchanges are off or the record
	// could not be written.
	Exchange string `json:"exchange,omitempty"`
	// Attempts is a tool call's attempts when its retry made more than one
	// (ItemMeta.Attempts).
	Attempts []ToolAttempt `json:"attempts,omitempty"`
	// DurationMS is how long the reporter says the priced thing ran, when
	// it says (a host module's own report, ModuleHost.Cost).
	DurationMS int64 `json:"duration_ms,omitempty"`
}

const (
	CostKindLLM  = "llm"
	CostKindTool = "tool"
	// CostKindExt is an extension's cost outside a tool call: a hook's
	// ctx.cost, a host module's own report (ModuleHost.Cost), named by
	// its reporter.
	CostKindExt = "ext"
)

// CostCallNote is the note that names one priced thing no item of the
// step records (docs/2026-10-04-design-kernel.md 1d): a model call a signal cut, an
// extension's cost outside a tool call. Its type is the loop's
// LedgerEventCostCall note; StepCallsOf reads it back.
func CostCallNote(c CostCall) Note {
	body, _ := json.Marshal(c)
	return Note{Type: LoopNoteType(LedgerEventCostCall), Body: body}
}

// StepCallsOf is every call a step names: the loop's items' (CallsOf),
// then the cost records among its notes (CostCallNote), in order.
func StepCallsOf(entries json.RawMessage, notes []Note) []CostCall {
	out := CallsOf(entries)
	want := LoopNoteType(LedgerEventCostCall)
	for _, n := range notes {
		if n.Type != want {
			continue
		}
		var c CostCall
		if json.Unmarshal(n.Body, &c) == nil {
			out = append(out, c)
		}
	}
	return out
}

// CallsOf is the calls a step recorded, read from the loop's items (as
// DigestOf reads the digest): every item whose accounting names a cost, a
// model response's (it names what served it) as llm, a tool result's as
// tool. Entries that are not the loop's items have none.
func CallsOf(entries json.RawMessage) []CostCall {
	var items []Item
	if json.Unmarshal(entries, &items) != nil {
		return nil
	}
	var out []CostCall
	for _, it := range items {
		if it.Arbor == nil || it.Arbor.Cost == nil {
			continue
		}
		c := CostCall{Kind: CostKindTool, Name: it.Name, Cost: *it.Arbor.Cost, Exchange: it.Arbor.Exchange, Attempts: it.Arbor.Attempts}
		if it.Arbor.Served != nil {
			c.Kind, c.Name, c.Usage = CostKindLLM, it.Arbor.Served.Model, it.Arbor.Usage
		}
		out = append(out, c)
	}
	return out
}

// Spend is a meter's cost counters in the shape the cost views show:
// model and tool micro-dollars, calls, unpriced calls.
type Spend struct {
	LLMMicros  int64
	ToolMicros int64
	Calls      int64
	Unpriced   int64
}

// SpendOf reads the cost counters of m.
func SpendOf(m Meter) Spend {
	return Spend{LLMMicros: m.Get(CounterModelMicros), ToolMicros: m.Get(CounterToolMicros),
		Calls: m.Get(CounterModelCalls) + m.Get(CounterToolCalls), Unpriced: m.Get(CounterUnpricedCalls)}
}

// TotalMicros is the spend in all.
func (s Spend) TotalMicros() int64 { return s.LLMMicros + s.ToolMicros }
