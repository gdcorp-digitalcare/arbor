package domain

import (
	"context"
	"encoding/json"
)

// LoopRunner is the engine seam (model.md §6 "Where the loop lives"): the
// runtime, through the script host, says "here is this agent's system
// prompt, the tools it may use, the messages that woke it, and the model
// policy it was pinned to; run the conversation and hand me back what
// happened." The engine owns everything between: context assembly, the
// model call through the gateway, tool dispatch, checkpoints after every
// model response and every tool result, retries and fallback, telemetry.
// Nothing in a bundle implements it.
type LoopRunner interface {
	Run(ctx context.Context, req LoopRequest) (LoopResult, error)
}

// LoopRequest is one turn's worth of work for the engine.
type LoopRequest struct {
	// Turn is the runtime's context for the turn: the session and agent
	// rows, the derived identity, the batch, resume data, the delta sink,
	// and the callbacks the engine checkpoints and drains through.
	Turn Activation
	// Instructions is the system prompt, with var: references resolved.
	Instructions string
	// Policy is the agent's pinned model policy.
	Policy ModelPolicy
	// Messages is the batch as the beforeTurn hooks left it. When nil, the
	// engine takes Turn.Batch.
	Messages []Message
	// ToolSelectors are the bundle's .tools() selectors, resolved against
	// the node's tool registry.
	ToolSelectors []string
	// Tools are the bundle's own tools: handlers that run in the sandbox.
	Tools []LoopTool
	// Skills are the skills the agent may load (model.md §6 "Skills"), in
	// the definition's order, as the host resolved them: the pinned prompt
	// text and each skill's own tools (none of them in Tools). Empty: the
	// agent has no skills and no skill tools.
	Skills []LoopSkill
	// MaxSkills bounds the skills loaded at once; 0 = DefaultMaxSkills.
	MaxSkills int
	// ApprovalTo is who answers an approval that names no addressee of its
	// own (a tool's needsApproval, a guardrail's approve rule, a tool's
	// run-time ask): nil = anyone who may post to the agent. The script
	// host sets the operators for an app that declares participants
	// (model.md §7.3c "Who answers an approval"): there, "anyone who may
	// post" is every player at the table.
	ApprovalTo *CallAddressee
	// Programs runs the run tool's programs (program.go): the script host's
	// sandbox. Nil: no program can run, and an agent that declares the run
	// tool is not offered it.
	Programs ProgramHost
	// Reply is the agent's typed final reply (AgentDef.Reply, reply.go):
	// every model call of the turn asks for its schema, no text streams,
	// and the final reply is held to it (LoopResult.ReplyValue). Nil: the
	// reply is text.
	Reply *ReplyDecl
	// Settle says a hook answered the turn in the loop's place (the SDK's
	// beforeTurn) on a batch that completes the agent's held calls
	// (TurnSettles, defect pass P2): the loop answers the record as on any
	// turn (the results journaled, an approved call run, what waited with
	// it journaled) and ends the turn with no model call; the hook's answer
	// is the reply.
	Settle bool
}

