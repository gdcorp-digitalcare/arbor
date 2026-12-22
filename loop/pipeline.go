package loop

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
)

// The loop as a pipeline (docs/2026-10-04-design-agent.md §2, 3c). A turn is a fixed
// sequence of stages, each a small function a feature defines in its own
// file; the order is the table below, and only the table, because order is
// behavior. docs/2026-10-04-design-agent.md carries the same table.
//
//	prepare      the activation: policy, unfinished turn, tools, history, fork
//	intake       the batch: held answers, the resume rule, passes, early ends
//	per model call:
//	  window       the request, source by source
//	  beforeModel  anything that ends the turn before spending
//	  (the recorded model call: generate)
//	  afterReply   the reply's guards and exits; the tool calls
//	  per tool call:
//	    beforeCall   judge it: answer without running, hold, or run
//	    (the recorded call: runTool)
//	    afterCall    what the turn learns from a journaled call
//	endState     what the final step commits of the agent's state
//	afterTurn    the result's last word (the wrap-up lever)
//
// The hooks around the loop (report, beforeTurn, afterTurn) are the SDK's,
// in the agent's receive (sdk/src/runtime.ts).

// verdict is what a stage decides.
type verdict int

const (
	goOn       verdict = iota // continue: the next stage runs
	answerCall                // answer this call with a result without running it (the plan carries it)
	holdCall                  // hold this call (the plan says why; holdsRest: it and every call after it)
	endTurn                   // end the turn: the decision carries its result, or its failure
	nextCall                  // make the next model call now: the rest of the stages do not run
)

// decision is a turn-level stage's verdict, with the turn's result (or its
// failure) when it ends the turn.
type decision struct {
	verdict verdict
	res     domain.LoopResult
	err     error
}

// ended ends the turn with res.
func ended(res domain.LoopResult) decision { return decision{verdict: endTurn, res: res} }

// endedWith ends the turn with res, or with err when it is not nil.
func endedWith(res domain.LoopResult, err error) decision {
	return decision{verdict: endTurn, res: res, err: err}
}

// failed ends the turn on err: nothing of the result commits.
func failed(err error) decision { return decision{verdict: endTurn, err: err} }

// The stage shapes.
type (
	// prepareStage readies the activation before any batch is read; policy
	// is the turn's model policy, which the first stage settles.
	prepareStage func(ctx context.Context, r *run, policy *domain.ModelPolicy) error
	// intakeStage reads the batch before the model is involved: it may end
	// the turn (a pass, a resumed reply, a halt) or set what later stages read.
	intakeStage func(ctx context.Context, r *run, in *intake) decision
	// windowSource contributes to the request of one model call, in order.
	windowSource func(ctx context.Context, r *run, w *window)
	// modelStage runs before each model call: it may end the turn.
	modelStage func(ctx context.Context, r *run, call int) decision
	// replyStage reads the model's reply: it may end the turn or make the
	// next call at once.
	replyStage func(ctx context.Context, r *run, rep *reply) decision
	// callStage judges one tool call before it runs, in call order:
	// goOn passes it to the next stage; answerCall, holdCall decide it.
	callStage func(ctx context.Context, r *run, p *callPlan) verdict
	// ranStage reads one call once its result is journaled, in call order.
	ranStage func(r *run, p *callPlan)
	// stateStage settles part of the agent's state for the final step and
	// says whether it changed it.
	stateStage func(r *run) bool
	// resultStage has the result's last word, after the final step is built
	// (a turn that failed has none).
	resultStage func(ctx context.Context, r *run, res *domain.LoopResult)
)

// stage is one entry of the table: a name for the reader (and the doc's
// table), and the function.
type stage[F any] struct {
	name string
	fn   F
}

// stages is the table's shape.
type stages struct {
	prepare     []stage[prepareStage]
	intake      []stage[intakeStage]
	window      []stage[windowSource]
	beforeModel []stage[modelStage]
	afterReply  []stage[replyStage]
	beforeCall  []stage[callStage]
	afterCall   []stage[ranStage]
	endState    []stage[stateStage]
	afterTurn   []stage[resultStage]
}

// pipeline is the order of the stages: the one place it is written (set in
// init: the stages reach the table back through finish).
var pipeline stages

