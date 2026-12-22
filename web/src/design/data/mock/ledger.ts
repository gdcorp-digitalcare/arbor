// The mock source for view/ledger and its step's reads: the overview's live
// mock (mock/session.ts) told as its 36 steps, then each step the live turn
// takes after them. The same session as the Overview's and the Topology's: the
// same actors and lanes, front's 23 steps, triage's 9, lookup-order's 3,
// draft-reply's 1; the held call at 20, the failure at 32, now at 36; the
// costs are the overview's spend line's.
//
// The story, in steps: front boots and greets (1), spawns triage with a
// handoff (2); Ana writes (4), front hands it to triage, which reads her
// history, searches the knowledge base and classifies the request (3–15);
// front spawns lookup-order (16), which fetches the customer (18) and calls
// lookup_order, held for approval (20). Meanwhile front keeps Ana company,
// refuses an employee at its door (23), spawns draft-reply (26), whose model
// returns no tool call (32, failed). triage remembers the order (33), front
// binds the archivist (34), sends it the conversation and the archivist closes
// with nothing to archive (35), and front sums up for Ana (36).
//
// STEPS holds what the overview does not: each step's messages, call, state
// and marks. tickLedger is pure (the overview is given), so a test drives it.
import { SESSION } from '../../story/pages/session-fixture';
import { ViewError } from '../errors';
import { sessionOverview } from './session';
import { argsPreviewOf, previewOf } from '../ledgerPreview';
import type { SessionOverviewView } from '../views';
import { codingExchange, codingLedger, codingStepDetail, isCodingSession } from './ledgerCoding';
import { isTeamSession, teamLedger, teamStepDetail } from './ledgerTeam';
import { storyOf, withActivity } from './activityStories';
import type {
  LedgerCursor, LedgerRead, ModelExchange, SessionLedgerRead,
  CallState, CredentialedRecord, GradeWindow, LedgerActor, LedgerMessage, LedgerStep, LedgerStepDetail, SessionLedgerView, StateChange, StepKind, StepMark, StepTrace, TraceSpan,
} from '../ledgerViews';

/** A message in: its kind, the sender (null: outside) and the sending step, or the participant who spoke. */
type In = { kind: string; from: string | null; fromStep?: number; speaker?: string; body?: unknown };
type Out = { kind: string; to: string | null; spawn?: boolean; via?: string; body?: unknown };

export interface Spec {
  step: number;
  actor: string;
  epoch: number;
  final?: boolean;
  kind: StepKind;
  in?: In[];
  call?: { tool: string; state: CallState; args: unknown; result?: unknown };
  out?: Out[];
  marks?: StepMark[];
  /** The state keys it set (null removes one). */
  set?: Record<string, unknown>;
  labels?: { key: string; value: string }[];
  notes?: { type: string; body: unknown }[];
  /** The bindings it made, as addressed. */
  bind?: string[];
}

const ANA = 'Ana';
const reply = (text: string): Out => ({ kind: 'reply', to: null, body: { text } });
const fromAna = (text: string): In => ({ kind: 'user_msg', from: null, speaker: ANA, body: { text } });

