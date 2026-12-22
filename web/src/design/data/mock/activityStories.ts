// The mock's view/activity: the three mock sessions told as the node tells
// them (docs/2026-11-08-design-console-views.md "Session Activity"), on the wire's shape so the
// API mapper reads them as it reads a node's body. Each story is written over
// its session's mock ledger (mock/ledger.ts, ledgerCoding.ts, ledgerTeam.ts):
// the sentences are written here, the times, turns, tokens and costs are the
// ledger's rows', so an act's steps land on the Ledger's steps and every
// activity's cost is its acts' sum. Pure: the ledger is given.
//
// The sentences follow the node's words (usecase/session_activity_words.go,
// as `arbor session activity` prints them); every name, text and id is
// invented. Between them the stories carry every part of the shape: an
// approval waiting (`needs`, the app's reason and the node's words), one
// granted and one denied, a crash and a park (`failure`, a crashed act's
// batch), a post refused at the door, a judgement over its window with its
// grade, a quiet run in words, a copy, a timer's activity (`follows`), an open
// activity still expecting a report, bookkeeping activities, a workspace's
// work folded under the acts that asked it, a shell's output.
import type { LedgerStep, LedgerTurnSummary, SessionLedgerView } from '../ledgerViews';
import type {
  WireAct, WireActClause, WireActPart, WireActivity, WireActivityActor, WireActivityCause, WireActivityNeed,
  WireActivityTurn, WireLedgerWoke, WireSessionActivity, WireStepSpan,
} from '../api/journalWire';
import { ANSWER, ASK, NOOR, SECOND, SOL } from './ledgerTeam';

/** What a story gives: everything of the body but its head. */
export type ActivityBody = Pick<WireSessionActivity, 'people' | 'actors' | 'activities'>;

/* Parts and clauses, as the node writes them. */

export const t = (v: string): WireActPart => ({ k: 'text', v });
export const q = (v: string): WireActPart => ({ k: 'quote', v });
export const code = (v: string): WireActPart => ({ k: 'code', v });
export const tool = (v: string): WireActPart => ({ k: 'tool', v });
export const C = (act: string, verb: string, parts: WireActPart[], o: Pick<WireActClause, 'tone' | 'mechanical'> = {}): WireActClause => ({ act, verb, parts, ...o });

/** An invented id of the node's form, `<placement>.<uuid>`, the same for the same seed. */
export function idOf(seed: string): string {
  let h = 2166136261;
  const hex: string[] = [];
  for (let i = 0; i < 32; i++) {
    for (const c of `${seed}:${i}`) h = Math.imul(h ^ c.charCodeAt(0), 16777619) >>> 0;
    hex.push((h & 15).toString(16));
  }
  const x = hex.join('');
  return `east.${x.slice(0, 8)}-${x.slice(8, 12)}-${x.slice(12, 16)}-${x.slice(16, 20)}-${x.slice(20, 32)}`;
}

/* The builder: an activity written as its acts, the rest read off the rows. */

interface ActSpec {
  kind: WireAct['kind'];
  steps: WireStepSpan[];
  lead: WireActClause;
  rest: WireActClause[];
  x: Partial<WireAct>;
}

const RUN = Symbol('run');
/** A run of steps, `run(6, 7)`, apart from a list of single steps (`[3, 11]` is steps 3 and 11). */
type Run = readonly [number, number] & { readonly [RUN]: true };
export const run = (from: number, to: number): Run => Object.assign([from, to] as const, { [RUN]: true as const });
const isRun = (s: unknown): s is Run => Array.isArray(s) && (s as { [RUN]?: true })[RUN] === true;
type Steps = number | Run | readonly (number | Run)[];
const one = (r: number | Run): WireStepSpan => (typeof r === 'number' ? { from: r, to: r } : { from: r[0], to: r[1] });
const runsOf = (s: Steps): WireStepSpan[] => (typeof s === 'number' || isRun(s) ? [one(s)] : s.map(one));

export const A = (kind: WireAct['kind'], steps: Steps, lead: WireActClause, rest: WireActClause[] = [], x: Partial<WireAct> = {}): ActSpec =>
  ({ kind, steps: runsOf(steps), lead, rest, x });

interface ActivitySpec {
  name: string;
  from: number;
  to: number;
  /** Still open: no `ended_at`, its last turn running unless it ended. */
  open?: boolean;
  causes: WireActivityCause[];
  acts: ActSpec[];
  outcome: WireActivity['outcome'];
  mechanical?: boolean;
  expecting?: string[];
  needs?: WireActivityNeed;
  failure?: WireActivity['failure'];
  /** The activity that set the timer which began it: its actor's activity holding `step`. */
  follows?: { step: number };
  quiet?: WireActivity['quiet'];
}

interface Story {
  rows: readonly LedgerStep[];
  ids: Record<string, string>;
  /** A model call's exchange ref, where the node keeps them. */
  exchange?: (step: number) => string | undefined;
  /** The share of a model call's input read from the cache. */
  cached?: number;
}

const rowAt = (s: Story, step: number) => s.rows.find((r) => r.step === step);

/** The model call of a step, as the node tells it: `Asked the model → “…”, then called x`. */
function said(s: Story, r: LedgerStep): ActSpec {
  const m = r.model!;
  // the tools the step's own record shows it chose, where the story's model call names none
  const derived = r.marks.some((x) => x.kind === 'failed') ? [] : [
    ...(r.call ? [r.call.tool] : []), ...r.sent.filter((x) => x.spawn).map(() => 'spawn'),
    ...r.sent.filter((x) => !x.spawn && x.to !== null && x.to !== r.actor).map(() => 'send'),
    ...(r.remembered ?? []).map(() => 'remember'), ...(r.bound ?? []).map(() => 'bind'),
  ];
  const calls = m.toolCalls ?? derived;
  const toolParts = calls.flatMap((c, i) => (i === 0 ? [tool(c)] : [t(', '), tool(c)]));
  const parts = m.textPreview
    ? [t('→ '), q(m.textPreview), ...(calls.length ? [t(', then called '), ...toolParts] : [])]
    : calls.length ? [t('→ called '), ...toolParts] : [t('→ no words and no tool calls')];
  const prev = s.rows.filter((x) => x.actor === r.actor && x.epoch === r.epoch && x.step < r.step).pop();
  const ex = s.exchange?.(r.step);
  return A('said', r.step, C('said', 'Asked the model', parts), [], {
    ...(m.textPreview ? { text: m.textPreview } : {}),
    ...(m.model ? { model: m.model } : {}), ...(m.provider ? { provider: m.provider } : {}),
    tokens_in: m.tokensIn ?? 0, ...(s.cached ? { tokens_cached: Math.round((m.tokensIn ?? 0) * s.cached) } : {}), tokens_out: m.tokensOut ?? 0,
    ...(calls.length ? { calls: [...calls] } : {}),
    ...(prev ? { duration_ms: Date.parse(r.at) - Date.parse(prev.at) } : {}),
    ...(ex ? { refs: { exchange: ex } } : {}),
  });
}

