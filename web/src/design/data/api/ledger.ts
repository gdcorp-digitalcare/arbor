// The API source for a session's Ledger: view/ledger, on the node now
// (GET /v1/apps/{app}/sessions/{id}/view/ledger, docs/console-handoff.md "Console views,
// third pass" §1). It is a ledger reader's route (participants with
// ledger.read), so it is read through the operator's door (infra/api.ts). The
// step's drawer and its page read the step's own view, view/ledger/{step}
// (docs/console-handoff.md "Console views, the fix pass" row 10): the
// payloads, the calls with their arguments and results, the model calls, the
// state (whether it changed, its document while still the actor's), the
// notes' bodies, the entries as recorded. It names no other actor, so the
// timeline's row for the step lends the senders' and addressees' names; the
// node and the labels set are not on it. The turn's trace
// (view/ledger/{step}/trace) is not served: data/ledger.ts keeps refusing it.
// The rows carry their content in short (docs/console-handoff.md "Asks of
// 2026-11-10, K1": the previews, a call's results, what woke a turn, who
// serves a hold, the step's summary) and page by steps (`before_step`).
import { api } from '../../../infra/api';
import type { Lane } from '../../values/ActorName';
import type {
  CredentialedRecord, ExchangeItem, GradeWindowRead, LedgerActor, LedgerCursor, LedgerRead, LedgerStepDetailRead, LedgerStepRead, LedgerTurnSummary, LedgerWoke, ModelExchange, SessionLedgerRead, StepMark,
} from '../ledgerViews';
import { argsPreviewOf, previewOf } from '../ledgerPreview';
import type {
  WireExchange, WireLedgerActor, WireLedgerGrade, WireLedgerMark, WireLedgerRow, WireLedgerTurn, WireLedgerWoke, WireSessionLedger, WireSessionStep,
} from './journalWire';
import { actorKind, headFactsOf, keysOf, servedOf } from './words';

/** Each actor's lane, in the view's tree order: one of the kit's eight, cycled. */
export function ledgerLanesOf(actors: readonly WireLedgerActor[]): Map<string, Lane> {
  return new Map(actors.map((a, i) => [a.id, ((i % 8) + 1) as Lane]));
}

const nameOf = (names: Map<string, string>, id: string) => names.get(id) ?? id;

/**
 * A served preview in the sentence's words: the node's is a message's text,
 * else its payload as compact JSON (`{"workspace":"ext","command":"go test
 * ./..."}`), so a JSON one is read for its telling value (`go test ./...`);
 * one cut short (no longer JSON) stays as served.
 */
const said = (p: string | undefined) => (p ? previewOf(p) ?? p : undefined);
const argsSaid = (p: string | undefined) => (p ? argsPreviewOf(p) ?? p : undefined);

/** A mark's event in words: `turn crashed`, `parked`, `spawned`; a hold on the row's own call `refund held`, else its request (`approval requested`). */
export function markWords(m: Pick<WireLedgerMark, 'kind' | 'detail' | 'call_id'>, calls: readonly WireLedgerRow['calls'][number][] = []): string {
  if (m.detail === 'park') return 'parked';
  if (m.detail === 'spawn') return 'spawned';
  const call = m.kind === 'held' && m.call_id ? calls.find((c) => c.call_id === m.call_id) : undefined;
  if (call) return `${call.tool} held`;
  return m.detail.replace(/_/g, ' ');
}

/** The row's marks as the node gives them: a held mark on the step that staged the hold and on the step whose call is held, each naming its call, and the actor that serves it where the hold names one. */
export function marksOf(r: WireLedgerRow, names: Map<string, string> = new Map()): StepMark[] {
  return r.marks.map((m) => ({
    kind: m.kind, detail: markWords(m, r.calls), ...(m.open ? { open: true } : {}), ...(m.call_id ? { callId: m.call_id } : {}),
    ...(m.served_by ? { servedBy: nameOf(names, m.served_by) } : {}),
  }));
}

/** What woke a turn, its sender and a served hold's asker by name. */
export function wokeOf(w: WireLedgerWoke, names: Map<string, string>): LedgerWoke {
  return {
    kind: w.kind, ...(w.call_id ? { callId: w.call_id } : {}), ...(w.tool ? { tool: w.tool } : {}),
    ...(w.from_agent ? { from: nameOf(names, w.from_agent) } : {}),
    ...(w.serves ? { serves: { callId: w.serves.call_id, ...(w.serves.step ? { step: w.serves.step } : {}) } } : {}),
  };
}

