package loop

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
)

// The model's intercepts (model.md §2.12 "Intercepts"). A model row of the
// session's table (the actor's role's, model:<role>, else model's) answers
// its model calls: stub with a reply per call, fault with the gateway's
// failure, recorded from the record. The replay: a fork whose model row is
// recorded answers its model calls from its origin's exchanges
// (domain.ExchangeReader, the record the artifact sink keeps) instead of a
// provider, until the first request the record does not hold: the branch
// point. A decorator over the gateway does it, chosen per activation from
// the session's pinned params (never a catalog read):
//
//   - each call's request, as the gateway would send it (requestView), is
//     put in canonical form (replayRequest: the model and its options, the
//     instructions, the items, the tools, the call's purpose; the stream
//     flag, item ids and accounting, timestamps and ids left out or
//     numbered by first appearance, domain.Canonical) and matched against
//     the origin's exchanges of the same definition not yet answered from,
//     oldest first; the row's tolerated parts are left out of the match
//     against an exchange the origin made up to and including the row's
//     through (default: the fork's position), so a variant is answered
//     from the record before that point;
//   - a match answers with the recorded response and usage at zero cost
//     (domain.CostReplayed); the fork's own exchange is marked replayed,
//     naming the one it came from, and is how a later activation knows
//     that record is spent;
//   - the first miss is the branch point: the turn stages a replay_branched
//     fact (domain.ReplayBranch: the actor, the nearest recorded request
//     and which parts of the request differed), shown on a root's outbox,
//     and from then on every call of the session is live; a strict replay
//     ends there instead: the call fails, and the turn ends the session
//     with outcome replay_branched.
//
// Tool calls follow their own rows (intercept.go).

// errReplayStrict is the call a strict replay refuses at its branch point.
var errReplayStrict = domain.New("conflict.replay_branched", "the replay left the record: the request is not one the origin made").WithRetryable(false)

// replayState is a replay fork's record for one activation.
type replayState struct {
	params domain.ForkParams
	// row is the model's recorded row: its strict and its tolerated parts.
	row      domain.Intercept
	tolerate map[string]bool
	// live: the session branched already (a replay_branched fact), or this
	// activation did: every call goes to the gateway.
	live bool
	// record is the origin's exchanges of this agent's definition not yet
	// answered from, oldest first.
	record []recordedCall
	// branch is the branch this activation found, staged once.
	branch *domain.ReplayBranch
	staged bool
}

// recordedCall is one origin exchange as the matcher reads it; tolerant
// when the origin made it at or before the row's through, so the row's
// tolerated parts are left out of its match.
type recordedCall struct {
	ref      string
	req      replayRequest
	resp     json.RawMessage
	tolerant bool
}

// replayRequest is a model request in canonical form, by part
// (domain.ReplayPart*), and its items one by one.
type replayRequest struct {
	parts map[string]string
	items []string
}

// replayParts is the order the parts are rendered and reported in.
var replayParts = []string{domain.ReplayPartPurpose, domain.ReplayPartModel, domain.ReplayPartInstructions, domain.ReplayPartTools,
	domain.ReplayPartItems, domain.ReplayPartOptions}

// replayDrop are the keys left out of a request's canonical form: what does
// not say what was asked (the stream flag, a truncation's count, an item's
// id, accounting and provider data, a tool's wire name).
var replayDrop = []string{"stream", "truncated", "dropped_items", "id", "arbor", "providerData", "wire_name"}

// replayIDKeys are the keys whose value is an id whatever its form.
var replayIDKeys = []string{"callId", "call_id"}

