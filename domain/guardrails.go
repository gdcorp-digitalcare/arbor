package domain

import (
	"fmt"
	"sort"
)

// Guardrail actions (model.md §6 "Tool guardrails"): what a matching rule
// does to a tool call.
const (
	GuardAllow = "allow" // run it; nothing recorded
	GuardWarn  = "warn"  // run it and record a guardrail_warn event
	GuardBlock = "block" // do not run it: the model hears "blocked by policy: <reason>"
	GuardHalt  = "halt"  // block it and end the turn (exit guardrail_halt)
	// GuardApprove runs the call only after an operator approves it (§7.3c),
	// as if the tool were annotated needs_approval.
	GuardApprove = "approve"
)

// ExitGuardrailHalt is the exit of a turn a halt rule ended.
const ExitGuardrailHalt = "guardrail_halt"

// GuardrailsConfig is the operators' tool policy for an agent, in settings
// (AppSettings.Guardrails, per agent under agents.<name>.guardrails) and
// pinned into the session at creation (SessionParams.Guardrails), so a
// running conversation keeps the policy it began with.
type GuardrailsConfig struct {
	// LeakedCalls is what the loop does with a final reply that prints a
	// tool call as text instead of making it (LeakedCallsRetry, the
	// default; LeakedCallsStrip; LeakedCallsOff).
	LeakedCalls string `json:"leaked_calls,omitempty" arbor:""`
	// Rules are judged in order; the first whose Match selects the tool
	// decides (a firewall, not a fold): `allow dns.lookup` before
	// `block dns.*` lets the one through.
	// One key: an actor's rules replace the app's whole (an ordered list
	// is never spliced), and `rules: []` (drop the app's rules) is not
	// absent: nil is unset and encodes as null, which a settings document
	// drops, so the tag has no omitempty (an empty list would be lost).
	Rules []GuardrailRule `json:"rules" arbor:""`
	// PerTurnCap bounds the calls of one tool in one turn, by tool name;
	// "*" is the bound of every tool not named. A call past the cap is
	// blocked.
	PerTurnCap map[string]int `json:"per_turn_cap,omitempty" arbor:""`
	// MaxRepeatCalls is how many identical calls (name and arguments) a
	// turn may make, successful ones included; the next is blocked. 0 =
	// unbounded (the loop's MaxRepeatFailures still bounds failures).
	MaxRepeatCalls int `json:"max_repeat_calls,omitempty" arbor:""`
	// PinSignatures blocks every call of a registry tool whose parameter
	// schema changed since the session began (SessionParams.Tools).
	PinSignatures bool `json:"pin_signatures,omitempty" arbor:""`
	// Cycles tunes the loop-cycle guard (identical-result stubs and cycle
	// detection), on by default; nil = the defaults.
	Cycles *CycleGuard `json:"cycles,omitempty" arbor:""`
}

// Leaked-call guard actions (model.md §6 "Tool guardrails", tasks 29c;
// found by the live RPG evening: a whisper ended with
// `<secrets>{…}</secrets>` instead of a note_write call).
const (
	// LeakedCallsRetry discards a reply holding a call the model should
	// have made, tells the model once that it printed a call as text, and
	// asks again (one more model call, counted against the turn's steps);
	// a retry that leaks again is stripped. A tag wrapping prose (ask) is
	// unwrapped and a secret tag removed, never retried (live RPG third
	// run N7), under retry and strip alike.
	LeakedCallsRetry = "retry"
	// LeakedCallsStrip sends the reply without the leaked calls, never
	// retried.
	LeakedCallsStrip = "strip"
	// LeakedCallsOff sends the reply as the model wrote it.
	LeakedCallsOff = "off"
)

// Over is c's keys over base's, key by key (docs/configuration-model.md
// §5): an actor's guardrails resolve over the app's. Rules is one key (set
// when not nil: an empty list drops the base's rules); PerTurnCap merges by
// tool name; Cycles by its own keys; the scalars each on their own. A key
// at its zero is unset, so a false PinSignatures or an empty LeakedCalls
// cannot turn the base's off.
func (c GuardrailsConfig) Over(base GuardrailsConfig) GuardrailsConfig {
	out := base
	if c.LeakedCalls != "" {
		out.LeakedCalls = c.LeakedCalls
	}
	if c.Rules != nil {
		out.Rules = c.Rules
	}
	if len(c.PerTurnCap) > 0 {
		caps := make(map[string]int, len(base.PerTurnCap)+len(c.PerTurnCap))
		for k, v := range base.PerTurnCap {
			caps[k] = v
		}
		for k, v := range c.PerTurnCap {
			caps[k] = v
		}
		out.PerTurnCap = caps
	}
	if c.MaxRepeatCalls != 0 {
		out.MaxRepeatCalls = c.MaxRepeatCalls
	}
	if c.PinSignatures {
		out.PinSignatures = true
	}
	if c.Cycles != nil {
		cy := CycleGuard{}
		if base.Cycles != nil {
			cy = *base.Cycles
		}
		if c.Cycles.Off {
			cy.Off = true
		}
		if c.Cycles.NoStubs {
			cy.NoStubs = true
		}
		if c.Cycles.MaxPeriod != 0 {
			cy.MaxPeriod = c.Cycles.MaxPeriod
		}
		if c.Cycles.Repeats != 0 {
			cy.Repeats = c.Cycles.Repeats
		}
		out.Cycles = &cy
	}
	return out
}