/** A turn of the page (S11) in the view's words: its actor by its key, its sender by its key. */
export function ledgerTurnOf(t: WireLedgerTurn, names: Map<string, string>): LedgerTurnSummary {
  return {
    actor: names.get(t.agent) ?? t.actor, agent: t.agent, ...(t.activity ? { activity: t.activity } : {}), epoch: t.epoch,
    ...(t.woke ? { woke: wokeOf(t.woke, names) } : {}),
    outcome: t.outcome, steps: t.steps, firstStep: t.first_step, lastStep: t.last_step, startedAt: t.started_at,
    ...(t.ended_at ? { endedAt: t.ended_at } : {}), cost: t.cost_micros,
  };
}

/** A row of the wire as the timeline's step. */
export function ledgerStepOf(r: WireLedgerRow, names: Map<string, string>): LedgerStepRead {
  return {
    step: r.session_step,
    pos: r.pos,
    at: r.at,
    actor: names.get(r.agent) ?? r.actor,
    epoch: r.epoch,
    turnStep: r.step,
    final: r.final,
    kind: r.kind,
    consumed: r.consumed.map((c) => ({
      kind: c.kind,
      from: c.from_agent ? nameOf(names, c.from_agent) : null,
      seq: c.seq,
      // a person by the name they gave (S13), else their participant id
      ...(c.speaker ? { speaker: c.speaker.name ?? c.speaker.participant } : {}),
      ...(c.from_step ? { fromStep: c.from_step } : {}),
      ...(said(c.preview) ? { preview: said(c.preview)! } : {}),
      ...(c.answers ? { answers: c.answers } : {}),
    })),
    ...(r.woke ? { woke: wokeOf(r.woke, names) } : {}),
    calls: r.calls.map((c) => ({
      tool: c.tool, state: c.state, callId: c.call_id, ...(c.open ? { open: true } : {}),
      ...(argsSaid(c.args_preview) ? { argsPreview: argsSaid(c.args_preview)! } : {}),
      // a failure's words stand where its result would
      ...(said(c.result_preview) ?? c.error ? { resultPreview: (said(c.result_preview) ?? c.error)! } : {}),
      ...(c.duration_ms !== undefined ? { durationMs: c.duration_ms } : {}),
      ...(c.error ? { error: true } : {}),
      ...(c.result_step ? { resultStep: c.result_step } : {}),
    })),
    results: (r.results ?? []).map((x) => ({
      callId: x.call_id, tool: x.tool,
      ...(said(x.preview) ?? x.error ? { preview: (said(x.preview) ?? x.error)! } : {}),
      ...(x.error ? { error: true } : {}),
      ...(x.duration_ms !== undefined ? { durationMs: x.duration_ms } : {}),
    })),
    sent: r.sent.map((m) => ({
      kind: m.kind,
      to: m.outbox || !m.to_agent ? null : nameOf(names, m.to_agent),
      pos: m.pos,
      ...(m.spawn ? { spawn: true } : {}),
      ...(m.via ? { via: m.via } : {}),
      ...(m.deliver_at ? { deliverAt: m.deliver_at } : {}),
      ...(said(m.preview) ? { preview: said(m.preview)! } : {}),
    })),
    ...(r.notes?.length ? { notes: r.notes } : {}),
    ...(r.summary ? { summary: r.summary } : {}),
    ...(r.model ? { model: {
      ...(r.model.provider ? { provider: r.model.provider } : {}), model: r.model.model,
      ...(r.model.text_preview ? { textPreview: r.model.text_preview } : {}),
      ...(r.model.tool_calls?.length ? { toolCalls: r.model.tool_calls } : {}),
      tokensIn: r.model.tokens_in, tokensOut: r.model.tokens_out,
    } } : {}),
    ...(r.withdrawn?.length ? { withdrawn: r.withdrawn.map((x) => ({ kind: x.kind, seq: x.seq, ...(x.from_step ? { fromStep: x.from_step } : {}), ...(said(x.preview) ? { preview: said(x.preview)! } : {}) })) } : {}),
    ...(r.changed ? { stateChanged: true } : {}),
    ...(r.bound?.length ? { bound: r.bound.map((b) => `${b.address} (${b.op})`) } : {}),
    ...(r.remembered?.length ? { remembered: r.remembered.map((m) => (m.op === 'forget' ? `forgot ${m.key}` : m.key)) } : {}),
    ...(r.closed ? { closed: true } : {}),
    marks: marksOf(r, names),
    cost: r.cost_micros,
    forkPoint: r.fork_point,
    ...(r.fork_at ? { forkAt: r.fork_at } : {}),
    ...(r.acted_for?.length ? { actedFor: r.acted_for } : {}),
    ...(r.activity ? { activity: { id: r.activity.id, ...(r.activity.key !== undefined ? { key: r.activity.key } : {}) } } : {}),
  };
}