// LoopTool is a tool the engine may offer the model. Call runs it: ctx
// carries identity and trace only; call is the handle through which the
// tool records events, reports its cost, draws randomness and reports
// progress (ToolCall). The loop builds one handle per call.
type LoopTool struct {
	Name string
	// ModelName is the name the model is shown and calls the tool by
	// (tool.{name}.name, docs/2026-10-23-design-overlay.md §3.1); "" is Name. The
	// loop maps a call to it back to Name at the model's boundary, and
	// everything else speaks Name.
	ModelName   string
	Description string
	Parameters  json.RawMessage // a JSON Schema object
	Annotations ToolAnnotations
	// Call runs the tool. It returns a result, an error (a failed call: the
	// model reads the error), or a Hold as the error (ToolCall.NeedsApproval,
	// ToolCall.Pending): the call is held, not failed (model.md §7.3c).
	Call func(ctx context.Context, call ToolCall, args json.RawMessage) (json.RawMessage, error)
	// RunsOnClient makes it a client tool (model.md §7.3c): the model sees
	// an ordinary tool, the loop never calls it (Call may be nil). A call
	// of it is held with reason client; the client's answer is its result.
	RunsOnClient bool
	// Client says who answers a client tool and how long they have; read
	// only when RunsOnClient.
	Client ClientTool
	// Keys are the declared names the tool writes under (the memory
	// module's note keys, on remember): a reply that prints one as a tag
	// (`<secrets>…</secrets>`) has leaked a call of it (the loop's
	// leaked-call guard).
	Keys []string
	// Recorded is set on a module's tool whose effects are outside the
	// session (the coding module's ws_ tools: a workspace's tree, a remote):
	// the loop treats it as an external tool, so a fork answers its calls
	// from the origin's record and a live fork refuses it when destructive.
	// Unset, a module's tool acts on the session's own state and always runs.
	Recorded bool
	// Retry is the tool's retry (toolretry.go): nil, it runs once. The loop
	// runs it again, inside the one recorded call, when an attempt fails
	// with a retryable domain.Error.
	Retry *ToolRetry
	// Output is the JSON Schema of the tool's result (the SDK's
	// ToolDef.output, docs/2026-10-21-design-eval.md §5.6), of the node's subset
	// (jsonschema): every result is validated against it, the handler's
	// and every answer that stands in for it (a fork's record or stub, a
	// client's answer, an external completion, a generated mock's), and
	// one that breaks it fails the call with CodeToolInvalidOutput. Empty:
	// no contract, the result as returned.
	Output json.RawMessage
	// Before and After are the tool's hooks around its handler (the SDK's
	// ToolDef.before and after): Before gets the model's arguments and
	// returns the arguments the handler (or whatever answers in its place)
	// gets; After gets the result, validated against Output, and those
	// arguments, and returns the result the model reads, doing the tool's
	// state management on the way. They run around every result of the
	// call, the handler's or an answer's, so the agent's state is derived
	// the same way from a mock as from the real call. Nil: none. Their
	// errors are the call's, as the handler's are; neither may hold.
	Before func(ctx context.Context, call ToolCall, args json.RawMessage) (json.RawMessage, error)
	After  func(ctx context.Context, call ToolCall, result, args json.RawMessage) (json.RawMessage, error)
	// Mock says the tool has no handler (the SDK's ToolDef with output and
	// no handler): like a client tool it is answered by someone else, here
	// the model in JSON mode (loop.GenerateResult) where the environment's
	// tools.mock is generate (ToolSettings); Call is nil. A revision with a
	// mock tool is refused where tools.mock is refuse (MockToolDetails).
	Mock bool
}

// CodeToolInvalidOutput is the error of a call whose result breaks the
// tool's output schema (LoopTool.Output): not retryable, the model reads
// the error and never the result.
const CodeToolInvalidOutput = "tool.invalid_output"

// Shaped says the loop has work around the tool's result: hooks to run or
// an output schema to hold the result to.
func (t LoopTool) Shaped() bool { return t.Before != nil || t.After != nil || len(t.Output) > 0 }

// ClientTool is a client tool's addressee and timeout.
type ClientTool struct {
	// To is who answers: the zero value is the speaker who woke the turn
	// (anyone who may post to the agent when no participant spoke).
	To ClientToolTo `json:"to,omitempty"`
	// Timeout bounds the wait; 0 = DefaultHeldTimeout.
	Timeout Duration `json:"timeout,omitempty"`
}

// ClientToolTo addresses a client tool's call: one of Role, Participant or
// Arg, or none for the speaker. Arg is the per-call addressee (model.md
// §7.3c): the name of the call's argument that carries it, a participant id
// or display name resolved against the session's present participants when
// the call is held (domain.ResolveParticipant); a value that names nobody,
// or more than one, fails the call with an error the model reads.
type ClientToolTo struct {
	Role        string `json:"role,omitempty"`
	Participant string `json:"participant,omitempty"`
	Arg         string `json:"arg,omitempty"`
}