/** The session's 36 steps, in commit order. */
const STEPS: Spec[] = [
  { step: 1, actor: 'front', epoch: 1, kind: 'replied', in: [{ kind: 'boot', from: null, body: {} }], out: [reply('Hello, this is the support desk. How can I help?')], set: { phase: 'greeting', turn: 1 } },
  { step: 2, actor: 'front', epoch: 1, final: true, kind: 'spawned', out: [{ kind: 'handoff', to: 'triage', spawn: true, body: { request: 'support', from: 'front' } }], marks: [{ kind: 'spawn', detail: 'spawned triage' }], set: { children: ['triage'] } },
  { step: 3, actor: 'triage', epoch: 1, kind: 'consumed', in: [{ kind: 'handoff', from: 'front', fromStep: 2 }], set: { request: 'support', turn: 1 } },
  { step: 4, actor: 'front', epoch: 2, kind: 'replied', in: [fromAna('Hi, my order from Tuesday still has not arrived. Can you tell me where it is?')], out: [reply('Sorry to hear that, Ana. Let me look into it.')], set: { phase: 'answering', turn: 2, customer: ANA }, labels: [{ key: 'channel', value: 'web' }], marks: [{ kind: 'label', detail: 'set channel: web' }] },
  { step: 5, actor: 'triage', epoch: 1, final: true, kind: 'called', call: { tool: 'read_history', state: 'done', args: { customer: ANA }, result: { orders: 3, last: 'A-20481' } }, set: { history: { orders: 3 } } },
  { step: 6, actor: 'front', epoch: 2, final: true, kind: 'sent', out: [{ kind: 'handoff', to: 'triage', body: { request: 'order not arrived', customer: ANA } }] },
  { step: 7, actor: 'triage', epoch: 2, kind: 'consumed', in: [{ kind: 'handoff', from: 'front', fromStep: 6 }], set: { turn: 2, request: 'order not arrived' } },
  { step: 8, actor: 'triage', epoch: 2, kind: 'called', call: { tool: 'search_kb', state: 'done', args: { query: 'order not arrived' }, result: { hits: ['late-delivery', 'carrier-trace'] } } },
  { step: 9, actor: 'front', epoch: 3, kind: 'replied', in: [fromAna('It is order A-20481.')], out: [reply('Thank you. I have the order number.')], set: { turn: 3, order: 'A-20481' } },
  { step: 10, actor: 'triage', epoch: 2, kind: 'called', call: { tool: 'search_kb', state: 'done', args: { query: 'late delivery policy' }, result: { hits: ['late-delivery'] } } },
  { step: 11, actor: 'front', epoch: 3, kind: 'called', call: { tool: 'search_kb', state: 'done', args: { query: 'carrier trace' }, result: { hits: ['carrier-trace'] } } },
  { step: 12, actor: 'triage', epoch: 2, kind: 'called', call: { tool: 'classify_intent', state: 'done', args: { text: 'order not arrived, A-20481' }, result: { intent: 'order-status', confidence: 0.92 } }, set: { intent: 'order-status' }, labels: [{ key: 'topic', value: 'order-status' }], marks: [{ kind: 'label', detail: 'set topic: order-status' }] },
  { step: 13, actor: 'triage', epoch: 2, kind: 'remembered', notes: [{ type: 'memory.remember', body: { key: 'customer_intent', text: 'Ana asks where order A-20481 is' } }] },
  { step: 14, actor: 'front', epoch: 3, kind: 'replied', out: [reply('One moment while I check where it is.')] },
  { step: 15, actor: 'triage', epoch: 2, final: true, kind: 'sent', out: [{ kind: 'child_report', to: 'front', body: { intent: 'order-status', needs: 'lookup', order: 'A-20481' } }], set: { reported: true } },
  { step: 16, actor: 'front', epoch: 3, kind: 'spawned', in: [{ kind: 'child_report', from: 'triage', fromStep: 15 }], out: [{ kind: 'lookup_request', to: 'lookup-order', spawn: true, body: { order: 'A-20481', customer: ANA } }], marks: [{ kind: 'spawn', detail: 'spawned lookup-order' }], set: { children: ['triage', 'lookup-order'], waitingOn: ['lookup-order'] } },
  { step: 17, actor: 'lookup-order', epoch: 1, kind: 'consumed', in: [{ kind: 'lookup_request', from: 'front', fromStep: 16 }], set: { order: 'A-20481', turn: 1 } },
  { step: 18, actor: 'lookup-order', epoch: 1, kind: 'called', call: { tool: 'fetch_customer', state: 'done', args: { customer: ANA }, result: { id: 'c_1042', tier: 'standard' } }, set: { customer: 'c_1042' } },
  { step: 19, actor: 'front', epoch: 3, final: true, kind: 'replied', out: [reply('I am checking with the carrier now and will have an answer in a moment.')] },
  { step: 20, actor: 'lookup-order', epoch: 1, kind: 'held', call: { tool: 'lookup_order', state: 'held', args: { order: 'A-20481' } }, marks: [{ kind: 'held', detail: 'lookup_order, held for approval', callId: 'call_20' }], set: { waiting: 'lookup_order' } },
  { step: 21, actor: 'front', epoch: 4, kind: 'replied', in: [fromAna('Any news from the carrier?')], out: [reply('Not yet; the trace is waiting on an approval.')], set: { turn: 4 } },
  { step: 22, actor: 'front', epoch: 4, kind: 'called', call: { tool: 'order_history', state: 'done', args: { order: 'A-20481' }, result: { placed: '2026-11-03', status: 'in_transit' } } },
  { step: 23, actor: 'front', epoch: 4, kind: 'refused', in: [{ kind: 'user_msg', from: null, speaker: 'Tim', body: { text: "Can you expedite Ana's order?" } }], marks: [{ kind: 'refusal', detail: 'ignored a user_msg from Tim (employee); refuses employee at the door' }], set: { refuse: ['employee'] } },
  { step: 24, actor: 'front', epoch: 4, kind: 'replied', out: [reply('Still waiting on the carrier; I have asked for a trace.')] },
  { step: 25, actor: 'front', epoch: 4, kind: 'called', call: { tool: 'search_kb', state: 'done', args: { query: 'delivery delays November' }, result: { hits: ['late-delivery'] } } },
  { step: 26, actor: 'front', epoch: 4, kind: 'spawned', out: [{ kind: 'draft_request', to: 'draft-reply', spawn: true, body: { order: 'A-20481', tone: 'warm' } }], marks: [{ kind: 'spawn', detail: 'spawned draft-reply' }], set: { children: ['triage', 'lookup-order', 'draft-reply'], waitingOn: ['lookup-order', 'draft-reply'] } },
  { step: 27, actor: 'front', epoch: 4, kind: 'replied', out: [reply('I am drafting a summary for you.')] },
  { step: 28, actor: 'front', epoch: 4, kind: 'called', call: { tool: 'order_history', state: 'denied', args: { order: 'A-20481' } } },
  { step: 29, actor: 'front', epoch: 4, kind: 'replied', out: [reply('The trace needs an approval on our side; it will not be long.')] },
  { step: 30, actor: 'front', epoch: 4, kind: 'called', call: { tool: 'search_kb', state: 'done', args: { query: 'trace request approval' }, result: { hits: ['carrier-trace'] } } },
  { step: 31, actor: 'front', epoch: 4, final: true, kind: 'replied', in: [fromAna('OK, thank you. Will I get an email when it moves?')], out: [reply('Yes: you will get an email as soon as the parcel moves.'), { kind: 'handoff', to: 'triage', body: { note: 'customer wants email updates' } }] },
  { step: 32, actor: 'draft-reply', epoch: 1, final: true, kind: 'failed', in: [{ kind: 'draft_request', from: 'front', fromStep: 26 }], out: [{ kind: 'child_event', to: 'front', body: { event: 'failed', reason: 'model returned no tool call' } }], marks: [{ kind: 'failed', detail: 'model returned no tool call' }], set: { turn: 1, request: 'A-20481' } },
  { step: 33, actor: 'triage', epoch: 3, final: true, kind: 'remembered', in: [{ kind: 'handoff', from: 'front', fromStep: 31 }], out: [{ kind: 'child_report', to: 'front', body: { noted: 'email updates' } }], notes: [{ type: 'memory.remember', body: { key: 'order_note', text: 'Ana wants email updates on A-20481' } }], set: { turn: 3 } },
  { step: 34, actor: 'front', epoch: 5, kind: 'bound', in: [{ kind: 'child_event', from: 'draft-reply', fromStep: 32 }], bind: ['@root:archivist'], set: { turn: 5, archivist: '@root:archivist', waitingOn: ['lookup-order'] } },
  { step: 35, actor: 'front', epoch: 5, kind: 'sent', out: [{ kind: 'archive', to: 'archivist', via: '@root:archivist', body: { conversation: 'support-main' } }], marks: [{ kind: 'close', detail: 'archivist closed: nothing to archive yet' }] },
  { step: 36, actor: 'front', epoch: 5, final: true, kind: 'replied', in: [{ kind: 'child_report', from: 'triage', fromStep: 33 }], out: [reply('Here is where things stand: the trace is requested and you will hear by email.')], set: { phase: 'answering' } },
];