/** The lanes: when each actor began and closed, as far as the page tells (an actor spawned before it is there from its first step). */
export function ledgerActorsOf(w: WireSessionLedger): LedgerActor[] {
  const lanes = ledgerLanesOf(w.actors);
  // each actor by its key: its name, or `stock (case-p8)` where the name repeats (keysOf)
  const names = keysOf(w.actors);
  const first = w.rows[0];
  return w.actors.map((a) => {
    // closed before the page's first step: no lane on it; closed after its last: open on it
    const closedBefore = !a.closed_step && a.closed_at && first && Date.parse(a.closed_at) < Date.parse(first.at);
    const closedAt = a.closed_step ?? (closedBefore ? 0 : undefined);
    return {
      name: names.get(a.id) ?? a.name,
      lane: lanes.get(a.id) ?? 1,
      kind: actorKind(a.kind),
      instanced: a.instanced,
      from: a.spawned_step ?? 0,
      ...(closedAt !== undefined ? { closedAt } : {}),
      ...(a.parent_id && names.has(a.parent_id) ? { parent: names.get(a.parent_id)! } : {}),
    };
  });
}

/** A grade as its windows: one an actor it judged, its steps the page's; a grade with no value yet, or outside the page, is not drawn. */
export function gradeWindowsOf(g: WireLedgerGrade, w: WireSessionLedger, names: Map<string, string>): GradeWindowRead[] {
  if (g.value === null) return [];
  const first = w.rows[0];
  const last = w.rows[w.rows.length - 1];
  const from = g.from_step ?? (first && g.from_pos < first.pos ? first.session_step : undefined);
  const to = g.to_step ?? (last && g.to_pos > last.pos ? last.session_step : undefined);
  if (from === undefined || to === undefined) return [];
  const base = { eval: g.eval, from, to, grade: g.value, ...(g.threshold !== undefined ? { threshold: g.threshold } : {}) };
  if (!g.actors?.length) return [base];
  return g.actors.map((a) => ({ ...base, actor: nameOf(names, a) }));
}

/** The node gives a cursor while a step is before the page (the page's first step, which the older page ends before), none on the page that holds step 1. */
const cursorOf = (w: WireSessionLedger): LedgerCursor | undefined =>
  w.next ? { beforeStep: w.next.before_step } : undefined;

export function sessionLedgerOf(w: WireSessionLedger): SessionLedgerRead {
  const newer = w.newer ? { after: w.newer.after, ...(w.newer.state !== undefined ? { state: w.newer.state } : {}), more: w.newer.more === true } : undefined;
  const names = keysOf(w.actors);
  const older = cursorOf(w);
  const ended = w.head.state === 'closed' || w.head.state === 'archived';
  return {
    asOf: w.as_of,
    ...(w.served ? { served: servedOf(w.served) } : {}),
    head: headFactsOf(w.head, w.labels),
    labels: w.labels,
    steps: { count: w.steps.count },
    actors: ledgerActorsOf(w),
    rows: w.rows.map((r) => ledgerStepOf(r, names)),
    ...(w.turns ? { turns: w.turns.map((t) => ledgerTurnOf(t, names)) } : {}),
    grades: w.grades.flatMap((g) => gradeWindowsOf(g, w, names)),
    // the node's view does not follow: only an ended session's tail is known
    ...(ended ? { tail: 'ended' as const } : {}),
    ...(older ? { older } : {}),
    ...(newer ? { newer } : {}),
  };
}

/** A tool's result as the loop records it, a JSON text, read as its value; any other text is itself. */
export function jsonOrText(v: unknown): unknown {
  if (typeof v !== 'string') return v;
  try { return JSON.parse(v) as unknown; } catch { return v; }
}

/**
 * A step's commit from view/ledger/{step}: the messages with their payloads
 * and times, every call with its arguments and the result a later step
 * recorded, every model call, the state, the notes with their bodies and the
 * entries as recorded (the raw disclosure). The step read names no other
 * actor: `known`, the timeline's row for the step, lends the senders' and
 * addressees' names (its messages are the same, in the same order); without
 * it an actor is its id, but for the stepping one.
 */
