package domain

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// The run tool (model.md §3.3 "The run tool"): one tool whose argument is a
// short program the model writes, run by the script host with the agent's
// tools bound as async functions. The loop owns the calls (each one through
// its stages and journaled as its own step entry); the host owns the
// sandbox the program runs in. ProgramHost is the seam between them.

// RunToolName is the run tool's name: reserved, as the platform's tools are.
const RunToolName = "run"

// ModuleRun is the run module on an agent row: the SDK's agent().run(),
// which gives the agent the run tool. Absent: no run tool.
const ModuleRun = "run"

// The run tool's limits: the defaults, and the most a definition may ask.
const (
	DefaultRunMaxCalls = 50
	DefaultRunTimeout  = 60 * time.Second
	MaxRunMaxCalls     = 500
	MaxRunTimeout      = 10 * time.Minute
)

// RunConfig is the run module's config on an agent row: how many tool
// calls one program may make, and its wall clock.
type RunConfig struct {
	MaxCalls int      `json:"max_calls,omitempty"`
	Timeout  Duration `json:"timeout,omitempty"`
}

// WithDefaults is c with every unset limit at its default.
func (c RunConfig) WithDefaults() RunConfig {
	if c.MaxCalls <= 0 {
		c.MaxCalls = DefaultRunMaxCalls
	}
	if c.Timeout <= 0 {
		c.Timeout = Duration(DefaultRunTimeout)
	}
	return c
}

// RunOf is the agent's run config; ok is false when it declares none (it
// has no run tool).
func RunOf(a Agent) (cfg RunConfig, ok bool, err error) {
	return ModuleConfig[RunConfig](a.Modules, ModuleRun)
}

// runConfigDetails checks a definition's run module: limits in range.
func runConfigDetails(field string, raw json.RawMessage) []Detail {
	var c RunConfig
	if err := json.Unmarshal(raw, &c); err != nil {
		return []Detail{FieldDetail(field, "format.json", err.Error())}
	}
	var out []Detail
	if c.MaxCalls < 0 || c.MaxCalls > MaxRunMaxCalls {
		out = append(out, FieldDetail(field+".max_calls", "range", fmt.Sprintf("max_calls is how many tool calls one program may make: 1 to %d", MaxRunMaxCalls)))
	}
	if c.Timeout < 0 || c.Timeout.D() > MaxRunTimeout {
		out = append(out, FieldDetail(field+".timeout", "range", fmt.Sprintf("timeout is a positive duration of at most %s", MaxRunTimeout)))
	}
	return out
}

// ProgramHost runs the run tool's programs: the script host's, handed to
// the loop with the turn (LoopRequest.Programs). Nil: no program can run,
// and the loop offers no run tool.
type ProgramHost interface {
	// Declare renders the tools a program may call as the TypeScript the
	// run tool's description carries: each tool under the global `tools`,
	// nested by the dots of its name where that can be done
	// (ProgramToolPaths), its parameters and, where it declares one, its
	// result.
	Declare(tools []ProgramTool) (string, error)
	// Run runs one program to its end. Its value is the program's return
	// value; a *ProgramFailure is the program's own failure (it threw, it
	// ran past its timeout); any other error is what a call (Program.Call)
	// stopped it with, returned as it came.
	Run(ctx context.Context, p Program) (ProgramResult, error)
}

// ProgramTool is one tool a program may call, as Declare renders it.
type ProgramTool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
	Output      json.RawMessage
}

// Program is one run of a program: its code (the body of an async
// function, JavaScript), the tools it may call by name, its wall clock, and
// the recorded calls the loop answers.
type Program struct {
	Code    string
	Tools   []string
	Timeout time.Duration
	// Call makes one tool call: the tool, its arguments (canonical JSON:
	// an object, its keys sorted) and the call's occurrence among the
	// program's calls with the same tool and arguments, from 1, counted in
	// the order the program made them. A *ProgramCallError is the call's
	// failure, thrown into the program, which may catch it; any other error
	// stops the program (a held call, the turn's failure). Called from any
	// goroutine, calls at once.
	Call func(ctx context.Context, c ProgramCall) (json.RawMessage, error)
	// Now and Random are the program's recorded clock and chance: the n-th
	// now() (ms since the epoch) and random() ([0, 1)) of the program, the
	// same on every run of it. Called on the program's goroutine.
	Now    func(n int) int64
	Random func(n int) float64
}

// ProgramCall is one tool call a program made.
type ProgramCall struct {
	Tool string
	Args json.RawMessage
	N    int
}

// ProgramResult is what a program came to: its return value as JSON (null
// when it returned nothing) and the lines it logged, bounded. Note says so
// when it returned nothing, so the model's next program ends in a return.
type ProgramResult struct {
	Value json.RawMessage `json:"result"`
	Logs  []string        `json:"logs,omitempty"`
	Note  string          `json:"note,omitempty"`
}

// ProgramReturnedNothing is ProgramResult.Note for a program whose value is
// undefined.
const ProgramReturnedNothing = "the program returned nothing: end it with `return <value>`"

// ProgramCallError is a tool call's failure as the program reads it: an
// Error thrown at the call, with the tool error's code and reason.
type ProgramCallError struct {
	Code   string
	Reason string
}

func (e *ProgramCallError) Error() string { return e.Code + ": " + e.Reason }

// ProgramFailure is a program's own failure, the run call's error: what it
// threw (the message, and the line of the program it threw at, 0 when
// unknown), or that it ran past its timeout; with the lines it logged.
type ProgramFailure struct {
	Message string
	Line    int
	Logs    []string
}

func (e *ProgramFailure) Error() string {
	var b strings.Builder
	b.WriteString("the program failed")
	if e.Line > 0 {
		fmt.Fprintf(&b, " at line %d", e.Line)
	}
	b.WriteString(": ")
	b.WriteString(e.Message)
	if len(e.Logs) > 0 {
		b.WriteString("\nconsole:\n")
		b.WriteString(strings.Join(e.Logs, "\n"))
	}
	return b.String()
}

// The codes of a program's own refusals of a call.
const (
	CodeRunMaxCalls       = "tool.max_calls"       // past the program's max_calls
	CodeRunUnknownTool    = "tool.unknown"         // no such tool a program may call
	CodeRunOutcomeUnknown = "tool.outcome_unknown" // in flight when the node died, and neither read-only nor idempotent
	CodeRunBlocked        = "tool.blocked"         // refused by a guardrail rule or cap
)

// ProgramToolPaths is how a program names each tool: nested under `tools`
// by the dots of its name (`tools.billing.lookup`) where every part is an
// identifier and no shorter tool's name is a prefix of it in parts (a tool
// `a` beside a tool `a.b`), and by its whole name otherwise
// (`tools['a.b']`). A nested tool's path is its parts; a flat one's is its
// name alone.
func ProgramToolPaths(names []string) map[string][]string {
	have := map[string]bool{}
	for _, n := range names {
		have[n] = true
	}
	out := make(map[string][]string, len(names))
	for _, n := range names {
		parts := strings.Split(n, ".")
		nested := true
		for i, p := range parts {
			if !jsIdentifier(p) || (i < len(parts)-1 && have[strings.Join(parts[:i+1], ".")]) {
				nested = false
				break
			}
		}
		if nested {
			out[n] = parts
		} else {
			out[n] = []string{n}
		}
	}
	return out
}

// jsIdentifier says s is a plain JavaScript identifier (ASCII).
func jsIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		alpha := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == '$'
		if !alpha && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return true
}