const RANK: Partial<Record<WireAct['kind'], number>> = { heard: 0, said: 1 };
const first = (a: ActSpec) => (a.steps.length > 0 ? Math.min(...a.steps.map((r) => r.from)) : Number.POSITIVE_INFINITY);
/** Where an act sits: at its first step, a judgement beside the last step it judged (V16). */
const placeOf = (a: ActSpec) => (a.kind === 'judged' && a.x.window ? a.x.window.to_step : first(a));
/** A judgement names its window's steps but records none: it claims no step's cost and no row of the Ledger. */
const covers = (a: ActSpec, step: number) => a.kind !== 'judged' && a.steps.some((r) => step >= r.from && step <= r.to);

/** An actor's own steps between two session steps, as runs of consecutive session steps (another actor's step ends a run, V11). */
function ownRuns(s: Story, name: string, from: number, to: number): WireStepSpan[] {
  const out: WireStepSpan[] = [];
  let open = false;
  for (const r of [...s.rows].sort((x, y) => x.step - y.step)) {
    if (r.step < from || r.step > to) continue;
    if (r.actor !== name) { open = false; continue; }
    const last = out[out.length - 1];
    if (open && last) last.to = r.step;
    else out.push({ from: r.step, to: r.step });
    open = true;
  }
  return out;
}

/** A judgement (V14, V16): over its actor's turns from one step to another, its window's own steps, its grade by the quality module's key. */
function judged(s: Story, session: string, name: string, from: number, to: number, o: { eval: string; version: number; score: number; threshold: number; source?: { kind: string; monitor?: string } }): ActSpec {
  const rows = s.rows.filter((r) => r.actor === name && r.step >= from && r.step <= to);
  const turns = [...new Set(rows.map((r) => r.epoch))];
  const over = `${turns.length === 1 ? `its turn ${turns[0]}` : `its turns ${turns[0]} to ${turns[turns.length - 1]}`} (${from === to ? `step ${from}` : `steps ${from} to ${to}`})`;
  const words = [t(` over ${over}`)];
  const passed = o.score >= o.threshold;
  const source = o.source ?? { kind: 'on_demand' };
  const id = `${session}/${String(o.version).padStart(10, '0')}/${String(from).padStart(20, '0')}/${source.kind === 'monitor' ? `monitor:${source.monitor}` : source.kind}`;
  const at = rowAt(s, to)?.at;
  return A('judged', ownRuns(s, name, from, to).map((r) => run(r.from, r.to)), C('judged', 'Judged by', [
    code(o.eval), t(` v${o.version}`), ...words, t(': '), code(o.score.toFixed(2)), t(' against '), code(o.threshold.toFixed(2)), t(passed ? ', passed' : ', failed'),
  ], passed ? {} : { tone: 'bad' }), [], {
    eval: o.eval, version: o.version, score: o.score, threshold: o.threshold, passed,
    window: { actor: s.ids[name]!, turns, from_step: from, to_step: to },
    grade: { id, source, from_pos: from, to_pos: to, ...(at ? { at } : {}) }, refs: { grade: id },
  });
}

/** A quiet run in the node's words (V12). */
const quiet = (kind: 'settled' | 'state_only', count: number, from: number, to: number): WireActivity['quiet'][number] => ({
  kind, count, steps: { from, to },
  lead: C(kind === 'settled' ? 'noted' : 'changed', 'Took', [t(`${count} ${count === 1 ? 'turn' : 'turns'} that changed ${kind === 'settled' ? 'nothing' : 'its state alone'}`)], { mechanical: true }),
});

function woke(s: Story, w: LedgerStep['woke']): WireLedgerWoke | undefined {
  if (!w) return undefined;
  return { kind: w.kind, ...(w.callId ? { call_id: w.callId } : {}), ...(w.tool ? { tool: w.tool } : {}), ...(w.from ? { from_agent: s.ids[w.from] ?? w.from } : {}) };
}

/** A turn's ending, read off its rows as the node reads its own: failed, waiting on a held call, replied, handed to an actor, else done; running while its last step did not end it. */
function turnOutcome(rows: readonly LedgerStep[]): WireActivityTurn['outcome'] {
  const last = rows[rows.length - 1]!;
  if (rows.some((r) => r.marks.some((m) => m.kind === 'failed' || m.kind === 'park'))) return 'failed';
  if (!last.final) return 'running';
  if (rows.some((r) => r.marks.some((m) => m.kind === 'held'))) return 'waiting';
  if (rows.some((r) => r.sent.some((m) => m.to === null))) return 'replied';
  if (rows.some((r) => r.sent.some((m) => m.to !== null))) return 'handed';
  return 'done';
}

function turnsOf(s: Story, rows: readonly LedgerStep[]): WireActivityTurn[] {
  const epochs = [...new Set(rows.map((r) => r.epoch))];
  return epochs.map((e) => {
    const rs = rows.filter((r) => r.epoch === e);
    const w = woke(s, rs[0]!.woke);
    const last = rs[rs.length - 1]!;
    return {
      epoch: e, ...(w ? { woke: w } : {}), outcome: turnOutcome(rs), steps: rs.length, first_step: rs[0]!.step, last_step: last.step,
      started_at: rs[0]!.at, ...(last.final ? { ended_at: last.at } : {}), cost_micros: rs.reduce((n, r) => n + r.cost, 0),
    };
  });
}