export function ledgerStepDetailOf(w: WireSessionStep, known?: LedgerStepRead): LedgerStepDetailRead {
  const r = w.row;
  // S3: the step read names every actor; an older capture names the stepping one alone. By their keys where the
  // roster (S4, with each actor's parent) says them: keysOf
  const names = new Map([...Object.entries(w.names ?? {}), [r.agent, r.actor], ...(w.roster ? keysOf(w.roster) : [])]);
  const step = ledgerStepOf(r, names);
  const sameRow = known?.step === r.session_step && !w.names;
  // S4: the roster in tree order gives the stepping actor its lane and kind, as the timeline's lanes do
  const at = w.roster?.findIndex((a) => a.id === r.agent) ?? -1;
  const me = at >= 0 ? w.roster![at]! : undefined;
  return {
    ...(me ? { lane: ((at % 8) + 1) as LedgerActor['lane'], kind: actorKind(me.kind), instanced: me.instanced } : {}),
    ...(w.names ? { names: { ...w.names, ...(w.roster ? Object.fromEntries(keysOf(w.roster)) : {}) } } : {}),
    ...(w.roster ? { roster: w.roster.map((a) => ({ id: a.id, name: names.get(a.id) ?? a.name, kind: a.kind, ...(a.parent_id ? { parentId: a.parent_id } : {}), instanced: a.instanced })) } : {}),
    step: step.step,
    pos: r.pos,
    at: r.at,
    actor: names.get(r.agent) ?? r.actor,
    epoch: r.epoch,
    turnStep: r.step,
    final: r.final,
    cost: r.cost_micros,
    forkPoint: r.fork_point,
    ...(r.fork_at ? { forkAt: r.fork_at } : {}),
    // the timeline's row names a hold's serving actor; alone, it is its id
    marks: sameRow ? known.marks : step.marks,
    consumed: w.consumed.map((c, i) => {
      const from = sameRow ? known.consumed[i]?.from : undefined;
      return {
        ...step.consumed[i]!,
        seq: c.seq,
        ...(from !== undefined ? { from } : {}),
        at: c.at,
        ...(c.payload !== undefined ? { payload: c.payload } : {}),
        ...(c.from_step ? { fromStep: c.from_step } : {}),
      };
    }),
    calls: w.calls.map((c) => ({
      tool: c.tool,
      state: c.state,
      callId: c.call_id,
      ...(c.open ? { open: true } : {}),
      ...(c.arguments !== undefined ? { arguments: c.arguments } : {}),
      ...(c.result !== undefined ? { result: jsonOrText(c.result) } : {}),
      ...(c.result_step ? { resultStep: c.result_step } : {}),
      ...(c.attempts ? { attempts: c.attempts } : {}),
    })),
    models: w.model.map((m, i) => ({
      ...responseOf(w.recorded, i),
      ...(m.exchange ? { exchange: m.exchange } : {}),
      ...(m.tokens?.cache_read ? { tokensCached: m.tokens.cache_read } : {}),
      name: m.model,
      ...(m.provider ? { provider: m.provider } : {}),
      ...(m.api ? { api: m.api } : {}),
      ...(m.tokens ? { tokens: { input: m.tokens.input, output: m.tokens.output } } : {}),
      cost: m.cost_micros,
      ...(m.latency_ms !== undefined ? { latency: m.latency_ms } : {}),
      ...(m.purpose ? { purpose: m.purpose } : {}),
    })),
    sent: w.sent.map((m, i) => {
      const to = sameRow ? known.sent[i]?.to : undefined;
      return { ...step.sent[i]!, ...(to !== undefined ? { to } : {}), pos: m.pos, ...(m.payload !== undefined ? { payload: m.payload } : {}) };
    }),
    state: {
      changed: w.state.changed,
      ...(w.state.sha256 ? { sha256: w.state.sha256 } : {}),
      ...(w.state.before ? { before: w.state.before } : {}),
      ...(w.state.document !== undefined ? { document: w.state.document } : {}),
    },
    notes: w.notes.map((n) => ({ type: n.type, ...(n.body !== undefined ? { body: n.body } : {}) })),
    raw: w.recorded,
    ...credentialedIn(w.recorded, r.acted_for),
  };
}

const str = (v: unknown) => (typeof v === 'string' && v !== '' ? v : undefined);

