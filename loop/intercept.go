package loop

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/jsonschema"
	"github.com/loaapp/arbor/telemetry"
)

// Intercepts (model.md §2.12 "Intercepts", docs/2026-10-21-design-eval.md §5.3). A
// session's table (params.intercepts, domain.Intercepts) says who answers
// each recorded call; the loop answers the two it makes, the model's and
// the tools': a model row resolves where the replay sits (replay.go,
// generator), a tool row in the before-call stage that decides a call
// (callIntercept) and, for a mode that is computed off the turn's
// goroutine (generate, fuzz, fault), in runTool, so the tool's before
// hook, its output check and its after hook run over every answer. A
// cutpoint with no row takes the session's default: the model live; a
// tool recorded in a fork (fork.go), live in a fresh session.
//
// The platform's own tools (spawn, send, remember, ...) are the actor's
// voice and are never intercepted: a row applies to the external tools
// (the registry's and the bundle's, and a module's recorded ones,
// r.tools.external). The model is never
// told: the request is the one it would have been sent. What answered a
// call is marked on its record (domain.ItemMeta.Intercepted on the result
// or the response's items, domain.Exchange.Intercepted on the model call's
// exchange) and in the audit.
//
// Calls are counted per actor (a stub's list, a fault's after and every):
// a tool's calls are its function calls in the actor's journal past the
// fork's position, then this activation's in call order; a model's calls
// are the exchanges the actor recorded in its session, then this
// activation's. A seed (params.seed) makes every draw repeat
// (domain.SeededFor, keyed by the actor's definition and the call).

// interceptState is the session's table as one activation reads it.
type interceptState struct {
	table    domain.Intercepts
	fork     bool
	at       int64 // the fork's position: steps at or before it are the origin's
	seed     *int64
	scenario string
	def      string // the actor's definition: what a draw is keyed by
	// tools counts each tool row's calls (by cutpoint) so far.
	tools map[string]int
	// journal is the actor's journal, read once when a fork or a counting
	// row needs it.
	journal []domain.TurnStep
}

// prepareIntercepts reads the session's table (a prepare stage), the
// record a fork's recorded tools answer from (fork.go), and the calls a
// counting tool row has seen.
func prepareIntercepts(ctx context.Context, r *run, _ *domain.ModelPolicy) error {
	params := r.req.Turn.Session.Params
	st := &interceptState{table: domain.InterceptsOf(params), scenario: domain.ScenarioOf(params), def: domain.DefinitionName(r.agent), tools: map[string]int{}}
	if seed, ok := domain.SeedOf(params); ok {
		st.seed = &seed
	}
	f, fork := domain.ForkOf(params)
	st.fork, st.at = fork, f.At
	r.icpt = st
	var steps []domain.TurnStep
	if fork || st.countsTools() {
		var err error
		if steps, err = r.journalSteps(ctx); err != nil {
			return err
		}
		st.journal = steps
	}
	if fork {
		if err := r.setupFork(ctx, f, steps); err != nil {
			return err
		}
	}
	if st.countsTools() {
		for _, s := range steps {
			if s.Pos <= st.at {
				continue // the origin's: a replay counts its own calls
			}
			for _, it := range journalItems([]domain.TurnStep{s}) {
				if it.Kind() != domain.ItemFunctionCall || domain.ReservedToolName(it.Name) {
					continue
				}
				if _, named := st.table.ToolNamed(it.Name); !named && !r.tools.external[it.Name] {
					continue // a module's unrecorded tool only a row naming it answers
				}
				if row, ok := st.table.Tool(it.Name); ok {
					st.tools[row.Cutpoint]++
				}
			}
		}
	}
	return nil
}

// countsTools says a tool row depends on how many calls it has seen: a
// stub with a list, a fault with after or every.
func (st *interceptState) countsTools() bool {
	for _, in := range st.table {
		if c, err := domain.ParseCutpoint(in.Cutpoint); err == nil && c.Kind == domain.CutTool && counts(in) {
			return true
		}
	}
	return false
}

func counts(in domain.Intercept) bool {
	return in.Mode == domain.InterceptStub && len(in.Values) > 1 || in.Mode == domain.InterceptFault && (in.After > 0 || in.Every > 0)
}

// random is a draw source for the call named by parts: the session's
// seeded one when it carries a seed (keyed by the actor's definition and
// parts), the engine's otherwise.
func (r *run) random(parts ...string) domain.Random {
	if st := r.icpt; st != nil && st.seed != nil {
		return domain.SeededFor(*st.seed, append([]string{st.def}, parts...)...)
	}
	return r.e.cfg.Random
}