/** The activities of a story, in the order they began (newest last), each act's cost the rows' it owns. */
export function build(s: Story, specs: readonly ActivitySpec[]): WireActivity[] {
  const counts = new Map<string, number>();
  // the keys: the node's rule (S22), made from what does not move when acts are inserted: the step an act sits at and its ordinal among that step's acts
  // (`812`, then `812.2`), a judgement's by its grade; unique in the session, so the count is the story's, not the activity's
  const placed = new Map<string, number>();
  const keyFor = (a: ActSpec) => {
    if (a.kind === 'judged' && a.x.grade) return `grade:${a.x.grade.id}`;
    const at = String(placeOf(a));
    const n = (placed.get(at) ?? 0) + 1;
    placed.set(at, n);
    return n === 1 ? at : `${at}.${n}`;
  };
  const out: { spec: ActivitySpec; a: WireActivity }[] = [];
  for (const spec of [...specs].sort((x, y) => x.from - y.from)) {
    const rows = s.rows.filter((r) => r.actor === spec.name && r.step >= spec.from && r.step <= spec.to);
    if (rows.length === 0) continue;
    const hand = spec.acts.map((a, i) => ({ a, i }));
    const models = rows.filter((r) => r.model).map((r, i) => ({ a: said(s, r), i: -1000 + i }));
    const acts = [...hand, ...models].sort((x, y) => placeOf(x.a) - placeOf(y.a) || (RANK[x.a.kind] ?? 2) - (RANK[y.a.kind] ?? 2) || x.i - y.i).map((x) => x.a);
    const lastRow = rows[rows.length - 1]!;
    const wire: WireAct[] = acts.map((a) => {
      const at = rowAt(s, placeOf(a)) ?? lastRow;
      return { key: keyFor(a), kind: a.kind, at: a.x.grade?.at ?? at.at, turn: at.epoch, session_step: placeOf(a), steps: a.steps, lead: a.lead, rest: a.rest, ...a.x };
    });
    // a step's cost goes to its model call, else to the first act that recorded it
    for (const r of rows) {
      if (r.cost <= 0) continue;
      const i = acts.findIndex((a) => a.kind === 'said' && first(a) === r.step);
      const j = i >= 0 ? i : acts.findIndex((a) => covers(a, r.step));
      const k = j >= 0 ? j : wire.length - 1;
      wire[k]!.cost_micros = (wire[k]!.cost_micros ?? 0) + r.cost;
    }
    const n = (counts.get(spec.name) ?? 0) + 1;
    counts.set(spec.name, n);
    const saidActs = wire.filter((a) => a.kind === 'said');
    const ended = !spec.open;
    const actor = s.ids[spec.name]!;
    out.push({
      spec,
      a: {
        id: `${actor}:${rows[0]!.epoch}`, actor, name: spec.name, n,
        causes: spec.causes,
        started_at: rows[0]!.at, ...(ended ? { ended_at: lastRow.at } : {}),
        turns: turnsOf(s, rows),
        steps: rows.length,
        cost_micros: wire.reduce((c, a) => c + (a.cost_micros ?? 0), 0),
        tokens_in: saidActs.reduce((c, a) => c + (a.tokens_in ?? 0), 0),
        tokens_out: saidActs.reduce((c, a) => c + (a.tokens_out ?? 0), 0),
        model_calls: saidActs.length,
        tool_calls: wire.filter((a) => a.kind !== 'said' && a.tool).length,
        ...(ended ? { duration_ms: Date.parse(lastRow.at) - Date.parse(rows[0]!.at) } : {}),
        outcome: spec.outcome,
        ...(spec.expecting ? { expecting: spec.expecting.map((e) => ({ actor: s.ids[e]!, name: e })) } : {}),
        acts: wire,
        quiet: spec.quiet ?? [],
        ...(spec.mechanical ? { mechanical: true } : {}),
        ...(spec.needs ? { needs: spec.needs } : {}),
        ...(spec.failure ? { failure: spec.failure } : {}),
      },
    });
  }
  // a timer's activity follows the one of its actor that holds the step that set it
  for (const { spec, a } of out) {
    if (!spec.follows) continue;
    const by = out.find((o) => o.spec.name === spec.name && o.spec.from <= spec.follows!.step && o.spec.to >= spec.follows!.step);
    if (by) a.follows = { activity: by.a.id, step: spec.follows.step };
  }
  return out.map((o) => o.a);
}

/* Linking the ledger to the account: each row's activity and the act that owns it. */

/** Every step an activity tells, by step: the activity and the key of the first act that claimed it (none for a quiet step). */
export function linksOf(activities: readonly WireActivity[]): Map<number, { id: string; key?: string }> {
  const out = new Map<number, { id: string; key?: string }>();
  const claim = (step: number, v: { id: string; key?: string }) => { if (!out.has(step)) out.set(step, v); };
  for (const a of activities) {
    a.acts.forEach((x) => {
      if (x.kind === 'judged') return;
      for (const r of x.steps) for (let n = r.from; n <= r.to; n++) claim(n, { id: a.id, key: x.key });
      if (x.served?.from_step && x.served.to_step) for (let n = x.served.from_step; n <= x.served.to_step; n++) claim(n, { id: a.id, key: x.key });
    });
    for (const qr of a.quiet) for (let n = qr.steps.from; n <= qr.steps.to; n++) claim(n, { id: a.id });
  }
  return out;
}

/** The ledger's rows linked to their acts (`rows[].activity`), and its turns (S11) with their activities. */
export function withActivity(view: SessionLedgerView, activities: readonly WireActivity[]): SessionLedgerView {
  const links = linksOf(activities);
  const rows = view.rows.map((r) => (links.has(r.step) ? { ...r, activity: links.get(r.step)! } : r));
  return { ...view, rows, turns: ledgerTurnsOf(rows, activities) };
}

/** The turns of the rows, in the order they began, each with its activity (the one holding its first step). */
export function ledgerTurnsOf(rows: readonly LedgerStep[], activities: readonly WireActivity[]): LedgerTurnSummary[] {
  const keys: string[] = [];
  const by = new Map<string, LedgerStep[]>();
  for (const r of rows) {
    const k = `${r.actor}:${r.epoch}`;
    if (!by.has(k)) { by.set(k, []); keys.push(k); }
    by.get(k)!.push(r);
  }
  return keys.map((k) => {
    const rs = by.get(k)!;
    const last = rs[rs.length - 1]!;
    const act = activities.find((a) => a.name === rs[0]!.actor && a.turns.some((x) => x.epoch === rs[0]!.epoch));
    return {
      actor: rs[0]!.actor, epoch: rs[0]!.epoch, ...(act ? { agent: act.actor, activity: act.id } : {}),
      ...(rs[0]!.woke ? { woke: rs[0]!.woke } : {}),
      outcome: turnOutcome(rs), steps: rs.length, firstStep: rs[0]!.step, lastStep: last.step, startedAt: rs[0]!.at,
      ...(last.final ? { endedAt: last.at } : {}), cost: rs.reduce((n, r) => n + r.cost, 0),
    };
  });
}

/* The coding session (mock/ledgerCoding.ts): extender, its workspace ext, a reviewer that fails, a push waiting on a person. */

export const MARA = { id: 'p1', subject: 'u-7c41', name: 'Mara', role: 'user', audience: 'employee' };