/**
 * The i-th model call's answer from the step's entries as recorded: the
 * assistant's text and the tool calls after it, up to the next assistant
 * message (the loop records each response's items in order). The step read
 * has no response of its own; its entries are the response as committed.
 */
export function responseOf(recorded: unknown, i: number): { text?: string; toolCalls?: { name: string; arguments?: unknown; callId?: string }[] } {
  const items = Array.isArray(recorded) ? (recorded as Record<string, unknown>[]) : [];
  const answers: { text: string[]; calls: { name: string; arguments?: unknown; callId?: string }[] }[] = [];
  let cur: (typeof answers)[number] | undefined;
  for (const it of items) {
    const type = (it['type'] as string | undefined) ?? 'message';
    if (type === 'message' && it['role'] === 'assistant') {
      cur = { text: [], calls: [] };
      answers.push(cur);
      const content = Array.isArray(it['content']) ? (it['content'] as { text?: string }[]) : [];
      for (const p of content) if (p.text) cur.text.push(p.text);
    } else if (type === 'function_call') {
      if (!cur) { cur = { text: [], calls: [] }; answers.push(cur); }
      cur.calls.push({ name: String(it['name'] ?? ''), arguments: jsonOrText(it['arguments']), ...(typeof it['callId'] === 'string' ? { callId: it['callId'] } : {}) });
    }
  }
  const a = answers[i];
  if (!a) return {};
  const text = a.text.join('\n').trim();
  return { ...(text ? { text } : {}), ...(a.calls.length > 0 ? { toolCalls: a.calls } : {}) };
}

/**
 * The step's credentialed records, read from its entries as recorded: a row
 * carrying `connection` (an exchange's, an MCP call's) or `acted_for` (a
 * recorded call's, a tool result's `arbor.acted_for`). Never a token: only
 * the connection, the holder and the subject. The row's `acted_for`, where
 * the view gives it, stands for the entries that say no more.
 */
export function credentialedIn(recorded: unknown, actedFor?: string[]): Pick<LedgerStepDetailRead, 'credentialed'> {
  const out: CredentialedRecord[] = [];
  const rows = Array.isArray(recorded) ? recorded : recorded && typeof recorded === 'object' && Array.isArray((recorded as { entries?: unknown }).entries) ? (recorded as { entries: unknown[] }).entries : [];
  for (const e of rows) {
    if (!e || typeof e !== 'object') continue;
    const o = e as Record<string, unknown>;
    const arbor = o['arbor'] && typeof o['arbor'] === 'object' ? (o['arbor'] as Record<string, unknown>) : {};
    const who = str(o['acted_for']) ?? str(arbor['acted_for']);
    const connection = str(o['connection']);
    if (!who && !connection) continue;
    const kind: CredentialedRecord['kind'] = o['endpoint'] !== undefined || o['request'] !== undefined ? 'http.exchange' : o['server'] !== undefined ? 'mcp.call' : 'call';
    const what = str(o['name']) ?? str(o['tool']) ?? str(o['endpoint']);
    out.push({ kind, ...(what ? { what } : {}), ...(who ? { actedFor: who } : {}), ...(connection ? { connection } : {}), ...(str(o['holder']) ? { holder: str(o['holder']) } : {}) });
  }
  for (const who of actedFor ?? []) if (!out.some((c) => c.actedFor === who)) out.push({ kind: 'call', actedFor: who });
  return out.length > 0 ? { credentialed: out } : {};
}

/**
 * The steps a page reads (`limit` counts steps since K1: default 200, at
 * most 1000). A page is whole writes, so a message from outside sits with
 * the step that consumed it.
 */
export const LEDGER_PAGE_STEPS = 200;

const pageQuery = (r: LedgerRead) => `limit=${LEDGER_PAGE_STEPS}${r.before ? `&before_step=${r.before.beforeStep}` : ''}${r.around !== undefined ? `&around_step=${r.around}` : ''}${r.after !== undefined ? `&after=${r.after}` : ''}${r.after !== undefined && r.state !== undefined ? `&state=${encodeURIComponent(r.state)}` : ''}${r.atLeast !== undefined ? `&at_least=${r.atLeast}` : ''}`;
export const ledgerPath = (app: string, id: string, read: LedgerRead = {}) => `/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/ledger?${pageQuery(read)}`;