/** The grade windows: two evals the monitors ran, one below its threshold. */
const GRADES: GradeWindow[] = [
  { eval: 'Triage handoff', actor: 'triage', from: 3, to: 15, grade: 0.6, threshold: 0.7 },
  { eval: 'Reply tone', actor: 'front', from: 21, to: 31, grade: 0.9, threshold: 0.7 },
];

/** When each actor began (the step that spawned it; 0 the boot) and the step it closed at. */
const LANES: Record<string, { from: number; closedAt?: number }> = {
  front: { from: 0 }, triage: { from: 2 }, 'lookup-order': { from: 16 }, 'draft-reply': { from: 26 }, archivist: { from: 34, closedAt: 35 },
};

const NODE = 'east-1';
/** A small hash, to spread the mock's token counts and span durations by step. */
const spread = (n: number, lo: number, hi: number) => lo + (((n * 2654435761) >>> 0) % (hi - lo + 1));
const MODEL = { name: 'qwen3-30b', provider: 'gateway' };
/** The agents make a model call each step; lookup-order and the archivist do not. */
const AGENTS = new Set(['front', 'triage', 'draft-reply']);

const iso = (d: Date) => d.toISOString();
const created = SESSION.created.getTime();

/** The steps' times: the boot just after the session opened, the held call at the fixture's since, the failure and now at theirs; evenly between. */
const PINS: [number, number][] = [[1, 400], [20, SESSION.held.since.getTime() - created], [32, 72_414], [36, SESSION.now.getTime() - created]];
function timeOf(step: number): string {
  for (let i = 1; i < PINS.length; i++) {
    const [s0, t0] = PINS[i - 1]!;
    const [s1, t1] = PINS[i]!;
    if (step <= s1) return iso(new Date(created + Math.round(t0 + ((step - s0) / (s1 - s0)) * (t1 - t0))));
  }
  return iso(SESSION.now);
}

/** A step's cost from the spend line (the running spend after each step): the difference to the step before. */
function costOf(series: readonly number[], step: number): number {
  const at = series[step - 1];
  if (at === undefined) return 0;
  return Math.max(0, at - (series[step - 2] ?? 0));
}

/** The view's row for a spec. */
/**
 * Whom a step acted for: front is bound to Ana (mock/topology.ts), so its
 * calls act for her; its order lookups go through her orders connection.
 */
const BOUND: Record<string, string> = { front: 'Ana' };
const actedForOf = (sp: Spec): string[] => (sp.call && BOUND[sp.actor] ? [BOUND[sp.actor]!] : []);
function credentialedOf(sp: Spec): CredentialedRecord[] {
  const who = actedForOf(sp)[0];
  if (!who || !sp.call) return [];
  const call: CredentialedRecord = { kind: 'call', what: sp.call.tool, actedFor: who };
  return sp.call.tool === 'order_history'
    ? [call, { kind: 'http.exchange', what: 'orders', actedFor: who, connection: 'orders', holder: 'participant' }]
    : [call];
}

/** What a message an actor sent carried: its sending step's send of that kind. */
const bodyOf = (m: In): unknown => m.body ?? (m.fromStep !== undefined ? STEPS.find((s) => s.step === m.fromStep)?.out?.find((o) => o.kind === m.kind)?.body : undefined);

/** What woke a turn, on its first step, as the node reads it off what the step consumed: the boot, else the first message. */
export function wokeOf(consumed: readonly { kind: string; from: string | null }[]): LedgerStep['woke'] {
  const boot = consumed.find((c) => c.kind === 'boot');
  if (boot) return { kind: 'boot' };
  const stop = consumed.find((c) => c.kind === 'terminate');
  if (stop) return { kind: 'stop', ...(stop.from ? { from: stop.from } : {}) };
  const first = consumed[0];
  if (!first) return undefined;
  return first.kind === 'wake' ? { kind: 'timer' } : { kind: 'message', ...(first.from ? { from: first.from } : {}) };
}