// ToolAnnotations describe a tool's side effects, and what the resume rule
// does with a call of it journaled without a result, found in flight after
// a crash (docs/model.md §3.1 "Resume"): Interrupted when the tool sets it,
// else the default its other annotations give (LoopTool.OnInterrupt). A
// tool with no annotations is treated as mutative.
type ToolAnnotations struct {
	ReadOnly    bool `json:"readOnly,omitempty"`
	Idempotent  bool `json:"idempotent,omitempty"`
	Destructive bool `json:"destructive,omitempty"`
	// Interrupted is what the resume rule does with a call of the tool that
	// was in flight when its node died: one of the four InterruptPolicy
	// values; "" takes the default (LoopTool.OnInterrupt).
	Interrupted InterruptPolicy `json:"interrupted,omitempty"`
	// EndsTurn says the turn is over once this call has run: the loop does
	// not ask the model again. join is one: the answer arrives with the
	// reports, in a later turn, and a model told to "stop and wait" often
	// does not.
	EndsTurn bool `json:"endsTurn,omitempty"`
	// NeedsApproval says a call runs only after a person approves it
	// (held.go): the loop holds the call, ends the turn, and resumes on the
	// answer, its timeout, or a terminate. A tool that asks only sometimes
	// returns ToolCall.NeedsApproval from Call instead.
	NeedsApproval bool `json:"needsApproval,omitempty"`
	// ApprovalTo is who answers the approval NeedsApproval asks for (a
	// role, a participant, or the operators); nil: the loop's default
	// (LoopRequest.ApprovalTo).
	ApprovalTo *CallAddressee `json:"approvalTo,omitempty"`
}

// InterruptPolicy is what the resume rule does with a call found in flight
// after a crash (started, no result recorded). The default path needs
// nobody: a tool's author who can make a repeat harmless (every call
// carries a stable idempotency key, ToolCall.ID) declares it idempotent
// and the call replays; anything else reads "unknown". Asking a person or
// parking is the author's choice, for a call whose repeat is harmful and
// cannot be made safe.
type InterruptPolicy string

const (
	// InterruptReplay runs the call again under the same call id and
	// idempotency key (a client tool's call is held for its client again).
	InterruptReplay InterruptPolicy = "replay"
	// InterruptUnknown does not run it: the model is handed a result saying
	// the call was interrupted, its outcome unknown, to check before
	// repeating it.
	InterruptUnknown InterruptPolicy = "unknown"
	// InterruptAsk holds the call as an approval before running it again.
	InterruptAsk InterruptPolicy = "ask"
	// InterruptPark parks the actor (parked_resume) until an operator
	// unparks it; the turn after the unpark reads the call "unknown".
	InterruptPark InterruptPolicy = "park"
)

// InterruptPolicies are the four values, in the order the documents give.
func InterruptPolicies() []InterruptPolicy {
	return []InterruptPolicy{InterruptReplay, InterruptUnknown, InterruptAsk, InterruptPark}
}

// Valid reports whether p is one of the four.
func (p InterruptPolicy) Valid() bool {
	switch p {
	case InterruptReplay, InterruptUnknown, InterruptAsk, InterruptPark:
		return true
	}
	return false
}

// OnInterrupt is what the resume rule does with a call of t found in
// flight: the tool's Interrupted when it sets one; else, from what the
// author declared, replay for a client tool (its call is held for the
// client again) and for a read-only or idempotent tool, destructive or
// not, and unknown for any other. A value that is none of the four (the
// manifest refuses one) reads unknown: it neither runs a call again nor
// waits on a person.
func (t LoopTool) OnInterrupt() InterruptPolicy {
	a := t.Annotations
	switch {
	case a.Interrupted.Valid():
		return a.Interrupted
	case a.Interrupted != "":
		return InterruptUnknown
	case t.RunsOnClient, a.ReadOnly, a.Idempotent:
		return InterruptReplay
	}
	return InterruptUnknown
}

