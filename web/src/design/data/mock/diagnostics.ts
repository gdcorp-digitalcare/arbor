// The mock source for view/diagnostics: the ledger's mock (mock/ledger.ts) told
// as its telemetry. One trace a turn (the ledger's own trace of the turn,
// stepTraceOf, with each span's attributes: the facets and the operation's),
// log lines a step from what it did (the turn's start and end, the model call,
// the tool call, the held call, the refusal at the door, the failure, a
// memory note, a label), one model exchange a model call (its latency the
// trace's arbor.llm.generate span, its tokens and cost the step's) and one HTTP
// exchange a tool call that reaches out (fetch_customer, order_history), and
// the outbound target's deliveries of front's replies. So the Diagnostics, the
// Ledger and its drawer's Trace tab agree.
//
// tickDiagnostics is pure (the ledger and the store are given), so a test
// drives it.
import { ledgerStore, sessionLedger, stepDetailOf, stepTraceOf, type Spec } from './ledger';
import type { LedgerStep, LedgerStepDetail, SessionLedgerView, TraceSpan } from '../ledgerViews';
import type { DiagExchange, DiagLog, DiagSpan, DiagTurn, SessionDiagnosticsView } from '../diagnosticsViews';

const MOCK_ONLY = {
  node: 'east-1',
  /** The tools that reach out over HTTP (arbor:http), with the request each makes. */
  http: {
    fetch_customer: (args: Record<string, unknown>) => ({ method: 'GET', url: `https://orders.example.internal/api/customers?name=${String(args.customer ?? '')}` }),
    order_history: (args: Record<string, unknown>) => ({ method: 'GET', url: `https://orders.example.internal/api/orders/${String(args.order ?? '')}/history` }),
  } as Record<string, (args: Record<string, unknown>) => { method: string; url: string }>,
  /** The gateway's credential header and the orders API's: redacted on every read. */
  modelHeader: 'cf-aig-authorization',
  httpHeader: 'authorization',
  /** The outbound target the ingress pushes front's replies to. */
  outbound: { target: 'crm-webhook', host: 'hooks.crm.example' },
  exporter: { name: 'the OTLP collector', traceUrl: 'https://traces.example.internal/trace/' },
};

const REDACTED = '[redacted]';
const iso = (ms: number) => new Date(ms).toISOString();

/** The turns of the ledger, in the order they started: each actor's steps of one epoch. */
function turnsOf(rows: readonly LedgerStep[]): LedgerStep[][] {
  const turns = new Map<string, LedgerStep[]>();
  for (const r of rows) {
    const k = `${r.actor}:${r.epoch}`;
    const t = turns.get(k);
    if (t) t.push(r); else turns.set(k, [r]);
  }
  return [...turns.values()];
}

/** A span's attributes: the facets every span of the turn carries, then the operation's own. */
function attributesOf(sp: TraceSpan, ledger: SessionLedgerView, row: LedgerStep, d: LedgerStepDetail | undefined): DiagSpan['attributes'] {
  const h = ledger.head;
  const facets: DiagSpan['attributes'] = {
    'session.id': h.id, 'session.kind': h.kind, 'agent.id': row.actor, 'turn.epoch': row.epoch, 'node.id': MOCK_ONLY.node,
    'bundle.app': h.app, 'bundle.release': h.release, 'bundle.revision': h.revision,
  };
  if (sp.step !== undefined) return { ...facets, 'turn.step': ledger.rows.find((r) => r.step === sp.step)?.turnStep ?? 0, 'arbor.step': sp.step };
  if (sp.name === 'arbor.llm.generate' && d?.model) {
    return {
      ...facets, 'model.provider': d.model.provider, 'llm.model': d.model.name, 'llm.request_model': d.model.name, 'llm.attempt': 1,
      'llm.usage.input_tokens': d.model.tokens.input, 'llm.usage.output_tokens': d.model.tokens.output,
      'llm.outcome': sp.status === 'error' ? 'failed' : 'served', ...(sp.error ? { 'llm.error_class': 'no_tool_call' } : {}), 'cost.micros': d.model.cost,
    };
  }
  if (sp.name === 'arbor.tool.call' && d?.call) return { ...facets, 'tool.name': d.call.tool, 'tool.state': d.call.state };
  if (sp.name === 'arbor.inbox.consume') return { ...facets, 'message.kind': sp.subject ?? '' };
  if (sp.name === 'arbor.outbox.send') return { ...facets, 'message.kind': sp.subject ?? '' };
  return facets;
}