function rowOf(sp: Spec, cost: number, turnStep: number, at: string): LedgerStep {
  const actedFor = actedForOf(sp);
  const woke = turnStep === 1 ? wokeOf(sp.in ?? []) : undefined;
  const callId = `call_${sp.step}`;
  const reply = sp.out?.find((o) => o.to === null && o.kind === 'reply');
  const agentStep = AGENTS.has(sp.actor) && sp.kind !== 'refused';
  return {
    step: sp.step, pos: sp.step * 3, at, actor: sp.actor, epoch: sp.epoch, turnStep, final: sp.final ?? false, kind: sp.kind,
    consumed: (sp.in ?? []).map((m) => {
      const preview = previewOf(bodyOf(m));
      return { kind: m.kind, from: m.from, ...(m.speaker ? { speaker: m.speaker } : {}), ...(m.fromStep !== undefined ? { fromStep: m.fromStep } : {}), ...(preview ? { preview } : {}) };
    }),
    ...(woke ? { woke } : {}),
    ...(sp.call ? { call: {
      tool: sp.call.tool, state: sp.call.state, callId,
      ...(argsPreviewOf(sp.call.args) ? { argsPreview: argsPreviewOf(sp.call.args)! } : {}),
      ...(sp.call.result !== undefined && previewOf(sp.call.result) ? { resultPreview: previewOf(sp.call.result)! } : {}),
      ...(sp.call.result !== undefined ? { durationMs: spread(sp.step + 5, 40, 320) } : {}),
    } } : {}),
    // a call done in the step records its result there too
    results: sp.call?.result !== undefined && sp.call.state === 'done'
      ? [{ callId, tool: sp.call.tool, ...(previewOf(sp.call.result) ? { preview: previewOf(sp.call.result)! } : {}), durationMs: spread(sp.step + 5, 40, 320) }]
      : [],
    ...(agentStep ? { model: {
      provider: MODEL.provider, model: MODEL.name,
      ...(sp.kind !== 'failed' && reply ? { textPreview: previewOf(reply.body)! } : {}),
      ...(sp.call ? { toolCalls: [sp.call.tool] } : {}),
      tokensIn: spread(sp.step, 380, 1400), tokensOut: sp.kind === 'failed' ? 0 : spread(sp.step + 1, 40, 220),
    } } : {}),
    sent: (sp.out ?? []).map((o) => {
      const preview = o.kind === 'boot' ? undefined : previewOf(o.body);
      return { kind: o.kind, to: o.to, ...(o.spawn ? { spawn: true } : {}), ...(o.via ? { via: o.via } : {}), ...(preview ? { preview } : {}) };
    }),
    bound: sp.bind ?? [],
    remembered: (sp.notes ?? []).filter((n) => n.type === 'memory.remember').map((n) => String((n.body as { key?: unknown }).key ?? '')),
    changed: Object.keys(sp.set ?? {}),
    marks: sp.marks ?? [],
    cost,
    // a fork is taken between writes: every step that ended a turn, and the held call (the point a probe replays its answer from)
    forkPoint: (sp.final ?? false) || sp.kind === 'held',
    ...(actedFor.length > 0 ? { actedFor } : {}),
  };
}

/** Each step's number in its turn: its place among its actor's steps of the same epoch. */
function turnSteps(specs: readonly Pick<Spec, 'step' | 'actor' | 'epoch'>[]): Map<number, number> {
  const seen = new Map<string, number>();
  const out = new Map<number, number>();
  for (const sp of specs) {
    const k = `${sp.actor}:${sp.epoch}`;
    const n = (seen.get(k) ?? 0) + 1;
    seen.set(k, n);
    out.set(sp.step, n);
  }
  return out;
}

/** Which marks still wait on a human: the held call while the overview holds it, the failure while it is in needs me. */
function withOpen(rows: LedgerStep[], overview: SessionOverviewView): LedgerStep[] {
  const open = new Set(overview.needsMe.map((n) => `${n.kind === 'park' ? 'park' : n.kind}:${'step' in n ? n.step : ''}`));
  return rows.map((r) => {
    if (r.marks.length === 0) return r;
    const marks = r.marks.map((m) => {
      const isOpen = (m.kind === 'held' || m.kind === 'failed' || m.kind === 'park') && open.has(`${m.kind}:${r.step}`);
      if (isOpen === (m.open ?? false)) return m;
      const { open: _o, ...rest } = m;
      return isOpen ? { ...rest, open: true } : rest;
    });
    return marks.some((m, i) => m !== r.marks[i]) ? { ...r, marks } : r;
  });
}

