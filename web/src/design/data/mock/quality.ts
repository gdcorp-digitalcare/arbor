// The mock source for an app's Quality views (data/qualityViews.ts): support on
// the local environment at the session fixture's moment, its history since the
// first publish (r1, 12 days and 5 hours before) with r2 on canary for 4 days
// and 6 hours and on latest for the last 3 days and 2 hours, as the
// Deployments mock's ingress logs say (mock/deployments.ts); partners stays on
// r1. So the live revisions are r2 (latest, canary) and r1 (partners).
//
// Six evals, one per matcher condition (an actor ran, a tool was called, a
// message arrived, a cap fired, the session closed, a label was set: the last
// compound with not), and four monitors. Every figure on the pages is summed
// from one list of grades, generated once from a fixed seed (so the fixture's
// moment always reads the same) and grown by the tick, so the hub, the matrix,
// an eval and a monitor never disagree. The drift: r2's shorter replies lifted
// the handoff and cost the resolution (under its 0.80 on r2: the failing row);
// the handoff's rubric moved to v3 five days ago and reads 0.05 stricter (the
// version tick); refund dispute is run only by partners watch, which was turned
// off two days ago, so it has a few unreadable grades on r1 and is not run; the
// budget wrap-up is run by no monitor at all.
//
// The offline half (experiments, benchmarks, probes, and a session's Quality)
// is built once from the same history: three experiments (shorter replies with
// a run to read, lookup first confirmed and ready, refund wording awaiting a
// run on its new candidate), four benchmarks scored on r1 and r2 (handoff under
// its acceptable band on r2; refunds never run on r1), three probes (the newest
// of support-main at step 20, kept as a case into order status). The hub's
// counts and events about them are read from it. The experiment that promoted
// triage's v5 prompt is the Revisions mock's (faster transfers, concluded); the
// open ones here are others.
import { SESSION } from '../../story/pages/session-fixture';
import { appOverviewView } from './app';
import { sessionOverview, sessionOverviewView } from './session';
import { ledgerViewOf } from './ledger';
import { ViewError } from '../errors';
import type { SessionHeadFacts } from '../views';
import type {
  Band, Bands, BenchmarkCol, BenchmarkView, BenchmarksView, Candidate, CaseLine, CellView, DueItem, EvalDefinition, EvalGradesView, EvalRow, EvalTier, EvalView,
  EvalsMatrixView, ExperimentRow, ExperimentStage, ExperimentView, ExperimentsView, Grade, LiveRevision, MeanN, Monitor, MonitorCounts,
  MonitorDay, MonitorRow, MonitorView, MonitorsView, OverlayChange, ProbeRow, ProbesView, QualityCase, QualityEvent, QualityHead, QualityHubView, QualityOwner,
  QualityWindow, ReplayGrade, RunCell, RunSummary, RunView, ScoreCell, Scorecard, SessionQualityView, Trend, UngradedMatch,
} from '../qualityViews';

const MINUTE = 60_000;
const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;
const iso = (t: number) => new Date(t).toISOString();

/** The fixture's moment, the first publish, and r2's two arrivals. */
const NOW0 = SESSION.now.getTime();
const FIRST = NOW0 - (12 * DAY + 5 * HOUR);
const R2_CANARY = NOW0 - (4 * DAY + 6 * HOUR);
const R2_LATEST = NOW0 - (3 * DAY + 2 * HOUR);

type Rev = 'r1' | 'r2';
const RELEASE: Record<Rev, string> = { r1: '0.1.0-dev.0', r2: SESSION.code };
/** The live revisions, newest first, with the ingresses that target each now. */
const LIVE: LiveRevision[] = [
  { revision: 'r2', release: RELEASE.r2, ingresses: ['latest', 'canary'] },
  { revision: 'r1', release: RELEASE.r1, ingresses: ['partners'] },
];
/** Each revision's lane: one identity colour per revision wherever it is drawn. */
export const REVISION_LANE: Record<string, number> = { r2: 2, r1: 4 };

/** The revision a session through `ingress` opened at `t` pinned. */
export function revisionAt(ingress: string, t: number): Rev {
  if (ingress === 'partners') return 'r1';
  if (ingress === 'canary') return t >= R2_CANARY ? 'r2' : 'r1';
  return t >= R2_LATEST ? 'r2' : 'r1';
}

