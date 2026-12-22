package loop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The run tool (model.md §3.3 "The run tool"). Its argument is a short
// program the model writes, the body of an async function in JavaScript;
// the script host runs it in a sandbox of its own (domain.ProgramHost)
// with the agent's tools bound as async functions under `tools`. What the
// model reads back is what the program returned.
//
// Every call a program makes is a step: it goes through the same stages
// as a call of a response (judge, the recorded call, settle, the
// after-call stages: hooks, the output check, guardrails, the cycle guard,
// approvals and client tools, a fork's record and the intercepts, the
// meter, the span), and its outcome is journaled at once as a step entry
// of role "run", never a conversation item: the model's window holds the
// run call and its result, not the inner calls. An inner call's id, its
// idempotency key, is the run call's id with the call's tool, arguments
// and occurrence (programCallID), the same on a rerun and different for
// every other call.
//
// The run call is safe to run again by construction (it is annotated
// idempotent): after a crash the resume rule runs the program again from
// the top, and every call it already made returns its record and sends
// nothing. A call with no record that was in flight (its "begun" entry
// committed, its outcome not) follows the resume rule for its own tool
// (LoopTool.OnInterrupt): replay runs it again under the same key (no
// "begun" entry is written for one: a rerun is what it would get anyway),
// ask holds it as an approval to run again, park parks the actor (after an
// operator's unpark it reads unknown), and unknown throws "outcome unknown"
// into the program, recorded so a second resume takes the same branch. A
// held inner call (an approval, a client tool, a hold the tool returned)
// stops the program and holds the run call unanswered with the inner call
// in the record (the HeldCall names the inner call); when the answer comes,
// the run call runs again and the held call hands back its answer.
// now() and random() (and the globals Date.now(), new Date(),
// Math.random() the host shadows with them) are recorded the same way.

// holdProgram is the hold the run tool returns when its program stopped on
// held inner calls: settle and the resume rule take the inner calls' holds
// from programs.held (heldOutcome).
const holdProgram domain.HoldReason = "program"

// Program entries: a step entry of role "run" per inner call (begun when it
// is dispatched, for a tool that is neither read-only nor idempotent; done
// with its outcome) and per recorded now() and random().
const (
	roleRun          = "run"
	programKindCall  = "call"
	programKindNow   = "now"
	programKindRand  = "random"
	programPhaseOpen = "begun"
	programPhaseDone = "done"
)

// programEntry is one step entry of a program. Name carries the tool, and
// Arbor its cost, under the names a call's result item uses, so the cost
// views count an inner call as the tool call it is (domain.CallsOf).
type programEntry struct {
	Role   string           `json:"role"`
	Run    string           `json:"run"`
	ID     string           `json:"id"`
	Kind   string           `json:"kind"`
	Phase  string           `json:"phase,omitempty"`
	Name   string           `json:"name,omitempty"`
	Args   json.RawMessage  `json:"args,omitempty"`
	Output *string          `json:"output,omitempty"`
	Error  *programError    `json:"error,omitempty"`
	Value  json.RawMessage  `json:"value,omitempty"`
	Arbor  *domain.ItemMeta `json:"arbor,omitempty"`
}

// programError is an inner call's failure, as the program read it.
type programError struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

// programs is the turn's run-tool state: the lock under which the inner
// calls' stages run and commit, one at a time (they come from the
// programs' goroutines; the stages were written for the turn's), and the
// inner calls a stopped program held, by its run call.
type programs struct {
	mu   sync.Mutex
	hmu  sync.Mutex
	held map[string][]heldReq
	// decl caches the declarations by the tool set they render.
	decl map[string]string
}

func (p *programs) setHolds(runID string, hs []heldReq) {
	p.hmu.Lock()
	defer p.hmu.Unlock()
	if p.held == nil {
		p.held = map[string][]heldReq{}
	}
	p.held[runID] = hs
}

func (p *programs) takeHolds(runID string) []heldReq {
	p.hmu.Lock()
	defer p.hmu.Unlock()
	hs := p.held[runID]
	delete(p.held, runID)
	return hs
}

