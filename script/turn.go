package script

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/grafana/sobek"

	"github.com/loaapp/arbor/domain"
)

// Receive evaluates the bundle in a fresh VM and binds the claimed agent.
// An agent runs exactly as an actor does (actor.go): its receive, over the
// batch, once per step; the SDK's agent() supplies a receive that handles
// the lifecycle messages and runs the loop with its hooks around it.
func (a *App) Receive(ctx context.Context, tc domain.Activation) (domain.Turn, error) {
	act, err := a.activate(ctx, tc)
	if err != nil {
		return nil, err
	}
	return newActorTurn(ctx, act)
}

// loopReply is what the "loop" host op resolves to (sdk/src/runtime.ts LoopReply).
type loopReply struct {
	Reply *string `json:"reply"`
	// Value is a typed agent's reply value (domain.LoopResult.ReplyValue):
	// Reply is its JSON.
	Value    json.RawMessage `json:"value,omitempty"`
	Streamed bool            `json:"streamed"`
	// Ran says the loop ran and journaled the batch it was handed; the
	// agent's receive journals what no loop saw (the journalFirst effect).
	Ran bool `json:"ran,omitempty"`
	// Passed says the loop passed (domain.LoopResult.Passed): no model
	// call, nothing said; the agent's receive skips afterTurn.
	Passed  bool          `json:"passed,omitempty"`
	Failure *modelFailure `json:"failure,omitempty"` // set when the model could not be reached and the bundle may answer instead
	// State is the turn's state after the loop's own changes (an approval
	// record, a loaded tool set) are layered onto what beforeTurn staged;
	// omitted when the loop left it unchanged. A bundle applies it to its
	// own view of the agent (ctx.agent.state) so afterTurn, reading that
	// view, sees the loop's result rather than beforeTurn's alone.
	State json.RawMessage `json:"state,omitempty"`
}

// modelFailure is the failure an onModelFailure hook receives (§8): the
// platform's code (limit.budget, limit.rate for a limit at the edge), the
// reason, whether the same call may succeed later, the model's class
// (transient, rate_limited, budget, auth, ...) and the provider's own code.
type modelFailure struct {
	Code         string `json:"code"`
	Reason       string `json:"reason"`
	Retryable    bool   `json:"retryable"`
	Class        string `json:"class,omitempty"`
	ProviderCode string `json:"provider_code,omitempty"`
}

func failureOf(err error) modelFailure {
	f := modelFailure{Code: domain.CodeOf(err), Reason: err.Error()}
	if de := domain.As(err); de != nil {
		f.Reason, f.Retryable = de.Reason, de.Retryable
	}
	f.Class, f.ProviderCode = domain.ModelFailureOf(err)
	if l, ok := domain.ModelLimitOf(err); ok {
		// a limit at the edge says so in the platform's code, in the
		// provider's words
		f.Code, f.Retryable, f.ProviderCode = l.Code, l.Code == domain.CodeLimitRate, l.ProviderCode
		if l.Message != "" {
			f.Reason = l.Message
		}
	}
	return f
}