func init() {
	pipeline = stages{
		prepare: []stage[prepareStage]{
			{"model policy", preparePolicy},                // pipeline.go
			{"unfinished turn", prepareUnfinished},         // status.go
			{"tool table", prepareTools},                   // loop.go
			{"history: the journal", prepareHistory},       // history.go
			{"history: compaction or window", prepareFold}, // compact.go
			{"intercepts", prepareIntercepts},              // intercept.go
			{"replay record", prepareReplay},               // replay.go
		},
		intake: []stage[intakeStage]{
			{"held calls answered", intakeHeld},           // held.go
			{"resume rule", intakeResume},                 // resume.go
			{"stale wakes dropped", intakeStaleWakes},     // subagents.go
			{"nothing new", intakeNothingNew},             // subagents.go
			{"child events held", intakeChildEvents},      // subagents.go
			{"join passes", intakeJoinPasses},             // subagents.go
			{"batch consumed", intakeConsume},             // loop.go
			{"join pass ends the turn", intakeJoinPass},   // subagents.go
			{"halted on replay", intakeHalted},            // guardrails.go
			{"resumed reply", intakeResumedReply},         // resume.go
			{"waiting or ended by a call", intakeWaiting}, // held.go
			{"settled for a hook", intakeSettled},         // held.go
		},
		window: []stage[windowSource]{
			{"conversation", windowConversation},        // request.go
			{"loaded skills", windowSkills},             // skills.go
			{"modules and tool sources", windowModules}, // request.go
			{"working memory", windowMemory},            // memory.go
			{"speaker tags", windowSpeakers},            // window.go
			{"children", windowChildren},                // children.go
			{"supervisor mode", windowSupervisor},       // supervisor.go
			{"deferred tools", windowDeferredTools},     // toolset.go
			{"budget: conserve", windowConserve},        // budget.go
			{"budget: exhausted", windowExhausted},      // budget.go
			{"cycle note", windowCycleNote},             // cycles.go
			{"closing directive", windowClosing},        // cycles.go
			{"leaked-call note", windowLeakNote},        // leakguard.go
			{"typed reply note", windowReplyNote},       // reply.go
			{"tool catalog", windowTools},               // request.go
		},
		beforeModel: []stage[modelStage]{
			{"drain at the boundary", modelDrain},     // interrupt.go
			{"max steps", modelMaxSteps},              // cycles.go
			{"budget exhausted", modelExhausted},      // budget.go
			{"meter allows", modelMeter},              // budget.go
			{"fold within the turn", modelFoldInTurn}, // compact.go
		},
		afterReply: []stage[replyStage]{
			{"interrupted", replyInterrupted},            // interrupt.go
			{"closing call", replyClosing},               // cycles.go
			{"replay branched, strict", replyBranched},   // replay.go
			{"failed", replyFailed},                      // pipeline.go
			{"paused", replyPaused},                      // pause.go
			{"leaked-call note spent", replyLeakNote},    // leakguard.go
			{"typed reply note spent", replyNoteSpent},   // reply.go
			{"empty completion", replyEmpty},             // cycles.go
			{"final reply", replyFinal},                  // leakguard.go
			{"tool calls", replyTools},                   // calls.go
			{"tools interrupted", replyToolsInterrupted}, // interrupt.go
			{"halted", replyHalted},                      // guardrails.go
			{"a call ended the turn", replyStopped},      // calls.go
			{"cycle observed", replyCycle},               // cycles.go
		},
		beforeCall: []stage[callStage]{
			{"still held", callStillHeld},             // held.go
			{"decided without running", callDecided},  // held.go
			{"unknown tool", callUnknown},             // calls.go
			{"load after a run", callLoadAfterRun},    // calls.go
			{"repeated failure", callRepeatedFailure}, // calls.go
			{"policy", callPolicy},                    // guardrails.go
			{"intercepts", callIntercept},             // intercept.go
			{"identical-result stub", callStub},       // cycles.go
			{"approval", callApproval},                // held.go
			{"client tool", callClient},               // held.go
		},
		afterCall: []stage[ranStage]{
			{"failure counted", ranFailure}, // calls.go
			{"cycle record", ranCycle},      // cycles.go
		},
		endState: []stage[stateStage]{
			{"join and children", (*run).joinState}, // subagents.go
			{"loaded tools", (*run).toolsState},     // toolset.go
			{"loaded skills", (*run).skillsState},   // skills.go
			{"status", (*run).statusState},          // status.go
			{"module keys", (*run).stepStateFinal},  // stepcall.go
			{"held calls", (*run).heldState},        // held.go
			{"call ids", (*run).callsState},         // generate.go
		},
		afterTurn: []stage[resultStage]{
			{"wrap-up lever", closeIdleChildren}, // backstops.go
		},
	}
}

