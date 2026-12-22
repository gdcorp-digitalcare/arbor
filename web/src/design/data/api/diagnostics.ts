// The API source for a session's Diagnostics: view/diagnostics, on the node
// now (GET /v1/apps/{app}/sessions/{id}/view/diagnostics, docs/console-handoff.md
// "Console views, third pass" §1), and a turn's spans on demand
// (…/view/diagnostics/turns/{trace_id}); both ledger readers' routes, read
// through the operator's door (infra/api.ts). A turn says how it ended (the
// node's status word: crash, watchdog, lease_lost, stale, error and lost are
// failures; shutdown and stopped are not) and its error's words; a lost row
// has no trace and no duration. What the view does not carry is left absent:
// an exchange's latency, status, request, response and redactions (one
// exchange read each), a delivery's count of entries pushed, the exporter's
// link.
import { api } from '../../../infra/api';
import type { Lane } from '../../values/ActorName';
import { FAILED_ENDINGS, type DiagLogRead, type LogLevel, type SessionDiagnosticsRead, type TurnSpansView } from '../diagnosticsViews';
import type { WireDiagDelivery, WireDiagLog, WireSessionDiagnostics, WireSessionTrace } from './journalWire';
import { actorKind, headFactsOf, keysOf } from './words';

const LEVELS: readonly LogLevel[] = ['debug', 'info', 'warn', 'error'];

/** A log line's level as the page ranks it: the four, `warning` read as warn; anything else is info. */
export function levelOf(level: string): LogLevel {
  const l = level.toLowerCase();
  if (l === 'warning') return 'warn';
  return (LEVELS as readonly string[]).includes(l) ? (l as LogLevel) : 'info';
}

/** A log line, its actor by its key where `names` (keysOf) has it. */
export function logOf(l: WireDiagLog, names: ReadonlyMap<string, string> = new Map()): DiagLogRead {
  const actor = (l.agent && names.get(l.agent)) || l.actor;
  return {
    id: l.id,
    at: l.at,
    level: levelOf(l.level),
    ...(actor ? { actor } : {}),
    msg: l.msg,
    ...(l.epoch ? { epoch: l.epoch } : {}),
    // the page links a line to its session-wide step; the step in its turn is the line's own attribute
    ...(l.session_step ? { step: l.session_step } : {}),
    ...(l.source ? { source: l.source } : {}),
    ...(l.trace_id ? { traceId: l.trace_id } : {}),
    attrs: l.attrs,
  };
}

/** A URL's host, or none when it is not one (a reference stays one). */
function hostOf(target: string | undefined): string | undefined {
  if (!target) return undefined;
  try {
    return new URL(target).host || undefined;
  } catch {
    return undefined;
  }
}

function deliveryOf(d: WireDiagDelivery) {
  const host = hostOf(d.target);
  return {
    target: d.ingress,
    ...(host ? { host } : {}),
    delivered: d.delivered,
    attempts: d.attempts,
    deadLetters: d.dead_letters,
    ...(d.last_at ? { lastAt: d.last_at } : {}),
    ...(d.last_error ? { lastError: d.last_error } : {}),
  };
}

export function sessionDiagnosticsOf(w: WireSessionDiagnostics): SessionDiagnosticsRead {
  // each actor by its key (keysOf; the view gives no parents, so a repeated name is told by its id's head)
  const names = keysOf(w.actors);
  return {
    asOf: w.as_of,
    head: headFactsOf(w.head, w.labels),
    labels: w.labels,
    steps: { count: w.steps.count },
    actors: w.actors.map((a, i) => ({ name: names.get(a.id) ?? a.name, lane: ((i % 8) + 1) as Lane, kind: actorKind(a.kind), instanced: a.instanced })),
    counts: {
      turns: w.counts.turns,
      // the page's `errors` counts failed turns; its `warnings` the lines at warn or above
      errors: w.counts.failed_turns,
      p95: w.counts.p95_ms,
      logs: w.counts.logs,
      exchanges: w.counts.exchanges,
      warnings: w.counts.warnings + w.counts.errors,
    },
    traces: w.turns.map((t) => ({
      ...(t.trace_id ? { traceId: t.trace_id } : {}),
      actor: names.get(t.agent) ?? t.actor,
      epoch: t.epoch,
      started: t.started_at,
      ...(t.duration_ms !== undefined ? { duration: t.duration_ms } : {}),
      steps: t.session_steps,
      cost: t.cost_micros,
      status: t.status !== 'ok' && FAILED_ENDINGS.includes(t.status) ? 'error' as const : 'ok' as const,
      ...(t.status !== 'ok' ? { ending: t.status } : {}),
      ...(t.error ? { error: t.error } : {}),
      ...(t.node ? { node: t.node } : {}),
      // a row no span here shows has none to read
      ...(t.trace_id ? { spanCount: t.spans } : {}),
    })),
    logs: w.logs.map((l) => logOf(l, names)),
    exchanges: w.exchanges.map((x) => ({
      ref: x.ref,
      kind: x.kind === 'http' ? 'http' : 'model',
      at: x.at,
      actor: names.get(x.agent) ?? x.actor,
      epoch: x.epoch,
      step: x.session_step,
      ...(x.model ? { model: x.model } : {}),
      ...(x.tokens ? { tokens: { input: x.tokens.input, output: x.tokens.output } } : {}),
      cost: x.cost_micros,
    })),
    deliveries: w.deliveries.map(deliveryOf),
  };
}

/** A turn's spans: the root first, each with its parent, the session step a step span committed, an OTEL error as the page's. */
export function turnSpansOf(w: WireSessionTrace): TurnSpansView {
  return {
    traceId: w.trace_id,
    spans: w.spans.map((sp) => ({
      id: sp.span_id,
      ...(sp.parent_id ? { parent: sp.parent_id } : {}),
      name: sp.name,
      ...(sp.subject ? { subject: sp.subject } : {}),
      start: sp.start_ms,
      duration: sp.duration_ms,
      status: sp.status === 'error' ? 'error' : 'ok',
      ...(sp.error ? { error: sp.error } : {}),
      ...(sp.session_step ? { step: sp.session_step } : {}),
      attributes: sp.attributes,
    })),
  };
}

export async function sessionDiagnostics(app: string, id: string): Promise<SessionDiagnosticsRead> {
  return sessionDiagnosticsOf(await api<WireSessionDiagnostics>(`/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/diagnostics`));
}

export async function turnSpans(app: string, id: string, traceId: string): Promise<TurnSpansView> {
  return turnSpansOf(await api<WireSessionTrace>(`/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/diagnostics/turns/${encodeURIComponent(traceId)}`));
}
