package loop

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// A fork's recorded tools (model.md §2.12 "Intercepts"). A fork is a
// session whose params carry `fork` (domain.ForkOf); a tool its table does
// not name, or names recorded, answers from the origin's record: a call
// the origin already made, same name and arguments (JSON, whitespace and
// key order aside), is answered with the origin's result without running;
// identical calls replay the origin's results in order, across activations
// too. A call with no record runs live when the tool is read-only, and
// otherwise fails with a result the model can adapt to. A live tool in a
// fork runs, except a destructive one, which refuses (intercept.go).
//
// The record applies to the external tools (the registry's and the
// bundle's) and to a module's tool that declares itself recorded
// (domain.LoopTool.Recorded: the coding module's ws_ tools, whose effects
// are a workspace's and a remote's): the platform's own (remember, notes,
// spawn, recall, ...) and a module's other tools act on the fork's own
// state and always run. The model is never told it is in
// a fork, since that would change what it does: the request is the one the
// origin would have sent. The audit (fork.recorded, fork.unrecorded) and
// the ledger (fork_replayed, guardrail_block with rule fork_live) are.

// Fork refusals: the results the model reads.
const (
	ForkNoRecord    = "no recorded result for this call in the origin; the fork runs tools in recorded mode"
	ForkDestructive = "destructive tools do not run in a fork"
)

// guardRuleForkLive is the record's rule for a destructive call refused in
// a live fork.
const guardRuleForkLive = "fork_live"

// forkState is a fork's record for one activation: the origin's results
// not yet replayed, by call (forkKey), oldest first.
type forkState struct {
	params domain.ForkParams
	record map[string][]recordedResult
}

type recordedResult struct {
	callID string
	output string
}

// forkKey is a call by name and arguments, the arguments as normalized JSON
// (whitespace and key order aside); arguments that are not JSON compare as
// written.
func forkKey(name, args string) string {
	var v any
	norm := strings.TrimSpace(args)
	if norm == "" {
		norm = "{}"
	}
	if json.Unmarshal([]byte(norm), &v) == nil {
		norm = string(mustJSON(v))
	}
	return name + "\x00" + norm
}

// setupFork indexes a fork's recorded results once for the activation
// (prepareIntercepts hands it the agent's journal, steps): every external
// tool's call and result, a program's inner calls among them (program.go:
// a fork's program answers its calls from the origin's), less the ones
// this fork already replayed (its fork_replayed events) and its own
// refusals. The journal is walked whole, not windowed: the record is what
// the origin did, whatever the model still sees of it. A replay (a model
// row recorded) also answers from what the origin recorded after the copy
// stopped.
func (r *run) setupFork(ctx context.Context, p domain.ForkParams, steps []domain.TurnStep) error {
	f := &forkState{params: p, record: map[string][]recordedResult{}}
	r.tools.fork = f
	if domain.InterceptsOf(r.req.Turn.Session.Params).Replays() {
		// a replay from an earlier position needs what came after it
		later, err := r.originSteps(ctx, p, func(pos int64) bool { return pos > p.At })
		if err != nil {
			return err
		}
		steps = append(append([]domain.TurnStep(nil), steps...), later...)
	}
	items := journalItems(steps)
	answers, spent := r.forkReplays(ctx)
	for _, e := range programEntries(steps) {
		if e.Kind != programKindCall || e.Phase != programPhaseDone || e.Error != nil || e.Output == nil ||
			!r.tools.external[e.Name] || answers[e.ID] || spent[e.ID] {
			continue
		}
		k := forkKey(e.Name, string(e.Args))
		f.record[k] = append(f.record[k], recordedResult{callID: e.ID, output: *e.Output})
	}
	calls := map[string]domain.Item{}
	for _, it := range items {
		switch it.Kind() {
		case domain.ItemFunctionCall:
			calls[it.CallID] = it
		case domain.ItemFunctionCallResult:
			c, ok := calls[it.CallID]
			if !ok || !r.tools.external[c.Name] || answers[it.CallID] || spent[it.CallID] {
				continue
			}
			// the handler's result, before an after hook shaped it: the
			// hook runs over the answer again (runTool)
			out := it.HandledText()
			if isForkRefusal(out) {
				continue
			}
			k := forkKey(c.Name, c.Arguments)
			f.record[k] = append(f.record[k], recordedResult{callID: c.CallID, output: out})
		}
	}
	return nil
}