/** The live turn's steps the overview has taken since the last read, as specs (the overview's tail says each turn's last step). */
function liveSpecs(last: number, overview: SessionOverviewView, known: readonly LedgerStep[]): Spec[] {
  const count = overview.steps.count;
  if (count <= last) return [];
  const actor = overview.steps.turn?.actor ?? 'front';
  const tail = overview.recentActivity.filter((r) => r.step! > SESSION.steps && r.actor === actor).sort((a, b) => a.step! - b.step!);
  // each new step belongs to the turn whose tail row is the first at or after it; past the tail (dropped rows), the current turn
  const turnOf = (s: number) => {
    const row = tail.find((r) => r.step! >= s);
    const m = row ? /^turn (\d+)$/.exec(row.head) : null;
    return { epoch: m ? Number(m[1]) : overview.steps.turn?.number ?? 1, end: row?.step ?? count };
  };
  const out: Spec[] = [];
  for (let s = last + 1; s <= count; s++) {
    const { epoch, end } = turnOf(s);
    const startOfTurn = !out.some((o) => o.epoch === epoch) && !known.some((k) => k.actor === actor && k.epoch === epoch);
    const final = s === end;
    if (startOfTurn && final) out.push({ step: s, actor, epoch, final, kind: 'replied', in: [fromAna('Thanks. Anything else I should know?')], out: [reply('Nothing more for now; I will write as soon as the carrier answers.')], set: { turn: epoch } });
    else if (startOfTurn) out.push({ step: s, actor, epoch, kind: 'consumed', in: [fromAna('Thanks. Anything else I should know?')], set: { turn: epoch } });
    else if (final) out.push({ step: s, actor, epoch, final, kind: 'replied', out: [reply('Nothing more for now; I will write as soon as the carrier answers.')] });
    else out.push({ step: s, actor, epoch, kind: 'called', call: { tool: 'search_kb', state: 'done', args: { query: 'carrier response times' }, result: { hits: ['carrier-trace'] } } });
  }
  return out;
}

/** The live specs, kept by step, so a later read (and a step's drawer) finds the same story. */
const liveStore = new Map<string, Map<number, Spec>>();

/**
 * The ledger at the overview's reading: the 36 steps (prev's, once read), then
 * every step the overview has taken since, each at its turn (from the tail),
 * the new spend shared between them, each live turn's last step at its tail
 * row's time and the steps before it 400 ms apart. The marks' `open` follows
 * the overview's needs me. Pure: the overview is given; `store` keeps the live
 * steps' specs for the step reads (a fresh map when none is given).
 */
export function tickLedger(prev: SessionLedgerView | undefined, overview: SessionOverviewView, store: Map<number, Spec> = new Map()): SessionLedgerView {
  const series = overview.spend.series;
  const turnStepOf = turnSteps(STEPS);
  let rows: LedgerStep[] = prev?.rows ?? STEPS.map((sp) => rowOf(sp, costOf(series, sp.step), turnStepOf.get(sp.step) ?? 1, timeOf(sp.step)));
  const last = rows[rows.length - 1]?.step ?? 0;
  const fresh = liveSpecs(last, overview, rows);
  if (fresh.length > 0) {
    const spent = rows.reduce((t, r) => t + r.cost, 0);
    const share = Math.max(0, overview.spend.spent - spent);
    const each = Math.floor(share / fresh.length);
    const ends = new Map(overview.recentActivity.map((r) => [r.step, r.at]));
    const byEpoch = new Map<string, number>();
    for (const r of rows) byEpoch.set(`${r.actor}:${r.epoch}`, Math.max(byEpoch.get(`${r.actor}:${r.epoch}`) ?? 0, r.turnStep));
    const added = fresh.map((sp, i) => {
      store.set(sp.step, sp);
      const k = `${sp.actor}:${sp.epoch}`;
      const ts = (byEpoch.get(k) ?? 0) + 1;
      byEpoch.set(k, ts);
      // the turn's last step at its tail row's time, the ones before it 400 ms apart
      const end = fresh.slice(i).find((f) => ends.has(f.step));
      const endAt = end ? Date.parse(ends.get(end.step)!) : Date.parse(overview.asOf);
      const at = iso(new Date(endAt - (end ? end.step - sp.step : 0) * 400));
      const cost = i === fresh.length - 1 ? share - each * (fresh.length - 1) : each;
      return rowOf(sp, cost, ts, at);
    });
    rows = [...rows, ...added];
  }
  rows = withOpen(rows, overview);
  return {
    asOf: overview.asOf,
    head: (({ id, label, state, app, release, revision, ingress, partition, placement, opened, elapsed, kind, replayOf, outcome }) => ({
      id, label, state, app, release, revision, ingress, partition, placement, opened, elapsed, kind,
      ...(replayOf !== undefined ? { replayOf } : {}), ...(outcome !== undefined ? { outcome } : {}),
    }))(overview.head),
    labels: overview.labels,
    steps: { count: overview.steps.count },
    actors: overview.miniTopology.map((n): LedgerActor => ({
      name: n.name, lane: n.lane, kind: n.kind, instanced: n.instanced, from: LANES[n.name]?.from ?? n.firstStep ?? 0,
      ...(LANES[n.name]?.closedAt !== undefined ? { closedAt: LANES[n.name]!.closedAt } : {}),
      ...(n.parent ? { parent: n.parent } : {}),
    })),
    rows,
    grades: GRADES,
    tail: overview.head.state === 'closed' || overview.head.state === 'archived' ? 'ended' : 'following',
  };
}

/** The ledger of the overview's fixture view, read once. */
export const ledgerViewOf = (overview: SessionOverviewView): SessionLedgerView => tickLedger(undefined, overview);

/* A step's commit: built from its spec and the row. */

const specOf = (step: number, store?: Map<number, Spec>): Spec | undefined => STEPS.find((s) => s.step === step) ?? store?.get(step);

/** A message's seq: the session's messages numbered as the steps send them (a stand-in for the inbox's order). */
const seqOf = (step: number, i: number) => 100 + step * 4 + i;