// programTools is the run tool, when the agent declares it (agent().run())
// and the host can run a program.
func (r *run) programTools(ctx context.Context) []domain.LoopTool {
	cfg, ok, err := domain.RunOf(r.agent)
	switch {
	case err != nil:
		r.log.WarnContext(ctx, "the run module's config does not parse; no run tool", slog.Any("error", err))
		return nil
	case !ok:
		return nil
	case r.req.Programs == nil:
		r.log.WarnContext(ctx, "the agent declares the run tool, and the host runs no programs; no run tool")
		return nil
	}
	cfg = cfg.WithDefaults()
	return []domain.LoopTool{{
		Name:        domain.RunToolName,
		Description: r.programDescription(ctx, cfg),
		Parameters: schema(map[string]any{"code": map[string]any{"type": "string",
			"description": "the program: the body of an async function in JavaScript, which awaits tools.<name>(args) and returns a JSON value"}}, "code"),
		// safe to run again by construction: every inner call it already
		// made hands back its record (the resume rule reruns it)
		Annotations: domain.ToolAnnotations{Idempotent: true},
		Call: func(ctx context.Context, call domain.ToolCall, args json.RawMessage) (json.RawMessage, error) {
			return r.runProgram(ctx, call, args, cfg)
		},
	}}
}

// programCallable says a program may call the tool: any tool of the table
// but the run tool itself and the platform's own (domain.ReservedToolName:
// spawn, send, broadcast, join, close, end_session, set_status, set_label,
// the tool and skill loaders, a supervisor's tools), the same line a fork's
// intercepts draw; a declared module's tools (memory, artifacts, search)
// act on the session's state as a script tool does, and are callable.
func (r *run) programCallable(name string) bool {
	if name == domain.RunToolName {
		return false
	}
	return r.tools.modules[name] || !domain.ReservedToolName(name)
}

// programTable is the tools a program may call this model call: what the
// model is offered of the table, less what a program may not call, by the
// name the program calls each by (the name the model is shown).
func (r *run) programTable() (names []string, byName map[string]domain.LoopTool) {
	byName = map[string]domain.LoopTool{}
	for _, t := range r.tools.offered() {
		if !r.programCallable(t.Name) {
			continue
		}
		n := t.Name
		if t.ModelName != "" {
			n = t.ModelName
		}
		names = append(names, n)
		byName[n] = t
	}
	sort.Strings(names)
	return names, byName
}

// programDescription is the run tool's description: what a program is,
// its limits, and the tools it may call as TypeScript declarations. It
// is rendered again for every model call (windowTools): a tool the model
// loads joins it.
func (r *run) programDescription(ctx context.Context, cfg domain.RunConfig) string {
	names, byName := r.programTable()
	tools := make([]domain.ProgramTool, 0, len(names))
	for _, n := range names {
		t := byName[n]
		tools = append(tools, domain.ProgramTool{Name: n, Description: t.Description, Parameters: t.Parameters, Output: t.Output})
	}
	key := strings.Join(names, "\x00")
	decl, ok := r.prog.decl[key]
	if !ok {
		var err error
		if decl, err = r.req.Programs.Declare(tools); err != nil {
			r.log.WarnContext(ctx, "the run tool's declarations were not rendered; it lists the tools by name", slog.Any("error", err))
			decl = "// " + strings.Join(names, ", ")
		}
		if r.prog.decl == nil {
			r.prog.decl = map[string]string{}
		}
		r.prog.decl[key] = decl
	}
	return fmt.Sprintf("Runs a short JavaScript program that calls your tools and returns what the program returns. "+
		"Use it when a task takes several tool calls whose results you only need to combine, filter or page through: "+
		"the calls run inside the program and only its return value comes back to you. "+
		"The code is the body of an async function: call a tool with `await tools.<name>(args)` (one object of arguments, "+
		"as you would send them; a call that fails throws an Error with `code` and `reason`, which the program may catch), "+
		"run calls together with Promise.all, and end with `return <value>`, a JSON value (a program that ends on an "+
		"expression instead, such as a call of a function it defined, returns that expression's value, and a program that "+
		"only defines functions runs its `main`). "+
		"console.log lines come back beside the result. "+
		"`now()` and `random()` (and Date.now(), new Date(), Math.random()) are recorded. "+
		"There is nothing else in scope: no network, no files, no messages. "+
		"At most %d tool calls and %s per program.\n\nThe tools:\n```ts\n%s\n```",
		cfg.MaxCalls, cfg.Timeout.D(), decl)
}

// refreshProgramTool renders the run tool's description for this model
// call (windowTools).
func (r *run) refreshProgramTool(ctx context.Context, t domain.LoopTool) domain.LoopTool {
	cfg, _, _ := domain.RunOf(r.agent)
	t.Description = r.programDescription(ctx, cfg.WithDefaults())
	return t
}