// LeakedCallsMode is the configured action, LeakedCallsRetry when unset.
func (c GuardrailsConfig) LeakedCallsMode() string {
	if c.LeakedCalls == "" {
		return LeakedCallsRetry
	}
	return c.LeakedCalls
}

// LedgerEventGuardrailLeakedCall records a reply that printed a tool call
// as text (GuardrailLeakedCallPayload). It is the journal: a participant
// never reads it (ReadFilter).
const LedgerEventGuardrailLeakedCall = "guardrail_leaked_call"

// What the leaked-call guard did with one block (GuardrailLeakedCallPayload's
// Action; live RPG third run N7).
const (
	// LeakedCallRetried: the reply held a call the model should have made;
	// it was discarded and the model asked once more.
	LeakedCallRetried = "retried"
	// LeakedCallStripped: the block was removed whole (a call not retried,
	// or a tag marking narrator-only material).
	LeakedCallStripped = "stripped"
	// LeakedCallUnwrapped: a tag wrapping prose lost its tags, its text
	// kept.
	LeakedCallUnwrapped = "unwrapped"
)

// GuardrailLeakedCallPayload is a guardrail_leaked_call event: the tag or
// tool name the block carried and its size in bytes, and what the loop did
// (LeakedCallRetried, LeakedCallStripped, LeakedCallUnwrapped). Never the
// block's content: it is what was to be kept.
type GuardrailLeakedCallPayload struct {
	AgentID string `json:"agent_id"`
	Tag     string `json:"tag"`
	Bytes   int    `json:"bytes"`
	Action  string `json:"action"`
}

// CycleGuard is the loop-cycle guard's tuning (model.md §6 "Tool
// guardrails"; found by the first live artifact run on an open-weights
// model, 2026-10-04). Zero values are the defaults.
type CycleGuard struct {
	// Off turns off both stubs and cycle detection.
	Off bool `json:"off,omitempty" arbor:""`
	// NoStubs runs every repeated call (cycle detection stays on).
	NoStubs bool `json:"no_stubs,omitempty" arbor:""`
	// MaxPeriod is the longest cycle detected, in calls (1–8; default 4).
	MaxPeriod int `json:"max_period,omitempty" arbor:""`
	// Repeats is how many times a cycle repeats before the model is told
	// (2–10; default 3); one more repetition ends tool use for the turn.
	Repeats int `json:"repeats,omitempty" arbor:""`
}

// Cycle guard defaults and bounds.
const (
	DefaultCycleMaxPeriod = 4
	DefaultCycleRepeats   = 3
	MaxCyclePeriod        = 8
	MaxCycleRepeats       = 10
)

// CycleGuard is the config's cycle guard with its defaults filled in.
func (c GuardrailsConfig) CycleGuard() CycleGuard {
	g := CycleGuard{}
	if c.Cycles != nil {
		g = *c.Cycles
	}
	if g.MaxPeriod <= 0 {
		g.MaxPeriod = DefaultCycleMaxPeriod
	}
	if g.Repeats <= 0 {
		g.Repeats = DefaultCycleRepeats
	}
	return g
}

// LedgerEventGuardrailCycle records the loop-cycle guard acting on a turn
// that repeats the same calls (GuardrailCyclePayload).
const LedgerEventGuardrailCycle = "guardrail_cycle"

// Cycle guard actions.
const (
	CycleNoted   = "note" // the model is told it is repeating itself
	CycleStopped = "stop" // tool use ends for the turn: the next call is made with tools off
)

// GuardrailCyclePayload is a guardrail_cycle event: the cycle's period in
// calls, the tools in it (names only: no argument values reach the
// ledger's telemetry), how many times it had repeated, and the action.
type GuardrailCyclePayload struct {
	AgentID string   `json:"agent_id"`
	Period  int      `json:"period"`
	Tools   []string `json:"tools"`
	Repeats int      `json:"repeats"`
	Action  string   `json:"action"`
}

// LedgerEventMaxSteps records a turn that spent its step budget
// (loop.max_calls): the loop made one more call with tools off for a
// closing reply (MaxStepsPayload).
const LedgerEventMaxSteps = "max_steps"

// MaxStepsPayload is a max_steps event: the model calls the turn made (the
// closing one included), the bound, and whether the closing call replied.
type MaxStepsPayload struct {
	AgentID  string `json:"agent_id"`
	Calls    int    `json:"calls"`
	MaxCalls int    `json:"max_calls"`
	Replied  bool   `json:"replied"`
}

