package runtime

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/trace"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/telemetry"
)

// The pump is a stream's delivery (docs/2026-10-04-design-kernel.md §5): the binder
// leaves a root's outbox entries for its stream inside the commit; the
// stream clients read is the ephemeral store, which cannot share the
// coordination store's transaction, so the node appends them after the
// commit and marks each delivered. Each entry goes under its position as
// the stream id ({pos}-0), so a listener resumes by position, and an id
// conflict means a pump got that far before (counted as delivered).

// pumpBatch bounds one backlog read.
const pumpBatch = 500

// pump appends a session's stream backlog to its streams, in position
// order; kind is the session's (session.kind on the delivery's span and
// lines, as on the turn's that pumps). Any failure leaves the rest for the
// sweeper.
func (n *Node) pump(ctx context.Context, sessionID, kind string) {
	entries, err := n.d.Coord.StreamBacklog(ctx, domain.StreamQuery{Session: sessionID, Limit: pumpBatch})
	if err != nil {
		n.logger(telemetry.Facets{SessionID: sessionID, SessionKind: kind, NodeID: n.cfg.NodeID}).WarnContext(ctx, "stream backlog read failed; the sweeper retries", slog.Any("error", err))
		return
	}
	n.deliver(ctx, entries, kind)
}

// deliver appends stream entries to their streams and marks each one
// delivered; the first failure on a stream stops that stream (a later
// entry must not overtake it), the others go on. kind is the session's
// when a turn's pump delivers them ("" from the sweeper, which reads no
// session).
func (n *Node) deliver(ctx context.Context, entries []domain.StreamEntry, kind string) int {
	return n.deliverBatch(ctx, entries, kind, map[string]bool{})
}

// deliverBatch is deliver for a caller that carries stopped, the bindings
// whose delivery failed, from batch to batch: a binding in it is skipped
// (a later row of a stream must never overtake the one that failed, whose
// append would then be refused as an id the stream passed and counted
// delivered) and a binding that fails here is added to it. It returns how
// many rows it delivered.
func (n *Node) deliverBatch(ctx context.Context, entries []domain.StreamEntry, kind string, stopped map[string]bool) int {
	if len(entries) == 0 {
		return 0
	}
	f := telemetry.Facets{SessionID: entries[0].SessionID, SessionKind: kind, AgentID: entries[0].Stream, NodeID: n.cfg.NodeID}
	ctx, span := n.d.Tracer.Start(ctx, "arbor.kernel.deliver", trace.WithAttributes(f.Attributes()...))
	defer span.End()
	opts := domain.AppendOpts{MaxLen: n.cfg.OutboxMaxLen, TTL: n.cfg.StreamTTL}
	appended := map[string]int{}
	total := 0
	for _, e := range entries {
		if stopped[e.Binding] {
			continue
		}
		log := n.logger(telemetry.Facets{SessionID: e.SessionID, SessionKind: kind, AgentID: e.Stream, NodeID: n.cfg.NodeID})
		id := domain.StreamEntryID(e.Pos)
		_, err := n.d.Streams.AppendStream(ctx, domain.OutboxStreamKey(e.SessionID, e.Stream), &id, domain.StreamFields(e), opts, n.d.Clock.Now())
		if err != nil && !domain.HasCode(err, domain.CodeStreamID) {
			log.WarnContext(ctx, "stream append failed; the sweeper retries", slog.String("id", id.String()), slog.Any("error", err))
			stopped[e.Binding] = true
			n.pumpFailed(e, domain.PumpStageAppend, err)
			continue
		}
		if err := n.d.Coord.MarkDelivered(ctx, e.Binding, e.Pos, n.d.Clock.Now()); err != nil {
			log.WarnContext(ctx, "mark delivered failed", slog.String("id", id.String()), slog.Any("error", err))
			stopped[e.Binding] = true
			n.pumpFailed(e, domain.PumpStageMark, err)
			continue
		}
		appended[e.SessionID+"/"+e.Stream]++
		total++
	}
	if n.d.Activity != nil {
		for _, e := range entries {
			k := e.SessionID + "/" + e.Stream
			if c := appended[k]; c > 0 {
				fields := agentFields(e.Stream, e.SessionID, 0)
				fields[domain.NodeFieldEvents] = strconv.Itoa(c)
				n.emit(domain.NodeEventPump, fields)
				appended[k] = 0
			}
		}
	}
	return total
}

// pumpFailed counts a failure of entry e's binding at stage (an append or
// a mark) as a pump_failed event: the stream's session and actor, the
// row's position and the error's code, never its text; like ones in a row
// (one stream, one stage) coalesce, the first's position and code kept.
func (n *Node) pumpFailed(e domain.StreamEntry, stage string, err error) {
	if n.d.Activity == nil {
		return
	}
	f := agentFields(e.Stream, e.SessionID, 0)
	f[domain.NodeFieldPosition] = strconv.FormatInt(e.Pos, 10)
	f[domain.NodeFieldStage] = stage
	f[domain.NodeFieldCode] = domain.CodeOf(err)
	n.coalesce(domain.NodeEventPumpFailed, e.SessionID+"\x00"+e.Stream+"\x00"+stage, f)
}

// sweeper runs Sweep every SweepInterval; tick is the first, armed by Run.
func (n *Node) sweeper(ctx context.Context, tick <-chan time.Time) {
	defer n.wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
			tick = n.loopTimer(loopSweeper, n.cfg.SweepInterval)
			n.Sweep()
			n.pass(loopSweeper, nil)
		}
	}
}

// Sweep runs one maintenance pass now: the store's sweep (lifetime
// expiry), the resource modules' lifecycle calls still owed (Lifecycle),
// the apps' retention (Retention), then the stream backlog older than
// RepumpAge that never reached its stream, drained batch after batch
// within the pass's bounds (drainBacklog). The duties come first and once,
// whatever the backlog's size. A no-op before Run.
func (n *Node) Sweep() {
	ctx := n.ctx()
	if ctx == nil {
		return
	}
	now := n.d.Clock.Now()
	terminated := 0
	res, err := n.d.Coord.Sweep(ctx, now)
	if err != nil {
		if n.observeCall(ctx, "sweep", err) {
			n.d.Logger.WarnContext(ctx, "sweep failed", slog.Any("error", err))
		}
	} else if n.observeCall(ctx, "sweep", nil); res.Terminated > 0 {
		terminated = res.Terminated
		n.d.Logger.InfoContext(ctx, "sweep terminated agents", slog.Int("terminated", res.Terminated))
	}
	if n.d.Lifecycle != nil {
		n.d.Lifecycle.Retry(ctx) // the resource modules' lifecycle calls still owed
	}
	if n.d.Retention != nil {
		n.d.Retention.Apply(ctx) // the closed sessions past their app's retention
	}

	read := n.drainBacklog(ctx, now)
	// A pass that did nothing is not an event: an idle node sweeps forever.
	// One event ends the pass, with the rows the whole pass read.
	if (terminated > 0 || read > 0) && n.d.Activity != nil {
		n.flushIdle()
		n.emit(domain.NodeEventSweep, map[string]string{
			domain.NodeFieldTerminated: strconv.Itoa(terminated), domain.NodeFieldRepumped: strconv.Itoa(read),
		})
	}
}