// programRun is one run of a run call's program: the run call, what an
// earlier run of it recorded, and the counters of this run.
type programRun struct {
	r       *run
	runID   string
	cfg     domain.RunConfig
	byName  map[string]domain.LoopTool
	recs    map[string]*programRecord
	sem     chan struct{}
	mu      sync.Mutex
	calls   int
	pending []json.RawMessage // now() and random() not yet committed: they ride the next commit
	held    []heldReq
	stopped bool
	fatal   error // the turn's failure, the first
}

// programRecord is what an earlier run of the program journaled for one
// call: begun (it was dispatched) and done (its outcome).
type programRecord struct {
	begun bool
	done  *programEntry
}

// errProgramStopped is what an inner call returns once the program is
// stopped (a held call, the turn's failure): the host ends the program.
var errProgramStopped = errors.New("the program is stopped")

// runProgram is the run tool's call: the program run by the host, each of
// its calls through the stages (programRun.call).
func (r *run) runProgram(ctx context.Context, call domain.ToolCall, args json.RawMessage, cfg domain.RunConfig) (json.RawMessage, error) {
	var in struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(args, &in); err != nil || strings.TrimSpace(in.Code) == "" {
		return nil, errors.New("run: code is the program, the body of an async function")
	}
	ctx, span := r.e.cfg.Tracer.Start(ctx, "arbor.tool.program", trace.WithAttributes(append(r.facets(),
		telemetry.KeyToolName.String(domain.RunToolName), telemetry.KeyToolCallID.String(call.ID()))...))
	defer span.End()
	recs, err := r.programRecords(ctx, call.ID())
	if err != nil {
		return nil, &turnFailure{err: err}
	}
	names, byName := r.programTable()
	pr := &programRun{r: r, runID: call.ID(), cfg: cfg, byName: byName, recs: recs, sem: make(chan struct{}, max(r.cfg.maxParallel, 1))}
	res, err := r.req.Programs.Run(ctx, domain.Program{Code: in.Code, Tools: names, Timeout: cfg.Timeout.D(),
		Call: pr.call, Now: pr.now, Random: pr.random})
	pr.mu.Lock()
	fatal, stopped, held := pr.fatal, pr.stopped, pr.held
	pr.mu.Unlock()
	if fatal != nil {
		span.RecordError(fatal)
		return nil, &turnFailure{err: fatal}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err := pr.flush(ctx); err != nil {
		return nil, &turnFailure{err: err}
	}
	if stopped {
		// held: the run call waits, unanswered, with the inner calls held
		r.prog.setHolds(call.ID(), held)
		return nil, &domain.Hold{Reason: holdProgram}
	}
	var pf *domain.ProgramFailure
	if errors.As(err, &pf) {
		span.RecordError(pf)
		return nil, errors.New(pf.Error())
	}
	if err != nil {
		return nil, fmt.Errorf("run: %w", err)
	}
	if len(res.Value) == 0 {
		res.Value = json.RawMessage(`null`)
	}
	return mustJSON(res), nil
}

// programCallID is an inner call's id, its idempotency key: the run call's
// id, a hash of the tool and its arguments, and the call's occurrence among
// the program's calls of them.
func programCallID(runID, tool string, args json.RawMessage, n int) string {
	sum := sha256.Sum256([]byte(tool + "\x00" + string(args)))
	return runID + "." + hex.EncodeToString(sum[:4]) + "." + strconv.Itoa(n)
}

// call is one call the program made: refused past the cap or for a tool it
// may not call; answered from its record when an earlier run made it; else
// through the stages.
func (pr *programRun) call(ctx context.Context, in domain.ProgramCall) (json.RawMessage, error) {
	pr.mu.Lock()
	if pr.stopped || pr.fatal != nil {
		pr.mu.Unlock()
		return nil, errProgramStopped
	}
	pr.calls++
	n := pr.calls
	pr.mu.Unlock()
	if n > pr.cfg.MaxCalls {
		return nil, &domain.ProgramCallError{Code: domain.CodeRunMaxCalls,
			Reason: fmt.Sprintf("the program made more than %d tool calls; do the rest in another run, or answer with what you have", pr.cfg.MaxCalls)}
	}
	tool, ok := pr.byName[in.Tool]
	if !ok {
		return nil, &domain.ProgramCallError{Code: domain.CodeRunUnknownTool, Reason: fmt.Sprintf("a program may not call %q: it is no tool of this program's table", in.Tool)}
	}
	r := pr.r
	id := programCallID(pr.runID, in.Tool, in.Args, in.N)
	c := domain.FunctionCall(id, tool.Name, string(in.Args))
	if rec := pr.recs[id]; rec != nil {
		if rec.done != nil {
			return pr.answer(ctx, rec.done)
		}
		// in flight when the node died, unless this turn decided it: the
		// answer to its interrupted approval (the resume rule's ask), or to
		// a hold its handler asked for at run time, after its begun entry
		// (ctx.needsApproval, ctx.pending); a resumed turn's decisions are
		// a crash's, and the call may have run after them
		_, decided := r.hold.decided[id]
		policy := tool.OnInterrupt() // replay: it runs again, under the same key
		if rec.begun && policy != domain.InterruptReplay && !(decided && !r.hold.resumed) {
			// the resume rule for its tool (LoopTool.OnInterrupt)
			note := ""
			switch policy {
			case domain.InterruptAsk:
				r.log.InfoContext(ctx, "resume: a program's interrupted call asks before it runs again", slog.String("tool", tool.Name), slog.String("call", id))
				return nil, pr.hold(r.interruptedHold(c, tool))
			case domain.InterruptPark:
				unparked, err := domain.ParkedOnResume(ctx, r.ledger(), id)
				if err != nil {
					return nil, pr.stop(fmt.Errorf("loop: read the actor's parks: %w", err))
				}
				if !unparked {
					r.log.WarnContext(ctx, "resume: a program's call was in flight and its tool says park; the actor parks", slog.String("tool", tool.Name), slog.String("call", id))
					return nil, pr.stop(domain.Conflict(domain.CodeParked, fmt.Sprintf("tool call %s (%s) was in flight when the node restarted, and its tool says park: an operator looks, then unparks the actor", id, tool.Name)).WithRetryable(false))
				}
				note = InterruptedUnparked
			}
			r.log.WarnContext(ctx, "resume: a program's call outcome unknown", slog.String("tool", tool.Name), slog.String("call", id))
			out := outcome{raw: interruptedResult(c, note), failed: true}
			e, err := pr.commitDone(ctx, c, out, domain.CodeRunOutcomeUnknown)
			if err != nil {
				return nil, pr.stop(err)
			}
			return pr.answer(ctx, e)
		}
	}
	pr.sem <- struct{}{}
	defer func() { <-pr.sem }()
	return pr.through(ctx, c, tool)
}

// through runs one inner call through the stages a call of a response
// goes through: a held call's answer, judge, the recorded call
// (dispatchOne), settle, its journal and the after-call stages.
func (pr *programRun) through(ctx context.Context, c domain.Item, tool domain.LoopTool) (json.RawMessage, error) {
	r := pr.r
	if d, ok := r.hold.decided[c.CallID]; ok && !d.run {
		// held and answered without running (answerHeld decided it): a
		// denial or a timeout, or a result in the handler's place, which
		// the tool's hooks and output schema shape as they would the
		// handler's (shapeAnswer)
		out := outcome{raw: d.result, failed: d.failed}
		if !d.failed && !d.asIs && tool.Shaped() {
			var fx effects
			out = r.runTool(ctx, &fx, tool, c, &outcome{raw: d.result})
			if out.err != nil {
				return nil, pr.stop(out.err)
			}
			out.events = append(fx.events, out.events...)
			fx.events = nil
			out.fx = fx.takeEffects()
			r.b.mu.Lock()
			r.b.staged.merge(&fx)
			r.b.mu.Unlock()
		}
		if d.metric != "" {
			r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), c.Name, d.metric)
		}
		r.prog.mu.Lock()
		e, err := pr.commitDone(ctx, c, out, "")
		r.prog.mu.Unlock()
		if err != nil {
			return nil, pr.stop(err)
		}
		return pr.answer(ctx, e)
	}

	r.prog.mu.Lock()
	plans, holdAt := r.judge(ctx, []domain.Item{c})
	if holdAt == 0 {
		// waits for approval before it runs
		r.prog.mu.Unlock()
		return nil, pr.hold(r.approvalHold(c))
	}
	p := plans[0]
	if p.held {
		r.prog.mu.Unlock()
		return nil, pr.hold(p.holds...)
	}
	if !p.job() {
		// answered by a stage without running: a refusal, a stub
		text := p.result.OutputText()
		out := outcome{raw: recordedRaw(text), failed: isErrorText(text)}
		code := domain.CodeToolFailed
		if p.verdict.refuses() {
			code = domain.CodeRunBlocked
		}
		e, err := pr.commitDone(ctx, c, out, code)
		r.prog.mu.Unlock()
		if err != nil {
			return nil, pr.stop(err)
		}
		return pr.answer(ctx, e)
	}
	if p.run && tool.OnInterrupt() != domain.InterruptReplay {
		// the resume rule needs to know it began
		begun := programEntry{Role: roleRun, Run: pr.runID, ID: c.CallID, Kind: programKindCall, Phase: programPhaseOpen, Name: c.Name, Args: json.RawMessage(c.Arguments)}
		if err := pr.commit(ctx, begun, nil); err != nil {
			r.prog.mu.Unlock()
			return nil, pr.stop(err)
		}
	}
	r.prog.mu.Unlock()

	if p.run || p.reshaped() {
		r.dispatchOne(ctx, p)
	}
	if p.out.err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, pr.stop(p.out.err)
	}

	r.prog.mu.Lock()
	defer r.prog.mu.Unlock()
	r.settle(ctx, plans)
	if p.held {
		return nil, pr.hold(p.holds...)
	}
	e, err := pr.commitDone(ctx, c, p.out, "")
	if err != nil {
		return nil, pr.stop(err)
	}
	for _, s := range pipeline.afterCall {
		s.fn(r, p)
	}
	return pr.answer(ctx, e)
}