/** The turn's trace, every span with its attributes. */
function turnOf(ledger: SessionLedgerView, turn: LedgerStep[], store: Map<number, Spec>): DiagTurn {
  const first = turn[0]!;
  const t = stepTraceOf(ledger, first.step, store)!;
  const details = new Map(turn.map((r) => [r.step, stepDetailOf(ledger, r.step, store)]));
  // each span's step: its own, or its parent step span's
  const stepOf = (sp: TraceSpan): number | undefined => sp.step ?? t.spans.find((p) => p.id === sp.parent)?.step;
  const spans: DiagSpan[] = t.spans.map((sp) => {
    const step = stepOf(sp);
    const row = turn.find((r) => r.step === step) ?? first;
    return { ...sp, attributes: attributesOf(sp, ledger, row, step !== undefined ? details.get(step) : undefined) };
  });
  const root = spans[0]!;
  const failed = spans.find((sp) => sp.status === 'error' && sp.error);
  return {
    traceId: t.traceId, actor: first.actor, epoch: first.epoch, started: first.at, duration: root.duration,
    steps: turn.map((r) => r.step), cost: turn.reduce((s, r) => s + r.cost, 0),
    status: failed ? 'error' : 'ok', ...(failed?.error ? { error: failed.error } : {}),
    node: MOCK_ONLY.node, spans,
  };
}

/** A step's log lines, from what it did. */
function logsOf(row: LedgerStep, d: LedgerStepDetail | undefined, trace: DiagTurn | undefined): DiagLog[] {
  const out: DiagLog[] = [];
  const at = Date.parse(row.at);
  const base = { actor: row.actor, epoch: row.epoch, step: row.step, ...(trace ? { traceId: trace.traceId } : {}) };
  const add = (level: DiagLog['level'], source: DiagLog['source'], msg: string, attrs: Record<string, string> = {}) => {
    out.push({ id: `log_${row.step}_${out.length}`, at: iso(at - 40 + out.length * 6), level, source, msg, ...base, attrs });
  };
  const firstOfTurn = row.turnStep === 1;
  if (firstOfTurn) add('info', 'runtime', 'turn started', { wake: row.consumed[0]?.kind ?? 'wake', 'node.id': MOCK_ONLY.node });
  for (const c of row.consumed) {
    add('debug', 'runtime', 'message consumed', { 'message.kind': c.kind, from: c.from ?? c.speaker ?? 'outside', ...(c.fromStep !== undefined ? { 'from.step': String(c.fromStep) } : {}) });
  }
  const llm = trace?.spans.find((sp) => sp.name === 'arbor.llm.generate' && trace.spans.find((p) => p.id === sp.parent)?.step === row.step);
  if (d?.model) {
    add(llm?.status === 'error' ? 'error' : 'debug', 'loop', llm?.status === 'error' ? `llm.generate failed: ${llm.error ?? 'error'}` : 'llm.generate', {
      'llm.model': d.model.name, 'llm.usage.input_tokens': String(d.model.tokens.input), 'llm.usage.output_tokens': String(d.model.tokens.output), latency_ms: String(llm?.duration ?? 0),
    });
  }
  if (d?.call) {
    if (d.call.state === 'held') add('warn', 'loop', `call held for approval: ${d.call.tool}`, { 'tool.name': d.call.tool, to: d.call.held?.to ?? 'the operators' });
    else add('info', 'loop', `tool call ${d.call.tool}`, { 'tool.name': d.call.tool, state: d.call.state });
  }
  for (const m of row.marks) {
    if (m.kind === 'refusal') add('warn', 'runtime', 'inbox refused a message', { reason: m.detail });
    if (m.kind === 'spawn') add('info', 'runtime', m.detail);
    if (m.kind === 'label') add('info', 'bundle', m.detail);
    if (m.kind === 'close') add('info', 'runtime', m.detail);
    if (m.kind === 'failed') add('error', 'runtime', 'turn crashed', { reason: m.detail, policy: 'park on failure' });
  }
  for (const key of row.remembered) add('info', 'module', 'memory.remember', { 'module.name': 'memory', key });
  if (row.final && !row.marks.some((m) => m.kind === 'failed')) add('info', 'runtime', 'turn ended', { steps: String(row.turnStep) });
  return out;
}