// canonicalRequest is a recorded request (the exchange's request, in
// requestView's shape) in canonical form, purpose included.
func canonicalRequest(purpose string, raw json.RawMessage) replayRequest {
	var v struct {
		Model        json.RawMessage   `json:"model"`
		Instructions json.RawMessage   `json:"instructions"`
		Items        []json.RawMessage `json:"items"`
		Tools        json.RawMessage   `json:"tools"`
		Temperature  json.RawMessage   `json:"temperature"`
		TopP         json.RawMessage   `json:"top_p"`
		MaxTokens    json.RawMessage   `json:"max_tokens"`
		Reasoning    json.RawMessage   `json:"reasoning"`
		Options      json.RawMessage   `json:"options"`
	}
	_ = json.Unmarshal(raw, &v)
	c := domain.NewCanonical(replayDrop, replayIDKeys)
	q := replayRequest{parts: map[string]string{domain.ReplayPartPurpose: purpose}}
	q.parts[domain.ReplayPartModel] = c.JSON(v.Model)
	q.parts[domain.ReplayPartInstructions] = c.JSON(v.Instructions)
	q.parts[domain.ReplayPartTools] = c.JSON(v.Tools)
	for _, it := range v.Items {
		q.items = append(q.items, c.JSON(it))
	}
	q.parts[domain.ReplayPartItems] = c.Render(toAny(q.items))
	q.parts[domain.ReplayPartOptions] = c.Render(map[string]any{"temperature": c.JSON(v.Temperature), "top_p": c.JSON(v.TopP),
		"max_tokens": c.JSON(v.MaxTokens), "reasoning": c.JSON(v.Reasoning), "options": c.JSON(v.Options)})
	return q
}