// Exit reasons: why a turn's loop ended. Stamped on the final step and on
// a child's report; derived by the runtime and the engine, never by a hook.
const (
	ExitCompleted     = "completed"      // final text, no tool calls
	ExitMaxSteps      = "max_steps"      // the model kept calling tools past the limit
	ExitProviderError = "provider_error" // no candidate could serve
	ExitTerminated    = "terminated"     // a terminate message or the crash policy ended it
	ExitStalled       = "stalled"        // the watchdog ended it
	ExitCapRefused    = "cap_refused"    // a cap refused the next model call (MeterView.Allows)
)

// LoopResult is what the loop contributed to the step. Its entries were
// already journaled through Turn.Checkpoint as they landed, except the
// final step's (FinalEntries); they are returned so a caller without a
// Checkpoint (a test, a bare host) can journal them itself.
type LoopResult struct {
	Entries []json.RawMessage // items, in order
	// FinalEntries are the items of the step that ended the turn on its
	// calls (a turn-ending call: join, a held call; model.md
	// §7.2 "The step is the only unit") when a Checkpoint is set: the loop
	// does not checkpoint that step, the host commits it as its final step,
	// with FinalMeter, the Events and the effects below, which are that
	// step's. Nil when the turn ended any other way, and without a
	// Checkpoint (Entries is everything then).
	FinalEntries []json.RawMessage
	FinalMeter   Meter
	Reply        string // the model's final text; "" when it ended on tool calls or an error
	// ReplyValue is the reply's value when the agent declares a typed
	// reply (LoopRequest.Reply): the JSON Reply holds, checked against the
	// schema; Reply is then that JSON text as extracted from what the
	// model wrote. Nil for a text reply or none.
	ReplyValue json.RawMessage
	Streamed   bool   // the reply already reached the client through Deltas
	Exit       string // an Exit* reason
	// Passed says the turn passed (docs/2026-10-04-design-agent.md decision 1): the
	// batch did not complete what the agent waits for (every joined
	// child's report, every held call's answer), so the loop consumed it,
	// recorded what arrived and ended the turn without a model call.
	Passed bool

	// Send is what the turn sent that no checkpoint carried, in order: the
	// engine's platform tools' (spawn, send, close, set_status's wakes...),
	// the platform's own signals on the outbox (status, error,
	// call_waiting, retract, fallback; a tool never writes there), the
	// supervisor's replies on a root's outbox, and the published facts (ledger
	// events). Everything, for a host without a Checkpoint; else what was
	// staged after the last one. The host commits it with its step.
	Send []Send
	// Notes are the loop's notes no checkpoint carried (domain.LoopEntries:
	// its own kinds, recorded beside its items), in order; the host commits
	// them with its step, as Send.
	Notes  []Note
	State  json.RawMessage   // nil = unchanged
	Labels map[string]string // labels to set
	// Withdraw is the pending messages the turn withdrew that no
	// checkpoint carried (Step.Withdraw): the wakes it set that can only
	// arrive stale (a held call's timeout once answered, a met join's
	// deadline). The host commits them with its step, as Send.
	Withdraw []string

	// Accounting for the turn's model calls.
	Calls int
	Usage Usage
	Cost  Cost
	// Meter is what every call of the turn added to the counters, for a
	// host that journals the run itself (no Checkpoint); with checkpoints
	// each step carried its own.
	Meter Meter
	// Served lists what answered each model call, in order.
	Served []Served
	// Audit is what happened that the record must show: fallbacks,
	// retractions, adjustments, blocked tools. The host publishes the
	// denials among them as ledger events and logs the rest.
	Audit []json.RawMessage
}