/** The state an actor holds after `step`: its specs' sets applied in order. */
function stateAfter(actor: string, step: number, specs: readonly Spec[]): Record<string, unknown> {
  const state: Record<string, unknown> = {};
  for (const sp of specs) {
    if (sp.actor !== actor || sp.step > step) continue;
    for (const [k, v] of Object.entries(sp.set ?? {})) {
      if (v === null) delete state[k];
      else state[k] = v;
    }
  }
  return state;
}

function changesOf(before: Record<string, unknown>, after: Record<string, unknown>): StateChange[] {
  const keys = [...new Set([...Object.keys(before), ...Object.keys(after)])];
  const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);
  return keys.flatMap((key): StateChange[] => {
    if (!(key in before)) return [{ key, change: 'added', after: after[key] }];
    if (!(key in after)) return [{ key, change: 'removed', before: before[key] }];
    return same(before[key], after[key]) ? [] : [{ key, change: 'changed', before: before[key], after: after[key] }];
  });
}


/** view/ledger/{step}: the step's four slots and the rest, as the node would answer it; undefined for a step the ledger does not hold. */
export function stepDetailOf(view: SessionLedgerView, step: number, store?: Map<number, Spec>): LedgerStepDetail | undefined {
  const row = view.rows.find((r) => r.step === step);
  const sp = specOf(step, store);
  const actor = view.actors.find((a) => a.name === row?.actor);
  if (!row || !sp || !actor) return undefined;
  const all = [...STEPS, ...(store ? [...store.values()] : [])];
  const before = stateAfter(row.actor, step - 1, all);
  const after = stateAfter(row.actor, step, all);
  const consumed: LedgerMessage[] = (sp.in ?? []).map((m, i) => {
    // a message an actor sent carries what its sending step's send carried
    const sentBy = m.fromStep !== undefined ? specOf(m.fromStep, store)?.out?.find((o) => o.kind === m.kind) : undefined;
    const sentAt = m.fromStep !== undefined ? view.rows.find((r) => r.step === m.fromStep)?.at : undefined;
    return {
      seq: m.fromStep !== undefined ? seqOf(m.fromStep, Math.max(0, (specOf(m.fromStep, store)?.out ?? []).findIndex((o) => o.kind === m.kind))) : seqOf(step, i) - 2,
      id: `msg_${(step * 7919).toString(16)}${i}`,
      kind: m.kind, from: m.from,
      ...(m.speaker ? { speaker: m.speaker } : {}),
      ...(m.fromStep !== undefined ? { fromStep: m.fromStep } : {}),
      at: sentAt ?? iso(new Date(Date.parse(row.at) - 600)),
      payload: m.body ?? sentBy?.body ?? {},
    };
  });
  const model = AGENTS.has(row.actor) && row.kind !== 'refused'
    ? { ...MODEL, tokens: { input: spread(step, 380, 1400), output: row.kind === 'failed' ? 0 : spread(step + 1, 40, 220) }, cost: row.cost }
    : undefined;
  const held = SESSION.held;
  const call = sp.call ? {
    tool: sp.call.tool, state: sp.call.state, arguments: sp.call.args,
    ...(sp.call.result !== undefined ? { result: sp.call.result } : {}),
    cost: 0,
    ...(sp.call.state === 'held' ? { held: { reason: 'approval' as const, since: iso(held.since), to: 'the operators' } } : {}),
  } : undefined;
  return {
    step, pos: row.pos, at: row.at, actor: row.actor, lane: actor.lane, kind: actor.kind, instanced: actor.instanced,
    epoch: row.epoch, turnStep: row.turnStep, final: row.final, cost: row.cost, node: NODE, forkPoint: row.forkPoint, marks: row.marks,
    consumed,
    ...(model ? { model } : {}),
    ...(call ? { call } : {}),
    sent: (sp.out ?? []).map((o) => ({ kind: o.kind, to: o.to, ...(o.spawn ? { spawn: true } : {}), ...(o.via ? { via: o.via } : {}), payload: o.body ?? {} })),
    state: { changed: changesOf(before, after), after },
    labels: sp.labels ?? [],
    notes: sp.notes ?? [],
    ...(credentialedOf(sp).length > 0 ? { credentialed: credentialedOf(sp) } : {}),
    raw: {
      agent_id: row.actor, epoch: row.epoch, step: row.turnStep, final: row.final, committed_at: row.at, processed: consumed.map((m) => m.seq),
      entries: [...(model ? [{ type: 'llm', model: MODEL.name }] : []), ...(call ? [{ type: 'tool', name: call.tool, arguments: call.arguments, ...(call.result !== undefined ? { result: call.result } : { held: 'approval' }) }] : [])],
      meter: { cost_micros: row.cost },
    },
  };
}

/* The turn's trace: the turn's root span, a span a step, and under each step what it did. */