// runLoop answers the "loop" host op: it hands the batch (as the hooks left
// it) to the LoopRunner, or journals that none is installed. The reply goes
// back to the sandbox, which emits it after afterTurn has had its say. It
// runs on the operation's goroutine while the sandbox may be running other
// hook code, so it touches the step's effects only under withFX.
// settle is a hook's answer on a batch that completes the held calls
// (LoopRequest.Settle): the loop applies the answers and calls no model.
func (a *activation) runLoop(ctx context.Context, batch []domain.Message, settle bool) (json.RawMessage, error) {
	if a.instructions == "" {
		return json.Marshal(loopReply{})
	}
	runner := a.app.loader.opts.Loop
	if runner == nil {
		a.withFX(func() {
			a.fx.entry(map[string]any{"role": "system", "note": "no loop runner installed", "instructions": a.instructions})
		})
		return json.Marshal(loopReply{})
	}
	tools, skillTools, err := a.tools(ctx)
	if err != nil {
		return nil, err
	}
	skills, maxSkills, err := a.skills(ctx, tools, skillTools)
	if err != nil {
		return nil, err
	}
	tc := a.tc
	tc.Deltas = a.tc.Deltas
	// The loop builds on what beforeTurn staged this step, not the row's
	// state as of the start of the turn (activation.currentState); tc is a
	// copy (Activation and Agent are both value types here), so this never
	// touches a.tc.
	a.withFX(func() { tc.Agent.State = a.currentState() })
	start := tc.Agent.State
	// Beneath every wrapper below the runtime's own Checkpoint and Drain go
	// through the drive's gate (gatedCheckpoint), and only they: the report
	// hook runs on the event loop and must never wait under the gate.
	opCtx := ctx // the operation's ctx: it ends with the drive the loop runs in
	if cp := tc.Checkpoint; cp != nil {
		tc.Checkpoint = func(cctx context.Context, in domain.Step, opts ...domain.CheckpointOpts) error {
			return a.gatedCheckpoint(opCtx, cctx, cp, in, opts...)
		}
	}
	if raw := tc.Drain; raw != nil {
		tc.Drain = func(dctx context.Context) []domain.Message {
			return a.gatedDrain(opCtx, raw, dctx)
		}
	}
	// A child report the loop drains mid-turn runs the report hook before
	// the loop reads it (reportDrained): a hook that throws ends the loop,
	// and its error is the turn's.
	ctx, hookErr, cancel := a.reportDrained(ctx, &tc)
	defer cancel()
	if drain := tc.Drain; drain != nil {
		// what the loop drains is the turn's: a timer among it is received
		tc.Drain = func(dctx context.Context) []domain.Message {
			msgs := drain(dctx)
			a.withFX(func() {
				for _, m := range msgs {
					a.received = append(a.received, m.ID)
				}
			})
			return msgs
		}
	}
	res, err := runner.Run(ctx, LoopRequest{
		Turn: tc, Instructions: a.instructions, Policy: a.policy(), ToolSelectors: a.toolSelectors,
		Messages: batch, Tools: tools, Skills: skills, MaxSkills: maxSkills,
		ApprovalTo: approvalDefault(a.app.Manifest),
		Programs:   programHost{withTimeout: a.app.loader.opts.WithTimeout},
		Reply:      a.reply,
		Settle:     settle,
	})
	if herr := hookErr(); herr != nil {
		return nil, herr
	}
	if err != nil {
		err = fmt.Errorf("loop: %w", err)
		if ctx.Err() != nil || cut(err) || !a.hooks["onModelFailure"] {
			return nil, err
		}
		// The bundle asked to hear about it (§8): the hook may answer for the
		// model; otherwise the receive reports failed and this error stands.
		f := failureOf(err)
		a.withFX(func() {
			a.fx.loopErr = err
			a.fx.publish(domain.LedgerEventInput{Kind: domain.LedgerEventModelFailure, Payload: failureJSON(f)})
		})
		return json.Marshal(loopReply{Failure: &f})
	}
	out := loopReply{Streamed: res.Streamed, Ran: true, Passed: res.Passed}
	a.withFX(func() {
		if tc.Checkpoint == nil {
			// Without the runtime's checkpoints the entries, and the cost of
			// the calls they journal, are the host's step's.
			a.fx.entries = append(a.fx.entries, res.Entries...)
			a.fx.addMeter(res.Meter)
		} else if len(res.FinalEntries) > 0 || res.FinalMeter != nil {
			// The loop's final step, when it ended the turn on its calls (a
			// join, an approval's hold): not checkpointed; it is this step's,
			// committed final with what its calls staged (model.md §7.2).
			a.fx.entries = append(a.fx.entries, res.FinalEntries...)
			a.fx.addMeter(res.FinalMeter)
		}
		a.fx.absorb(res, start)
		a.fx.loopRan, a.fx.loopReply = true, res.Reply
		if res.Reply != "" {
			reply := res.Reply
			out.Reply = &reply
			a.fx.replyStreamed = res.Streamed
		}
		out.Value = res.ReplyValue
		// The loop's own state change, if any, is already layered onto what
		// beforeTurn staged (it started from that, via tc.Agent.State
		// above); hand it back so the bundle's view of ctx.agent.state is
		// current for afterTurn, instead of stuck at what beforeTurn alone
		// staged.
		out.State = a.fx.state
	})
	return json.Marshal(out)
}