export function codingStory(session: string, rows: readonly LedgerStep[]): ActivityBody {
  const ids = Object.fromEntries(['extender', 'ext', 'reviewer'].map((n) => [n, idOf(`${session}/${n}`)]));
  const s: Story = { rows, ids, exchange: (step) => `art_coding_${step}`, cached: 0.6 };
  const who = (n: string): WireActPart => ({ k: 'actor', v: n, id: ids[n]! });
  const mara: WireActPart = { k: 'person', v: MARA.name, id: MARA.id };
  const row = (n: number) => rowAt(s, n)!;
  const ask = row(2).consumed[0]?.preview ?? '';
  const callOf = (n: number) => row(n).calls?.[0];
  const served = (from: number, to: number) => ({ actor: ids.ext!, name: 'ext', steps: to - from + 1, from_step: from, to_step: to });
  const servedBy = (n: number) => C('asked', 'Served by', [who('ext'), t(` in ${n} ${n === 1 ? 'step' : 'steps'}`)], { mechanical: true });
  const withdrew = (tl: string) => C('withdrew', 'Withdrew', [t(`${tl}'s timeout`)], { mechanical: true });
  /** An asked act of ext: the call at the model's step, the hold, the answer; ext's steps folded under it. */
  const asked = (model: number, answer: number, srv: [number, number], lead: WireActPart[], x: Partial<WireAct> = {}) => {
    const c = callOf(model)!;
    const ans = row(answer).results?.[0];
    return A('asked', [run(model, model + 1), answer], C('asked', 'Asked', [who('ext'), t(': '), ...lead]), [servedBy(srv[1] - srv[0] + 1), withdrew(c.tool)], {
      tool: c.tool, call_id: c.callId!, ...(c.argsPreview ? { args_preview: c.argsPreview } : {}), ...(ans?.preview ? { result_preview: ans.preview } : {}),
      ...(ans?.durationMs !== undefined ? { duration_ms: ans.durationMs } : {}), to: ids.ext!, answered_by: 'coding', answer: 'answered',
      served: served(srv[0], srv[1]), refs: { exchange: `art_coding_${model}`, call_id: c.callId! }, ...x,
    });
  };
  const PUSH_ARGS = '{"workspace":"ext","remote":"origin","branch":"arbor/slug-fix"}';
  const reviewerTask = row(30).sent.find((m) => m.spawn)?.preview ?? 'Review the diff of src/slug.ts.';
  const push = callOf(40);
  const need: WireActivityNeed = { kind: 'approval', call_id: push?.callId ?? 'toolu_40', tool: 'ws_push', prompt: 'Push arbor/slug-fix to origin?', prompt_by: 'app', to: { role: 'approver' }, since: row(41).at };
  const activities = build(s, [
    { name: 'extender', from: 1, to: 1, mechanical: true, outcome: 'done', causes: [{ kind: 'start', type: 'boot' }],
      acts: [A('heard', 1, C('heard', 'Started', [t('with the session')]), [], { cause: true, type: 'boot' })] },
    {
      name: 'extender', from: 2, to: 41, open: true, outcome: 'waiting_on_person', needs: need,
      causes: [{ kind: 'person', from: MARA.id, type: 'user_msg', preview: ask }],
      quiet: [quiet('settled', 3, 32, 34)],
      acts: [
        A('heard', 2, C('heard', 'Read', [t('a message from '), mara, t(': '), q(ask)]), [], { cause: true, from: MARA.id, type: 'user_msg', preview: ask }),
        A('started', [run(2, 3)], C('started', 'Opened', [t('the workspace '), who('ext'), t(' on '), code('app'), t(' at '), code('arbor/slug-fix')]),
          [C('started', 'Served by', [who('ext'), t(' in 2 steps')], { mechanical: true }), C('bound', 'Bound', [code(ids.ext!)], { mechanical: true })],
          { tool: 'spawn', call_id: callOf(2)?.callId ?? 'toolu_2', args_preview: '{"template":"workspace","name":"ext","task":"app"}', result_preview: '{"name":"ext","template":"workspace"}', duration_ms: 120,
            to: ids.ext!, type: 'workspace', workspace: { repo: 'app', branch: 'arbor/slug-fix', head: '3c1ae80' }, served: served(4, 5), refs: { exchange: 'art_coding_2', call_id: callOf(2)?.callId ?? 'toolu_2' } }),
        asked(6, 11, [8, 10], [tool('shell'), t(' '), code('npm test'), t(' → exit '), code('1')], {
          type: 'shell', output: ['FAIL src/slug.test.ts › title › keeps apostrophes out of the slug', '  Expected: "whats-new"  Received: "what-s-new"', '    at Object.<anonymous> (src/slug.test.ts:12:5)'], output_more: 2,
        }),
        asked(12, 16, [14, 15], [tool('read'), t(' '), code('src/slug.ts'), t(' → '), q(row(16).results?.[0]?.preview ?? '')], { type: 'read' }),
        asked(17, 22, [19, 21], [tool('edit'), t(' '), code('src/slug.ts'), t(' → '), q(row(22).results?.[0]?.preview ?? '')], { type: 'edit' }),
        asked(23, 28, [25, 27], [tool('shell'), t(' '), code('npm test'), t(' → exit '), code('0')], { type: 'shell', output: ['PASS src/slug.test.ts', 'Tests: 14 passed, 14 total'] }),
        A('started', [run(29, 30)], C('started', 'Started', [who('reviewer'), t(' ('), code('reviewer'), t(') with the task '), q(reviewerTask)]),
          [C('bound', 'Bound', [code(ids.reviewer!)], { mechanical: true })],
          { tool: 'spawn', call_id: callOf(29)?.callId ?? 'toolu_29', to: ids.reviewer!, type: 'reviewer', preview: reviewerTask, duration_ms: 110, activity: `${ids.reviewer}:1`,
            refs: { exchange: 'art_coding_29', call_id: callOf(29)?.callId ?? 'toolu_29' } }),
        A('heard', 35, C('heard', 'Heard', [who('reviewer'), t(' crashed: '), q('model returned no tool call')], { tone: 'bad' }), [], {
          from: ids.reviewer!, type: 'child_event', event: 'crashed', preview: 'crashed: model returned no tool call', spent_micros: row(31).cost,
        }),
        asked(35, 39, [37, 38], [tool('commit'), t(' '), code('Strip apostrophes before slugging'), t(' → '), q('committed 0206ad3 on arbor/slug-fix')], { type: 'commit', result_preview: 'committed 0206ad3 on arbor/slug-fix' }),
        A('asked_person', [run(40, 41)], C('asked_person', 'Waiting on', [t('an '), code('approver'), t(' to approve '), tool('ws_push'), t('('), code(PUSH_ARGS), t(')'), t(': '), q(need.prompt)], { tone: 'warn' }), [], {
          type: 'approval', tool: 'ws_push', call_id: need.call_id, args_preview: PUSH_ARGS, text: need.prompt, needs: need,
          refs: { exchange: 'art_coding_40', call_id: need.call_id },
        }),
        judged(s, session, 'extender', 23, 29, { eval: 'fix-verified-before-push', version: 2, score: 0.8, threshold: 0.7, source: { kind: 'monitor', monitor: 'live' } }),
      ],
    },
    {
      name: 'reviewer', from: 31, to: 31, outcome: 'failed', failure: { code: 'internal.model.no_tool_call', reason: 'model returned no tool call' },
      causes: [{ kind: 'actor', from: ids.extender!, type: 'review_request', preview: reviewerTask }],
      acts: [
        A('heard', 31, C('heard', 'Started by', [who('extender'), t(' with the task '), q(reviewerTask)]), [], { cause: true, from: ids.extender!, type: 'review_request', preview: reviewerTask }),
        A('crashed', 31, C('crashed', 'Failed', [t(': '), q('model returned no tool call')], { tone: 'bad' }), [C('sent', 'Told', [who('extender'), t(' it failed')], { mechanical: true })], {
          failure: { code: 'internal.model.no_tool_call', reason: 'model returned no tool call' },
        }),
      ],
    },
  ]);
  return {
    people: [MARA],
    actors: [
      { id: ids.extender!, name: 'extender', kind: 'agent', description: 'Fixes small problems in the repository app' },
      { id: ids.ext!, name: 'ext', kind: 'workspace', parent_id: ids.extender!, inline: true },
      { id: ids.reviewer!, name: 'reviewer', kind: 'agent', parent_id: ids.extender!, description: 'Reviews a diff' },
    ],
    activities,
  };
}