// toolRow is the row that answers a call of the tool: its own or the
// every-tool row; the default (recorded in a fork, live in a fresh
// session) when there is none.
func (st *interceptState) toolRow(name string) domain.Intercept {
	if row, ok := st.table.Tool(name); ok {
		return row
	}
	return st.defaultTool()
}

// defaultTool is a tool's mode when no row names it: recorded in a fork,
// live in a fresh session.
func (st *interceptState) defaultTool() domain.Intercept {
	if st.fork {
		return domain.Intercept{Cutpoint: domain.CutTool, Mode: domain.InterceptRecorded}
	}
	return domain.Intercept{Cutpoint: domain.CutTool, Mode: domain.InterceptLive}
}

// callIntercept applies the table to one call (a before-call stage):
// answered here, left to runTool (p.out.by), refused, or run.
func callIntercept(ctx context.Context, r *run, p *callPlan) verdict {
	switch fv, out := r.interceptDecide(ctx, p.c, p.tool); fv {
	case forkAnswer:
		p.out, p.answered = out, true
		return answerCall
	case forkRefuse:
		p.result = resultItem(p.c.CallID, p.c.Name, out.raw)
		return answerCall
	}
	return goOn
}

// interceptDecide applies the table to one external call, on the turn's
// goroutine and in call order, so a call is numbered in order and
// identical calls take the record in order: answered here (recorded,
// stub), answered by runTool in the handler's place (generate, fuzz,
// fault: the outcome's by), refused (a fork's record missing, a
// destructive tool in a fork), or run.
func (r *run) interceptDecide(ctx context.Context, c domain.Item, tool domain.LoopTool) (forkVerdict, outcome) {
	st := r.icpt
	if st == nil || domain.ReservedToolName(c.Name) {
		return forkRun, outcome{}
	}
	if !r.tools.external[c.Name] {
		// a module's unrecorded tool: the fork's default and the every-tool row leave
		// it to act on the session's own state; a row naming it answers it
		if _, named := st.table.ToolNamed(c.Name); !named {
			return forkRun, outcome{}
		}
	}
	row := st.toolRow(c.Name)
	if counts(row) {
		st.tools[row.Cutpoint]++
	}
	k := st.tools[row.Cutpoint]
	if row.Mode == domain.InterceptFault && !row.Faults(k) {
		if !r.tools.external[c.Name] {
			return forkRun, outcome{} // a module's unrecorded tool's default: it runs
		}
		row = st.defaultTool() // a call the fault does not apply to takes the default
	}
	audit := func() {
		r.b.audit(map[string]any{"event": "intercept." + row.Mode, "tool": c.Name, "call_id": c.CallID, "cutpoint": row.Cutpoint, "n": k})
	}
	switch row.Mode {
	case domain.InterceptLive:
		// a destructive tool runs in a live fork only where a row names it
		// (tool:<name>): the every-tool row and the default never reach the
		// outside world for it
		if _, named := st.table.ToolNamed(c.Name); st.fork && tool.Annotations.Destructive && !named {
			r.b.notice(domain.LedgerEventGuardrailBlock, map[string]any{"event": "guardrail.block", "tool": c.Name, "call_id": c.CallID, "rule": guardRuleForkLive, "reason": ForkDestructive, "action": domain.GuardBlock})
			r.log.WarnContext(ctx, "destructive tool call refused in a fork", slog.String("tool", c.Name))
			r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), c.Name, telemetry.ToolBlocked)
			return forkRefuse, outcome{raw: mustJSON(map[string]string{"error": ForkDestructive}), failed: true}
		}
		return forkRun, outcome{}
	case domain.InterceptRecorded:
		return r.recordedAnswer(ctx, c, tool)
	case domain.InterceptStub:
		audit()
		return forkAnswer, outcome{raw: append(json.RawMessage(nil), row.Value(k)...), answered: domain.InterceptStub}
	case domain.InterceptGenerate, domain.InterceptFuzz, domain.InterceptFault:
		audit()
		return forkAnswer, outcome{by: &row}
	}
	return forkRun, outcome{}
}

// The faults' results, as the model reads them: nothing says the failure
// was a replay's.
const (
	faultToolError   = "the tool failed"
	faultToolTimeout = "the tool did not answer within its timeout"
)