// hold stops the program on held calls: the run call is held with them.
func (pr *programRun) hold(hs ...heldReq) error {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	for _, h := range hs {
		h.parent = pr.runID
		pr.held = append(pr.held, h)
	}
	pr.stopped = true
	return errProgramStopped
}

// stop stops the program on the turn's failure.
func (pr *programRun) stop(err error) error {
	pr.mu.Lock()
	defer pr.mu.Unlock()
	if pr.fatal == nil {
		pr.fatal = err
	}
	return errProgramStopped
}

// commitDone journals an inner call's outcome (the result as a call's is
// journaled: a placeholder when it is large) and returns its entry. code is
// the failure's code when the outcome says none.
func (pr *programRun) commitDone(ctx context.Context, c domain.Item, out outcome, code string) (*programEntry, error) {
	e := programEntry{Role: roleRun, Run: pr.runID, ID: c.CallID, Kind: programKindCall, Phase: programPhaseDone, Name: c.Name, Args: json.RawMessage(c.Arguments)}
	text := resultText(out.raw)
	if out.failed {
		if code == "" {
			code = domain.CodeToolFailed
		}
		e.Error = &programError{Code: code, Reason: errorText(text)}
	} else {
		journal, _ := pr.r.resultOutput(ctx, c, text)
		e.Output = &journal
	}
	e.Arbor = resultMeta(out, pr.r.actedFor())
	if err := pr.commit(ctx, e, &out); err != nil {
		return nil, err
	}
	return &e, nil
}