// journalSteps is every step the agent journaled: each epoch before this
// one down to the history's epoch bound (MaxEpochs epochs back, the
// resumed one among them, as loadHistory counts them), and the resumed
// epoch. It is read in the one walk the history reads too (walkJournal).
func (r *run) journalSteps(ctx context.Context) ([]domain.TurnStep, error) {
	if r.conv.walked == nil {
		if err := r.walkJournal(ctx); err != nil {
			return nil, err
		}
	}
	var resumeEpoch int64 = -1
	if len(r.conv.resumeSteps) > 0 {
		resumeEpoch = r.conv.resumeSteps[0].Epoch
	}
	w := r.conv.walked
	var steps []domain.TurnStep
	for k := len(w.epochs) - 1; k >= 0; k-- { // oldest first
		if e := w.epochs[k]; resumeEpoch < 0 || e < resumeEpoch {
			steps = append(steps, w.steps[e]...)
		} // else carried by Resume (a turn may span epochs)
	}
	return append(steps, r.conv.resumeSteps...), nil
}

// journalWalk is the agent's journal as one walk read it, down to floor:
// the epochs with steps, newest first, and their steps.
type journalWalk struct {
	floor  int64
	epochs []int64
	steps  map[int64][]domain.TurnStep
}

// walkJournal reads the agent's journal once, down to the epoch bound,
// for what reads it whole (a fork's record, a counting intercept); the
// history walks what it read (historySource) instead of reading it again.
func (r *run) walkJournal(ctx context.Context) error {
	floor := r.agent.Epoch - int64(r.e.cfg.MaxEpochs)
	w := &journalWalk{floor: floor, steps: map[int64][]domain.TurnStep{}}
	src := r.readHistory(ctx, floor)
	for {
		epoch, ok, err := src.next(ctx)
		if err != nil {
			return fmt.Errorf("loop: read the journal: %w", err)
		}
		if !ok {
			break
		}
		st, err := src.steps(ctx, epoch)
		if err != nil {
			return fmt.Errorf("loop: load steps for epoch %d: %w", epoch, err)
		}
		if len(st) > 0 {
			w.epochs = append(w.epochs, epoch)
			w.steps[epoch] = st
		}
	}
	r.conv.walked = w
	return nil
}

// needsJournal says the activation reads its journal whole: a fork's
// record, or an intercept that counts a tool's calls.
func (r *run) needsJournal() bool {
	params := r.req.Turn.Session.Params
	_, fork := domain.ForkOf(params)
	return fork || (&interceptState{table: domain.InterceptsOf(params)}).countsTools()
}

// originSteps is the steps of the origin's actor standing where this one
// stands (domain.ForestPlaces) whose positions keep admits: a replay's
// record past the fork point. Nothing when the engine reads no agent rows
// or the origin has no such actor (an archived origin's rows are in its
// archive file, which the loop does not read).
func (r *run) originSteps(ctx context.Context, p domain.ForkParams, keep func(pos int64) bool) ([]domain.TurnStep, error) {
	if r.e.cfg.Agents == nil || p.From == "" {
		return nil, nil
	}
	mine, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
	if err != nil {
		return nil, fmt.Errorf("loop: the fork's actors: %w", err)
	}
	theirs, err := r.e.cfg.Agents.ListAgents(ctx, p.From)
	if domain.HasCode(err, "not_found") {
		return nil, nil // the origin was purged: its record went with it
	}
	if err != nil {
		return nil, fmt.Errorf("loop: the origin's actors: %w", err)
	}
	place := domain.ForestPlaces(mine)[r.agent.ID]
	var origin *domain.Agent
	for id, pl := range domain.ForestPlaces(theirs) {
		if pl == place {
			for i := range theirs {
				if theirs[i].ID == id {
					origin = &theirs[i]
				}
			}
		}
	}
	if origin == nil {
		return nil, nil
	}
	var steps []domain.TurnStep
	for epoch := max(int64(1), origin.Epoch-int64(r.e.cfg.MaxEpochs)+1); epoch <= origin.Epoch; epoch++ {
		st, err := r.e.cfg.Steps.LoadSteps(ctx, origin.ID, epoch)
		if err != nil {
			return nil, fmt.Errorf("loop: load the origin's steps for epoch %d: %w", epoch, err)
		}
		for _, s := range st {
			if keep(s.Pos) {
				steps = append(steps, s)
			}
		}
	}
	return steps, nil
}

// forkReplays reads this agent's fork_replayed notes from its own ledger:
// the fork's calls that were answered from the record, and the origin's
// calls whose results they spent. Without a ledger reader, every activation
// replays from the first record.
func (r *run) forkReplays(ctx context.Context) (answers, spent map[string]bool) {
	answers, spent = map[string]bool{}, map[string]bool{}
	notes, err := r.notes(ctx, domain.LedgerEventForkReplayed)
	if err != nil {
		r.log.WarnContext(ctx, "fork replays not read; the record replays from its start", slog.Any("error", err))
		return answers, spent
	}
	for _, n := range notes {
		var p domain.ForkReplayedPayload
		if json.Unmarshal(n.Body, &p) != nil || p.AgentID != r.agent.ID {
			continue
		}
		answers[p.CallID], spent[p.OriginCallID] = true, true
	}
	return answers, spent
}