func toAny(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// diff is the parts of q that differ from o, in replayParts order, and the
// index of the first item that differs (-1 when the items are equal).
func (q replayRequest) diff(o replayRequest) ([]string, int) {
	var parts []string
	for _, p := range replayParts {
		if q.parts[p] != o.parts[p] {
			parts = append(parts, p)
		}
	}
	item := -1
	for i := 0; i < max(len(q.items), len(o.items)); i++ {
		if i >= len(q.items) || i >= len(o.items) || q.items[i] != o.items[i] {
			item = i
			break
		}
	}
	return parts, item
}

// against is the parts q differs from a recorded call in, less the
// tolerated ones when the call is tolerant, and the first differing item.
func (st *replayState) against(q replayRequest, rec recordedCall) ([]string, int) {
	parts, item := q.diff(rec.req)
	if !rec.tolerant || len(st.tolerate) == 0 {
		return parts, item
	}
	kept := parts[:0:0]
	for _, p := range parts {
		if !st.tolerate[p] {
			kept = append(kept, p)
		}
	}
	return kept, item
}

// take answers q from the record: the oldest recorded call it matches,
// removed from the record.
func (st *replayState) take(q replayRequest) (recordedCall, bool) {
	for i, rec := range st.record {
		if parts, _ := st.against(q, rec); len(parts) == 0 {
			st.record = append(st.record[:i:i], st.record[i+1:]...)
			return rec, true
		}
	}
	return recordedCall{}, false
}

// nearest is the recorded call q differs least from (the fewest parts, the
// oldest first), with the parts and the first item that differ; none when
// the record holds nothing for this definition.
func (st *replayState) nearest(q replayRequest) (rec recordedCall, parts []string, item int, ok bool) {
	best := -1
	for _, c := range st.record {
		p, it := st.against(q, c)
		if best < 0 || len(p) < best {
			best, rec, parts, item, ok = len(p), c, p, it, true
		}
	}
	return rec, parts, item, ok
}

// modelIntercept is a stub's or a fault's model row for one activation and
// the actor's model calls so far (when the row counts them).
type modelIntercept struct {
	row   domain.Intercept
	calls int
}

// prepareReplay reads the model's row for the activation (a prepare
// stage): nothing for a model live; a stub's or a fault's row and the
// calls it counts from; a replay fork's record, every call live once the
// session has branched.
func prepareReplay(ctx context.Context, r *run, _ *domain.ModelPolicy) error {
	row, ok := r.modelRow(ctx)
	if !ok {
		return nil
	}
	if row.Mode == domain.InterceptStub || row.Mode == domain.InterceptFault {
		mi := &modelIntercept{row: row}
		if counts(row) {
			n, err := r.modelCallsBefore(ctx)
			if err != nil {
				return err
			}
			mi.calls = n
		}
		r.modelIcpt = mi
		return nil
	}
	p, ok := domain.ForkOf(r.req.Turn.Session.Params)
	if !ok || row.Mode != domain.InterceptRecorded {
		return nil // recorded is a fork's: a fresh session's row is refused at its open
	}
	st := &replayState{params: p, row: row, tolerate: map[string]bool{}}
	for _, part := range row.Tolerate {
		st.tolerate[part] = true
	}
	r.replay = st
	sid := r.agent.SessionID
	if l := r.e.cfg.Ledger; l != nil {
		evs, err := l.LedgerEvents(ctx, sid, []string{domain.LedgerEventReplayBranched}, 0, 1)
		if err != nil {
			return err
		}
		if len(evs) > 0 {
			st.live = true
			return nil
		}
	}
	reader := r.e.cfg.ExchangeRecords
	if reader == nil {
		r.log.WarnContext(ctx, "replay: this engine reads no exchanges; the first model call branches")
		return nil
	}
	// what this fork already answered from the record (its own exchanges
	// name the ones they replayed)
	own, err := reader.SessionExchanges(ctx, sid)
	if err != nil {
		return err
	}
	spent := map[string]bool{}
	for _, x := range own {
		if x.Replayed && x.ReplayOf != "" {
			spent[x.ReplayOf] = true
		}
	}
	origin, err := reader.SessionExchanges(ctx, p.From)
	if err != nil {
		return err
	}
	tolerant, err := r.tolerantExchanges(ctx, st)
	if err != nil {
		return err
	}
	def := domain.DefinitionName(r.agent)
	for _, x := range origin {
		if spent[x.Ref] || x.Error != nil || len(x.Response) == 0 || definitionOf(x.DefinitionURN) != def {
			continue
		}
		st.record = append(st.record, recordedCall{ref: x.Ref, req: canonicalRequest(x.Purpose, x.Request), resp: x.Response, tolerant: tolerant[x.Ref]})
	}
	return nil
}

// tolerantExchanges is the origin's exchanges a tolerant row leaves its
// parts out of the match against: the ones its counterpart actor's steps
// at or before the row's through (default: the fork's position), or the
// fork's copies of them, name (domain.ItemMeta.Exchange). None when the
// row tolerates nothing.
func (r *run) tolerantExchanges(ctx context.Context, st *replayState) (map[string]bool, error) {
	if len(st.tolerate) == 0 {
		return nil, nil
	}
	through := st.row.Through
	if through == 0 {
		through = st.params.At
	}
	steps, err := r.originSteps(ctx, st.params, func(pos int64) bool { return pos <= through })
	if err != nil {
		return nil, err
	}
	// and the fork's own copy of them (a fork copies its origin's steps
	// through its position, naming the same exchanges)
	if r.icpt != nil {
		for _, s := range r.icpt.journal {
			if s.Pos <= min(through, st.params.At) {
				steps = append(steps, s)
			}
		}
	}
	out := map[string]bool{}
	for _, it := range journalItems(steps) {
		if it.Arbor != nil && it.Arbor.Exchange != "" {
			out[it.Arbor.Exchange] = true
		}
	}
	return out, nil
}

// definitionOf is the definition name an urn names ("" when malformed).
func definitionOf(urn string) string {
	_, name, _, err := domain.ParseDefinitionURN(urn)
	if err != nil {
		return ""
	}
	return name
}

// generator is the gateway this call goes through: the stub or the fault
// the model's row answers the agent's own calls with (a compaction's, a
// mock tool's go to the gateway), or the replay decorator over it in a
// replay fork that has not branched.
func (r *run) generator(purpose string, call int) Generator {
	if mi := r.modelIcpt; mi != nil && purpose == purposeGenerate {
		mi.calls++
		if mi.row.Mode == domain.InterceptStub {
			return stubGenerator{r: r, row: mi.row, k: mi.calls}
		}
		if mi.row.Faults(mi.calls) {
			return faultGenerator{r: r, fault: mi.row.FaultOf()}
		}
		return r.e.cfg.Generator
	}
	if r.replay == nil || r.replay.live {
		return r.e.cfg.Generator
	}
	return replayGenerator{r: r, next: r.e.cfg.Generator, purpose: purpose, call: call}
}

// stubGenerator answers a model call with the row's k-th value: its text
// and the tool calls it asks for (domain.ModelStubOf), at zero cost.
type stubGenerator struct {
	r   *run
	row domain.Intercept
	k   int
}

func (g stubGenerator) Generate(_ context.Context, _ domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	r := g.r
	r.gen.intercepted = domain.InterceptStub
	s, err := domain.ModelStubOf(g.row.Value(g.k))
	var out []domain.Item
	if s.Text != "" {
		out = append(out, domain.AssistantText(s.Text))
	}
	for i, c := range s.Calls {
		args := string(c.Arguments)
		if args == "" {
			args = "{}"
		}
		out = append(out, domain.FunctionCall(stubCallID(r.agent.Epoch, g.k, i), c.Name, args))
	}
	resp := &model.Response{Model: "stub", Output: out, Finish: model.FinishStop, Served: domain.Served{Provider: "intercept", Model: "stub"},
		Cost: domain.Cost{Priced: true, Source: domain.CostStubbed}, Intercepted: domain.InterceptStub}
	return func(yield func(model.Event, error) bool) {
		if err != nil {
			yield(model.Event{}, err)
			return
		}
		if req.Stream && s.Text != "" {
			if !yield(model.Event{Type: model.EventTextDelta, Delta: s.Text}, nil) {
				return
			}
		}
		yield(model.Event{Type: model.EventDone, Response: resp}, nil)
	}
}

// faultGenerator fails a model call as the gateway would: a transient
// failure (HTTP 503) when the fault is retryable, a malformed reply
// otherwise, which no retry mends.
type faultGenerator struct {
	r     *run
	fault domain.Fault
}

func (g faultGenerator) Generate(context.Context, domain.ModelPolicy, model.Request) iter.Seq2[model.Event, error] {
	g.r.gen.intercepted = domain.InterceptFault
	e := &model.Error{Provider: "gateway", Class: model.ClassMalformed, Message: orDefault(g.fault.Message, "the model's reply could not be read")}
	if g.fault.Retryable {
		e.Class, e.Status, e.Message = model.ClassTransient, 503, orDefault(g.fault.Message, "the model is unavailable")
	}
	return func(yield func(model.Event, error) bool) { yield(model.Event{}, e) }
}

// replayGenerator answers from the record, and branches on the first miss.
type replayGenerator struct {
	r       *run
	next    Generator
	purpose string
	call    int
}

func (g replayGenerator) Generate(ctx context.Context, policy domain.ModelPolicy, req model.Request) iter.Seq2[model.Event, error] {
	r, st := g.r, g.r.replay
	q := canonicalRequest(g.purpose, requestView(req, r.e.cfg.MaxExchangeBytes))
	if rec, ok := st.take(q); ok {
		resp, err := replayedResponse(rec)
		return func(yield func(model.Event, error) bool) {
			if err != nil {
				yield(model.Event{}, err)
				return
			}
			if text := resp.Text(); req.Stream && text != "" {
				if !yield(model.Event{Type: model.EventTextDelta, Delta: text}, nil) {
					return
				}
			}
			yield(model.Event{Type: model.EventDone, Response: resp}, nil)
		}
	}
	b := &domain.ReplayBranch{Agent: r.agent.ID, Definition: domain.DefinitionName(r.agent), Epoch: r.agent.Epoch, Call: g.call,
		Diff: []string{}, Item: -1, Strict: st.row.Strict}
	if rec, parts, item, ok := st.nearest(q); ok {
		b.Exchange, b.Diff, b.Item = rec.ref, parts, item
	} else {
		b.Diff = []string{domain.ReplayPartUnrecorded}
	}
	st.branch, st.live = b, true
	r.log.InfoContext(ctx, "replay branched", slog.String("exchange", b.Exchange), slog.Any("diff", b.Diff), slog.Bool("strict", b.Strict))
	if st.row.Strict {
		return func(yield func(model.Event, error) bool) { yield(model.Event{}, errReplayStrict) }
	}
	return g.next.Generate(ctx, policy, req)
}

// replayedResponse is a recorded response as the gateway would have
// returned it, at zero cost, naming the exchange it came from.
func replayedResponse(rec recordedCall) (*model.Response, error) {
	var v exchangeResponse
	if err := json.Unmarshal(rec.resp, &v); err != nil {
		return nil, domain.Internal("replay: decode the recorded response "+rec.ref, err)
	}
	return &model.Response{ID: v.ID, Model: v.Model, Output: v.Items, Usage: v.Usage, Finish: model.Finish(v.Finish), FinishDetail: v.FinishDetail,
		Served: v.Served, Attempts: v.Attempts, Cost: domain.Cost{Priced: true, Source: domain.CostReplayed}, Replayed: rec.ref, Intercepted: domain.InterceptRecorded}, nil
}

// stageBranch stages the branch this activation found, once: the
// replay_branched fact, with the step that commits next, and on a root's
// outbox (a child's outbox is its report path).
func (r *run) stageBranch() {
	st := r.replay
	if st == nil || st.branch == nil || st.staged {
		return
	}
	st.staged = true
	r.b.stageEvent(domain.LedgerEventReplayBranched, st.branch)
	if r.agent.ParentID == "" {
		var body map[string]any
		_ = json.Unmarshal(mustJSON(st.branch), &body)
		r.b.emit(domain.LedgerEventReplayBranched, body)
	}
	r.b.audit(map[string]any{"event": "replay.branched", "exchange": st.branch.Exchange, "diff": st.branch.Diff})
}

// replyBranched ends a strict replay at its branch point (an after-reply
// stage, before a failed call ends the turn): the branch is recorded, the
// session's outcome is replay_branched (on the entry root's outbox), and
// every live root is terminated, which closes the session.
func replyBranched(ctx context.Context, r *run, rep *reply) decision {
	if rep.err == nil || !errors.Is(rep.err, errReplayStrict) {
		return decision{}
	}
	r.stageBranch()
	var targets []string
	if r.e.cfg.Agents != nil {
		rows, err := r.e.cfg.Agents.ListAgents(ctx, r.agent.SessionID)
		if err != nil {
			return failed(err)
		}
		for _, a := range rows {
			if a.ParentID == "" && a.ID != r.agent.ID && a.Status != domain.AgentClosed && a.Status != domain.AgentClosing {
				targets = append(targets, a.ID)
			}
		}
	}
	o := domain.Outcome{Status: domain.OutcomeStatusFor(domain.EndReasonReplayBranched), EndReason: domain.EndReasonReplayBranched,
		Summary: "the replay left the record"}
	var sends []domain.Send
	if r.req.Turn.Session.EntryAgent == r.agent.ID {
		// the entry root's outcome is the session's; another actor's branch
		// leaves the store to derive it when the roots close
		sends = append(sends, domain.Send{To: domain.ToOutside, Type: domain.KindOutcome, Body: mustJSON(o)})
	}
	sends = append(sends, domain.TerminateSends(targets)...)
	self := r.agent.ID
	if r.agent.ParentID != "" {
		self = ""
	}
	if self != "" {
		sends = append(sends, domain.Send{To: domain.Address(self), Type: string(domain.KindTerminate), Body: mustJSON(map[string]string{"reason": o.EndReason})})
	}
	r.b.stageWith(nil, func(s *effects) { s.sends = append(s.sends, sends...) })
	r.b.audit(map[string]any{"event": "replay.strict_end", "terminated": emptyIfNil(targets)})
	return ended(r.finish(domain.ExitCompleted, ""))
}
