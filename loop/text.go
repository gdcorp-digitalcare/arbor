package loop

import (
	"context"
	"log/slog"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/model"
	"github.com/loaapp/arbor/telemetry"
)

// A model call made outside the loop: a hook's ctx.llm.text (model.md
// §10.5, §3.2). One user message under the node's base policy, no tools,
// no history; recorded as an exchange as the loop's own calls are
// (recordExchange, purpose llm_text), its ref handed back for the call's
// cost record.

// TextCall is one such call: the agent it is made for, its number among
// the activation's text calls (from 1), and the prompt.
type TextCall struct {
	Agent  domain.Agent
	Call   int
	Prompt string
	// Active tells the turn that is making the call that it is busy
	// (domain.Activation.MarkActive): the call in flight is its activity.
	// Nil: nothing is told.
	Active func()
}

// TextResult is what a text call answered: the text, what served it, its
// usage and cost, and the ref of its recorded exchange ("" when exchanges
// are off or the record could not be written).
type TextResult struct {
	Text     string
	Served   domain.Served
	Usage    domain.Usage
	Cost     domain.Cost
	Exchange string
}

// spanText is a text call's span; its last segment is the exchange's
// purpose (purposeOf).
const spanText = "arbor.llm.text"

// Text makes one text call through the engine's gateway under its base
// model and records its exchange, failed or not.
func (e *Engine) Text(ctx context.Context, c TextCall) (TextResult, error) {
	policy := e.cfg.Base.Policy()
	if len(policy.Candidates) == 0 || policy.Candidates[0].Model == "" {
		return TextResult{}, model.Invalid("loop", "the node has no base model for a text call")
	}
	a := c.Agent
	r := &run{e: e, agent: a, req: domain.LoopRequest{Turn: domain.Activation{Agent: a}}, gen: modelCalls{ids: map[string]bool{}},
		log: e.cfg.Logger.With(slog.String(string(telemetry.KeySessionID), a.SessionID), slog.String(string(telemetry.KeyAgentID), a.ID),
			slog.String(string(telemetry.KeyLogSource), telemetry.LogSourceLoop))}
	r.gen.provider = primaryProvider(policy)
	ctx, span := e.cfg.Tracer.Start(ctx, spanText, trace.WithAttributes(telemetry.KeySessionID.String(a.SessionID), telemetry.KeyAgentID.String(a.ID),
		telemetry.KeyModelProvider.String(r.gen.provider)))
	defer span.End()
	req := model.Request{Items: []domain.Item{domain.UserText(c.Prompt)}}
	started := e.cfg.Clock.Now()
	var events gatewayEvents
	var resp *model.Response
	var err error
	gctx, timedOut, endWatch := e.watchCall(ctx, policy, c.Active)
	defer endWatch()
	for ev, gerr := range e.cfg.Generator.Generate(gctx, policy, req) {
		if gerr != nil {
			err = gerr
			break
		}
		switch ev.Type {
		case model.EventRetract:
			if ev.Retract != nil {
				events.retractions = append(events.retractions, *ev.Retract)
			}
		case model.EventFallback:
			if ev.Fallback != nil {
				events.fallbacks = append(events.fallbacks, *ev.Fallback)
			}
		case model.EventDone:
			resp = ev.Response
		}
	}
	if (err != nil || resp == nil) && timedOut() {
		err = callTimedOut(policy)
	}
	if err == nil && resp == nil {
		err = model.Malformed("loop", "the gateway ended without a response", nil)
	}
	if err != nil {
		span.RecordError(err)
		resp = nil
	}
	ref := r.recordExchange(ctx, spanText, policy, req, resp, events, err, started, c.Call)
	if err != nil {
		return TextResult{}, err
	}
	return TextResult{Text: resp.Text(), Served: resp.Served, Usage: resp.Usage, Cost: resp.Cost, Exchange: ref}, nil
}