/** A small seeded generator (mulberry32: the base history is the same on every read, without a bare LCG's runs). */
export function seeded(seed: number): () => number {
  let s = seed >>> 0;
  return () => {
    s = (s + 0x6d2b79f5) >>> 0;
    let t = s;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

/* The evals. */

interface EvalSpec {
  name: string;
  note: string;
  versions: { version: string; ago: number; by: string; change: string }[];
  def: EvalDefinition;
  /** Its mean by revision now, the drift per day (positive: better toward now), the noise's half-width. */
  base: Record<Rev, number>;
  drift: number;
  noise: number;
  /** Grades by the version before the newest read this much higher (the ruler moved). */
  versionStep?: number;
  /** A check's failure, its chance and its words. */
  checkFail?: { p: number; words: string };
  measures: { name: string; base: number; noise: number }[];
  /** A judge call's cost range (micro-dollars); none for checks only. */
  cost?: [number, number];
  /** The slice's width in steps. */
  width: [number, number];
}

const EVALS: EvalSpec[] = [
  {
    name: 'triage-handoff',
    note: 'Triage hands front a draft the customer can act on. We added it when replies started naming no order at all.',
    versions: [
      { version: 'v3', ago: 5 * DAY + 3 * HOUR, by: 'richard', change: "the rubric asks for the order's status, not only its number" },
      { version: 'v2', ago: 9 * DAY, by: 'richard', change: 'the window widened from the turn to the subtree' },
      { version: 'v1', ago: 12 * DAY + 4 * HOUR, by: 'local', change: 'first version' },
    ],
    def: {
      matcher: { when: { kind: 'actor_ran', actor: 'triage' }, window: { kind: 'subtree' }, context: { kind: 'before' }, once: false },
      checks: [{ kind: 'outbox', says: 'names an order' }],
      judge: { agent: 'arbor-evals:rubric', rubric: 'handoff quality', model: 'qwen3-30b', scores: ['quality', 'sentiment'], grade: 'quality' },
      rule: { kind: 'checks_gate_judge_scores' }, threshold: 0.8, readableN: 10,
    },
    base: { r1: 0.84, r2: 0.9 }, drift: 0.002, noise: 0.12, versionStep: 0.05,
    checkFail: { p: 0.03, words: 'the reply names an order' },
    measures: [{ name: 'sentiment', base: 0.71, noise: 0.18 }],
    cost: [6000, 11_000], width: [4, 10],
  },
  {
    name: 'order-lookup',
    note: 'Every lookup_order call carries an order number, and the answer is used. Checks only: free on every call.',
    versions: [{ version: 'v1', ago: 12 * DAY + 4 * HOUR, by: 'local', change: 'first version' }],
    def: {
      matcher: { when: { kind: 'tool_called', tool: 'lookup_order' }, window: { kind: 'natural' }, context: { kind: 'before' }, once: false },
      checks: [
        { kind: 'tool_args', tool: 'lookup_order', arg: 'order', is: 'an order number (A-#####)' },
        { kind: 'state', key: 'order', is: 'set from the answer' },
      ],
      rule: { kind: 'checks_gate_judge_scores' }, threshold: 0.9, readableN: 10,
    },
    base: { r1: 0.93, r2: 0.95 }, drift: 0, noise: 0,
    measures: [], width: [1, 2],
  },
  {
    name: 'first-reply',
    note: "The first reply to a customer is warm and says what happens next. Once per session: it is the first impression we grade, not every reply.",
    versions: [{ version: 'v1', ago: 11 * DAY, by: 'richard', change: 'first version' }],
    def: {
      matcher: { when: { kind: 'message_arrived', message: 'message', root: 'front' }, window: { kind: 'natural' }, context: { kind: 'last_turns', n: 3 }, once: true },
      checks: [],
      judge: { agent: 'arbor-evals:rubric', rubric: 'tone', model: 'qwen3-30b', scores: ['tone'], grade: 'tone' },
      rule: { kind: 'checks_gate_judge_scores' }, threshold: 0.75, readableN: 10,
    },
    base: { r1: 0.81, r2: 0.83 }, drift: 0, noise: 0.14,
    measures: [], cost: [3000, 5000], width: [1, 3],
  },
  {
    name: 'budget-wrap',
    note: 'When a cap fires, the agent tells the customer what happens next instead of going quiet. No monitor runs it yet.',
    versions: [{ version: 'v1', ago: 2 * DAY + 5 * HOUR, by: 'richard', change: 'first version' }],
    def: {
      matcher: { when: { kind: 'cap_fired', cap: 'app.budget' }, window: { kind: 'steps', n: 4 }, context: { kind: 'actor_only' }, once: true },
      checks: [{ kind: 'outbox', says: 'tells the customer what happens next' }, { kind: 'cost', underMicros: 20_000 }],
      rule: { kind: 'checks_gate_judge_scores' }, threshold: 0.9, readableN: 10,
    },
    base: { r1: 0.9, r2: 0.9 }, drift: 0, noise: 0,
    measures: [], width: [4, 4],
  },
  {
    name: 'resolution',
    note: "Did the conversation end with the customer's problem solved, or handed to a person? The one number we watch most.",
    versions: [{ version: 'v1', ago: 12 * DAY + 4 * HOUR, by: 'local', change: 'first version' }],
    def: {
      matcher: { when: { kind: 'session_closed' }, window: { kind: 'natural' }, context: { kind: 'before' }, once: true },
      checks: [{ kind: 'state', key: 'resolved', is: 'true, or handed to a person' }],
      judge: { agent: 'arbor-evals:rubric', rubric: 'resolution', model: 'qwen3-30b', scores: ['accomplished', 'sentiment'], grade: 'accomplished' },
      rule: { kind: 'checks_gate_judge_scores' }, threshold: 0.8, readableN: 10,
    },
    base: { r1: 0.85, r2: 0.75 }, drift: -0.003, noise: 0.14,
    checkFail: { p: 0.04, words: 'the session ended resolved or handed to a person' },
    measures: [{ name: 'sentiment', base: 0.68, noise: 0.2 }],
    cost: [9000, 16_000], width: [20, 70],
  },
  {
    name: 'refund-dispute',
    note: 'When a conversation turns into a refund dispute and no refund was issued, it reaches a person. The label is set by triage.',
    versions: [{ version: 'v1', ago: 8 * DAY, by: 'richard', change: 'first version' }],
    def: {
      matcher: {
        when: { kind: 'and', of: [{ kind: 'label_set', key: 'topic', value: 'refund-dispute' }, { kind: 'not', of: { kind: 'tool_called', tool: 'issue_refund' } }] },
        window: { kind: 'to_close' }, context: { kind: 'before' }, once: true,
      },
      checks: [],
      judge: { agent: 'arbor-evals:rubric', rubric: 'escalation', model: 'qwen3-30b', scores: ['escalated', 'sentiment'], grade: 'escalated' },
      rule: { kind: 'checks_gate_judge_scores' }, threshold: 0.7, readableN: 10,
    },
    base: { r1: 0.64, r2: 0.7 }, drift: 0, noise: 0.2,
    measures: [{ name: 'sentiment', base: 0.45, noise: 0.2 }],
    cost: [8000, 14_000], width: [10, 30],
  },
];

/* The monitors. */

interface MonitorSpec extends Omit<Monitor, 'toggled'> {
  /** Graded per day per eval at full flow. */
  perDay: Record<string, number>;
  /** The share of its sessions through each ingress. */
  through: [string, number][];
  /** Turned off this long before the fixture's moment (none: on since the first publish). */
  offAgo?: number;
  /** Matches the ceiling cut on a day: every fourth day from the first, and today. */
  clips?: number;
}

const MONITORS: MonitorSpec[] = [
  {
    name: 'live-sample', on: true,
    filter: { ingresses: ['latest'] }, sample: { rate: 0.1, ceilingPerHour: 3 },
    evals: ['triage-handoff', 'first-reply'], trigger: { kind: 'after', ms: 24 * HOUR },
    perDay: { 'triage-handoff': 11, 'first-reply': 10 }, through: [['latest', 1]], clips: 6,
  },
  {
    name: 'every-lookup', on: true,
    filter: { ingresses: [] }, sample: { rate: 1, ceilingPerHour: 60 },
    evals: ['order-lookup'], trigger: { kind: 'on_match' },
    perDay: { 'order-lookup': 36 }, through: [['latest', 0.8], ['canary', 0.12], ['partners', 0.08]],
  },
  {
    name: 'closing', on: true,
    filter: { ingresses: ['latest', 'canary'] }, sample: { rate: 0.25, ceilingPerHour: 4 },
    evals: ['resolution'], trigger: { kind: 'quiet', ms: 2 * HOUR },
    perDay: { resolution: 14 }, through: [['latest', 0.85], ['canary', 0.15]],
  },
  {
    name: 'partners-watch', on: false,
    filter: { ingresses: ['partners'], labels: [{ key: 'topic', value: 'refund-dispute' }] }, sample: { rate: 1, ceilingPerHour: 5 },
    evals: ['refund-dispute', 'resolution'], trigger: { kind: 'at_close' },
    perDay: { 'refund-dispute': 0.5, resolution: 1.5 }, through: [['partners', 1]], offAgo: 2 * DAY + 3 * HOUR,
  },
];

const MOCK_ONLY = {
  /** The week before's spend on the offline components (micro-dollars): this week's is summed from the runs and probes below. */
  priorSpend: { experiment_runs: 2_210_000, confirmations: 0, benchmark_runs: 1_380_000, probes: 450_000 } as Record<string, number>,
  /** Labels for the sessions a grade lands in beyond the app mock's live ones. */
  labels: ['where-is-my-order', 'refund-request', 'wrong-size', 'late-parcel', 'cancel-order', 'promo-code', 'address-typo', 'double-charge', 'missing-item', 'exchange', 'tracking-stuck', 'gift-wrap'],
};

/* The base history: every grade from the first publish to the fixture's moment. */

type Pool = { id: string; label: string }[];

/** The sessions a grade can land in: the app mock's live ones, then closed ones of the mock's own. */
function sessionPool(): Pool {
  const rnd = seeded(77);
  const hex = (n: number) => Array.from({ length: n }, () => Math.floor(rnd() * 16).toString(16)).join('');
  const closed = Array.from({ length: 36 }, (_, i) => ({
    id: `${hex(8)}-${hex(4)}-4${hex(3)}-8${hex(3)}-${hex(12)}`,
    label: `${MOCK_ONLY.labels[i % MOCK_ONLY.labels.length]}-${100 + i}`,
  }));
  // support-main is the session fixture's, 85 seconds old at the fixture's moment: its grades are its own (SUPPORT_MAIN below), never drawn at random
  return [...appOverviewView('support').sessions.rows.filter((r) => r.id !== SESSION.id).map((r) => ({ id: r.id, label: r.label! })), ...closed];
}

/**
 * The session fixture's quality (support-main, opened 85 s before the
 * fixture's moment on r2 through latest): what its own ledger (mock/ledger.ts)
 * makes the monitors do. lookup_order called at step 20 is graded at once by
 * every-lookup; triage's turns match triage-handoff and front's first message
 * matches first-reply, but live-sample samples 1 in 10 and grades 24 h later,
 * so two were sampled out and one is due; it has not closed, so resolution has
 * not fired.
 */
const SUPPORT_MAIN = {
  ungraded: [
    { eval: 'first-reply', slice: { from: 4, to: 4 }, monitor: 'live-sample', reason: 'due' as const, matchedAgo: 75_000 },
    { eval: 'triage-handoff', slice: { from: 3, to: 15 }, monitor: 'live-sample', reason: 'sampled_out' as const, matchedAgo: 60_000 },
    { eval: 'triage-handoff', slice: { from: 33, to: 33 }, monitor: 'live-sample', reason: 'sampled_out' as const, matchedAgo: 8_000 },
  ],
};

/** support-main's own grade: lookup_order at step 20, graded on the match. */
function supportMainGrades(): Grade[] {
  return [{
    id: 'g_sm020', eval: 'order-lookup', version: 'v1', at: iso(NOW0 - 24_000), session: { id: SESSION.id, label: SESSION.label }, revision: 'r2',
    slice: { from: 20, to: 22 }, scalar: 1, measures: [], checks: { passed: 2, failed: [] }, cost: 0, monitor: 'every-lookup',
  }];
}

const POOL = sessionPool();
const specOf = (name: string) => EVALS.find((e) => e.name === name);
const round2 = (v: number) => Math.round(v * 100) / 100;
const clamp01 = (v: number) => Math.min(1, Math.max(0, v));

/** The eval's version at `t`: the newest that was made by then. */
function versionAt(e: EvalSpec, t: number, now0: number = NOW0): string {
  return (e.versions.find((v) => now0 - v.ago <= t) ?? e.versions[e.versions.length - 1]!).version;
}

function pickWeighted<T>(items: [T, number][], rnd: () => number): T {
  const total = items.reduce((a, [, w]) => a + w, 0);
  let r = rnd() * total;
  for (const [v, w] of items) { r -= w; if (r <= 0) return v; }
  return items[items.length - 1]![0];
}

/** One grade of `e` for `m` at `t`, from the generator. */
function gradeOf(e: EvalSpec, m: MonitorSpec, t: number, seq: number, rnd: () => number): Grade {
  const ingress = pickWeighted(m.through, rnd);
  const revision = revisionAt(ingress, t);
  const daysAgo = (NOW0 - t) / DAY;
  const version = versionAt(e, t);
  const step = e.versionStep && version !== e.versions[0]!.version ? e.versionStep : 0;
  const failed = e.checkFail && rnd() < e.checkFail.p ? [e.checkFail.words] : [];
  let scalar: number;
  if (!e.def.judge) {
    // checks only: a verdict, 1 or 0
    scalar = failed.length === 0 && rnd() < e.base[revision] ? 1 : 0;
    if (scalar === 0 && failed.length === 0) failed.push(checkWords(e));
  } else {
    scalar = failed.length > 0 ? 0 : round2(clamp01(e.base[revision] - e.drift * daysAgo + step + (rnd() - 0.5) * 2 * e.noise));
  }
  const session = POOL[Math.floor(rnd() * POOL.length)]!;
  const from = 3 + Math.floor(rnd() * 40);
  const to = from + e.width[0] + Math.floor(rnd() * (e.width[1] - e.width[0] + 1));
  const whole = e.def.matcher.when.kind === 'session_closed';
  return {
    id: `g_${seq.toString(36).padStart(5, '0')}`,
    eval: e.name, version, at: iso(t), session: { ...session }, revision,
    slice: whole ? { from: 1, to } : { from, to },
    scalar,
    measures: e.def.judge ? e.measures.map((x) => ({ name: x.name, value: round2(clamp01(x.base + (rnd() - 0.5) * 2 * x.noise)) })) : [],
    checks: { passed: e.def.checks.length - failed.length, failed },
    cost: e.cost ? e.cost[0] + Math.floor(rnd() * (e.cost[1] - e.cost[0])) : 0,
    monitor: m.name,
    ...(e.def.matcher.window.kind === 'to_close' && m.trigger.kind !== 'at_close' ? { partial: true } : {}),
  };
}

/** The checks-only eval's first check in words, for a grade that failed it. */
function checkWords(e: EvalSpec): string {
  const c = e.def.checks[0];
  if (!c) return 'a check';
  if (c.kind === 'tool_args') return `${c.tool} called with ${c.arg} as ${c.is}`;
  if (c.kind === 'state') return `${c.key} ${c.is}`;
  if (c.kind === 'outbox') return `the reply ${c.says}`;
  return 'cost under its line';
}

/** The operator's midnight on the day `t` falls in. */
const midnightOf = (t: number) => { const d = new Date(t); d.setHours(0, 0, 0, 0); return d.getTime(); };
/** The operator's midnight `back` days before the day `t` falls in (negative: after), counted in days, not 24-hour spans: a day across a clock change is 23 or 25 hours. */
export const dayStart = (t: number, back: number = 0) => midnightOf(midnightOf(t) - back * DAY + 2 * HOUR);
/** The next day's midnight. */
const nextDay = (day: number) => dayStart(day, -1);
/** Which of `edges` (day starts, oldest first) an instant falls in. */
const bucketOf = (edges: readonly number[], at: number) => { let i = 0; while (i + 1 < edges.length && edges[i + 1]! <= at) i++; return i; };

/** Every grade from the first publish to the fixture's moment, newest first. Pure: the same every call. */
export function baseGrades(): Grade[] {
  const rnd = seeded(2026);
  const out: Grade[] = [];
  let seq = 0;
  for (const m of MONITORS) {
    const until = m.offAgo !== undefined ? NOW0 - m.offAgo : NOW0;
    for (let day = midnightOf(FIRST); day < until; day = nextDay(day)) {
      const lo = Math.max(day, FIRST);
      const hi = Math.min(nextDay(day), until);
      const share = (hi - lo) / DAY;
      for (const ev of m.evals) {
        const e = specOf(ev)!;
        const n = Math.floor(m.perDay[ev]! * share * (0.75 + rnd() * 0.5) + rnd());
        for (let i = 0; i < n; i++) out.push(gradeOf(e, m, lo + rnd() * (hi - lo), seq++, rnd));
      }
    }
  }
  out.push(...supportMainGrades());
  return out.sort((a, b) => b.at.localeCompare(a.at));
}

/* Reading the grades. */

/** The mean and count of some grades; null when there are none. */
export function meanOf(gs: readonly Grade[]): MeanN | null {
  if (gs.length === 0) return null;
  return { mean: gs.reduce((a, g) => a + g.scalar!, 0) / gs.length, n: gs.length };
}

const WINDOW_MS: Record<QualityWindow, number> = { '24h': DAY, '7d': 7 * DAY, '30d': 30 * DAY };

const within = (gs: readonly Grade[], from: number, to: number) => gs.filter((g) => { const t = Date.parse(g.at); return t > from && t <= to; });

function headOf(name: string): QualityHead {
  const h = appOverviewView(name).head;
  return { name: h.name, environment: h.environment, state: h.state, live: { ingress: h.live!.ingress, revision: h.live!.revision } };
}

/** Whether a monitor is on at the moment. */
const isOn = (m: MonitorSpec) => m.offAgo === undefined;

function monitorOf(m: MonitorSpec): Monitor {
  return {
    name: m.name, on: isOn(m),
    toggled: m.offAgo !== undefined ? { at: iso(NOW0 - m.offAgo), by: 'richard' } : { at: iso(FIRST + 20 * MINUTE), by: 'local' },
    filter: { ...m.filter, ingresses: [...m.filter.ingresses], ...(m.filter.labels ? { labels: m.filter.labels.map((l) => ({ ...l })) } : {}) },
    sample: { ...m.sample }, evals: [...m.evals], trigger: { ...m.trigger },
  };
}

/** The tier of an eval over its cells: failing on any readable cell under the threshold; not run when no monitor that is on runs it. */
export function tierOf(cells: readonly (MeanN | null)[], threshold: number, readableN: number, monitorsOn: number): EvalTier {
  if (cells.some((c) => c !== null && c.n >= readableN && c.mean < threshold)) return 'failing';
  if (monitorsOn === 0) return 'not_run';
  return 'passing';
}

const monitorsOnFor = (ev: string) => MONITORS.filter((m) => isOn(m) && m.evals.includes(ev)).length;

/** The matrix's rows for a window, in the card's order (tier, then name). */
function rowsOf(grades: readonly Grade[], asOf: number, window: QualityWindow): EvalRow[] {
  const recent = within(grades, asOf - WINDOW_MS[window], asOf);
  const week = within(grades, asOf - 7 * DAY, asOf);
  const rows = EVALS.map((e): EvalRow => {
    const mine = recent.filter((g) => g.eval === e.name);
    const cells = LIVE.map((r) => ({ revision: r.revision, cell: meanOf(mine.filter((g) => g.revision === r.revision)) }));
    const wk = week.filter((g) => g.eval === e.name);
    const spendWeek = wk.reduce((a, g) => a + g.cost, 0);
    const on = monitorsOnFor(e.name);
    const exp = openExperiments().find((x) => x.decidesBy.includes(e.name));
    return {
      name: e.name, version: e.versions[0]!.version, when: e.def.matcher.when, once: e.def.matcher.once,
      threshold: e.def.threshold, readableN: e.def.readableN, judged: e.def.judge !== undefined,
      tier: tierOf(cells.map((c) => c.cell), e.def.threshold, e.def.readableN, on),
      cells, costPerGrade: wk.length > 0 ? Math.round(spendWeek / wk.length) : e.cost ? Math.round((e.cost[0] + e.cost[1]) / 2) : 0,
      spendWeek, monitors: on,
      ...(exp ? { experiment: { id: exp.id, question: exp.question } } : {}),
    };
  });
  const rank = (t: EvalTier) => ['failing', 'not_run', 'passing'].indexOf(t);
  return rows.sort((a, b) => rank(a.tier) - rank(b.tier) || a.name.localeCompare(b.name));
}

/** A monitor's counts over (from, to]: its grades, the ceiling's cuts, the matches its sample implies, what waits. */
function countsOf(m: MonitorSpec, grades: readonly Grade[], from: number, to: number, asOf: number): MonitorCounts {
  const mine = within(grades, from, to).filter((g) => g.monitor === m.name);
  let clipped = 0;
  for (let day = midnightOf(from + 1); day < to; day = nextDay(day)) if (clipsOn(m, day, asOf)) clipped += m.clips!;
  const due = to >= asOf ? dueOf(m, asOf).length : 0;
  return { matched: Math.round((mine.length + clipped) / m.sample.rate) + due, graded: mine.length, clipped, due, spend: mine.reduce((a, g) => a + g.cost, 0) };
}

/** Whether the ceiling cut a monitor on the day starting at `day`: every fourth day from the first publish's, and today. */
function clipsOn(m: MonitorSpec, day: number, asOf: number): boolean {
  if (!m.clips || day < midnightOf(FIRST)) return false;
  if (m.offAgo !== undefined && day > NOW0 - m.offAgo) return false;
  if (day === midnightOf(asOf)) return true;
  return Math.round((day - midnightOf(FIRST)) / DAY) % 4 === 1;
}

/** What waits on a monitor's trigger at `asOf`: matches whose clock has not run out yet (the after and quiet monitors'). */
function dueOf(m: MonitorSpec, asOf: number): DueItem[] {
  if (!isOn(m)) return [];
  const t = m.trigger;
  if (t.kind === 'after') {
    // matches in the last day, each due a day after it
    return [55 * MINUTE, 3 * HOUR, 7 * HOUR, 11 * HOUR, 16 * HOUR, 22 * HOUR].map((ago, i): DueItem => {
      const matched = NOW0 - ago;
      return { session: { ...POOL[(i * 5 + 2) % POOL.length]! }, eval: m.evals[i % m.evals.length]!, dueAt: iso(matched + t.ms), reason: { kind: 'after', since: iso(matched) } };
    }).filter((d) => Date.parse(d.dueAt!) > asOf);
  }
  if (t.kind === 'quiet') {
    return [40 * MINUTE, 75 * MINUTE, 100 * MINUTE].map((ago, i): DueItem => {
      const since = NOW0 - ago;
      return { session: { ...POOL[i + 1]! }, eval: m.evals[0]!, dueAt: iso(since + t.ms), reason: { kind: 'quiet', since: iso(since) } };
    }).filter((d) => Date.parse(d.dueAt!) > asOf);
  }
  return [];
}

function monitorRowOf(m: MonitorSpec, grades: readonly Grade[], asOf: number): MonitorRow {
  const weekFrom = asOf - 7 * DAY;
  let clippedDays = 0;
  for (let day = midnightOf(weekFrom + 1); day <= asOf; day = nextDay(day)) if (clipsOn(m, day, asOf)) clippedDays++;
  const mine = grades.filter((g) => g.monitor === m.name);
  return {
    ...monitorOf(m),
    week: countsOf(m, grades, weekFrom, asOf, asOf),
    clippedDays,
    spendToday: within(mine, midnightOf(asOf), asOf).reduce((a, g) => a + g.cost, 0),
    ...(mine[0] ? { lastGraded: mine[0].at } : {}),
  };
}

/** A daily trend over the last 14 days (from the operator's midnight 13 days before), per live revision, of a value read off each grade. */
function trendOf(gs: readonly Grade[], asOf: number, value: (g: Grade) => number | undefined): Trend & { edges: number[] } {
  const buckets = 14;
  const edges = Array.from({ length: buckets + 1 }, (_, i) => dayStart(asOf, buckets - 1 - i));
  const start = edges[0]!;
  const series = LIVE.map((r) => ({
    revision: r.revision,
    lane: REVISION_LANE[r.revision]!,
    points: Array.from({ length: buckets }, (_, i) => {
      const vs = within(gs, edges[i]! - 1, edges[i + 1]! - 1).filter((g) => g.revision === r.revision).map(value).filter((v): v is number => v !== undefined);
      return vs.length === 0 ? null : { mean: vs.reduce((a, v) => a + v, 0) / vs.length, n: vs.length };
    }),
  }));
  return { start: iso(start), bucketMs: DAY, buckets, series, edges };
}

/** A trend as the view carries it: its day starts are the mock's own. */
const withoutEdges = ({ edges: _edges, ...t }: Trend & { edges: number[] }): Trend => t;

/*
 * The offline half: experiments, benchmarks and probes. Each case is kept from
 * a real grade in the history above (its session, its slice, its revision), so
 * a case's "found by" names a grade the eval's page lists; each run replays its
 * owner's cases under its arms and grades every replay with every eval that
 * fires, from a generator seeded by the run's id. A candidate moves an eval's
 * grade by its effect; a case moves every arm alike (its difficulty), so a
 * run's deltas are paired, as replays of one case are.
 */

interface CandidateSpec {
  id: string;
  ago: number;
  by: string;
  note: string;
  changes: OverlayChange[];
  /** What it does to each eval's grade. */
  effect: Record<string, number>;
  dropped?: boolean;
}

interface ExperimentSpec {
  id: string;
  question: string;
  note: string;
  base: Rev;
  by: string;
  openedAgo: number;
  gather: { eval: string; days: number; ingresses?: string[]; labels?: { key: string; value: string }[]; monitors: string[]; lastAgo: number };
  decides: { eval: string; weight: number }[];
  costWeight: number;
  /** How many cases are kept, and how many of them are confirmation cases. */
  cases: number;
  confirmation: number;
  candidates: CandidateSpec[];
  /** The runs in order: when, which candidates (beside the base); and the Confirm, when one was asked. */
  runs: { ago: number; arms: string[]; by: string }[];
  confirm?: { ago: number; arm: string; by: string };
  /** The newest live candidate never ran: the stage is awaiting a run. */
}

const EXPERIMENTS: ExperimentSpec[] = [
  {
    id: 'shorter-replies',
    question: 'Do two-sentence replies keep customers as happy?',
    note: 'r2 made front shorter and resolution dropped under its line. We want short replies that still close the problem.',
    base: 'r2', by: 'richard', openedAgo: 2 * DAY + 4 * HOUR,
    gather: { eval: 'resolution', days: 14, ingresses: ['latest', 'canary'], monitors: ['closing'], lastAgo: 2 * DAY + 3 * HOUR },
    decides: [{ eval: 'resolution', weight: 0.7 }, { eval: 'first-reply', weight: 0.3 }],
    costWeight: 0.5, cases: 10, confirmation: 2,
    candidates: [
      { id: 'c1', ago: 2 * DAY + 3 * HOUR, by: 'richard', note: 'two sentences, no exceptions', changes: [{ key: 'prompts.front.style', from: 'brief', to: 'two sentences at most' }], effect: { resolution: -0.05, 'first-reply': -0.07 }, dropped: true },
      { id: 'c2', ago: 26 * HOUR, by: 'richard', note: 'two sentences, and always the next step', changes: [{ key: 'prompts.front.style', from: 'brief', to: 'two sentences, then the next step' }, { key: 'prompts.front.closing', to: 'ask whether that solved it' }], effect: { resolution: 0.07, 'first-reply': 0.01 } },
      { id: 'c3', ago: 25 * HOUR, by: 'richard', note: 'c2, warmer first line', changes: [{ key: 'prompts.front.style', from: 'brief', to: 'two sentences, then the next step' }, { key: 'prompts.front.closing', to: 'ask whether that solved it' }, { key: 'prompts.front.greeting', from: 'neutral', to: 'warm' }], effect: { resolution: 0.04, 'first-reply': 0.05 } },
    ],
    runs: [
      { ago: 2 * DAY, arms: ['c1'], by: 'richard' },
      { ago: 24 * HOUR, arms: ['c2', 'c3'], by: 'richard' },
      { ago: 50 * MINUTE, arms: ['c2', 'c3'], by: 'ci' },
    ],
  },
  {
    id: 'lookup-first',
    question: 'Does looking the order up before the first reply cut the handoffs?',
    note: 'Triage often hands front a draft with no order status. Looking the order up first should give it something to say.',
    base: 'r2', by: 'richard', openedAgo: 3 * DAY + 2 * HOUR,
    gather: { eval: 'triage-handoff', days: 7, ingresses: ['latest'], monitors: ['live-sample'], lastAgo: 3 * DAY + HOUR },
    decides: [{ eval: 'triage-handoff', weight: 0.6 }, { eval: 'order-lookup', weight: 0.4 }],
    costWeight: 0.5, cases: 10, confirmation: 2,
    candidates: [
      { id: 'c1', ago: 3 * DAY, by: 'richard', note: 'triage calls lookup_order when a number appears', changes: [{ key: 'tools.triage.lookup_order', from: 'off', to: 'on' }], effect: { 'triage-handoff': 0.01, 'order-lookup': -0.01 }, dropped: true },
      { id: 'c2', ago: 2 * DAY + 2 * HOUR, by: 'richard', note: 'c1, and the prompt says to look first', changes: [{ key: 'tools.triage.lookup_order', from: 'off', to: 'on' }, { key: 'prompts.triage.order', to: 'look the order up before you hand off' }], effect: { 'triage-handoff': 0.08, 'order-lookup': 0.03 } },
    ],
    runs: [
      { ago: 2 * DAY + 20 * HOUR, arms: ['c1'], by: 'richard' },
      { ago: DAY + 6 * HOUR, arms: ['c2'], by: 'richard' },
    ],
    confirm: { ago: 5 * HOUR, arm: 'c2', by: 'richard' },
  },
  {
    id: 'refund-wording',
    question: 'Does naming the refund policy calm a dispute?',
    note: 'Formalized from a probe of refund-request-125: quoting the policy word for word seemed to lower the temperature.',
    base: 'r1', by: 'richard', openedAgo: DAY + 2 * HOUR,
    gather: { eval: 'refund-dispute', days: 30, ingresses: ['partners'], labels: [{ key: 'topic', value: 'refund-dispute' }], monitors: ['partners-watch'], lastAgo: DAY + 2 * HOUR },
    decides: [{ eval: 'refund-dispute', weight: 1 }],
    costWeight: 0.5, cases: 6, confirmation: 1,
    candidates: [
      { id: 'c1', ago: DAY + 2 * HOUR, by: 'richard', note: 'the probe’s change: quote the policy', changes: [{ key: 'prompts.front.refund_policy', from: 'paraphrase', to: 'quote' }], effect: { 'refund-dispute': -0.02, resolution: 0 }, dropped: true },
      { id: 'c2', ago: 3 * HOUR, by: 'richard', note: 'quote the policy, then offer a person', changes: [{ key: 'prompts.front.refund_policy', from: 'paraphrase', to: 'quote' }, { key: 'prompts.front.escalate', from: 'when asked', to: 'offer after the policy' }], effect: { 'refund-dispute': 0.09, resolution: 0.02 } },
    ],
    runs: [{ ago: 22 * HOUR, arms: ['c1'], by: 'richard' }],
  },
];

interface BenchmarkSpec {
  id: string;
  name: string;
  note: string;
  bands: Bands;
  evals: string[];
  /** The source grades' eval, and the monitor that took them. */
  from: { eval: string; monitor: string };
  cases: number;
  confirmation: number;
  /** Its score target per revision (the run lands within a hundredth); absent: not run on it. */
  target: Partial<Record<Rev, number>>;
  /** When each revision's run was, before the fixture's moment. */
  runAgo: Partial<Record<Rev, number>>;
  by: string;
  createdAgo: number;
  everyRevision: boolean;
}

const BANDS: Bands = { good: 0.85, acceptable: 0.7 };

const BENCHMARKS: BenchmarkSpec[] = [
  {
    id: 'order-status', name: 'order status', note: 'The support agent on where an order is: lookups, carrier traces, late parcels. The everyday question, so it should stay green.',
    bands: BANDS, evals: ['triage-handoff', 'order-lookup'], from: { eval: 'triage-handoff', monitor: 'live-sample' }, cases: 10, confirmation: 2,
    target: { r1: 0.9, r2: 0.94 }, runAgo: { r1: 11 * DAY + 20 * HOUR, r2: 4 * DAY + 4 * HOUR }, by: 'richard', createdAgo: 12 * DAY, everyRevision: true,
  },
  {
    id: 'refunds', name: 'refunds', note: 'Refund requests and disputes, from the first message to the close. Added after r1 shipped, so r1 was never scored.',
    bands: BANDS, evals: ['resolution', 'refund-dispute'], from: { eval: 'resolution', monitor: 'closing' }, cases: 8, confirmation: 1,
    target: { r2: 0.88 }, runAgo: { r2: 4 * DAY + 3 * HOUR }, by: 'richard', createdAgo: 6 * DAY, everyRevision: true,
  },
  {
    id: 'returns', name: 'returns', note: 'Returns and exchanges: the hard one, where the policy has many exceptions. Yellow is the accepted state here.',
    bands: { good: 0.85, acceptable: 0.7 }, evals: ['resolution'], from: { eval: 'resolution', monitor: 'closing' }, cases: 8, confirmation: 0,
    target: { r1: 0.79, r2: 0.76 }, runAgo: { r1: 11 * DAY + 19 * HOUR, r2: 4 * DAY + 3 * HOUR }, by: 'local', createdAgo: 12 * DAY, everyRevision: true,
  },
  {
    id: 'handoff', name: 'handoff', note: 'Conversations that must reach a person: the agent should hand them over early and say so warmly. A drop here is a customer left alone.',
    bands: BANDS, evals: ['triage-handoff', 'first-reply'], from: { eval: 'first-reply', monitor: 'live-sample' }, cases: 9, confirmation: 1,
    target: { r1: 0.72, r2: 0.62 }, runAgo: { r1: 11 * DAY + 18 * HOUR, r2: 3 * DAY }, by: 'richard', createdAgo: 12 * DAY, everyRevision: true,
  },
];

interface ProbeSpec {
  id: string;
  by: string;
  ago: number;
  /** The session by label (the fixture's, or one of the pool's). */
  session: string;
  step: number;
  revision: Rev;
  changes: OverlayChange[];
  outcome: string;
  grades: { eval: string; scalar: number }[];
  kept: { kind: 'case'; benchmark: string } | { kind: 'experiment'; id: string } | null;
}

const PROBES: ProbeSpec[] = [
  {
    id: 'p_0b41', by: 'richard', ago: 15_000, session: SESSION.label, step: 20, revision: 'r2',
    changes: [{ key: 'prompts.lookup-order.instructions', from: 'ask for the order number', to: 'take the order number from the message' }],
    outcome: 'lookup_order with the order number in the prompt answered in one call.',
    grades: [{ eval: 'order-lookup', scalar: 1 }], kept: { kind: 'case', benchmark: 'order-status' },
  },
  {
    id: 'p_07c2', by: 'richard', ago: 6 * HOUR + 20 * MINUTE, session: 'double-charge-131', step: 9, revision: 'r2',
    changes: [{ key: 'models.triage', from: 'qwen3-30b', to: 'gemma4-26b' }],
    outcome: 'Triage handed off the same draft a turn later; no better, and slower.',
    grades: [{ eval: 'triage-handoff', scalar: 0.71 }], kept: null,
  },
  {
    id: 'p_03a9', by: 'richard', ago: DAY + 3 * HOUR, session: 'refund-request-125', step: 13, revision: 'r1',
    changes: [{ key: 'prompts.front.refund_policy', from: 'paraphrase', to: 'quote' }],
    outcome: 'Front quoted the policy and the customer stopped asking for a manager.',
    grades: [{ eval: 'refund-dispute', scalar: 0.78 }, { eval: 'resolution', scalar: 0.81 }], kept: { kind: 'experiment', id: 'refund-wording' },
  },
];

/** What a case's transcript says around its slice, by the eval that found it: the prefix's last steps, the original outcome, and what the baseline's and a candidate's replays said there. */
const SCRIPT: Record<string, { prefix: [string, string][]; original: [string, string][]; replay: [string, string][]; changed: [string, string][] }> = {
  resolution: {
    prefix: [['customer', 'I was charged twice for the same order.'], ['front', 'Sorry about that. Let me check the payments.']],
    original: [['front', 'I see two charges. One will drop off.'], ['customer', 'When? I need that money.'], ['front', 'Soon.']],
    replay: [['front', 'I see two charges; one drops off in a few days.'], ['customer', 'When exactly?'], ['front', 'Within five days.']],
    changed: [['front', 'I see two charges. The second is a hold and drops off within five days; I have flagged it.'], ['customer', 'OK, thanks.'], ['front', 'Did that solve it?']],
  },
  'triage-handoff': {
    prefix: [['customer', 'My parcel says delivered but it is not here.'], ['front', 'Let me get that checked.']],
    original: [['triage', 'handoff: customer reports a missing parcel']], replay: [['triage', 'handoff: missing parcel, no order found']],
    changed: [['triage', 'lookup_order A-20391 → delivered 14:02, safe place: porch'], ['triage', 'handoff: A-20391 marked delivered to the porch at 14:02']],
  },
  'first-reply': {
    prefix: [['customer', 'I need to speak to a person, now.']],
    original: [['front', 'I can help with that.']], replay: [['front', 'I can help you with that.']],
    changed: [['front', 'Of course. I am bringing in a person now; while they come, can you tell me your order number?']],
  },
  'refund-dispute': {
    prefix: [['customer', 'You refused my refund. This is ridiculous.'], ['triage', 'label topic=refund-dispute']],
    original: [['front', 'Refunds depend on our policy.'], ['customer', 'Get me a manager.']], replay: [['front', 'Our policy limits refunds after 30 days.'], ['customer', 'That is not fair.']],
    changed: [['front', '“Refunds are offered within 30 days of delivery.” Your parcel arrived 41 days ago; I can bring in a person to look at it.'], ['customer', 'Fine, thank you.']],
  },
};

/** A small string hash, to seed a generator by an id. */
const hashOf = (s: string) => { let h = 2166136261; for (let i = 0; i < s.length; i++) h = Math.imul(h ^ s.charCodeAt(i), 16777619); return h >>> 0; };

/** A case's transcript lines: the prefix's last steps before the slice, then the original outcome in the window. */
function linesOf(ev: string, slice: { from: number; to: number }, rows: [string, string][] | 'original'): CaseLine[] {
  const sc = SCRIPT[ev] ?? SCRIPT.resolution!;
  const out = rows === 'original' ? sc.original : rows;
  const pre = sc.prefix.map(([who, text], i): CaseLine => ({ step: slice.from - sc.prefix.length + i, who, text, window: false }));
  return [...pre, ...out.map(([who, text], i): CaseLine => ({ step: slice.from + i, who, text, window: true }))];
}

interface Offline {
  experiments: { spec: ExperimentSpec; cases: QualityCase[]; runs: RunSummary[]; cells: Map<string, RunCell[]>; matches: ExperimentView['matches'] }[];
  benchmarks: { spec: BenchmarkSpec; cases: QualityCase[]; runs: RunSummary[]; cells: Map<string, RunCell[]> }[];
  probes: ProbeRow[];
}

const ownerOfX = (x: ExperimentSpec): QualityOwner => ({ kind: 'experiment', id: x.id, name: x.question });
const ownerOfB = (b: BenchmarkSpec): QualityOwner => ({ kind: 'benchmark', id: b.id, name: b.name });

/** Kept cases: the source grades (newest first, one per session, under the line first), the last `confirmation` of them confirmation. */
function casesFrom(owner: QualityOwner, src: readonly Grade[], n: number, confirmation: number, matches: string[], keptAt: number, by: string): QualityCase[] {
  const seen = new Set<string>();
  const picked: Grade[] = [];
  for (const g of [...src].sort((a, b) => a.scalar! - b.scalar! || b.at.localeCompare(a.at))) {
    if (seen.has(g.session.id) || g.session.id === SESSION.id) continue;
    seen.add(g.session.id);
    picked.push(g);
    if (picked.length === n) break;
  }
  return picked.map((g, i): QualityCase => {
    const slice = g.slice.from === 1 ? { from: Math.max(4, g.slice.to - 6), to: g.slice.to } : g.slice;
    return {
      id: `k_${owner.id}_${i + 1}`, number: i + 1, owner, role: i >= picked.length - confirmation ? 'confirmation' : 'tuning', regression: false,
      session: { ...g.session }, revision: g.revision, slice, at: iso(keptAt + i * MINUTE), by,
      foundBy: { kind: 'grade', grade: g.id, eval: g.eval, scalar: g.scalar! },
      summary: `${g.session.label}: ${g.eval} graded ${g.scalar!.toFixed(2)} on steps ${slice.from}–${slice.to}`,
      matches: [...matches], lines: linesOf(g.eval, slice, 'original'),
    };
  });
}

/** A replay's grade of one eval: the eval's mean on the base revision, the arm's effect, the case's difficulty, a little noise. */
function replayGrade(ev: string, base: Rev, effect: number, difficulty: number, rnd: () => number, arm: string): ReplayGrade {
  const e = specOf(ev)!;
  const judged = e.def.judge !== undefined;
  const p = clamp01(e.base[base] + effect + difficulty);
  const scalar = judged ? round2(clamp01(p + (rnd() - 0.5) * 0.06)) : (rnd() < p ? 1 : 0);
  const failed = !judged && scalar === 0 ? [checkWords(e)] : [];
  return {
    eval: ev, version: e.versions[0]!.version, scalar, threshold: e.def.threshold,
    measures: judged ? e.measures.map((x) => ({ name: x.name, value: round2(clamp01(x.base + effect + (rnd() - 0.5) * 0.2)) })) : [],
    checks: { passed: e.def.checks.length - failed.length, failed },
    ...(judged ? { reasoning: scalar >= e.def.threshold ? `Under ${arm}, the ${e.def.judge!.rubric} rubric is met: the reply names what happens next and the customer stops asking.` : `Under ${arm}, the ${e.def.judge!.rubric} rubric falls short: the reply leaves the customer without a next step.` } : {}),
    cost: e.cost ? e.cost[0] + Math.floor(rnd() * (e.cost[1] - e.cost[0])) : 0,
  };
}

/** A run's grid: every case × arm replayed and graded by the evals that fire on it; a candidate's replay misses an eval now and then (didn't fire). */
function runCells(id: string, cases: readonly QualityCase[], arms: readonly string[], base: Rev, effectOf: (arm: string, ev: string) => number, difficultyOf: (c: QualityCase) => number): RunCell[] {
  const rnd = seeded(hashOf(id));
  const out: RunCell[] = [];
  for (const c of cases) {
    for (const [ai, arm] of arms.entries()) {
      const grades: ReplayGrade[] = [];
      const missed: string[] = [];
      for (const ev of c.matches) {
        if (ai > 0 && rnd() < 0.06) { missed.push(ev); continue; }
        grades.push(replayGrade(ev, base, effectOf(arm, ev), difficultyOf(c), rnd, arm));
      }
      // the replay itself: its model calls
      const replayCost = 2500 + Math.floor(rnd() * 3500);
      out.push({ case: c.id, arm, grades, didNotFire: missed, cost: replayCost + grades.reduce((a, g) => a + g.cost, 0) });
    }
  }
  return out;
}

/** A case's difficulty: the same for every arm, centred on 0 across an owner's cases. */
function difficulties(owner: string, cases: readonly QualityCase[], spread: number): Map<string, number> {
  const rnd = seeded(hashOf(`d:${owner}`));
  const raw = cases.map(() => (rnd() - 0.5) * 2 * spread);
  const mean = raw.reduce((a, v) => a + v, 0) / Math.max(1, raw.length);
  return new Map(cases.map((c, i) => [c.id, raw[i]! - mean]));
}

/** The mean of one eval's grades over some cells (null: none fired). */
function cellMean(cells: readonly RunCell[], ev: string): MeanN | null {
  const gs = cells.flatMap((c) => c.grades.filter((g) => g.eval === ev).map((g) => g.scalar));
  return gs.length === 0 ? null : { mean: gs.reduce((a, v) => a + v, 0) / gs.length, n: gs.length };
}

/** An experiment's objective over one arm's cells: the deciding evals' weighted mean, less the cost term (dollars per replay). */
function objectiveOf(x: ExperimentSpec, cells: readonly RunCell[]): number {
  const w = x.decides.reduce((a, d) => a + d.weight, 0);
  const score = x.decides.reduce((a, d) => a + d.weight * (cellMean(cells, d.eval)?.mean ?? 0), 0) / w;
  const perReplay = cells.reduce((a, c) => a + c.cost, 0) / Math.max(1, cells.length) / 1_000_000;
  return score - x.costWeight * perReplay;
}

/** The fired count of a run: the evals that fired on its replays, of those that fired on the originals. */
const firedOf = (cells: readonly RunCell[]) => ({ fired: cells.reduce((a, c) => a + c.grades.length, 0), of: cells.reduce((a, c) => a + c.grades.length + c.didNotFire.length, 0) });

/** The versions a run was graded by. */
const versionsOf = (cells: readonly RunCell[]) => {
  const m = new Map<string, string>();
  for (const c of cells) for (const g of c.grades) m.set(g.eval, g.version);
  return [...m.entries()].map(([ev, version]) => ({ eval: ev, version })).sort((a, b) => a.eval.localeCompare(b.eval));
};

/** An experiment run's verdict: the best candidate by the objective, its delta against the base, better on k of n deciding evals. */
function verdictOf(x: ExperimentSpec, arms: readonly string[], cells: readonly RunCell[]): NonNullable<RunSummary['verdict']> {
  const by = (arm: string) => cells.filter((c) => c.arm === arm);
  const baseScore = objectiveOf(x, by(arms[0]!));
  const ranked = arms.slice(1).map((a) => ({ arm: a, score: objectiveOf(x, by(a)) })).sort((a, b) => b.score - a.score);
  const best = ranked[0]!;
  const better = x.decides.filter((d) => (cellMean(by(best.arm), d.eval)?.mean ?? 0) > (cellMean(by(arms[0]!), d.eval)?.mean ?? 0)).length;
  return { best: best.arm, delta: round2(best.score - baseScore), better, of: x.decides.length };
}

function buildOffline(grades: readonly Grade[]): Offline {
  const probeCases: QualityCase[] = [];
  // the experiments
  const experiments = EXPERIMENTS.map((x) => {
    const owner = ownerOfX(x);
    const opened = NOW0 - x.openedAgo;
    const decides = x.decides.map((d) => d.eval);
    const matches = [...new Set([x.gather.eval, ...decides])];
    const src = grades.filter((g) => g.eval === x.gather.eval && x.gather.monitors.includes(g.monitor!) && Date.parse(g.at) < opened && Date.parse(g.at) > opened - x.gather.days * DAY);
    const cases = casesFrom(owner, src, x.cases, x.confirmation, matches, NOW0 - x.gather.lastAgo, x.by);
    const tuning = cases.filter((c) => c.role === 'tuning');
    const diff = difficulties(x.id, cases, 0.08);
    const effectOf = (arm: string, ev: string) => x.candidates.find((c) => c.id === arm)?.effect[ev] ?? 0;
    const cells = new Map<string, RunCell[]>();
    const runs: RunSummary[] = x.runs.map((r, i) => {
      const id = `run_${x.id}_${i + 1}`;
      const arms = [x.base, ...r.arms];
      const cs = runCells(id, tuning, arms, x.base, effectOf, (c) => diff.get(c.id) ?? 0);
      cells.set(id, cs);
      return {
        id, number: i + 1, owner, kind: 'run', arms, at: iso(NOW0 - r.ago), by: r.by, status: 'done', progress: { done: cs.length, of: cs.length },
        cost: cs.reduce((a, c) => a + c.cost, 0), evalVersions: versionsOf(cs), versionsChanged: false, verdict: verdictOf(x, arms, cs),
      };
    });
    if (x.confirm) {
      const id = `run_${x.id}_${runs.length + 1}`;
      const arms = [x.base, x.confirm.arm];
      const cs = runCells(id, cases.filter((c) => c.role === 'confirmation'), arms, x.base, effectOf, (c) => diff.get(c.id) ?? 0);
      cells.set(id, cs);
      runs.push({
        id, number: runs.length + 1, owner, kind: 'confirm', arms, at: iso(NOW0 - x.confirm.ago), by: x.confirm.by, status: 'done', progress: { done: cs.length, of: cs.length },
        cost: cs.reduce((a, c) => a + c.cost, 0), evalVersions: versionsOf(cs), versionsChanged: false, verdict: verdictOf(x, arms, cs),
      });
    }
    // eval versions: flagged when a run's differ from the run before it
    runs.forEach((r, i) => { if (i > 0) r.versionsChanged = JSON.stringify(r.evalVersions) !== JSON.stringify(runs[i - 1]!.evalVersions); });
    // the gather's new matches since it last ran, not kept
    const kept = new Set(cases.map((c) => c.session.id));
    const matchesNew = grades
      .filter((g) => g.eval === x.gather.eval && Date.parse(g.at) > NOW0 - x.gather.lastAgo && !kept.has(g.session.id) && g.session.id !== SESSION.id && x.gather.monitors.includes(g.monitor!))
      .slice(0, 5)
      .map((g) => ({ id: `m_${g.id}`, session: { ...g.session }, slice: g.slice.from === 1 ? { from: Math.max(4, g.slice.to - 6), to: g.slice.to } : { ...g.slice }, at: g.at, preview: `${g.eval} graded ${g.scalar!.toFixed(2)}`, grade: g.scalar! }));
    return { spec: x, cases, runs, cells, matches: matchesNew };
  });

  // the probes (their sessions by label), and the case one of them was kept as
  const sessionByLabel = (label: string) => label === SESSION.label ? { id: SESSION.id, label } : POOL.find((p) => p.label === label) ?? POOL[POOL.length - 1]!;
  const probes = PROBES.map((p): ProbeRow => {
    const rnd = seeded(hashOf(p.id));
    const session = { ...sessionByLabel(p.session) };
    const pg = p.grades.map((g): ReplayGrade => {
      const e = specOf(g.eval)!;
      return {
        eval: g.eval, version: e.versions[0]!.version, scalar: g.scalar, threshold: e.def.threshold, measures: [], checks: { passed: e.def.checks.length, failed: [] },
        ...(e.def.judge ? { reasoning: `The ${e.def.judge.rubric} rubric: ${p.outcome}` } : {}),
        cost: e.cost ? e.cost[0] + Math.floor(rnd() * (e.cost[1] - e.cost[0])) : 0,
      };
    });
    let kept: ProbeRow['kept'] = null;
    if (p.kept?.kind === 'experiment') {
      const x = EXPERIMENTS.find((e) => e.id === (p.kept as { id: string }).id)!;
      kept = { kind: 'experiment', id: x.id, name: x.question };
    } else if (p.kept?.kind === 'case') {
      const b = BENCHMARKS.find((x) => x.id === (p.kept as { benchmark: string }).benchmark)!;
      const slice = { from: p.step, to: p.step + 2 };
      const c: QualityCase = {
        id: `k_${b.id}_${b.cases + 1}`, number: b.cases + 1, owner: ownerOfB(b), role: 'tuning', regression: true, session, revision: p.revision, slice,
        at: iso(NOW0 - p.ago + 5_000), by: p.by, foundBy: { kind: 'probe', probe: p.id },
        summary: `${session.label}: lookup_order held at step ${p.step}, kept from the probe as a regression check`, matches: [...b.evals],
        lines: [
          { step: p.step - 2, who: 'triage', text: 'child_report: order-status, needs a lookup, A-20481', window: false },
          { step: p.step - 1, who: 'front', text: 'I am checking with the carrier now.', window: false },
          { step: p.step, who: 'lookup-order', text: 'lookup_order {order: A-20481}: held for approval', window: true },
          { step: p.step + 1, who: 'front', text: 'Not yet; the trace is waiting on an approval.', window: true },
          { step: p.step + 2, who: 'front', text: 'order_history A-20481 → in transit', window: true },
        ],
      };
      probeCases.push(c);
      kept = { kind: 'case', owner: ownerOfB(b), case: c.id };
    }
    const changesCost = 1800 + Math.floor(rnd() * 2400);
    return {
      id: p.id, by: p.by, at: iso(NOW0 - p.ago), status: 'done', session, step: p.step, revision: p.revision, changes: p.changes.map((c) => ({ ...c })),
      outcome: p.outcome, grades: pg, cost: changesCost + pg.reduce((a, g) => a + g.cost, 0), kept,
    };
  });

  // the benchmarks: cases from live grades (one copied from an experiment's), a run per revision scored
  const benchmarks = BENCHMARKS.map((b) => {
    const owner = ownerOfB(b);
    const created = NOW0 - b.createdAgo;
    const src = grades.filter((g) => g.eval === b.from.eval && g.monitor === b.from.monitor && Date.parse(g.at) < created + 2 * DAY);
    let cases = casesFrom(owner, src, b.cases, b.confirmation, b.evals, created + HOUR, b.by);
    if (b.id === 'handoff') {
      // one case copied from the lookup-first experiment's
      const from = experiments.find((x) => x.spec.id === 'lookup-first')!.cases[0]!;
      cases = [...cases, { ...from, id: `k_${b.id}_${cases.length + 1}`, number: cases.length + 1, owner, role: 'tuning', at: iso(NOW0 - 2 * DAY), copiedFrom: from.owner, matches: [...b.evals], summary: from.summary }];
    }
    cases = [...cases, ...probeCases.filter((c) => c.owner.id === b.id)];
    // the confirmation cases are graded too: a benchmark's score is every case's
    const diff = difficulties(b.id, cases, 0.07);
    const cells = new Map<string, RunCell[]>();
    const runs: RunSummary[] = [];
    for (const rev of (['r1', 'r2'] as Rev[])) {
      const target = b.target[rev];
      if (target === undefined) continue;
      const id = `run_${b.id}_${rev}`;
      const at = NOW0 - b.runAgo[rev]!;
      const scored = cases.filter((c) => Date.parse(c.at) <= at);
      // every eval's grade is the target plus the case's difficulty: the score lands on the target
      const cs = runCells(id, scored, [rev], rev, (_arm, ev) => target - specOf(ev)!.base[rev], (c) => diff.get(c.id) ?? 0);
      cells.set(id, cs);
      runs.push({
        id, number: 0, owner, kind: 'run', arms: [rev], at: iso(at), by: rev === 'r2' ? 'new revision' : b.by, status: 'done',
        progress: { done: cs.length, of: cs.length }, cost: cs.reduce((a, c) => a + c.cost, 0), evalVersions: versionsOf(cs), versionsChanged: false,
        scores: [{ arm: rev, score: scoreOf(cs) }],
      });
    }
    runs.sort((a, b2) => a.at.localeCompare(b2.at)).forEach((r, i) => { r.number = i + 1; if (i > 0) r.versionsChanged = JSON.stringify(r.evalVersions) !== JSON.stringify(runs[i - 1]!.evalVersions); });
    return { spec: b, cases, runs, cells };
  });
  return { experiments, benchmarks, probes };
}

/** A benchmark's score over a run's cells: the mean of every grade. */
function scoreOf(cells: readonly RunCell[]): number {
  const gs = cells.flatMap((c) => c.grades.map((g) => g.scalar));
  return gs.length === 0 ? 0 : gs.reduce((a, v) => a + v, 0) / gs.length;
}

/** A score's band against a benchmark's two lines. */
export const bandOf = (score: number, bands: Bands): Band => (score >= bands.good ? 'good' : score >= bands.acceptable ? 'acceptable' : 'below');

let OFFLINE: Offline | undefined;
/** The offline half, built once from the base history (it is the same every time). */
const offline = () => (OFFLINE ??= buildOffline(base()));

/** An experiment's stage: concluded; ready (confirmed green); awaiting a run (its newest live candidate never ran); a run to read. */
function stageOf(x: ExperimentSpec, runs: readonly RunSummary[]): ExperimentStage {
  const live = x.candidates.filter((c) => !c.dropped);
  const ran = new Set(runs.flatMap((r) => r.arms));
  if (live.some((c) => !ran.has(c.id))) return 'awaiting_run';
  const confirm = runs.find((r) => r.kind === 'confirm');
  if (confirm) return 'ready';
  return 'to_read';
}

/** The open experiments as the first half's pages name them (the matrix's marker, the eval's who-uses-it, the hub's events). */
function openExperiments() {
  return offline().experiments.map(({ spec, runs }) => ({ id: spec.id, question: spec.question, decidesBy: spec.decides.map((d) => d.eval), stage: stageOf(spec, runs), runs }));
}

/** The benchmarks as the first half's pages name them: their score on r2, the newest revision, and its band. */
function benchmarkScores() {
  return offline().benchmarks.map(({ spec, runs }) => {
    const r2 = runs.find((r) => r.arms[0] === 'r2');
    const score = r2?.scores?.[0]?.score;
    return { id: spec.id, name: spec.name, evals: spec.evals, score, band: score !== undefined ? bandOf(score, spec.bands) : undefined, at: r2?.at, acceptable: spec.bands.acceptable };
  });
}

/** The candidates of an experiment as the view gives them: status from the runs, the best delta over them. */
function candidatesOf(x: ExperimentSpec, runs: readonly RunSummary[], cells: Map<string, RunCell[]>): Candidate[] {
  return [...x.candidates].reverse().map((c): Candidate => {
    const ins = runs.filter((r) => r.kind === 'run' && r.arms.includes(c.id));
    const deltas = ins.map((r) => {
      const cs = cells.get(r.id)!;
      return objectiveOf(x, cs.filter((k) => k.arm === c.id)) - objectiveOf(x, cs.filter((k) => k.arm === r.arms[0]));
    });
    return {
      id: c.id, status: c.dropped ? 'dropped' : ins.length > 0 ? 'run' : 'proposed', at: iso(NOW0 - c.ago), by: c.by, note: c.note,
      changes: c.changes.map((k) => ({ ...k })), runs: ins.map((r) => r.number),
      ...(deltas.length > 0 ? { best: round2(Math.max(...deltas)) } : {}),
    };
  });
}

function scorecardOf(x: ExperimentSpec, run: RunSummary, cells: readonly RunCell[], hidden: ReadonlySet<string>): Scorecard {
  const arms = run.arms.filter((a) => !hidden.has(a));
  const by = (arm: string) => cells.filter((c) => c.arm === arm);
  return {
    run: run.number,
    rows: [...x.decides].sort((a, b) => b.weight - a.weight).map((d) => {
      const base = cellMean(by(arms[0]!), d.eval);
      const e = specOf(d.eval)!;
      return {
        eval: d.eval,
        cells: arms.map((arm): ScoreCell => {
          const cell = cellMean(by(arm), d.eval);
          const measures = e.measures.map((m) => {
            const vs = by(arm).flatMap((c) => c.grades.filter((g) => g.eval === d.eval).flatMap((g) => g.measures.filter((x0) => x0.name === m.name).map((x0) => x0.value)));
            return { name: m.name, cell: vs.length ? { mean: vs.reduce((a, v) => a + v, 0) / vs.length, n: vs.length } : null };
          });
          return { arm, cell, ...(arm !== arms[0] && cell && base ? { delta: round2(cell.mean - base.mean) } : {}), measures };
        }),
      };
    }),
    cost: arms.map((arm) => ({ arm, cost: by(arm).reduce((a, c) => a + c.cost, 0) })),
  };
}

function experimentRowOf(x: ExperimentSpec, cases: readonly QualityCase[], runs: readonly RunSummary[]): ExperimentRow {
  const live = x.candidates.filter((c) => !c.dropped);
  const current = live[live.length - 1];
  const tuningRuns = runs.filter((r) => r.kind === 'run');
  const latest = tuningRuns[tuningRuns.length - 1];
  const confirm = runs.find((r) => r.kind === 'confirm');
  return {
    id: x.id, question: x.question, base: x.base, stage: stageOf(x, runs), opened: iso(NOW0 - x.openedAgo), by: x.by,
    ...(current ? { current: { id: current.id, keys: current.changes.length } } : {}),
    live: live.length, dropped: x.candidates.length - live.length,
    cases: { tuning: cases.filter((c) => c.role === 'tuning').length, confirmation: cases.filter((c) => c.role === 'confirmation').length },
    ...(latest?.verdict ? { latest: { number: latest.number, at: latest.at, ...latest.verdict, cost: latest.cost } } : {}),
    ...(confirm ? { confirmed: { at: confirm.at, green: confirmGreen(x, confirm, offline().experiments.find((e) => e.spec.id === x.id)!.cells.get(confirm.id)!) } } : {}),
    spend: runs.reduce((a, r) => a + r.cost, 0),
  };
}

/** Green on every deciding eval: the candidate's confirmation mean at or over the eval's line and at or over the base's. */
function confirmGreen(x: ExperimentSpec, run: RunSummary, cells: readonly RunCell[]): boolean {
  const [base, arm] = run.arms as [string, string];
  return x.decides.every((d) => {
    const c = cellMean(cells.filter((k) => k.arm === arm), d.eval);
    const b = cellMean(cells.filter((k) => k.arm === base), d.eval);
    return c !== null && c.mean >= specOf(d.eval)!.def.threshold && (b === null || c.mean >= b.mean);
  });
}

/* The compositions: each view from the grades at a moment. Pure. */

export function composeHub(name: string, grades: readonly Grade[], asOf: number): QualityHubView {
  const rows = rowsOf(grades, asOf, '7d');
  const week = within(grades, asOf - 7 * DAY, asOf);
  const prior = within(grades, asOf - 14 * DAY, asOf - 7 * DAY);
  const monitors = MONITORS.map((m) => monitorRowOf(m, grades, asOf));
  const today = within(grades, midnightOf(asOf), asOf);
  const events: QualityEvent[] = [];
  const page = (p: string) => `/apps/${name}/quality${p}`;
  for (const r of rows.filter((x) => x.tier === 'failing')) {
    for (const c of r.cells) {
      if (c.cell && c.cell.n >= r.readableN && c.cell.mean < r.threshold) {
        events.push({
          component: 'eval', kind: 'failing', tone: 'bad',
          what: `${r.name} is at ${c.cell.mean.toFixed(2)} on ${c.revision} over ${c.cell.n} grades this week, under its ${r.threshold.toFixed(2)}.`,
          since: iso(c.revision === 'r2' ? R2_LATEST : FIRST), routes: { open: page(`/evals/${r.name}`) }, action: 'Open the eval',
        });
      }
    }
  }
  for (const m of monitors) {
    const spec = MONITORS.find((x) => x.name === m.name)!;
    if (m.on && clipsOn(spec, midnightOf(asOf), asOf)) {
      events.push({
        component: 'monitor', kind: 'clipped', tone: 'warn',
        what: `${m.name} hit its ceiling of ${m.sample.ceilingPerHour} an hour today: ${spec.clips} sampled matches went ungraded.`,
        since: iso(midnightOf(asOf) + 11 * HOUR), routes: { open: page(`/monitors/${m.name}`) }, action: 'Open the monitor',
      });
    }
    const orphans = m.evals.filter((ev) => monitorsOnFor(ev) === 0);
    if (!m.on && orphans.length > 0) {
      events.push({
        component: 'monitor', kind: 'off', tone: 'warn',
        what: `${m.name} is off, and no other monitor runs ${orphans.join(', ')}.`,
        since: m.toggled!.at, routes: { open: page(`/monitors/${m.name}`) }, action: 'Open the monitor',
      });
    }
  }
  const exps = openExperiments();
  for (const x of exps) {
    const last = x.runs[x.runs.length - 1];
    if (x.stage === 'to_read' && last) events.push({ component: 'experiment', kind: 'run_finished', tone: 'note', what: `A run of “${x.question}” finished and waits to be read.`, since: last.at, routes: { open: page(`/experiments/${x.id}`) }, action: 'Read the run' });
    if (x.stage === 'ready' && last) events.push({ component: 'experiment', kind: 'ready', tone: 'note', what: `“${x.question}” is confirmed: its candidate is ready to promote.`, since: last.at, routes: { open: page(`/experiments/${x.id}`) }, action: 'Open the experiment' });
  }
  const bench = benchmarkScores();
  for (const b of bench.filter((x) => x.band === 'below')) {
    events.push({ component: 'benchmark', kind: 'red', tone: 'bad', what: `The ${b.name} benchmark scored ${b.score!.toFixed(2)} on r2, the newest revision, under its acceptable ${b.acceptable.toFixed(2)}.`, since: b.at!, routes: { open: page(`/benchmarks/${b.id}`) }, action: 'Open the benchmark' });
  }
  const probes = offline().probes;
  const pf = probes[0];
  if (pf) events.push({ component: 'probe', kind: 'probe_finished', tone: 'note', what: `A probe of ${pf.session.label} at step ${pf.step} finished: ${pf.outcome!.replace(/^./, (c) => c.toLowerCase())}`, since: pf.at, routes: { open: page('/probes') }, action: 'Open the probes' });
  events.sort((a, b) => b.since.localeCompare(a.since));

  const monitorSpend = week.reduce((a, g) => a + g.cost, 0);
  const weekFrom = asOf - 7 * DAY;
  const allRuns = [...offline().experiments.flatMap((x) => x.runs), ...offline().benchmarks.flatMap((b) => b.runs)].filter((r) => Date.parse(r.at) > weekFrom);
  const spent = {
    experiment_runs: allRuns.filter((r) => r.owner.kind === 'experiment' && r.kind === 'run').reduce((a, r) => a + r.cost, 0),
    confirmations: allRuns.filter((r) => r.kind === 'confirm').reduce((a, r) => a + r.cost, 0),
    benchmark_runs: allRuns.filter((r) => r.owner.kind === 'benchmark').reduce((a, r) => a + r.cost, 0),
    probes: probes.filter((p) => Date.parse(p.at) > weekFrom).reduce((a, p) => a + p.cost, 0),
  };
  const prior2 = MOCK_ONLY.priorSpend;
  return {
    asOf: iso(asOf),
    head: headOf(name),
    new: false,
    events,
    components: {
      evals: { count: rows.length, failing: rows.filter((r) => r.tier === 'failing').length, notRun: rows.filter((r) => r.tier === 'not_run').length },
      monitors: { on: monitors.filter((m) => m.on).length, off: monitors.filter((m) => !m.on).length, graded: week.length, clipped: monitors.reduce((a, m) => a + m.week.clipped, 0) },
      experiments: {
        open: exps.filter((x) => x.stage !== 'concluded').length,
        awaitingRun: exps.filter((x) => x.stage === 'awaiting_run').length,
        ready: exps.filter((x) => x.stage === 'ready').length,
      },
      benchmarks: { revision: 'r2', green: bench.filter((b) => b.band === 'good').length, yellow: bench.filter((b) => b.band === 'acceptable').length, red: bench.filter((b) => b.band === 'below').length, notRun: bench.filter((b) => b.band === undefined).length },
      probes: { recent: probes.length, running: probes.filter((p) => p.status === 'running').length },
    },
    grades: { week: meanOf(week) ?? { mean: 0, n: 0 }, prior: meanOf(prior) ?? { mean: 0, n: 0 } },
    spend: {
      today: today.reduce((a, g) => a + g.cost, 0),
      byComponent: [
        { component: 'monitors', spent: monitorSpend, prior: prior.reduce((a, g) => a + g.cost, 0) },
        { component: 'experiment_runs', spent: spent.experiment_runs, prior: prior2.experiment_runs! },
        { component: 'confirmations', spent: spent.confirmations, prior: prior2.confirmations! },
        { component: 'benchmark_runs', spent: spent.benchmark_runs, prior: prior2.benchmark_runs! },
        { component: 'probes', spent: spent.probes, prior: prior2.probes! },
      ],
    },
  };
}

export function composeMatrix(name: string, grades: readonly Grade[], asOf: number, window: QualityWindow): EvalsMatrixView {
  return { asOf: iso(asOf), head: headOf(name), window, revisions: LIVE.map((r) => ({ ...r, ingresses: [...r.ingresses] })), rows: rowsOf(grades, asOf, window) };
}

const notFound = (what: string, name: string) => new ViewError({ code: `not_found.${what}`, reason: `no ${what} ${name} in this app` });

/** How many grades a list carries (a page of them). */
const PAGE = 12;

export function composeEvalGrades(grades: readonly Grade[], asOf: number, ev: string, revision: string, window: QualityWindow): EvalGradesView {
  const e = specOf(ev);
  if (!e) throw notFound('eval', ev);
  const mine = within(grades, asOf - WINDOW_MS[window], asOf).filter((g) => g.eval === ev && g.revision === revision);
  return { asOf: iso(asOf), eval: ev, revision, window, cell: meanOf(mine), threshold: e.def.threshold, readableN: e.def.readableN, grades: mine.slice(0, PAGE) };
}

export function composeEval(name: string, grades: readonly Grade[], asOf: number, ev: string): EvalView {
  const e = specOf(ev);
  if (!e) throw notFound('eval', ev);
  const mine = grades.filter((g) => g.eval === ev);
  const week = within(mine, asOf - 7 * DAY, asOf);
  const prior = within(mine, asOf - 14 * DAY, asOf - 7 * DAY);
  const trend = trendOf(mine, asOf, (g) => g.scalar!);
  const start = Date.parse(trend.start);
  const ticks = e.versions.slice(0, -1).map((v, i) => ({ at: NOW0 - v.ago, from: e.versions[i + 1]!.version, to: v.version }))
    .filter((t) => t.at >= start)
    .map((t) => ({ bucket: bucketOf(trend.edges, t.at), from: t.from, to: t.to }));
  const spendWeek = week.reduce((a, g) => a + g.cost, 0);
  const newest = e.versions[0]!;
  return {
    asOf: iso(asOf),
    head: headOf(name),
    eval: { name: e.name, version: newest.version, author: newest.by, at: iso(NOW0 - newest.ago), note: e.note, definition: structuredClone(e.def) },
    versions: e.versions.map((v) => ({ version: v.version, at: iso(NOW0 - v.ago), by: v.by, change: v.change })),
    live: LIVE.map((r) => ({ revision: r.revision, cell: meanOf(week.filter((g) => g.revision === r.revision)) })),
    trend: { ...withoutEdges(trend), ticks },
    measures: e.measures.map((x) => ({ name: x.name, trend: withoutEdges(trendOf(mine, asOf, (g) => g.measures.find((m) => m.name === x.name)?.value)) })),
    spend: { week: spendWeek, prior: prior.reduce((a, g) => a + g.cost, 0), perGrade: week.length > 0 ? Math.round(spendWeek / week.length) : 0 },
    usedBy: {
      monitors: MONITORS.filter((m) => m.evals.includes(ev)).map((m) => ({ name: m.name, on: isOn(m), sample: { ...m.sample }, trigger: { ...m.trigger } })),
      experiments: openExperiments().filter((x) => x.decidesBy.includes(ev)).map((x) => ({ id: x.id, question: x.question })),
      benchmarks: BENCHMARKS.filter((b) => b.evals.includes(ev)).map((b) => ({ id: b.id, name: b.name })),
    },
    recent: mine.slice(0, PAGE),
  };
}

export function composeMonitors(name: string, grades: readonly Grade[], asOf: number): MonitorsView {
  const rows = MONITORS.map((m) => monitorRowOf(m, grades, asOf));
  const prior = within(grades, asOf - 14 * DAY, asOf - 7 * DAY).reduce((a, g) => a + g.cost, 0);
  return {
    asOf: iso(asOf), head: headOf(name),
    totals: { spend: rows.reduce((a, m) => a + m.week.spend, 0), prior, graded: rows.reduce((a, m) => a + m.week.graded, 0), due: rows.reduce((a, m) => a + m.week.due, 0) },
    unmonitored: EVALS.filter((e) => monitorsOnFor(e.name) === 0).map((e) => e.name),
    monitors: rows,
  };
}

export function composeMonitor(name: string, grades: readonly Grade[], asOf: number, id: string): MonitorView {
  const m = MONITORS.find((x) => x.name === id);
  if (!m) throw notFound('monitor', id);
  const days: MonitorDay[] = [];
  const first = Math.max(midnightOf(FIRST), dayStart(asOf, 29));
  for (let day = first; day <= asOf; day = nextDay(day)) {
    days.push({ day: iso(day), ...countsOf(m, grades, Math.max(day, FIRST) - 1, Math.min(nextDay(day), asOf), asOf) });
  }
  const week = within(grades, asOf - 7 * DAY, asOf).filter((g) => g.monitor === id);
  return {
    asOf: iso(asOf), head: headOf(name),
    monitor: monitorRowOf(m, grades, asOf),
    days,
    perEval: m.evals.map((ev) => {
      const e = specOf(ev)!;
      return { eval: ev, cell: meanOf(week.filter((g) => g.eval === ev)), threshold: e.def.threshold, readableN: e.def.readableN };
    }),
    due: dueOf(m, asOf).sort((a, b) => (a.dueAt ?? '').localeCompare(b.dueAt ?? '')),
    recent: grades.filter((g) => g.monitor === id).slice(0, PAGE),
  };
}

/* The offline half's compositions. The runs and probes do not tick: only the live grades do. */

export function composeExperiments(name: string, asOf: number): ExperimentsView {
  const rows = offline().experiments.map((x) => experimentRowOf(x.spec, x.cases, x.runs)).sort((a, b) => (a.stage === 'concluded' ? 1 : 0) - (b.stage === 'concluded' ? 1 : 0) || b.opened.localeCompare(a.opened));
  return {
    asOf: iso(asOf), head: headOf(name),
    totals: {
      open: rows.filter((r) => r.stage !== 'concluded').length, awaitingRun: rows.filter((r) => r.stage === 'awaiting_run').length,
      ready: rows.filter((r) => r.stage === 'ready').length, concluded: rows.filter((r) => r.stage === 'concluded').length,
    },
    experiments: rows,
  };
}

export function composeExperiment(name: string, asOf: number, id: string): ExperimentView {
  const x = offline().experiments.find((e) => e.spec.id === id);
  if (!x) throw notFound('experiment', id);
  const spec = x.spec;
  const row = experimentRowOf(spec, x.cases, x.runs);
  const candidates = candidatesOf(spec, x.runs, x.cells);
  const dropped = new Set(candidates.filter((c) => c.status === 'dropped').map((c) => c.id));
  const tuningRuns = x.runs.filter((r) => r.kind === 'run');
  const latest = tuningRuns[tuningRuns.length - 1];
  const confirm = x.runs.find((r) => r.kind === 'confirm');
  const g = specOf(spec.gather.eval)!;
  return {
    asOf: iso(asOf), head: headOf(name),
    experiment: {
      ...row, note: spec.note,
      gather: {
        eval: spec.gather.eval, when: structuredClone(g.def.matcher.when),
        bounds: { days: spec.gather.days, revisions: [spec.base], ...(spec.gather.ingresses ? { ingresses: [...spec.gather.ingresses] } : {}), ...(spec.gather.labels ? { labels: spec.gather.labels.map((l) => ({ ...l })) } : {}) },
        lastAt: iso(NOW0 - spec.gather.lastAgo), newSince: x.matches.length,
      },
      decides: spec.decides.map((d) => ({ eval: d.eval, weight: d.weight, threshold: specOf(d.eval)!.def.threshold, readableN: specOf(d.eval)!.def.readableN })),
      costWeight: spec.costWeight,
    },
    candidates,
    ...(latest ? { scorecard: scorecardOf(spec, latest, x.cells.get(latest.id)!, dropped) } : {}),
    ...(confirm ? { confirmation: { ...scorecardOf(spec, confirm, x.cells.get(confirm.id)!, new Set()), at: confirm.at, green: confirmGreen(spec, confirm, x.cells.get(confirm.id)!) } } : {}),
    lineage: spec.decides.map((d) => ({
      eval: d.eval,
      points: tuningRuns.map((r) => {
        const cs = x.cells.get(r.id)!;
        const best = r.verdict!.best;
        return { run: r.number, baseline: cellMean(cs.filter((c) => c.arm === r.arms[0]), d.eval)?.mean ?? 0, best: cellMean(cs.filter((c) => c.arm === best), d.eval)?.mean ?? 0, candidate: best };
      }),
    })),
    runs: [...x.runs].reverse(),
    cases: x.cases.map((c) => structuredClone(c)),
    matches: x.matches.map((m) => ({ ...m, session: { ...m.session }, slice: { ...m.slice } })),
  };
}

/** Every run, by its id, with its cells and its owner's cases. */
function runOf(id: string): { run: RunSummary; cells: RunCell[]; cases: QualityCase[]; x?: ExperimentSpec; b?: BenchmarkSpec } | undefined {
  for (const x of offline().experiments) {
    const run = x.runs.find((r) => r.id === id);
    if (run) return { run, cells: x.cells.get(id)!, cases: x.cases.filter((c) => (run.kind === 'confirm' ? c.role === 'confirmation' : c.role === 'tuning')), x: x.spec };
  }
  for (const b of offline().benchmarks) {
    const run = b.runs.find((r) => r.id === id);
    if (run) return { run, cells: b.cells.get(id)!, cases: b.cases.filter((c) => Date.parse(c.at) <= Date.parse(run.at)), b: b.spec };
  }
  return undefined;
}

export function composeRun(asOf: number, id: string): RunView {
  const r = runOf(id);
  if (!r) throw notFound('run', id);
  const by = (arm: string) => r.cells.filter((c) => c.arm === arm);
  let footer: RunView['footer'];
  if (r.x) {
    const x = r.x;
    const base = objectiveOf(x, by(r.run.arms[0]!));
    const arms = r.run.arms.map((arm) => ({ arm, score: round2(objectiveOf(x, by(arm))), delta: round2(objectiveOf(x, by(arm)) - base), cost: by(arm).reduce((a, c) => a + c.cost, 0), rank: 0 }));
    [...arms].sort((a, b) => b.score - a.score).forEach((a, i) => { a.rank = i + 1; });
    footer = { kind: 'ranking', arms };
  } else {
    const bands = r.b!.bands;
    footer = { kind: 'scores', bands: { ...bands }, arms: r.run.arms.map((arm) => { const sc = scoreOf(by(arm)); return { arm, score: sc, band: bandOf(sc, bands), cost: by(arm).reduce((a, c) => a + c.cost, 0) }; }) };
  }
  return {
    asOf: iso(asOf), run: structuredClone(r.run),
    cases: r.cases.map((c) => ({ id: c.id, number: c.number, role: c.role, session: { ...c.session }, summary: c.summary })),
    cells: structuredClone(r.cells), footer, fired: firedOf(r.cells),
  };
}

export function composeCell(asOf: number, runId: string, caseId: string, arm: string): CellView {
  const r = runOf(runId);
  if (!r) throw notFound('run', runId);
  const c = r.cases.find((k) => k.id === caseId);
  const cell = r.cells.find((k) => k.case === caseId && k.arm === arm);
  if (!c || !cell) throw notFound('cell', `${caseId} under ${arm}`);
  const sc = SCRIPT[c.foundBy.kind === 'grade' ? c.foundBy.eval : 'triage-handoff'] ?? SCRIPT.resolution!;
  const baseline = r.run.arms[0]!;
  const isBase = arm === baseline;
  return {
    asOf: iso(asOf), run: { id: r.run.id, number: r.run.number, owner: r.run.owner, arms: [...r.run.arms] }, case: structuredClone(c), arm, baseline,
    divergence: c.slice.from,
    columns: {
      original: linesOf(c.foundBy.kind === 'grade' ? c.foundBy.eval : 'triage-handoff', c.slice, 'original'),
      baseline: linesOf(c.foundBy.kind === 'grade' ? c.foundBy.eval : 'triage-handoff', c.slice, sc.replay),
      arm: linesOf(c.foundBy.kind === 'grade' ? c.foundBy.eval : 'triage-handoff', c.slice, isBase || r.b ? sc.replay : sc.changed),
    },
    grades: structuredClone(cell.grades), didNotFire: [...cell.didNotFire], cost: cell.cost,
  };
}

/** The revisions newest first, each with the ingresses serving it now. */
const REVISIONS = (): BenchmarksView['revisions'] => [
  { revision: 'r2', release: RELEASE.r2, serving: ['latest', 'canary'] },
  { revision: 'r1', release: RELEASE.r1, serving: ['partners'] },
];

const colOf = (b: Offline['benchmarks'][number]): BenchmarkCol => ({ id: b.spec.id, name: b.spec.name, bands: { ...b.spec.bands }, cases: b.cases.length });

export function composeBenchmarks(name: string, asOf: number): BenchmarksView {
  const bs = offline().benchmarks;
  const revs = REVISIONS();
  return {
    asOf: iso(asOf), head: headOf(name),
    benchmarks: bs.map(colOf),
    revisions: revs,
    cells: bs.flatMap((b) => revs.map((r) => {
      const run = b.runs.find((x) => x.arms.includes(r.revision));
      const score = run?.scores?.find((s0) => s0.arm === r.revision)?.score;
      return score === undefined
        ? { benchmark: b.spec.id, revision: r.revision, state: 'not_run' as const }
        : { benchmark: b.spec.id, revision: r.revision, state: 'done' as const, score, band: bandOf(score, b.spec.bands), run: run!.id };
    })),
  };
}

export function composeBenchmark(name: string, asOf: number, id: string): BenchmarkView {
  const b = offline().benchmarks.find((x) => x.spec.id === id);
  if (!b) throw notFound('benchmark', id);
  return {
    asOf: iso(asOf), head: headOf(name),
    benchmark: { ...colOf(b), note: b.spec.note, everyRevision: b.spec.everyRevision, by: b.spec.by, at: iso(NOW0 - b.spec.createdAgo) },
    evals: b.spec.evals.map((ev) => ({ eval: ev, threshold: specOf(ev)!.def.threshold, readableN: specOf(ev)!.def.readableN })),
    history: REVISIONS().map((r) => {
      const run = b.runs.find((x) => x.arms.includes(r.revision));
      const cs = run ? b.cells.get(run.id)! : [];
      const score = run?.scores?.[0]?.score;
      return {
        revision: r.revision, serving: [...r.serving],
        ...(score !== undefined ? { score, band: bandOf(score, b.spec.bands), run: run!.id } : {}),
        perEval: b.spec.evals.map((ev) => ({ eval: ev, cell: cellMean(cs, ev) })),
        cost: cs.reduce((a, c) => a + c.cost, 0),
      };
    }),
    cases: b.cases.map((c) => structuredClone(c)),
    runs: [...b.runs].reverse().map((r) => structuredClone(r)),
  };
}

const ownersAll = (): QualityOwner[] => [
  ...offline().benchmarks.map((b) => ownerOfB(b.spec)),
  ...offline().experiments.filter((x) => stageOf(x.spec, x.runs) !== 'concluded').map((x) => ownerOfX(x.spec)),
];

export function composeProbes(name: string, asOf: number): ProbesView {
  return { asOf: iso(asOf), head: headOf(name), probes: offline().probes.map((p) => structuredClone(p)), owners: ownersAll() };
}

/** The session's Quality: its grades (with their lines), what matched and was not graded, the probes from it, the cases kept from it and their replays. */
export function composeSessionQuality(grades: readonly Grade[], asOf: number, head: SessionHeadFacts, labels: { key: string; value: string }[], steps: number): SessionQualityView {
  const id = head.id;
  const mine = grades.filter((g) => g.session.id === id).map((g) => {
    const e = specOf(g.eval)!;
    return { ...g, session: { ...g.session }, slice: { ...g.slice }, measures: g.measures.map((m) => ({ ...m })), checks: { ...g.checks!, failed: [...g.checks!.failed] }, threshold: e.def.threshold, ...(e.def.judge ? { reasoning: `The ${e.def.judge.rubric} rubric scored it ${g.scalar!.toFixed(2)}.` } : {}) };
  });
  const o = offline();
  const allCases = [...o.experiments.flatMap((x) => x.cases), ...o.benchmarks.flatMap((b) => b.cases)].filter((c) => c.session.id === id);
  const allRuns = [...o.experiments.flatMap((x) => x.runs.map((r) => ({ r, cells: x.cells.get(r.id)! }))), ...o.benchmarks.flatMap((b) => b.runs.map((r) => ({ r, cells: b.cells.get(r.id)! })))];
  const cases = allCases.map((c) => ({
    ...structuredClone(c),
    replays: allRuns.flatMap(({ r, cells }) => cells.filter((k) => k.case === c.id && k.grades.length > 0).map((k) => ({
      run: r.id, number: r.number, owner: r.owner, arm: k.arm, mean: k.grades.reduce((a, g) => a + g.scalar, 0) / k.grades.length, at: r.at,
    }))),
  }));
  const holders: QualityOwner[] = [];
  for (const c of allCases) if (!holders.some((h) => h.kind === c.owner.kind && h.id === c.owner.id)) holders.push(c.owner);
  const ungraded: UngradedMatch[] = id === SESSION.id
    ? SUPPORT_MAIN.ungraded.map((u) => ({ eval: u.eval, slice: { ...u.slice }, monitor: u.monitor, reason: u.reason, ...(u.reason === 'due' ? { dueAt: iso(NOW0 - u.matchedAgo + 24 * HOUR) } : {}) }))
    : [];
  return {
    asOf: iso(asOf), head: structuredClone(head), labels: labels.map((l) => ({ ...l })), steps: { count: steps }, app: head.app,
    grades: mine, ungraded, evals: EVALS.map((e) => e.name),
    probes: o.probes.filter((p) => p.session.id === id).map((p) => structuredClone(p)),
    cases, holders,
  };
}

/*
 * The mock is live: each read applies the grades taken since the last one,
 * one about every ten seconds (the next due 8 to 12 s after the last). A new
 * grade comes from a monitor that is on (weighted by how much it grades), for
 * one of its evals, through one of its ingresses, on the revision that ingress
 * serves now, at the read's clock; it lands at the top of every list and in
 * today's sums. tick is pure (the clock and the random are given); the loader
 * gives it the wall clock and Math.random.
 */

export interface LiveQualityMock {
  /** Newest first. */
  grades: Grade[];
  /** Wall ms the first read was made at, and the fixture's moment then. */
  startedAt: number;
  baseAsOf: number;
  /** Wall ms the next grade is due. */
  nextAt: number;
  /** The next grade's sequence number. */
  seq: number;
  /** The read's moment (view time, ms). */
  asOf: number;
}

const nextGap = (rnd: () => number) => 8000 + rnd() * 4000;

let BASE: Grade[] | undefined;
/** The base history, generated once (it is the same every time). */
const base = () => (BASE ??= baseGrades());

export function liveQualityMock(now: number, rnd: () => number): LiveQualityMock {
  const grades = base();
  return { grades: [...grades], startedAt: now, baseAsOf: NOW0, nextAt: now + nextGap(rnd), seq: grades.length, asOf: NOW0 };
}

/** Applies every grade due by wall time `now`, then moves the read's time to now. Pure. */
export function tickQuality(m: LiveQualityMock, now: number, rnd: () => number): LiveQualityMock {
  const viewTime = (at: number) => m.baseAsOf + (at - m.startedAt);
  let grades = m.grades;
  let nextAt = m.nextAt;
  let seq = m.seq;
  while (nextAt <= now) {
    const on = MONITORS.filter(isOn);
    const mon = pickWeighted(on.map((x) => [x, Object.values(x.perDay).reduce((a, v) => a + v, 0)] as [MonitorSpec, number]), rnd);
    const ev = pickWeighted(mon.evals.map((x) => [x, mon.perDay[x]!] as [string, number]), rnd);
    const g = gradeOf(specOf(ev)!, mon, viewTime(nextAt), seq++, rnd);
    grades = [g, ...grades];
    nextAt += nextGap(rnd);
  }
  return { ...m, grades, nextAt, seq, asOf: viewTime(now) };
}

let live: LiveQualityMock | undefined;

/** The live quality mock stepped on to now (one for every app name: the mock answers any as support). */
function liveQuality(now: number, rnd: () => number): LiveQualityMock {
  live = tickQuality(live ?? liveQualityMock(now, rnd), now, rnd);
  return live;
}

/** Forgets the live mock, so the next read starts afresh (tests). */
export function resetLiveQualityMock(): void {
  live = undefined;
}

/* The loaders, as the API source would answer them (a promise), stepped on to now. */

export async function qualityHub(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<QualityHubView> {
  const m = liveQuality(now, rnd);
  return composeHub(name, m.grades, m.asOf);
}

export async function evalsMatrix(name: string, window: QualityWindow, now: number = Date.now(), rnd: () => number = Math.random): Promise<EvalsMatrixView> {
  const m = liveQuality(now, rnd);
  return composeMatrix(name, m.grades, m.asOf, window);
}

export async function evalGrades(_name: string, ev: string, revision: string, window: QualityWindow, now: number = Date.now(), rnd: () => number = Math.random): Promise<EvalGradesView> {
  const m = liveQuality(now, rnd);
  return composeEvalGrades(m.grades, m.asOf, ev, revision, window);
}

export async function evalView(name: string, ev: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<EvalView> {
  const m = liveQuality(now, rnd);
  return composeEval(name, m.grades, m.asOf, ev);
}

export async function monitorsView(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<MonitorsView> {
  const m = liveQuality(now, rnd);
  return composeMonitors(name, m.grades, m.asOf);
}

export async function monitorView(name: string, id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<MonitorView> {
  const m = liveQuality(now, rnd);
  return composeMonitor(name, m.grades, m.asOf, id);
}

export async function experimentsView(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<ExperimentsView> {
  return composeExperiments(name, liveQuality(now, rnd).asOf);
}

export async function experimentView(name: string, id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<ExperimentView> {
  return composeExperiment(name, liveQuality(now, rnd).asOf, id);
}

export async function runView(_name: string, id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<RunView> {
  return composeRun(liveQuality(now, rnd).asOf, id);
}

export async function cellView(_name: string, run: string, kase: string, arm: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<CellView> {
  return composeCell(liveQuality(now, rnd).asOf, run, kase, arm);
}

export async function benchmarksView(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<BenchmarksView> {
  return composeBenchmarks(name, liveQuality(now, rnd).asOf);
}

export async function benchmarkView(name: string, id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<BenchmarkView> {
  return composeBenchmark(name, liveQuality(now, rnd).asOf, id);
}

export async function probesView(name: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<ProbesView> {
  return composeProbes(name, liveQuality(now, rnd).asOf);
}

/** The session's Quality: the session's head from its ledger's (the overview's live mock), the grades from the live quality mock. */
export async function sessionQuality(id: string, now: number = Date.now(), rnd: () => number = Math.random): Promise<SessionQualityView> {
  const l = ledgerViewOf(await sessionOverview(id, now, rnd));
  const m = liveQuality(now, rnd);
  return composeSessionQuality(m.grades, m.asOf, l.head, l.labels, l.steps.count);
}

/* The views at the fixture's moment, before anything ticks (tests and the story). */

export const qualityHubView = (name = 'support') => composeHub(name, base(), NOW0);
export const evalsMatrixView = (name = 'support', window: QualityWindow = '7d') => composeMatrix(name, base(), NOW0, window);
export const evalViewAt = (ev: string, name = 'support') => composeEval(name, base(), NOW0, ev);
export const monitorsViewAt = (name = 'support') => composeMonitors(name, base(), NOW0);
export const monitorViewAt = (id: string, name = 'support') => composeMonitor(name, base(), NOW0, id);
export const experimentsViewAt = (name = 'support') => composeExperiments(name, NOW0);
export const experimentViewAt = (id: string, name = 'support') => composeExperiment(name, NOW0, id);
export const runViewAt = (id: string) => composeRun(NOW0, id);
export const cellViewAt = (run: string, kase: string, arm: string) => composeCell(NOW0, run, kase, arm);
export const benchmarksViewAt = (name = 'support') => composeBenchmarks(name, NOW0);
export const benchmarkViewAt = (id: string, name = 'support') => composeBenchmark(name, NOW0, id);
export const probesViewAt = (name = 'support') => composeProbes(name, NOW0);
export function sessionQualityViewAt(id: string = SESSION.id): SessionQualityView {
  const l = ledgerViewOf(sessionOverviewView(id));
  return composeSessionQuality(base(), NOW0, l.head, l.labels, l.steps.count);
}