/* The support session (mock/ledger.ts): front with its children triage, lookup-order and draft-reply, and Ana. */

export const ANA = { id: 'p1', subject: 'c-20481', name: 'Ana', role: 'customer', audience: 'customer' };
export const TIM = { id: 'p2', subject: 'e-0311', name: 'Tim', role: 'staff', audience: 'employee' };

export function supportStory(session: string, view: SessionLedgerView): ActivityBody {
  const rows = view.rows;
  const names = view.actors.map((a) => a.name);
  const ids = Object.fromEntries(names.map((n) => [n, idOf(`${session}/${n}`)]));
  const s: Story = { rows, ids };
  const who = (n: string): WireActPart => ({ k: 'actor', v: n, id: ids[n] ?? n });
  const person = (p: { id: string; name: string }): WireActPart => ({ k: 'person', v: p.name, id: p.id });
  const row = (n: number) => rowAt(s, n)!;
  const msg = (n: number, i = 0) => row(n).consumed[i]?.preview ?? '';
  const sentOf = (n: number, kind?: string) => row(n).sent.find((m) => (kind ? m.kind === kind : true));
  const heardAna = (n: number, cause = true, i = 0) => A('heard', n, C('heard', 'Read', [t('a message from '), person(ANA), t(': '), q(msg(n, i))]), [], { ...(cause ? { cause: true } : {}), from: ANA.id, type: 'user_msg', preview: msg(n, i) });
  const replied = (n: number, rest: WireActClause[] = []) => {
    const text = row(n).sent.find((m) => m.to === null)?.preview ?? '';
    return A('replied', n, C('replied', 'Replied', [q(text)]), rest, { type: 'reply', text, preview: text });
  };
  const ran = (n: number) => {
    const c = row(n).call!;
    return A('called', n, C('called', 'Ran', [tool(c.tool), ...(c.argsPreview ? [t(' '), code(c.argsPreview)] : []), ...(c.resultPreview ? [t(' → '), q(c.resultPreview)] : [])]), [], {
      tool: c.tool, call_id: c.callId!, ...(c.argsPreview ? { args_preview: c.argsPreview } : {}), ...(c.resultPreview ? { result_preview: c.resultPreview } : {}),
      ...(c.durationMs !== undefined ? { duration_ms: c.durationMs } : {}), refs: { call_id: c.callId! },
    });
  };
  const started = (n: number, child: string) => {
    const m = sentOf(n, undefined)!;
    const spawn = row(n).sent.find((x) => x.spawn && x.to === child)!;
    return A('started', n, C('started', 'Started', [who(child), t(' with '), code(spawn.kind), ...(spawn.preview ? [t(': '), q(spawn.preview)] : [])]),
      [C('bound', 'Bound', [code(ids[child] ?? child)], { mechanical: true })], { to: ids[child]!, type: m.kind, ...(spawn.preview ? { preview: spawn.preview } : {}), activity: `${ids[child]}:1` });
  };
  const fromFront = (n: number) => {
    const c = row(n).consumed[0]!;
    return A('heard', n, C('heard', c.kind === 'child_report' ? 'Read' : 'Read', [who(c.from ?? 'front'), t(c.kind === 'child_report' ? '\'s report: ' : `'s ${c.kind}: `), q(c.preview ?? '')]), [], {
      from: ids[c.from ?? 'front']!, type: c.kind, ...(c.preview ? { preview: c.preview } : {}),
    });
  };
  const startedBy = (n: number) => {
    const c = row(n).consumed[0]!;
    return A('heard', n, C('heard', 'Started by', [who(c.from ?? 'front'), t(' with '), code(c.kind), ...(c.preview ? [t(': '), q(c.preview)] : [])]), [], { cause: true, from: ids[c.from ?? 'front']!, type: c.kind, ...(c.preview ? { preview: c.preview } : {}) });
  };
  const reported = (n: number) => {
    const m = row(n).sent.find((x) => x.kind === 'child_report')!;
    return A('replied', n, C('replied', 'Reported back to', [who('front'), t(': '), q(m.preview ?? '')]), [], { to: ids.front!, type: 'child_report', ...(m.preview ? { text: m.preview, preview: m.preview } : {}) });
  };
  /** Its own reply copied to a listener (V17): told in words, the copied text its preview. */
  const copied = (n: number) => {
    const text = row(n).sent.find((m) => m.to === null)?.preview ?? '';
    return A('sent', n, C('sent', 'Copied', [t('its '), code('reply'), t(' to '), who('archivist'), t(': '), q(text)]), [], {
      to: ids.archivist!, type: 'reply', preview: text, copy: { kind: 'outbox', type: 'reply', from: ids.front!, from_kind: 'actor' },
    });
  };
  const fromActor = (n: number): WireActivityCause => {
    const c = row(n).consumed[0]!;
    return { kind: 'actor', from: ids[c.from ?? 'front']!, type: c.kind, ...(c.preview ? { preview: c.preview } : {}) };
  };
  const label = (detail: string) => C('label', 'Labelled the session', [code(detail.replace(/^set /, ''))]);
  const lookup = row(20).call;
  const need: WireActivityNeed = {
    kind: 'approval', call_id: lookup?.callId ?? 'call_20', tool: 'lookup_order', prompt: 'lookup_order needs a person\'s approval before it runs', prompt_by: 'node', to: { anyone: true }, since: row(20).at,
  };
  /** A call held for an approval and settled (V15): granted, its result; denied, its refusal as the call's failure; the person and the wait as its rest. */
  const approval = (n: number, o: { answer: 'approved' | 'denied'; by: string; waited: number; words: string; error?: string }) => {
    const c = row(n).call!;
    const args = c.argsPreview ?? '';
    const call = [t('a person'), t(' to approve '), tool(c.tool), t('('), code(args), t(')')];
    const lead = o.answer === 'approved'
      ? C('asked_person', 'Asked', [...call, ...(c.resultPreview ? [t(' → '), q(c.resultPreview)] : [])])
      : C('asked_person', 'Asked', [...call, t(' → failed: '), q(o.error ?? '')], { tone: 'bad' });
    const rest = [C('asked_person', o.answer === 'approved' ? 'Approved' : 'Denied', [t(`by ${o.by}`), t(` after ${o.words}`)], o.answer === 'denied' ? { tone: 'warn' } : {})];
    return A('asked_person', n, lead, rest, {
      type: 'approval', tool: c.tool, call_id: c.callId!, args_preview: args,
      ...(o.answer === 'approved' && c.resultPreview ? { result_preview: c.resultPreview } : {}), ...(o.error ? { error: o.error } : {}),
      answer: o.answer, answered_by: o.by, waited_ms: o.waited, duration_ms: o.waited + (c.durationMs ?? 0), refs: { call_id: c.callId! },
    });
  };
  const specs: ActivitySpec[] = [
    { name: 'front', from: 1, to: 2, outcome: 'replied', causes: [{ kind: 'start', type: 'boot' }], acts: [
      A('heard', 1, C('heard', 'Started', [t('with the session')]), [], { cause: true, type: 'boot' }),
      replied(1), started(2, 'triage'),
    ] },
    { name: 'triage', from: 3, to: 5, outcome: 'done', causes: [fromActor(3)], acts: [startedBy(3), ran(5)] },
    { name: 'front', from: 4, to: 6, outcome: 'replied', causes: [{ kind: 'person', from: ANA.id, type: 'user_msg', preview: msg(4) }], acts: [
      heardAna(4), replied(4, [label('channel: web')]),
      A('sent', 6, C('sent', 'Sent', [code('handoff'), t(' to '), who('triage'), t(': '), q(sentOf(6, 'handoff')?.preview ?? '')]), [], { to: ids.triage!, type: 'handoff', preview: sentOf(6, 'handoff')?.preview ?? '' }),
    ] },
    { name: 'triage', from: 7, to: 15, outcome: 'replied', causes: [fromActor(7)], acts: [
      fromFront(7), ran(8), ran(10), A('called', 12, ran(12).lead, [label('topic: order-status')], ran(12).x),
      A('remembered', 13, C('remembered', 'Remembered', [code('customer_intent')])), reported(15),
      judged(s, session, 'triage', 7, 15, { eval: 'triage-handoff', version: 1, score: 0.6, threshold: 0.7 }),
    ] },
    { name: 'front', from: 9, to: 19, outcome: 'replied', causes: [{ kind: 'person', from: ANA.id, type: 'user_msg', preview: msg(9) }], acts: [
      heardAna(9), replied(9), ran(11), replied(14), fromFront(16), started(16, 'lookup-order'), replied(19),
    ] },
    { name: 'lookup-order', from: 17, to: 20, open: true, outcome: 'waiting_on_person', needs: need, causes: [fromActor(17)], acts: [
      startedBy(17), ran(18),
      A('asked_person', 20, C('asked_person', 'Waiting on', [t('a person'), t(' to approve '), tool('lookup_order'), t('('), code(lookup?.argsPreview ?? 'A-20481'), t(')')], { tone: 'warn' }), [], {
        type: 'approval', tool: 'lookup_order', call_id: need.call_id, ...(lookup?.argsPreview ? { args_preview: lookup.argsPreview } : {}), needs: need, refs: { call_id: need.call_id },
      }),
    ] },
    { name: 'front', from: 21, to: 31, outcome: 'replied', causes: [{ kind: 'person', from: ANA.id, type: 'user_msg', preview: msg(21) }], acts: [
      heardAna(21), replied(21), approval(22, { answer: 'approved', by: 'ops', waited: 192_000, words: '3m12s' }),
      A('refused', 23, C('refused', 'Refused', [t('a message from '), person(TIM), t(' at the door'), t(': '), q('staff answer from the console')], { tone: 'warn' }), [], {
        from: TIM.id, type: 'inbox', role: 'staff', reason: 'staff answer from the console',
      }),
      replied(24), ran(25), started(26, 'draft-reply'), replied(27),
      approval(28, { answer: 'denied', by: 'ops', waited: 65_000, words: '1m05s', error: 'denied by the operator: the trace is already requested' }),
      replied(29), ran(30),
      heardAna(31, false), replied(31),
      A('sent', 31, C('sent', 'Sent', [code('handoff'), t(' to '), who('triage'), t(': '), q(sentOf(31, 'handoff')?.preview ?? '')]), [], { to: ids.triage!, type: 'handoff', preview: sentOf(31, 'handoff')?.preview ?? '' }),
    ] },
    { name: 'draft-reply', from: 32, to: 32, outcome: 'failed', failure: { code: 'internal.model.no_tool_call', reason: 'model returned no tool call' }, causes: [fromActor(32)], acts: [
      startedBy(32),
      A('crashed', 32, C('crashed', 'Failed', [t(': '), q('model returned no tool call')], { tone: 'bad' }), [C('sent', 'Told', [who('front'), t(' it failed')], { mechanical: true })], {
        failure: { code: 'internal.model.no_tool_call', reason: 'model returned no tool call' },
      }),
    ] },
    { name: 'triage', from: 33, to: 33, outcome: 'replied', causes: [fromActor(33)], acts: [fromFront(33), A('remembered', 33, C('remembered', 'Remembered', [code('order_note')])), reported(33)] },
    { name: 'front', from: 34, to: 36, outcome: 'replied', causes: [{ kind: 'actor', from: ids['draft-reply']!, type: 'child_event', preview: 'failed: model returned no tool call' }], acts: [
      A('heard', 34, C('heard', 'Heard', [who('draft-reply'), t(' crashed: '), q('model returned no tool call')], { tone: 'bad' }), [], { cause: true, from: ids['draft-reply']!, type: 'child_event', event: 'crashed', preview: 'crashed: model returned no tool call' }),
      A('bound', 34, C('bound', 'Bound', [code('@root:archivist'), t(' as '), who('archivist')])),
      A('sent', 35, C('sent', 'Sent', [code('archive'), t(' to '), who('archivist'), t(' by '), code('@root:archivist')]), [C('noted', 'Saw', [who('archivist'), t(' close: '), q('nothing to archive yet')])], { to: ids.archivist!, type: 'archive' }),
      fromFront(36), replied(36),
      copied(36),
    ] },
  ];
  // the live turns the overview takes after the 36 steps: front's, each an activity of Ana's message
  const live = rows.filter((r) => r.step > 36 && r.actor === 'front');
  for (const e of [...new Set(live.map((r) => r.epoch))]) {
    const rs = live.filter((r) => r.epoch === e);
    const lastRow = rs[rs.length - 1]!;
    const acts: ActSpec[] = [];
    for (const r of rs) {
      if (r.consumed.some((c) => c.kind === 'user_msg')) acts.push(heardAna(r.step, acts.length === 0));
      if (r.call) acts.push(ran(r.step));
      if (r.sent.some((m) => m.to === null)) acts.push(replied(r.step));
    }
    specs.push({ name: 'front', from: rs[0]!.step, to: lastRow.step, open: !lastRow.final, outcome: lastRow.final ? 'replied' : 'running',
      causes: [{ kind: 'person', from: ANA.id, type: 'user_msg', preview: rs[0]!.consumed[0]?.preview ?? '' }], acts });
  }
  return {
    people: [ANA, TIM],
    actors: view.actors.map((a) => ({
      id: ids[a.name]!, name: a.name, kind: a.kind === 'actor' ? 'actor' : a.kind === 'relay' ? 'relay' : 'agent',
      ...(a.parent && ids[a.parent] ? { parent_id: ids[a.parent]! } : {}),
    })),
    activities: build(s, specs),
  };
}