/** A step's exchanges: its model call, and its tool call when the tool reaches out. */
function exchangesOf(row: LedgerStep, d: LedgerStepDetail | undefined, trace: DiagTurn | undefined): DiagExchange[] {
  if (!d) return [];
  const out: DiagExchange[] = [];
  const under = (name: string) => trace?.spans.find((sp) => sp.name === name && trace.spans.find((p) => p.id === sp.parent)?.step === row.step);
  const said = d.consumed.map((m) => (m.payload as { text?: unknown })?.text).find((t): t is string => typeof t === 'string');
  if (d.model) {
    const llm = under('arbor.llm.generate');
    const failed = llm?.status === 'error';
    const reply = d.sent.find((m) => m.to === null);
    out.push({
      ref: `art_x${row.step.toString(16).padStart(4, '0')}m`, kind: 'model', at: iso(Date.parse(row.at) - (llm?.duration ?? 0)), actor: row.actor, epoch: row.epoch, step: row.step,
      model: d.model.name, provider: d.model.provider, purpose: 'generate', latency: llm?.duration ?? 0, tokens: d.model.tokens, cost: d.model.cost,
      status: failed ? 'error' : 'ok', ...(failed ? { error: llm?.error ?? 'error' } : {}),
      request: {
        model: d.model.name, headers: { [MOCK_ONLY.modelHeader]: REDACTED },
        instructions: `the ${row.actor} prompt, as pinned`,
        input: said ? [{ role: 'user', content: said }] : d.consumed.map((m) => ({ role: 'user', content: JSON.stringify(m.payload) })),
        tools: d.call ? [d.call.tool] : [], stream: false,
      },
      response: failed
        ? { output: [{ type: 'message', text: 'I will draft that now.' }], finish: 'stop', error: llm?.error }
        : {
          output: d.call
            ? [{ type: 'function_call', name: d.call.tool, arguments: d.call.arguments }]
            : [{ type: 'message', text: (reply?.payload as { text?: string } | undefined)?.text ?? '' }],
          usage: d.model.tokens, finish: d.call ? 'tool_calls' : 'stop',
        },
      redacted: [`request.headers.${MOCK_ONLY.modelHeader}`],
    });
  }
  const http = d.call && d.call.state !== 'held' ? MOCK_ONLY.http[d.call.tool] : undefined;
  if (http && d.call) {
    const tool = under('arbor.tool.call');
    const req = http(d.call.arguments as Record<string, unknown>);
    out.push({
      ref: `art_x${row.step.toString(16).padStart(4, '0')}h`, kind: 'http', at: iso(Date.parse(row.at) - (tool?.duration ?? 0)), actor: row.actor, epoch: row.epoch, step: row.step,
      method: req.method, url: req.url, code: 200, latency: tool?.duration ?? 0, cost: 0, status: 'ok',
      request: { method: req.method, url: req.url, headers: { [MOCK_ONLY.httpHeader]: REDACTED, accept: 'application/json' } },
      response: { status: 200, headers: { 'content-type': 'application/json' }, body: d.call.result ?? {} },
      redacted: [`request.headers.${MOCK_ONLY.httpHeader}`],
    });
  }
  return out;
}