// isForkRefusal says whether a result is one of the fork's own refusals:
// not a record of anything.
func isForkRefusal(out string) bool {
	var v struct {
		Error string `json:"error"`
	}
	return json.Unmarshal([]byte(out), &v) == nil && (v.Error == ForkNoRecord || v.Error == ForkDestructive)
}

// forkVerdict is what the fork's record decided about one call.
type forkVerdict int

const (
	forkRun    forkVerdict = iota // run it as any session would
	forkAnswer                    // answered without running: the outcome is the answer
	forkRefuse                    // refused: the outcome is the refusal
)

// recordedAnswer answers one external call from the fork's record, on the
// turn's goroutine and in call order (so identical calls take the record in
// order). It writes the audit; the outcome of an answer carries its
// fork_replayed event, which commits with the result, and is marked
// recorded.
func (r *run) recordedAnswer(ctx context.Context, c domain.Item, tool domain.LoopTool) (forkVerdict, outcome) {
	f := r.tools.fork
	if f == nil {
		return forkRun, outcome{}
	}
	k := forkKey(c.Name, c.Arguments)
	if q := f.record[k]; len(q) > 0 {
		rec := q[0]
		f.record[k] = q[1:]
		r.b.audit(map[string]any{"event": "fork.recorded", "tool": c.Name, "call_id": c.CallID, "origin_call_id": rec.callID})
		ev := domain.LedgerEventInput{Kind: domain.LedgerEventForkReplayed, Payload: mustJSON(domain.ForkReplayedPayload{
			AgentID: r.agent.ID, Tool: c.Name, CallID: c.CallID, OriginCallID: rec.callID})}
		return forkAnswer, outcome{raw: recordedRaw(r.hydrate(ctx, rec.output)), events: []domain.LedgerEventInput{ev}, answered: domain.InterceptRecorded}
	}
	if tool.Annotations.ReadOnly || tool.RunsOnClient {
		// read-only: live; a client tool's call: held for the client, as
		// in any session (the platform never runs it, so there is nothing
		// to keep from running; in a replay its answer is the origin's,
		// fed to the fork's call at its place)
		return forkRun, outcome{}
	}
	r.b.audit(map[string]any{"event": "fork.unrecorded", "tool": c.Name, "call_id": c.CallID})
	r.e.cfg.Metrics.ToolRefused(ctx, r.metricDims(ctx), c.Name, telemetry.ToolBlocked)
	return forkRefuse, outcome{raw: mustJSON(map[string]string{"error": ForkNoRecord}), failed: true}
}

// recordedRaw is a recorded result's text as the value it was: JSON as
// itself, so a tool's after hook and output schema read the value the
// handler returned; any other text as a JSON string. The model reads the
// same text either way (resultText).
func recordedRaw(text string) json.RawMessage {
	if t := strings.TrimSpace(text); t != "" && json.Valid([]byte(t)) {
		return json.RawMessage(t)
	}
	return mustJSON(text)
}

// hydrate is a recorded result as the origin's model read it: a placeholder
// (a result too large to journal) becomes the bytes it stands for, when the
// artifact can be read; otherwise the result as journaled.
func (r *run) hydrate(ctx context.Context, output string) string {
	if !strings.HasPrefix(strings.TrimSpace(output), "{") {
		return output
	}
	var ph Placeholder
	dec := json.NewDecoder(bytes.NewReader([]byte(output)))
	dec.DisallowUnknownFields()
	if dec.Decode(&ph) != nil || ph.Kind != "tool_result" || ph.Ref == "" || r.e.cfg.Artifacts == nil {
		return output
	}
	data, err := r.readArtifact(ctx, ph.Ref)
	if err != nil {
		r.log.WarnContext(ctx, "recorded result's artifact not read; replaying the placeholder", slog.String("ref", ph.Ref), slog.Any("error", err))
		return output
	}
	return string(data)
}

// readArtifact reads an artifact of the agent's session, from its own home
// alone. A fork owns the bytes its copied steps name (ForkSession copies
// them into the fork's home when it is made, F-5), so a ref is never read
// through the origin: an origin purged since takes nothing from the fork.
func (r *run) readArtifact(ctx context.Context, ref string) ([]byte, error) {
	_, data, err := r.e.cfg.Artifacts.Get(ctx, r.agent.SessionID, ref)
	return data, err
}