// commit journals one entry of the program as a checkpoint of its own,
// with what the program drew since the last one and, for a call's outcome,
// its cost, ledger events and effects. Under r.prog.mu.
func (pr *programRun) commit(ctx context.Context, e programEntry, out *outcome) error {
	r := pr.r
	pr.mu.Lock()
	entries := append(pr.pending, mustJSON(e))
	pr.pending = nil
	pr.mu.Unlock()
	rec := record{entries: entries}
	if out != nil {
		rec.cost, rec.events, rec.fx = out.meter, out.events, out.fx
		r.b.mu.Lock()
		r.b.res.Meter = r.b.res.Meter.Plus(out.meter)
		r.b.mu.Unlock()
		r.overBudget(ctx, out.meter)
	}
	return r.b.commit(ctx, rec)
}

// flush commits what the program drew that no call's commit carried.
func (pr *programRun) flush(ctx context.Context) error {
	pr.mu.Lock()
	pending := pr.pending
	pr.pending = nil
	pr.mu.Unlock()
	if len(pending) == 0 {
		return nil
	}
	pr.r.prog.mu.Lock()
	defer pr.r.prog.mu.Unlock()
	return pr.r.b.commit(ctx, record{entries: pending})
}

// answer is a recorded outcome as the program reads it: the result, or a
// failure it may catch.
func (pr *programRun) answer(ctx context.Context, e *programEntry) (json.RawMessage, error) {
	if e.Error != nil {
		return nil, &domain.ProgramCallError{Code: e.Error.Code, Reason: e.Error.Reason}
	}
	if e.Output == nil {
		return json.RawMessage(`null`), nil
	}
	return recordedRaw(pr.r.hydrate(ctx, *e.Output)), nil
}