// Run implements domain.LoopRunner: the pipeline, in order.
func (e *Engine) Run(ctx context.Context, req domain.LoopRequest) (res domain.LoopResult, err error) {
	r := e.newRun(req)
	// The facets ride the context from here down, so the gateway's and the
	// providers' spans carry the session too.
	ctx = telemetry.WithFacets(ctx, r.facetSet())
	ctx, span := e.cfg.Tracer.Start(ctx, "arbor.loop.run", trace.WithAttributes(r.facets()...))
	defer span.End()
	span.SetAttributes(attribute.String("budget.mode", string(r.budgetMode())))
	defer func() {
		if err == nil {
			for _, s := range pipeline.afterTurn {
				s.fn(ctx, r, &res)
			}
		}
	}()
	var policy domain.ModelPolicy
	for _, s := range pipeline.prepare {
		if err := s.fn(ctx, r, &policy); err != nil {
			return domain.LoopResult{}, err
		}
	}
	in := &intake{batch: r.batch()}
	for _, s := range pipeline.intake {
		if d := s.fn(ctx, r, in); d.verdict == endTurn {
			return d.res, d.err
		}
	}
	for call := 1; ; call++ {
		if d := r.modelCall(ctx, policy, call); d.verdict == endTurn {
			return d.res, d.err
		}
	}
}

// modelCall is one round of the turn: the stages before the model call,
// the recorded call, and the stages after its reply.
func (r *run) modelCall(ctx context.Context, policy domain.ModelPolicy, call int) decision {
	for _, s := range pipeline.beforeModel {
		if d := s.fn(ctx, r, call); d.verdict == endTurn {
			return d
		}
	}
	resp, err := r.generate(ctx, policy, call)
	rep := &reply{call: call, resp: resp, err: err}
	if resp != nil {
		rep.calls = resp.Calls()
	}
	for _, s := range pipeline.afterReply {
		if d := s.fn(ctx, r, rep); d.verdict != goOn {
			return d
		}
	}
	return decision{verdict: nextCall}
}

// newRun is the turn's data over the request. A delivery reaches every
// behavior as the entry itself; the loop reads it as it reads a message
// (present.go).
func (e *Engine) newRun(req domain.LoopRequest) *run {
	req.Messages, req.Turn.Batch = presentAll(req.Messages), presentAll(req.Turn.Batch)
	if drain := req.Turn.Drain; drain != nil {
		req.Turn.Drain = func(ctx context.Context) []domain.Message { return presentAll(drain(ctx)) }
	}
	tc := req.Turn
	a := tc.Agent
	r := &run{e: e, req: req, agent: a, tools: newTable(), b: newStepBuilder(tc), gen: modelCalls{ids: map[string]bool{}},
		log: e.cfg.Logger.With(slog.String(string(telemetry.KeySessionID), a.SessionID), slog.String(string(telemetry.KeySessionKind), string(tc.Session.Kind.OrLive())), slog.String(string(telemetry.KeyAgentID), a.ID), slog.Int64(string(telemetry.KeyTurnEpoch), a.Epoch), slog.String(string(telemetry.KeyLogSource), telemetry.LogSourceLoop))}
	r.b.stateBase = r.stepStateBase
	r.esc = newEscalation(tc)
	r.cfg.voices = e.voicesFor(a, tc.Session)
	r.cfg.maxCalls, r.cfg.maxParallel = e.knobInt(domain.TunableMaxCalls, e.cfg.MaxCalls), e.knobInt(domain.TunableMaxParallelTool, e.cfg.MaxParallelTools)
	if cfg, ok, err := domain.ModuleConfig[domain.HTTPConfig](a.Modules, domain.ModuleHTTP); err == nil && ok {
		r.cfg.exposure = cfg
	}
	return r
}

// preparePolicy settles the turn's model policy: the session's pin, else the
// node's base model.
func preparePolicy(_ context.Context, r *run, policy *domain.ModelPolicy) error {
	*policy = r.req.Policy
	if len(policy.Candidates) == 0 {
		*policy = r.e.cfg.Base.Policy()
	}
	if len(policy.Candidates) == 0 || policy.Candidates[0].Model == "" {
		return model.Invalid("loop", "the agent has no model: nothing was pinned and the node has no base model")
	}
	r.mock.policy = *policy // a mock tool's answer is the agent's model's (mock.go)
	r.conv.policy = *policy
	return nil
}

// intake is what the intake stages share: the batch, what of it the turn
// keeps, and what reading it decided.
type intake struct {
	batch []domain.Message
	kept  []domain.Message // the batch less stale wakes and held calls' answers
	// answered: the batch answered the held calls and the waiting calls were
	// replayed; waiting: it does not complete the record (the turn passes);
	// stop: a call ended the turn (a join, a further hold); resuming:
	// neither answered nor waiting, so the resume rule applies; passJoin:
	// the batch passes under a pending join.
	answered, waiting, stop, resuming, passJoin bool
}

// reply is what the after-reply stages share: the model call's number, its
// response (nil when it failed), its failure, its tool calls, and whether
// they ended the turn.
type reply struct {
	call  int
	resp  *model.Response
	err   error
	calls []domain.Item
	stop  bool
}

// replyFailed ends the turn on a failed model call.
func replyFailed(_ context.Context, _ *run, rep *reply) decision {
	if rep.err != nil {
		return failed(rep.err)
	}
	return decision{}
}