// reportDrained wraps the turn's Drain so that messages the loop drains at a
// step boundary (a child report that arrived while the turn ran, merged
// under steer: model.md §7.2) run the sandbox's report hook before the loop
// reads them, as a report in the batch the turn started with does: the
// hook's contract is "a child report is in the batch", and a drained
// report is in it. The hook runs on the owner through callOnLoop, so what
// it stages (a setState, a send, its journal entry) is the step's, as a
// tool handler's is. A hook that throws cancels the loop's ctx; the error
// it returns then is the turn's. The runtime's Drain is untouched: the loop
// gets the drained messages as they came.
func (a *activation) reportDrained(ctx context.Context, tc *domain.Activation) (context.Context, func() error, context.CancelFunc) {
	drain := tc.Drain
	if drain == nil || !a.hooks["report"] {
		return ctx, func() error { return nil }, func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	var mu sync.Mutex
	var failed error
	tc.Drain = func(dctx context.Context) []domain.Message {
		msgs := drain(dctx)
		if len(msgs) == 0 {
			return msgs
		}
		if err := a.report(dctx, msgs); err != nil {
			mu.Lock()
			if failed == nil {
				failed = err
			}
			mu.Unlock()
			cancel()
		}
		return msgs
	}
	return ctx, func() error {
		mu.Lock()
		defer mu.Unlock()
		return failed
	}, cancel
}

// report runs the activation's report entry (sdk/src/runtime.ts) over
// messages drained mid-turn, presented as a receive's batch is.
func (a *activation) report(ctx context.Context, msgs []domain.Message) error {
	wire := actorMessages(msgs, 0)
	if err := a.senderDefinitions(ctx, wire); err != nil {
		return err
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return err
	}
	_, err = a.callOnLoop(ctx, func() (sobek.Value, error) {
		fn, ok := sobek.AssertFunction(a.act.Get("report"))
		if !ok {
			return nil, errors.New("activation has no report()")
		}
		return fn(a.act, a.vm.ToValue(string(raw)))
	})
	if err != nil {
		return fmt.Errorf("report hook: %w", err)
	}
	return nil
}

// policy is the agent's pinned model policy: the session's pinned config for
// this definition name, or an empty policy for the engine to fill from its
// base.
func (a *activation) policy() domain.ModelPolicy {
	params := sessionParams(a.tc.Session)
	if cfg, ok := params.Models[a.name]; ok {
		return cfg.Policy()
	}
	return domain.ModelPolicy{}
}

// journalFirst puts the batch's messages at the given places ahead of what
// the receive journaled, where the transcript reads in order: the agent's
// receive asks for those no loop saw (sdk/src/runtime.ts).
func (e *effects) journalFirst(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		At []int `json:"at"`
		// As is each message as the agent read it (sdk/src/present.ts: a
		// delivery presented as before bindings), its kind and payload;
		// absent: as it arrived.
		As []struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		} `json:"as"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, fmt.Errorf("journalFirst: %w", err)
	}
	head := make([]json.RawMessage, 0, len(in.At)+len(e.entries))
	for n, i := range in.At {
		if i < 0 || i >= len(e.a.batch) {
			return nil, fmt.Errorf("journalFirst: no message at %d of the batch", i)
		}
		m := e.a.batch[i]
		if n < len(in.As) && in.As[n].Kind != "" {
			m.Kind, m.Payload = domain.MessageKind(in.As[n].Kind), in.As[n].Payload
		}
		head = append(head, messageEntry(m))
	}
	e.entries = append(head, e.entries...)
	return json.RawMessage(`{}`), nil
}

func messageEntry(m domain.Message) json.RawMessage {
	e := map[string]any{"role": "user", "kind": string(m.Kind)}
	if m.Seq != 0 {
		e["seq"] = m.Seq
	}
	if len(m.Payload) > 0 {
		e["payload"] = json.RawMessage(m.Payload)
	}
	raw, _ := json.Marshal(e)
	return raw
}

func hasKind(ms []domain.Message, k domain.MessageKind) bool {
	for _, m := range ms {
		if m.Kind == k {
			return true
		}
	}
	return false
}

func failureJSON(f modelFailure) json.RawMessage {
	raw, _ := json.Marshal(f)
	return raw
}

// approvalDefault is who answers an approval that names no addressee
// (model.md §7.3c "Who answers an approval"): in an app that declares
// roles the operators (anyone who may post would be every player at
// the table); in one that declares none, nil (anyone who may post: the
// session's one user and its operators, as before 2026-10-04).
func approvalDefault(m domain.Manifest) *domain.CallAddressee {
	if len(m.Session.Roles) == 0 {
		return nil
	}
	return &domain.CallAddressee{Operators: true}
}