// now is the program's n-th now(): its record, or the clock's, recorded.
func (pr *programRun) now(n int) int64 {
	id := pr.runID + "." + programKindNow + "." + strconv.Itoa(n)
	if rec := pr.recs[id]; rec != nil && rec.done != nil {
		var v int64
		if json.Unmarshal(rec.done.Value, &v) == nil {
			return v
		}
	}
	v := pr.r.e.cfg.Clock.Now().UnixMilli()
	pr.draw(id, programKindNow, mustJSON(v))
	return v
}

// random is the program's n-th random(): its record, or a draw (from the
// session's seeded source when it carries a seed), recorded.
func (pr *programRun) random(n int) float64 {
	id := pr.runID + "." + programKindRand + "." + strconv.Itoa(n)
	if rec := pr.recs[id]; rec != nil && rec.done != nil {
		var v float64
		if json.Unmarshal(rec.done.Value, &v) == nil {
			return v
		}
	}
	v := domain.Float64(pr.r.random(roleRun, pr.runID, strconv.Itoa(n)))
	pr.draw(id, programKindRand, mustJSON(v))
	return v
}

// draw keeps a recorded value for the next commit: until the program's next
// call is journaled, nothing it computed from the value has left the turn,
// so a crash before then may draw it again.
func (pr *programRun) draw(id, kind string, value json.RawMessage) {
	e := programEntry{Role: roleRun, Run: pr.runID, ID: id, Kind: kind, Phase: programPhaseDone, Value: value}
	pr.mu.Lock()
	pr.pending = append(pr.pending, mustJSON(e))
	pr.mu.Unlock()
}

// programRecords is what earlier runs of the run call's program journaled,
// by entry id: nothing for a call this activation made; for one in the
// history (a resumed turn's, or one held and now answered), the entries of
// every step since the epoch that made it.
func (r *run) programRecords(ctx context.Context, runID string) (map[string]*programRecord, error) {
	at := -1
	for i, it := range r.conv.history {
		if it.Kind() == domain.ItemFunctionCall && it.CallID == runID {
			at = i
		}
	}
	if at < 0 || at >= len(r.conv.epochs) {
		return nil, nil
	}
	below := r.agent.Epoch
	if len(r.conv.resumeSteps) > 0 {
		below = r.conv.resumeSteps[0].Epoch // the resumed turn's steps are carried by Resume
	}
	var steps []domain.TurnStep
	if from := r.conv.epochs[at]; from < below {
		src := r.readHistory(ctx, from)
		for {
			epoch, ok, err := src.next(ctx)
			if err != nil {
				return nil, fmt.Errorf("loop: the run call's records: %w", err)
			}
			if !ok {
				break
			}
			st, err := src.steps(ctx, epoch)
			if err != nil {
				return nil, fmt.Errorf("loop: the run call's records: %w", err)
			}
			if epoch < below {
				steps = append(st, steps...) // newest first: older ones go in front
			}
		}
	}
	steps = append(steps, r.conv.resumeSteps...)
	recs := map[string]*programRecord{}
	for _, e := range programEntries(steps) {
		if e.Run != runID {
			continue
		}
		rec := recs[e.ID]
		if rec == nil {
			rec = &programRecord{}
			recs[e.ID] = rec
		}
		switch e.Phase {
		case programPhaseOpen:
			rec.begun = true
		case programPhaseDone:
			e := e
			rec.done = &e
		}
	}
	return recs, nil
}

// programEntries is every program entry of steps, in order.
func programEntries(steps []domain.TurnStep) []programEntry {
	var out []programEntry
	for _, s := range steps {
		var raws []json.RawMessage
		if json.Unmarshal(s.Entries, &raws) != nil {
			continue
		}
		for _, raw := range raws {
			var e programEntry
			if json.Unmarshal(raw, &e) != nil || e.Role != roleRun || e.ID == "" {
				continue
			}
			out = append(out, e)
		}
	}
	return out
}

// isErrorText says a result is an error object ({"error": ...}).
func isErrorText(text string) bool {
	var v map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &v) != nil {
		return false
	}
	_, ok := v["error"]
	return ok && len(v) == 1
}

// errorText is the error a failed result carries, or the result itself.
func errorText(text string) string {
	var v struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(text), &v) == nil && v.Error != "" {
		return v.Error
	}
	return text
}