/** A page of the ledger: view/ledger, its rows with their content in short. */
export async function sessionLedger(app: string, id: string, what: LedgerRead = {}, read: <T>(path: string) => Promise<T> = api): Promise<SessionLedgerRead> {
  return sessionLedgerOf(await read<WireSessionLedger>(ledgerPath(app, id, what)));
}

const exchangePath = (app: string, id: string, ref: string) => `/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/exchanges/${encodeURIComponent(ref)}`;

/** An item of the exchange as words: who said it and what (a message's text parts joined, a call's name and arguments). */
function exchangeItemOf(raw: unknown): ExchangeItem {
  const o = (raw ?? {}) as Record<string, unknown>;
  const type = (o['type'] as string | undefined) ?? 'message';
  const texts = (v: unknown) => (Array.isArray(v) ? v.map((p) => (p && typeof p === 'object' ? ((p as { text?: string }).text ?? '') : String(p))).filter(Boolean).join('\n') : typeof v === 'string' ? v : '');
  if (type === 'message') {
    const role = o['role'];
    const text = texts(o['content']);
    return { role: role === 'assistant' ? 'assistant' : role === 'system' ? 'system' : role === 'user' ? 'user' : 'other', ...(text ? { text } : {}), ...(role !== 'user' && role !== 'assistant' && role !== 'system' ? { name: String(role ?? ''), value: raw } : {}) };
  }
  if (type === 'function_call') return { role: 'call', name: String(o['name'] ?? ''), value: jsonOrText(o['arguments']) };
  if (type === 'function_call_result') return { role: 'result', name: String(o['name'] ?? ''), value: jsonOrText(o['output']) };
  if (type === 'reasoning') return { role: 'reasoning', text: texts(o['content']) || texts(o['rawContent']) };
  return { role: 'other', name: type, value: raw };
}

/** GET /v1/apps/{app}/sessions/{id}/exchanges/{ref}: a model call as made, in the drawer's words. */
export function exchangeOf(w: WireExchange): ModelExchange {
  const req = (w.request ?? {}) as { instructions?: string; items?: unknown[]; tools?: { name: string; description?: string }[] };
  const res = (w.response ?? {}) as { text?: string; items?: unknown[]; finish?: string; finish_detail?: string; model?: string };
  const resItems = (res.items ?? []).map(exchangeItemOf);
  return {
    ref: w.ref ?? '',
    ...(w.at ? { at: w.at } : {}),
    ...(w.purpose ? { purpose: w.purpose } : {}),
    ...(w.served?.model ?? res.model ? { model: w.served?.model ?? res.model } : {}),
    ...(w.served?.provider ? { provider: w.served.provider } : {}),
    ...(req.instructions ? { instructions: req.instructions } : {}),
    items: (req.items ?? []).map(exchangeItemOf),
    tools: (req.tools ?? []).map((t) => ({ name: t.name, ...(t.description ? { description: t.description } : {}) })),
    response: {
      ...(res.text ? { text: res.text } : {}),
      items: resItems,
      toolCalls: resItems.filter((i) => i.role === 'call').map((i) => ({ name: i.name ?? '', arguments: i.value })),
      ...(res.finish ? { finish: res.finish } : {}),
      ...(res.finish_detail ? { finishDetail: res.finish_detail } : {}),
    },
    ...(w.usage ? { usage: { input: w.usage.input, output: w.usage.output, ...(w.usage.cache_read ? { cacheRead: w.usage.cache_read } : {}), ...(w.usage.cache_write ? { cacheWrite: w.usage.cache_write } : {}), ...(w.usage.reasoning ? { reasoning: w.usage.reasoning } : {}) } } : {}),
    ...(w.cost?.total_micros !== undefined ? { cost: w.cost.total_micros } : {}),
    ...(w.latency_ms !== undefined ? { latency: w.latency_ms } : {}),
    ...(w.error ? { error: { code: w.error.code, reason: w.error.reason } } : {}),
    raw: w,
  };
}

export async function modelExchange(app: string, id: string, ref: string, read: (path: string) => Promise<WireExchange> = api): Promise<ModelExchange> {
  return exchangeOf(await read(exchangePath(app, id, ref)));
}

/** A step's commit: view/ledger/{step} (a step past the session's count is the node's `not_found.step`). */
export async function ledgerStep(app: string, id: string, step: number, known?: LedgerStepRead, read: (path: string) => Promise<WireSessionStep> = api): Promise<LedgerStepDetailRead> {
  return ledgerStepDetailOf(await read(`/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/ledger/${step}`), known);
}