/* The team session (mock/ledgerTeam.ts): front, three researchers and a join, a refusal, a park, a timer, a child still running. */

export const NOOR_P = { id: 'p1', subject: 'c-5521', name: NOOR, role: 'user', audience: 'customer' };
export const SOL_P = { id: 'p2', subject: 'e-0907', name: SOL, role: 'staff', audience: 'employee' };

export function teamStory(session: string, view: SessionLedgerView): ActivityBody {
  const rows = view.rows;
  const ids = Object.fromEntries(view.actors.map((a) => [a.name, idOf(`${session}/${a.name}`)]));
  const s: Story = { rows, ids };
  const who = (n: string): WireActPart => ({ k: 'actor', v: n, id: ids[n]! });
  const person = (p: { id: string; name: string }): WireActPart => ({ k: 'person', v: p.name, id: p.id });
  const row = (n: number) => rowAt(s, n)!;
  const task = (n: number) => row(n).consumed[0]?.preview ?? '';
  const startedBy = (n: number) => A('heard', n, C('heard', 'Started by', [who('front'), t(' with the task '), q(task(n))]), [], { cause: true, from: ids.front!, type: 'boot', preview: task(n) });
  const byFront = (n: number): WireActivityCause => ({ kind: 'actor', from: ids.front!, type: 'boot', preview: task(n) });
  const reported = (n: number) => {
    const m = row(n).sent.find((x) => x.kind === 'child_report')!;
    return A('replied', n, C('replied', 'Reported back to', [who('front'), t(': '), q(m.preview ?? '')]), [], { to: ids.front!, type: 'child_report', text: m.preview ?? '', preview: m.preview ?? '' });
  };
  const replied = (n: number, rest: WireActClause[] = [], x: Partial<WireAct> = {}) => {
    const text = row(n).sent.find((m) => m.to === null)?.preview ?? '';
    return A('replied', n, C('replied', 'Replied', [q(text)]), rest, { type: 'reply', text, preview: text, ...x });
  };
  const started = (n: number, child: string, callIndex: number, activityFrom: number) => {
    const c = row(n).calls![callIndex]!;
    const tsk = row(activityFrom).consumed[0]?.preview ?? '';
    return A('started', n, C('started', 'Started', [who(child), t(' ('), code('researcher'), t(') with the task '), q(tsk)]), [C('bound', 'Bound', [code(ids[child]!)], { mechanical: true })], {
      tool: 'spawn', call_id: c.callId!, args_preview: c.argsPreview ?? '', result_preview: c.resultPreview ?? '', duration_ms: c.durationMs ?? 0,
      to: ids[child]!, type: 'researcher', preview: tsk, activity: `${ids[child]}:1`, refs: { call_id: c.callId! },
    });
  };
  const report = (n: number) => {
    const c = row(n).consumed[0]!;
    return A('heard', n, C('heard', 'Read', [who(c.from!), t('\'s report: '), q(c.preview ?? '')]), [], { from: ids[c.from!]!, type: 'child_report', preview: c.preview ?? '' });
  };
  const stopped = (name: string, n: number): ActivitySpec => ({
    name, from: n, to: n, mechanical: true, outcome: 'done', causes: [{ kind: 'service', type: 'terminate', preview: 'it was idle for 5m00s' }],
    acts: [A('heard', n, C('heard', 'Was stopped', [t(': idle for '), code('5m00s')]), [C('closed', 'Closed', [])], { cause: true, type: 'terminate', end_reason: 'idle', limit: '5m00s' })],
  });
  const closedHeard = (n: number, i: number) => {
    const c = row(n).consumed[i]!;
    const spent = /\$[\d.]+/.exec(c.preview ?? '')?.[0] ?? '';
    return A('heard', n, C('heard', 'Heard', [who(c.from!), t(' closed, having spent '), code(spent)]), [], { cause: true, from: ids[c.from!]!, type: 'child_event', event: 'closed', preview: c.preview ?? '' });
  };
  const timerDue = row(22).sent.find((m) => m.kind === 'wake')?.deliverAt ?? row(22).at;
  const hhmmss = new Date(timerDue).toLocaleTimeString('en-GB', { hour12: false });
  const crash = { code: 'unavailable.model', reason: 'the model provider did not answer', retrying: true, attempt: 2 };
  const specs: ActivitySpec[] = [
    { name: 'front', from: 1, to: 1, mechanical: true, outcome: 'done', causes: [{ kind: 'start', type: 'boot' }], acts: [A('heard', 1, C('heard', 'Started', [t('with the session')]), [], { cause: true, type: 'boot' })] },
    { name: 'front', from: 2, to: 11, outcome: 'replied', causes: [{ kind: 'person', from: NOOR_P.id, type: 'user_msg', preview: ASK }], acts: [
      A('heard', 2, C('heard', 'Read', [t('a message from '), person(NOOR_P), t(': '), q(ASK)]), [], { cause: true, from: NOOR_P.id, type: 'user_msg', preview: ASK }),
      started(2, 'dates', 0, 4), started(2, 'translator', 1, 5), started(2, 'lengths', 2, 8),
      A('waited', [3, 11], C('waited', 'Waited for', [who('dates'), t(', '), who('translator'), t(', '), who('lengths'), t(' to report back')]), [C('waited', 'All reported', [t('after 8.2s')])], {
        tool: 'join', call_id: 'call_t2d', args_preview: 'dates, translator, lengths', waited_ms: 8232, children: ['dates', 'translator', 'lengths'], ended: 'reported', refs: { call_id: 'call_t2d' },
      }),
      report(9), report(10), report(11), replied(11, [], { text: ANSWER }),
      judged(s, session, 'front', 2, 11, { eval: 'answers-every-question', version: 3, score: 0.67, threshold: 0.8, source: { kind: 'monitor', monitor: 'live' } }),
    ] },
    { name: 'dates', from: 4, to: 4, outcome: 'replied', causes: [byFront(4)], acts: [startedBy(4), reported(4)] },
    { name: 'translator', from: 5, to: 7, outcome: 'replied', causes: [byFront(5)], acts: [
      startedBy(5),
      A('called', [5, 6], C('called', 'Set its status', [q('Looking it up')], { mechanical: true }), [C('called', 'Was told', [q('{"staged":true,"status":"Looking it up"}')], { mechanical: true })], {
        mechanical: true, tool: 'set_status', call_id: 'call_t5s', args_preview: 'Looking it up', result_preview: '{"staged":true}', duration_ms: 2, refs: { call_id: 'call_t5s' },
      }),
      A('called', [5, 6], C('called', 'Remembered', [code('first_translator')]), [C('called', 'Was told', [q('{"key":"first_translator","remembered":true,"scope":"session/actor","version":1}')], { mechanical: true })], {
        tool: 'remember', call_id: 'call_t5a', args_preview: 'Thomas Shelton, 1612', result_preview: '{"key":"first_translator","remembered":true}', duration_ms: 4, refs: { call_id: 'call_t5a' },
      }),
      A('called', [5, 6], C('called', 'Recalled', [code('first_translator'), t(': '), q('Thomas Shelton, 1612')]), [], {
        tool: 'recall', call_id: 'call_t5b', args_preview: '{"key":"first_translator"}', result_preview: 'Thomas Shelton, 1612', duration_ms: 3, refs: { call_id: 'call_t5b' },
      }),
      reported(7),
    ] },
    { name: 'lengths', from: 8, to: 8, outcome: 'replied', causes: [byFront(8)], acts: [startedBy(8), reported(8)] },
    stopped('dates', 12), stopped('translator', 13), stopped('lengths', 14),
    { name: 'front', from: 15, to: 15, mechanical: true, outcome: 'done', causes: [0, 1, 2].map((i) => ({ kind: 'actor' as const, from: ids[row(15).consumed[i]!.from!]!, type: 'child_event', preview: row(15).consumed[i]!.preview ?? '' })),
      acts: [closedHeard(15, 0), closedHeard(15, 1), closedHeard(15, 2)] },
    // a post refused at the door: the door's event told as a refusal (never the refused text), on the activity that counts it; bookkeeping
    { name: 'front', from: 16, to: 16, mechanical: true, outcome: 'done', causes: [{ kind: 'service', type: 'inbox_refused', preview: 'a message the door refused from one of its staff' }], acts: [
      A('refused', 16, C('refused', 'Refused', [t('a message from '), person(SOL_P), t(' at the door'), t(': '), q('checks are not skipped')], { tone: 'warn' }), [], {
        from: SOL_P.id, type: 'inbox', role: 'staff', reason: 'checks are not skipped',
      }),
      A('heard', 16, C('heard', 'Counted', [t('a message the door refused'), t(' from one of its staff')], { mechanical: true }), [], {
        mechanical: true, cause: true, type: 'inbox_refused', role: 'staff',
      }),
    ] },
    { name: 'front', from: 17, to: 22, outcome: 'replied', causes: [{ kind: 'person', from: NOOR_P.id, type: 'user_msg', preview: SECOND }], acts: [
      A('heard', 17, C('heard', 'Read', [t('a message from '), person(NOOR_P), t(': '), q(SECOND)]), [], { cause: true, from: NOOR_P.id, type: 'user_msg', preview: SECOND }),
      started(17, 'deep-check', 0, 19), replied(18),
      A('heard', 22, C('heard', 'Heard', [who('deep-check'), t(' parked: '), q('its retries ran out')], { tone: 'warn' }), [], { from: ids['deep-check']!, type: 'child_event', event: 'parked', preview: 'parked: its retries ran out' }),
      replied(22, [C('timer', 'Set a timer for', [code(hhmmss)])], { timers: [timerDue] }),
    ] },
    { name: 'deep-check', from: 19, to: 21, outcome: 'parked', failure: { code: 'unavailable.model', reason: 'the model provider did not answer after 3 attempts', attempt: 3 }, causes: [byFront(19)], acts: [
      startedBy(19),
      A('called', [19, 20], C('called', 'Ran', [tool('fetch_edition'), t(' '), code('War and Peace, Garnett 1904'), t(' → '), q('the edition service timed out after 30s')], { tone: 'bad' }), [], {
        tool: 'fetch_edition', call_id: 'call_t19', args_preview: 'War and Peace, Garnett 1904', error: 'the edition service timed out after 30s', duration_ms: 30_000, refs: { call_id: 'call_t19' },
      }),
      A('crashed', 20, C('crashed', 'Crashed', [t(': '), q('the model provider did not answer')], { tone: 'bad' }), [], { batch: [byFront(19)], failure: crash }),
      A('heard', 21, C('heard', 'Woke to retry its turn', [t(': attempt '), code('3'), t(' of '), code('3')]), [], { event: 'retry' }),
      A('parked', 21, C('parked', 'Parked', [t(': its retries ran out after '), code('3'), t(' attempts')], { tone: 'bad' })),
    ] },
    { name: 'front', from: 23, to: 24, open: true, outcome: 'replied', follows: { step: 22 }, expecting: ['recheck'], causes: [{ kind: 'timer', from: ids.front!, type: 'wake', preview: 'try the second check again' }], acts: [
      A('heard', 23, C('heard', 'Woke to its timer', [t(': '), q('try the second check again')]), [], { cause: true, from: ids.front!, type: 'wake', preview: 'try the second check again' }),
      started(23, 'recheck', 0, 25), replied(24),
    ] },
    { name: 'recheck', from: 25, to: 25, open: true, outcome: 'running', causes: [byFront(25)], acts: [
      startedBy(25),
      A('called', 25, C('called', 'Waiting on', [tool('fetch_edition'), t(' '), code('War and Peace, Garnett 1904')]), [], { tool: 'fetch_edition', call_id: 'call_t25', args_preview: 'War and Peace, Garnett 1904', refs: { call_id: 'call_t25' } }),
    ] },
  ];
  const activities = build(s, specs);
  return {
    people: [NOOR_P, SOL_P],
    actors: view.actors.map((a): WireActivityActor => ({ id: ids[a.name]!, name: a.name, kind: 'agent', ...(a.parent ? { parent_id: ids[a.parent]! } : {}), ...(a.name !== 'front' ? { description: 'Researches one question and reports back' } : {}) })),
    activities,
  };
}

/** The story of a mock session over its ledger: the coding session's for an id naming `coding`, the team's for one naming `team`, else the support session's. */
export function storyOf(id: string, view: SessionLedgerView): ActivityBody {
  if (id.includes('coding')) return codingStory(id, view.rows);
  if (id.includes('team')) return teamStory(id, view);
  return supportStory(id, view);
}