/** A step's children, in order: [name, subject, ms, error]. */
function stepWork(sp: Spec | undefined, row: LedgerStep): [string, string | undefined, number, string | undefined][] {
  const out: [string, string | undefined, number, string | undefined][] = [];
  if (row.consumed.length > 0) out.push(['arbor.inbox.consume', row.consumed.map((c) => c.kind).join(', '), spread(row.step, 2, 6), undefined]);
  // the behavior's function over the step's messages (an agent's is the loop, whose model call follows)
  out.push(['arbor.behavior.receive', AGENTS.has(row.actor) ? 'the agent loop' : row.actor, spread(row.step + 2, 1, 3), undefined]);
  if (AGENTS.has(row.actor) && row.kind !== 'refused') {
    out.push(['arbor.llm.generate', MODEL.name, spread(row.step + 3, 600, 2400), row.kind === 'failed' ? 'model returned no tool call' : undefined]);
  }
  if (sp?.call) out.push(['arbor.tool.call', sp.call.state === 'held' ? `${sp.call.tool} (held for approval)` : sp.call.tool, sp.call.state === 'held' ? spread(row.step, 8, 14) : spread(row.step + 5, 40, 320), undefined]);
  if (row.sent.length > 0) out.push(['arbor.outbox.send', row.sent.map((m) => m.kind).join(', '), spread(row.step + 7, 1, 4), undefined]);
  out.push(['arbor.store.commit', undefined, spread(row.step + 11, 4, 12), undefined]);
  return out;
}

/** view/ledger/{step}/trace: the trace of the turn that made the step, its step span named; undefined for a step the ledger does not hold. */
export function stepTraceOf(view: SessionLedgerView, step: number, store?: Map<number, Spec>): StepTrace | undefined {
  const row = view.rows.find((r) => r.step === step);
  if (!row) return undefined;
  const turn = view.rows.filter((r) => r.actor === row.actor && r.epoch === row.epoch);
  const t0 = Date.parse(turn[0]!.at);
  const root = `span_${row.actor}_${row.epoch}`;
  const spans: TraceSpan[] = [];
  let end = 0;
  for (const r of turn) {
    const work = stepWork(specOf(r.step, store), r);
    const id = `span_s${r.step}`;
    // the step's span ends at its commit; its work runs back from there
    const total = work.reduce((t, [, , ms]) => t + ms, 0) + work.length;
    const stop = Math.max(Date.parse(r.at) - t0, total);
    const start = stop - total;
    spans.push({ id, parent: root, name: 'arbor.turn.step', subject: `step ${r.step}`, start, duration: total, status: work.some((w) => w[3]) ? 'error' : 'ok', ...(work.find((w) => w[3]) ? { error: work.find((w) => w[3])![3]! } : {}), step: r.step });
    let at = start;
    work.forEach(([name, subject, ms, error], i) => {
      spans.push({ id: `${id}_${i}`, parent: id, name, ...(subject ? { subject } : {}), start: at, duration: ms, status: error ? 'error' : 'ok', ...(error ? { error } : {}) });
      at += ms + 1;
    });
    end = Math.max(end, stop);
  }
  const failed = spans.some((s) => s.status === 'error');
  spans.unshift({ id: root, name: 'arbor.turn', subject: `${row.actor} turn ${row.epoch}`, start: 0, duration: end, status: failed ? 'error' : 'ok' });
  return { epoch: row.epoch, traceId: `4bf92f3577b34da6a3ce929d0e0e${(row.epoch * 4096 + row.actor.length).toString(16).padStart(4, '0')}`, stepSpan: `span_s${step}`, spans };
}

/* The loaders: the overview's live mock read, the ledger stepped on to it. */

const live = new Map<string, SessionLedgerView>();

const storeOf = (id: string) => {
  let s = liveStore.get(id);
  if (!s) { s = new Map(); liveStore.set(id, s); }
  return s;
};

/** The live steps' specs of one session's mock, for the views built on the ledger (mock/chat.ts, mock/diagnostics.ts) to read a live step's commit and trace. */
export const ledgerStore = (id: string): Map<number, Spec> => storeOf(id);