/** The p95 of a list of durations (nearest rank); 0 for none. */
export function p95(ms: readonly number[]): number {
  if (ms.length === 0) return 0;
  const sorted = [...ms].sort((a, b) => a - b);
  return sorted[Math.max(0, Math.ceil(sorted.length * 0.95) - 1)]!;
}

/** The last step a diagnostics view has read: the newest step its traces hold. */
function lastStepOf(v: SessionDiagnosticsView | undefined): number {
  return v ? Math.max(0, ...v.traces.flatMap((t) => t.steps)) : 0;
}

/**
 * The diagnostics at the ledger's reading: prev's traces where their turn has
 * no new step (the same objects), each turn with a new step traced again, and
 * the log lines and exchanges of every step after prev's appended. Pure: the
 * ledger and the store are given.
 */
export function tickDiagnostics(prev: SessionDiagnosticsView | undefined, ledger: SessionLedgerView, store: Map<number, Spec> = new Map()): SessionDiagnosticsView {
  const after = lastStepOf(prev);
  const traces = turnsOf(ledger.rows).map((turn) => {
    const old = prev?.traces.find((t) => t.actor === turn[0]!.actor && t.epoch === turn[0]!.epoch);
    return old && old.steps.length === turn.length ? old : turnOf(ledger, turn, store);
  });
  const traceOf = (r: LedgerStep) => traces.find((t) => t.actor === r.actor && t.epoch === r.epoch);
  const logs = [...(prev?.logs ?? [])];
  const exchanges = [...(prev?.exchanges ?? [])];
  for (const r of ledger.rows) {
    if (r.step <= after) continue;
    const d = stepDetailOf(ledger, r.step, store);
    logs.push(...logsOf(r, d, traceOf(r)));
    exchanges.push(...exchangesOf(r, d, traceOf(r)));
  }
  const replies = ledger.rows.filter((r) => r.sent.some((m) => m.to === null));
  const lastReply = replies[replies.length - 1];
  return {
    asOf: ledger.asOf,
    head: ledger.head,
    labels: ledger.labels,
    steps: ledger.steps,
    actors: ledger.actors.map((a) => ({ name: a.name, lane: a.lane, kind: a.kind, instanced: a.instanced })),
    counts: {
      turns: traces.length, errors: traces.filter((t) => t.status === 'error').length, p95: p95(traces.map((t) => t.duration)),
      logs: logs.length, exchanges: exchanges.length, warnings: logs.filter((l) => l.level === 'warn' || l.level === 'error').length,
    },
    traces,
    logs,
    exchanges,
    deliveries: [{
      target: MOCK_ONLY.outbound.target, host: MOCK_ONLY.outbound.host,
      // one entry a reply on front's outbox; one retried after a 503
      entries: replies.length, delivered: replies.length, attempts: replies.length + 1, deadLetters: 0,
      ...(lastReply ? { lastAt: lastReply.at } : {}), lastError: 'one push answered 503 and was delivered on its retry',
    }],
    exporter: MOCK_ONLY.exporter,
  };
}

/** The diagnostics of a ledger, read once. */
export const diagnosticsViewOf = (ledger: SessionLedgerView): SessionDiagnosticsView => tickDiagnostics(undefined, ledger);

/* The loader: the ledger's live mock read, the diagnostics stepped on to it. */

const live = new Map<string, SessionDiagnosticsView>();

export async function sessionDiagnostics(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionDiagnosticsView> {
  const v = tickDiagnostics(live.get(id), await sessionLedger(id, now, rnd), ledgerStore(id));
  live.set(id, v);
  return v;
}

/** Forgets every live diagnostics view (tests; with resetLiveMocks and resetLedgerMocks). */
export function resetDiagnosticsMocks(): void {
  live.clear();
}