// CodeToolFault is a tool error a fault row answered with; CodeToolTimeout
// a timeout it answered with.
const (
	CodeToolFault   = "tool.failed"
	CodeToolTimeout = "unavailable.tool_timeout"
)

// interceptAnswer answers a call in its handler's place by the row's mode
// (runTool, off the turn's goroutine): the model in JSON mode against the
// output schema (generate, with the session's scenario), a value drawn from
// the schema (fuzz, under the seed), or a failure (fault).
func (r *run) interceptAnswer(ctx context.Context, tool domain.LoopTool, c domain.Item, args json.RawMessage, progress func(string), row domain.Intercept) invoked {
	switch row.Mode {
	case domain.InterceptGenerate:
		h := r.newHandle(c, nil, progress)
		began := r.e.cfg.Clock.Now()
		raw, resp, exchange, err := r.GenerateResult(ctx, MockRequest{Tool: tool.Name, Description: tool.Description, Arguments: args, Output: tool.Output, Scenario: r.icpt.scenario})
		return invoked{call: h, raw: raw, err: err, took: r.e.cfg.Clock.Now().Sub(began), model: resp, exchange: exchange, answered: domain.InterceptGenerate}
	case domain.InterceptFuzz:
		draw := jsonschema.Fuzz
		if row.Invalid {
			draw = jsonschema.FuzzInvalid
		}
		raw, err := draw(tool.Output, r.random(row.Cutpoint, c.CallID))
		if err != nil {
			err = domain.New(domain.CodeToolInvalidOutput, fmt.Sprintf("%s: no value could be drawn from its output schema: %v", tool.Name, err)).WithRetryable(false)
		}
		return invoked{call: r.newHandle(c, nil, progress), raw: raw, err: err, answered: domain.InterceptFuzz}
	}
	f := row.FaultOf()
	inv := invoked{call: r.newHandle(c, nil, progress), answered: domain.InterceptFault}
	switch f.Kind {
	case domain.FaultTimeout:
		inv.err = domain.New(CodeToolTimeout, orDefault(f.Message, faultToolTimeout)).WithRetryable(true)
	case domain.FaultMalformed:
		// what breaks the output schema, or a truncated document where the
		// tool declares none
		raw, err := jsonschema.FuzzInvalid(tool.Output, r.random(row.Cutpoint, c.CallID))
		if len(tool.Output) == 0 || err != nil {
			raw = mustJSON(`{"result": [{"id": 1, "na`)
		}
		inv.raw = raw
	default:
		inv.err = domain.New(CodeToolFault, orDefault(f.Message, faultToolError)).WithRetryable(f.Retryable)
	}
	return inv
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// modelRow is the row that answers the actor's model calls: its role's,
// else the every-model row; live when there is none.
func (r *run) modelRow(ctx context.Context) (domain.Intercept, bool) {
	st := r.icpt
	if st == nil || !st.table.Has(domain.CutModel) {
		return domain.Intercept{}, false
	}
	role := ""
	if m, err := domain.ParseManifest(r.req.Turn.Session.Manifest); err == nil {
		role = m.Agents[domain.DefinitionName(r.agent)].Model
	} else {
		r.log.WarnContext(ctx, "intercepts: the session's manifest does not parse; a role's row is not found", slog.Any("error", err))
	}
	row, ok := st.table.Model(role)
	if !ok || row.Mode == domain.InterceptLive {
		return domain.Intercept{}, false
	}
	return row, true
}

// modelCalls is how many model calls the actor made in its session before
// this activation (its exchanges of purpose generate): what a counting
// model row numbers from. 0 without an exchange reader.
func (r *run) modelCallsBefore(ctx context.Context) (int, error) {
	reader := r.e.cfg.ExchangeRecords
	if reader == nil {
		return 0, nil
	}
	xs, err := reader.SessionExchanges(ctx, r.agent.SessionID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, x := range xs {
		if x.AgentID == r.agent.ID && x.Purpose == purposeGenerate {
			n++
		}
	}
	return n, nil
}

// purposeGenerate is the agent's own model call (purposeOf of its span):
// the call a model stub or fault stands in for. A compaction's call, a
// mock tool's, a summary's go to the gateway.
const purposeGenerate = "generate"

// stubCallID is a stubbed reply's i-th tool call's id: unique in the
// actor's journal (its epoch and the model call's number), the same on
// every run.
func stubCallID(epoch int64, k, i int) string {
	return "stub_" + strconv.FormatInt(epoch, 10) + "_" + strconv.Itoa(k) + "_" + strconv.Itoa(i)
}