export async function sessionLedger(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionLedgerView> {
  const v = tickLedger(live.get(id), await sessionOverview(id, now, rnd), storeOf(id));
  live.set(id, v);
  return v;
}

const noStep = (step: number) => new ViewError({ code: 'not_found.step', reason: `the session has no step ${step}` });

export async function ledgerStep(id: string, step: number, now: number = Date.now(), rnd: () => number = Math.random): Promise<LedgerStepDetail> {
  const d = stepDetailOf(await sessionLedger(id, now, rnd), step, storeOf(id));
  if (!d) throw noStep(step);
  return d;
}

export async function ledgerStepTrace(id: string, step: number, now: number = Date.now(), rnd: () => number = Math.random): Promise<StepTrace> {
  const t = stepTraceOf(await sessionLedger(id, now, rnd), step, storeOf(id));
  if (!t) throw noStep(step);
  return t;
}

/** Forgets every live ledger, so the next read starts afresh (tests; with resetLiveMocks). */
export function resetLedgerMocks(): void {
  live.clear();
  liveStore.clear();
}

/* The Ledger page's reads: a page of the view at a time, as the node pages it, from now backwards. */

/** How many steps a mock page holds: fewer than either story, so the page's *Load earlier steps* is used. */
export const MOCK_LEDGER_PAGE = 30;

/**
 * A page of a whole view, as view/ledger pages it: the newest `size` steps
 * before the cursor (none: from now), with the cursor of the page before it
 * while a step is left before it. The lanes and the grades stay the whole
 * view's (the mock knows them all).
 */
export function pageOf(v: SessionLedgerView, before?: LedgerCursor, size: number = MOCK_LEDGER_PAGE): SessionLedgerRead {
  const upto = before ? before.beforeStep : Number.POSITIVE_INFINITY;
  const held = v.rows.filter((r) => r.step < upto);
  return cut(v, held.slice(Math.max(0, held.length - size)));
}

/** A page of rows of the whole view: its turns whole wherever they fall (S11), the cursor of the page before it, the one of the steps after it. */
function cut(v: SessionLedgerView, rows: SessionLedgerView['rows']): SessionLedgerRead {
  const first = rows[0];
  const last = rows[rows.length - 1];
  const turns = v.turns?.filter((t) => rows.some((r) => r.actor === t.actor && r.epoch === t.epoch));
  const lastOfAll = v.rows[v.rows.length - 1];
  return {
    ...v, rows, ...(turns ? { turns } : {}),
    ...(first && first.step > 1 ? { older: { beforeStep: first.step } } : {}),
    ...(last ? { newer: { after: last.pos, more: lastOfAll !== undefined && last.step < lastOfAll.step } } : {}),
  };
}

/**
 * The page that holds step `n`, as view/ledger?around_step= serves it: `size`
 * steps with `n` near the middle; full from step 1 near the start, the newest
 * page near the end. A step the session does not have is not_found.step.
 */
export function aroundOf(v: SessionLedgerView, n: number, size: number = MOCK_LEDGER_PAGE): SessionLedgerRead {
  if (!v.rows.some((r) => r.step === n)) throw noStep(n);
  const total = v.rows[v.rows.length - 1]!.step;
  let lo = Math.max(1, n - Math.floor(size / 2));
  if (lo + size - 1 > total) lo = Math.max(1, total - size + 1);
  return cut(v, v.rows.filter((r) => r.step >= lo && r.step < lo + size));
}

/**
 * What view/ledger?after= serves: the steps whose write reaches past the
 * position (the oldest `size`), and each earlier row with a held, parked or
 * failed mark whose actor has a new one, sent again (the node's wider rule:
 * a resent row may not have changed); `newer` is always there, `more` when
 * steps lie past the page.
 */
export function afterOf(v: SessionLedgerView, after: number, size: number = MOCK_LEDGER_PAGE): SessionLedgerRead {
  const fresh = v.rows.filter((r) => r.pos > after).slice(0, size);
  const resent = v.rows.filter((r) => r.pos <= after && r.marks.some((m) => m.kind === 'held' || m.kind === 'park' || m.kind === 'failed') && fresh.some((f) => f.actor === r.actor));
  const rows = [...resent, ...fresh];
  const turns = v.turns?.filter((t) => rows.some((r) => r.actor === t.actor && r.epoch === t.epoch));
  const last = fresh[fresh.length - 1];
  const lastOfAll = v.rows[v.rows.length - 1];
  return {
    ...v, rows, ...(turns ? { turns } : {}),
    newer: { after: last ? last.pos : after, more: last !== undefined && lastOfAll !== undefined && last.step < lastOfAll.step },
  };
}

/** A mock session's whole ledger with its rows linked to the Activity's acts and its turns: the coding story, the team story, else the support session's. */
export async function linkedLedger(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionLedgerView> {
  const v = isCodingSession(id) ? codingLedger(id, await sessionOverview(id, now, rnd))
    : isTeamSession(id) ? teamLedger(id, await sessionOverview(id, now, rnd))
    : await sessionLedger(id, now, rnd);
  return withActivity(v, storyOf(id, v).activities);
}

/** The Ledger's read of a page: the coding session's story for an id that names `coding`, else the support session's. */
export async function ledgerPage(id: string, read: LedgerRead = {}, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionLedgerRead> {
  const v = await linkedLedger(id, now, rnd);
  if (read.around !== undefined) return aroundOf(v, read.around);
  if (read.after !== undefined) return afterOf(v, read.after);
  return pageOf(v, read.before);
}

/** A step's commit for the Ledger: the coding story's, or the support session's. */
export async function ledgerPageStep(id: string, step: number, now: number = Date.now(), rnd: () => number = Math.random): Promise<LedgerStepDetail> {
  if (isTeamSession(id)) {
    const d = teamStepDetail(teamLedger(id, await sessionOverview(id, now, rnd)), step);
    if (!d) throw noStep(step);
    return d;
  }
  if (!isCodingSession(id)) return ledgerStep(id, step, now, rnd);
  const d = codingStepDetail(codingLedger(id, await sessionOverview(id, now, rnd)), step);
  if (!d) throw noStep(step);
  return d;
}

/** The turn's trace of a step, either story. */
export async function ledgerPageTrace(id: string, step: number, now: number = Date.now(), rnd: () => number = Math.random): Promise<StepTrace> {
  if (!isCodingSession(id) && !isTeamSession(id)) return ledgerStepTrace(id, step, now, rnd);
  const overview = await sessionOverview(id, now, rnd);
  const t = stepTraceOf(isTeamSession(id) ? teamLedger(id, overview) : codingLedger(id, overview), step);
  if (!t) throw noStep(step);
  return t;
}

/** A model call's exchange, either story: the coding session keeps them; the support session's node has them off. */
export async function ledgerExchange(id: string, ref: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<ModelExchange> {
  const x = isCodingSession(id) ? codingExchange(codingLedger(id, await sessionOverview(id, now, rnd)), ref) : undefined;
  if (!x) throw new ViewError({ code: 'not_found.exchange', reason: `the session keeps no exchange ${ref}` });
  return x;
}