// GuardrailRule is one rule: a tool name or `prefix.*`, an action, and the
// reason the model and the ledger are given.
type GuardrailRule struct {
	Match  string `json:"match" arbor:"required"`
	Action string `json:"action" arbor:"required"`
	Reason string `json:"reason,omitempty" arbor:""`
	// To is who answers an approve rule's approval (a role, a participant,
	// the operators or the parent), or, on an allow rule, the approval the
	// tool asks for itself (the call is not held before it runs); nil: the
	// loop's default. No other rule takes one.
	To *CallAddressee `json:"to,omitempty" arbor:""`
}

// Rule is the first rule matching tool, if any.
func (c GuardrailsConfig) Rule(tool string) (GuardrailRule, bool) {
	for _, r := range c.Rules {
		if MatchSelector(r.Match, tool) {
			return r, true
		}
	}
	return GuardrailRule{}, false
}

// Cap is the per-turn cap of tool: its own, else "*"'s; ok is false when
// neither bounds it.
func (c GuardrailsConfig) Cap(tool string) (int, bool) {
	if n, ok := c.PerTurnCap[tool]; ok {
		return n, true
	}
	n, ok := c.PerTurnCap["*"]
	return n, ok
}

// guardrailsDetails checks a guardrails config: every rule names a tool
// selector and a known action; caps and the repeat bound are not negative.
func guardrailsDetails(field string, c GuardrailsConfig) []Detail {
	var details []Detail
	for i, r := range c.Rules {
		f := fmt.Sprintf("%s.rules[%d]", field, i)
		if r.Match == "" {
			details = append(details, FieldDetail(f+".match", "required", "a rule matches a tool name or prefix.*"))
		} else if !ValidSelector(r.Match) {
			details = append(details, FieldDetail(f+".match", "format.selector", fmt.Sprintf("%q is not a tool selector (a name, prefix.*, or *)", r.Match)))
		}
		switch r.Action {
		case GuardAllow, GuardWarn, GuardBlock, GuardHalt, GuardApprove:
		case "":
			details = append(details, FieldDetail(f+".action", "required", "action is required: allow, warn, block, halt or approve"))
		default:
			details = append(details, FieldDetail(f+".action", "enum", fmt.Sprintf("unknown action %q; want allow, warn, block, halt or approve", r.Action)))
		}
		if r.To != nil && r.Action != GuardApprove && r.Action != GuardAllow {
			details = append(details, FieldDetail(f+".to", "not_allowed", "only an approve or an allow rule names who answers"))
		} else {
			details = append(details, addresseeDetails(f+".to", r.To)...)
		}
	}
	tools := make([]string, 0, len(c.PerTurnCap))
	for k := range c.PerTurnCap {
		tools = append(tools, k)
	}
	sort.Strings(tools)
	for _, k := range tools {
		if k == "" || (k != "*" && !ValidSelector(k)) {
			details = append(details, FieldDetail(field+".per_turn_cap", "format", fmt.Sprintf("%q is not a tool name or *", k)))
		}
		if c.PerTurnCap[k] < 0 {
			details = append(details, FieldDetail(field+".per_turn_cap."+k, "range", "a cap is 0 or more calls per turn"))
		}
	}
	switch c.LeakedCalls {
	case "", LeakedCallsRetry, LeakedCallsStrip, LeakedCallsOff:
	default:
		details = append(details, FieldDetail(field+".leaked_calls", "enum", fmt.Sprintf("unknown leaked_calls %q; want retry, strip or off", c.LeakedCalls)))
	}
	if c.MaxRepeatCalls < 0 {
		details = append(details, FieldDetail(field+".max_repeat_calls", "range", "max_repeat_calls is 0 (unbounded) or more"))
	}
	if g := c.Cycles; g != nil {
		if g.MaxPeriod < 0 || g.MaxPeriod > MaxCyclePeriod {
			details = append(details, FieldDetail(field+".cycles.max_period", "range", fmt.Sprintf("max_period is 1 to %d calls (0: the default, %d)", MaxCyclePeriod, DefaultCycleMaxPeriod)))
		}
		if g.Repeats < 0 || g.Repeats == 1 || g.Repeats > MaxCycleRepeats {
			details = append(details, FieldDetail(field+".cycles.repeats", "range", fmt.Sprintf("repeats is 2 to %d (0: the default, %d)", MaxCycleRepeats, DefaultCycleRepeats)))
		}
	}
	return details
}

// ValidateGuardrails checks one guardrails config, req.invalid with field
// details on failure.
func ValidateGuardrails(field string, c GuardrailsConfig) error {
	if details := guardrailsDetails(field, c); len(details) > 0 {
		return Invalid("invalid guardrails", details...)
	}
	return nil
}
