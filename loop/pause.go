package loop

import (
	"context"
	"log/slog"

	"github.com/loaapp/arbor/model"
)

// replyPaused continues a turn the provider paused (an after-reply stage,
// before the final reply): a response that finished with model.FinishPause
// and called no function is not an answer. The provider ran its own tools
// (a server tool's search, a fetch) for as long as one response may, and
// asks for the conversation back as it is, with this response appended, to
// let the model go on. The paused response is journaled and recorded
// already (its items, the server tools' blocks among them, are in the
// context the next call sends); the next call is made over it with no new
// user item, one recorded step as every model call is.
//
// A turn the provider keeps pausing past model.MaxPauseContinues
// continuations in a row stops: the last response is handled as any other,
// so what the model wrote so far is the reply. A response that is not
// paused ends the run.
func replyPaused(ctx context.Context, r *run, rep *reply) decision {
	if rep.err != nil || rep.resp == nil || rep.resp.Finish != model.FinishPause || len(rep.calls) > 0 {
		r.pauses = 0
		return decision{}
	}
	if r.pauses >= model.MaxPauseContinues {
		r.b.audit(map[string]any{"event": "loop.pause_exhausted", "call": rep.call, "continues": r.pauses})
		r.log.WarnContext(ctx, "the provider kept pausing the turn; stopping", slog.Int("continues", r.pauses), slog.Int("max", model.MaxPauseContinues))
		r.pauses = 0
		return decision{}
	}
	r.pauses++
	r.b.audit(map[string]any{"event": "loop.pause_continue", "call": rep.call, "continue": r.pauses})
	return decision{verdict: nextCall}
}
