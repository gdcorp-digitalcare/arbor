// The API source for an app's Quality views: the quality module's views on
// the node (GET /v1/admin/apps/{app}/view/quality/…, operators' routes
// through the edge's rule for a module's views, `view.module.hub` and
// `view.module`; docs/console-handoff.md "Quality, second design (wave 3)"
// and "(wave 2)"), each mapped here to the page's shape (qualityWire.ts →
// qualityViews.ts). One read a page: what a view does not carry is left
// absent (the type marks it optional), never filled from a second read; where
// the page's words need a sentence and the view gives structure, the sentence
// is written here. The views a page reads that no route serves refuse with
// the envelope the node would send (data/quality.ts).
import { api } from '../../../infra/api';
import type {
  BenchmarkView, BenchmarksView, Candidate, CaseLine, CellView, Check, DecidingEval, DueItem, EvalRow, EvalView, EvalsMatrixView, ExperimentRow, ExperimentStage, ExperimentsView, Grade, JudgeContext,
  JudgedWindow, Judge, Matcher, MeanN, Monitor, MonitorCounts, MonitorRow, MonitorView, MonitorsView, OverlayChange, ProbeRow, ProbesView,
  EvalGradesView, ExperimentView, QualityEvent, QualityHead, QualityHubView, QualityOwner, RunSummary, RunView, ScoreCell, Scorecard, QualityWindow, SessionCase, SessionQualityView, Trend, Trigger, UngradedMatch, When,
} from '../qualityViews';
import type {
  WireCheck, WireCondition, WireExperimentCases, WireExperimentReport, WireEvalPage, WireEvalsMatrix, WireExperimentRow, WireExperimentRows, WireGradeRow, WireHeatmap, WireHub,
  WireCellGrades, WireMatch, WireMatcher, WireMonitor, WireMonitorPage, WireMonitors, WireProbeRow, WireProbes, WireQualityEvent, WireSessionQualityView, WireTally,
  WireBenchmarkPage, WireCellPage, WireEnvBody, WireRunView, WireTrigger, WireWindow,
} from './qualityWire';
import { headFactsOf, rev } from './words';

/* The words the views share. */

/** The app's views' root: the edge's rule for a module's views. */
const MODULE = 'quality';
const root = (app: string) => `/v1/admin/apps/${encodeURIComponent(app)}/view/${MODULE}`;

/** The page's windows on the wire: the month is `1m` there. */
const WIRE_WINDOW: Record<QualityWindow, WireWindow['name']> = { '24h': '24h', '7d': '7d', '30d': '1m' };
/** The wire's window as the page names it (72h and 14d have no page word: the nearest wider one). */
export function windowOf(w: WireWindow['name']): QualityWindow {
  return w === '24h' ? '24h' : w === '72h' || w === '7d' ? '7d' : '30d';
}

/**
 * The head a Quality page draws. The quality views carry neither the app's
 * state nor its default ingress (both are the app's Overview's), so the head
 * is the app's name and the environment the view names (`env`).
 */
export const headOf = (app: string, w: WireEnvBody): QualityHead => ({ name: app, environment: w.env });

/** An eval's version as the pages write it: `v3`. */
export const version = (n: number): string => `v${n}`;

/** A Go duration string (domain.Duration: `24h0m0s`, `90m0s`, `1.5s`) in milliseconds; 0 when it is none. */
export function durationMs(d: string | undefined): number {
  if (!d) return 0;
  const unit: Record<string, number> = { h: 3_600_000, m: 60_000, s: 1_000, ms: 1, us: 0.001, 'µs': 0.001, ns: 0.000001 };
  let ms = 0;
  for (const [, n, u] of d.matchAll(/([0-9.]+)(h|ms|m|s|us|µs|ns)/g)) ms += Number(n) * (unit[u!] ?? 0);
  return Math.round(ms);
}

export const meanN = (g: { mean: number; n: number } | undefined | null): MeanN | null => (g && g.n > 0 ? { mean: g.mean, n: g.n } : null);

/** A session as a list names it: the views carry no external id, so its label is its id. */
const sessionOf = (id: string) => ({ id, label: id });

/* An eval's structure. */

export function whenOf(c: WireCondition): When {
  if (c.actor_ran) return { kind: 'actor_ran', actor: c.actor_ran.definition };
  if (c.tool_called) return { kind: 'tool_called', tool: c.tool_called.name };
  if (c.message_arrived) return { kind: 'message_arrived', message: c.message_arrived.kind, root: c.message_arrived.root };
  if (c.cap_fired) return { kind: 'cap_fired' };
  if (c.session_closed) return { kind: 'session_closed' };
  if (c.label_set) return { kind: 'label_set', key: c.label_set.key, ...(c.label_set.value !== undefined && c.label_set.value !== '' ? { value: c.label_set.value } : {}) };
  if (c.and) return { kind: 'and', of: c.and.map(whenOf) };
  if (c.or) return { kind: 'or', of: c.or.map(whenOf) };
  if (c.not) return { kind: 'not', of: whenOf(c.not) };
  return { kind: 'session_closed' };
}

export function matcherOf(m: WireMatcher): Matcher {
  const w = m.window;
  const window: JudgedWindow = w?.extend === 'subtree' ? { kind: 'subtree' } : w?.extend === 'steps' ? { kind: 'steps', n: w.steps ?? 0 } : w?.extend === 'close' ? { kind: 'to_close' } : { kind: 'natural' };
  const c = m.context;
  const context: JudgeContext = c?.actor ? { kind: 'actor_only' } : c?.turns ? { kind: 'last_turns', n: c.turns } : { kind: 'before' };
  return { when: whenOf(m.when), window, context, once: Boolean(m.once) };
}

/** A check as its own label (check.Check.Label: the name it was given, else what it reads). */
export function checkOf(c: WireCheck): Check {
  if (c.name) return { kind: 'named', says: c.name };
  const not = c.not ? 'not ' : '';
  switch (c.slot) {
    case 'consumed': return { kind: 'named', says: `${not}consumed ${c.kind ?? 'a message'}${c.from ? ` from ${c.from}` : ''}` };
    case 'recorded': return { kind: 'named', says: c.call ? `${not}recorded ${c.call}` : `${not}recorded text ${c.text ?? ''}` };
    case 'sent': return { kind: 'named', says: `${not}sent ${c.kind ?? 'a message'}${c.to ? ` to ${c.to}` : ''}${c.match ? ` matching ${c.match}` : ''}${c.once ? ' once' : ''}` };
    case 'recovered': return { kind: 'named', says: c.not ? 'never faulted' : 'recovered' };
    case 'state': return { kind: 'named', says: c.hash ? `the state's hash is the ${c.hash}'s` : `${not}state ${c.path ?? ''} is ${JSON.stringify(c.equals)}` };
    case 'meter': return { kind: 'named', says: `${c.counter ?? 'a counter'} at most ${c.max ?? 0}` };
  }
  return { kind: 'named', says: c.slot };
}

/** The judge: the shipped grader when the eval names no agent (quality.Grader, arbor-quality's). */
export function judgeOf(j: { agent: string; rubric?: string; score?: string }): Judge {
  const grade = j.score || 'score';
  return { agent: j.agent || 'arbor-quality:grader', rubric: j.rubric ?? '', scores: [grade], grade };
}

export function triggerOf(t: WireTrigger): Trigger {
  switch (t.kind) {
    case 'after': return { kind: 'after', ms: durationMs(t.duration) };
    case 'quiet': return { kind: 'quiet', ms: durationMs(t.duration) };
    case 'at_close': return { kind: 'at_close' };
    default: return { kind: 'on_match' };
  }
}

/* A grade as the lists show it. */

export function gradeOf(eval_: string, g: WireGradeRow): Grade {
  return {
    id: g.key,
    eval: eval_,
    version: version(g.version),
    at: g.matched_at,
    session: sessionOf(g.session),
    revision: rev(g.revision),
    slice: { from: g.slice.from, to: g.slice.to },
    scalar: g.value,
    measures: Object.entries(g.measures ?? {}).map(([name, value]) => ({ name, value })),
    cost: g.cost_micros,
    ...(g.source.kind === 'monitor' && g.source.monitor ? { monitor: g.source.monitor } : {}),
    ...(g.slice.partial ? { partial: true } : {}),
  };
}

/* view/quality: the hub. */

const EVENT: Record<string, { tone: QualityEvent['tone']; action: string }> = {
  below_threshold: { tone: 'bad', action: 'Open the eval' },
  clipped: { tone: 'warn', action: 'Open the monitor' },
  due_growing: { tone: 'warn', action: 'Open the monitor' },
  off_with_dependents: { tone: 'warn', action: 'Open the monitor' },
  run_done: { tone: 'note', action: 'Read the run' },
  holdout_done: { tone: 'note', action: 'Read the confirmation' },
  run_failed: { tone: 'bad', action: 'Open the experiment' },
  benchmark_red: { tone: 'bad', action: 'Open the benchmark' },
  probe_done: { tone: 'note', action: 'Open the probes' },
};

/** The page that owns an event (a console path under the app). */
function eventPath(app: string, e: WireQualityEvent): string {
  const a = `/apps/${encodeURIComponent(app)}/quality`;
  const id = encodeURIComponent(e.id);
  switch (e.component) {
    case 'eval': return `${a}/evals/${id}`;
    case 'monitor': return `${a}/monitors/${id}`;
    case 'experiment': return `${a}/experiments/${id}`;
    case 'benchmark': return `${a}/benchmarks/${id}`;
    default: return `${a}/probes`;
  }
}

const SPEND_COMPONENT = { monitors: 'monitors', experiment_runs: 'experiment_runs', holdout_runs: 'confirmations', benchmark_runs: 'benchmark_runs', probes: 'probes', on_demand: 'on_demand' } as const;

export function qualityHubOf(app: string, w: WireHub): QualityHubView {
  const c = w.counts;
  return {
    asOf: w.window.until,
    head: headOf(app, w),
    new: c.evals.count === 0,
    events: w.events.map((e) => ({
      component: e.component,
      kind: e.kind,
      tone: EVENT[e.kind]?.tone ?? 'note',
      what: e.text,
      since: e.at,
      routes: { open: eventPath(app, e) },
      action: EVENT[e.kind]?.action ?? 'Open',
    })),
    components: {
      evals: { count: c.evals.count, failing: c.evals.failing },
      monitors: { on: c.monitors.on, graded: c.monitors.graded_week, clipped: c.monitors.clipped_week },
      experiments: { open: c.experiments.open, awaitingRun: c.experiments.awaiting_run, ready: c.experiments.ready },
      benchmarks: { revision: rev(c.benchmarks.revision), green: c.benchmarks.good, yellow: c.benchmarks.acceptable, red: c.benchmarks.poor, notRun: c.benchmarks.not_run, running: c.benchmarks.running },
      probes: { recent: c.probes.recent },
    },
    spend: { byComponent: w.spend.map((x) => ({ component: SPEND_COMPONENT[x.component], spent: x.micros, prior: x.prior_micros })) },
  };
}

/* view/quality/evals: the matrix. */

export function evalsMatrixOf(app: string, w: WireEvalsMatrix): EvalsMatrixView {
  const tierRank = { failing: 0, not_run: 1, passing: 2 } as const;
  const rows: EvalRow[] = w.rows.map((r) => {
    const n = r.cells.reduce((a, c) => a + c.grade.n, 0);
    const spent = r.cells.reduce((a, c) => a + c.cost_micros, 0);
    // the row's tier: failing on any live revision, else not run (no monitor), else passing
    const tier = r.cells.some((c) => c.tier === 'failing') ? 'failing' : r.monitors.length === 0 ? 'not_run' : 'passing';
    return {
      name: r.eval,
      version: version(r.version),
      threshold: r.threshold,
      readableN: r.readable_n,
      tier,
      cells: r.cells.map((c) => ({ revision: rev(c.revision), cell: meanN(c.grade) })),
      costPerGrade: n > 0 ? Math.round(spent / n) : 0,
      spendWeek: spent,
      monitors: r.monitors.length,
      ...(r.experiment_open ? { experiment: {} } : {}),
    };
  });
  rows.sort((a, b) => tierRank[a.tier] - tierRank[b.tier] || a.name.localeCompare(b.name));
  return {
    asOf: w.window.until,
    head: headOf(app, w),
    window: windowOf(w.window.name),
    revisions: w.revisions.map((r) => ({ revision: rev(r.revision), ingresses: r.ingresses })),
    rows,
  };
}

/* view/quality/evals/{eval}/grades: the matrix's cell. */

export function evalGradesOf(w: WireCellGrades): EvalGradesView {
  return {
    asOf: w.as_of,
    eval: w.eval,
    revision: rev(w.revision),
    window: windowOf(w.window.name),
    cell: meanN(w.cell),
    threshold: w.threshold,
    readableN: w.readable_n,
    grades: w.items.map((g) => ({ ...gradeOf(w.eval, g), checks: { passed: g.checks.passed, failed: g.checks.failed } })),
    ...(w.next ? { next: w.next } : {}),
  };
}

/* view/quality/evals/{eval}: the eval. */

const CHANGED: Record<string, string> = { note: 'the note', matcher: 'the matcher', checks: 'the checks', judge: 'the judge', rule: 'the grade rule', threshold: 'the threshold', readable_n: 'the readable count' };

/** A version's change in a line, from the fields that differ from the version before. */
export function changeLine(first: boolean, changed: readonly string[]): string {
  if (first) return 'first version';
  if (changed.length === 0) return 'no field changed';
  const xs = changed.map((f) => CHANGED[f] ?? f);
  return `changed ${xs.length <= 1 ? xs[0] : `${xs.slice(0, -1).join(', ')} and ${xs[xs.length - 1]}`}`;
}

/** A revision's identity colour (--lane-1 … --lane-8), fixed per revision. */
const laneOf = (revision: number) => ((revision - 1) % 8 + 8) % 8 + 1;

export function evalViewOf(app: string, w: WireEvalPage): EvalView {
  const e = w.eval;
  const bucketMs = durationMs(w.bucket) || 86_400_000;
  const since = Date.parse(w.window.since);
  const start = Math.floor(since / bucketMs) * bucketMs;
  const buckets = Math.max(1, Math.floor((Date.parse(w.window.until) - start) / bucketMs) + 1);
  const index = (at: string) => Math.min(buckets - 1, Math.max(0, Math.floor((Date.parse(at) - start) / bucketMs)));
  const trendOf = (pick: (p: WireEvalPage['trend'][number]) => { mean: number; n: number } | undefined): Trend => ({
    start: new Date(start).toISOString(),
    bucketMs,
    buckets,
    series: w.revisions.map((r) => {
      const points: (MeanN | null)[] = Array.from({ length: buckets }, () => null);
      for (const p of w.trend) if (p.revision === r.revision) points[index(p.bucket)] = meanN(pick(p));
      return { revision: rev(r.revision), lane: laneOf(r.revision), points };
    }),
  });
  const measureNames = [...new Set(w.trend.flatMap((p) => Object.keys(p.measures ?? {})))].sort();
  // the window's figures per live revision, summed from its buckets
  const live = w.revisions.map((r) => {
    let n = 0;
    let sum = 0;
    for (const p of w.trend) if (p.revision === r.revision) { n += p.grade.n; sum += p.grade.mean * p.grade.n; }
    return { revision: rev(r.revision), cell: n > 0 ? { mean: sum / n, n } : null };
  });
  const graded = w.trend.reduce((a, p) => a + p.grade.n, 0);
  const cost = w.trend.reduce((a, p) => a + p.cost_micros, 0);
  const versions = [...w.versions].reverse();
  const ticks = w.versions.filter((v, i) => v.in_window && i > 0).map((v) => {
    const i = w.versions.indexOf(v);
    return { bucket: index(v.at), from: version(w.versions[i - 1]!.version), to: version(v.version) };
  });
  return {
    asOf: w.window.until,
    head: headOf(app, w),
    eval: {
      name: e.name,
      version: version(e.version),
      ...(e.created_by ? { author: e.created_by } : {}),
      at: e.created_at,
      ...(e.note ? { note: e.note } : {}),
      definition: {
        matcher: matcherOf(e.matcher),
        checks: (e.checks ?? []).map(checkOf),
        ...(e.judge ? { judge: judgeOf(e.judge) } : {}),
        rule: { kind: 'checks_gate_judge_scores' },
        threshold: e.threshold,
        readableN: e.readable_n,
      },
    },
    versions: versions.map((v) => ({ version: version(v.version), at: v.at, ...(v.by ? { by: v.by } : {}), change: changeLine(v.version === w.versions[0]?.version, v.changed) })),
    live,
    trend: { ...trendOf((p) => p.grade), ticks },
    measures: measureNames.map((name) => ({ name, trend: trendOf((p) => p.measures?.[name]) })),
    spend: { week: w.week.micros, prior: w.week.prior_micros, perGrade: graded > 0 ? Math.round(cost / graded) : 0 },
    usedBy: {
      monitors: w.monitors.map((m) => ({ name: m.id, on: m.on, sample: { rate: m.sample.rate, ceilingPerHour: m.sample.ceiling ?? 0 }, trigger: triggerOf(m.trigger) })),
      experiments: w.experiments.map((x) => ({ id: x.id, question: x.question })),
      benchmarks: w.benchmarks.map((b) => ({ id: b, name: b })),
    },
    recent: w.recent.items.map((g) => gradeOf(e.name, g)),
  };
}

/* view/quality/monitors and view/quality/monitors/{id}. */

export function monitorOf(m: WireMonitor): Monitor {
  const f = m.filter;
  return {
    name: m.id,
    on: m.on,
    filter: {
      ingresses: f.ingress ? [f.ingress] : [],
      ...(f.revision ? { revisions: [rev(f.revision)] } : {}),
      ...(f.partition ? { partition: f.partition } : {}),
      ...(f.labels && Object.keys(f.labels).length > 0 ? { labels: Object.entries(f.labels).map(([key, value]) => ({ key, value })) } : {}),
    },
    sample: { rate: m.sample.rate, ceilingPerHour: m.sample.ceiling ?? 0 },
    evals: m.evals,
    trigger: triggerOf(m.trigger),
  };
}

const countsOf = (t: WireTally): MonitorCounts => ({ matched: t.matched, graded: t.graded, clipped: t.clipped, due: t.due, spend: t.spend_micros });

function monitorRowOf(m: WireMonitor, week: WireTally): MonitorRow {
  return { ...monitorOf(m), week: countsOf(week) };
}

export function monitorsViewOf(app: string, w: WireMonitors, asOf: string): MonitorsView {
  return {
    asOf,
    head: headOf(app, w),
    totals: {
      spend: w.items.reduce((a, x) => a + x.week.spend_micros, 0),
      graded: w.items.reduce((a, x) => a + x.week.graded, 0),
      due: w.items.reduce((a, x) => a + x.due_now, 0),
    },
    unmonitored: w.unmonitored,
    monitors: w.items.map((x) => monitorRowOf(x.monitor, x.week)),
  };
}

/** Why a due match waits, from its trigger: after since the match; quiet since the session's last row (its due time less the quiet span); at close. */
export function dueOf(x: WireMatch): DueItem {
  const reason: DueItem['reason'] = x.trigger.kind === 'quiet' && x.due_at
    ? { kind: 'quiet', since: new Date(Date.parse(x.due_at) - durationMs(x.trigger.duration)).toISOString() }
    : x.trigger.kind === 'at_close' || !x.due_at
      ? { kind: 'at_close' }
      : { kind: 'after', since: x.matched_at };
  return { session: sessionOf(x.session), eval: x.eval, ...(x.due_at ? { dueAt: x.due_at } : {}), reason };
}

export function monitorViewOf(app: string, w: WireMonitorPage, asOf: string): MonitorView {
  const sum = (k: keyof WireTally) => w.days.slice(-7).reduce((a, d) => a + d[k], 0);
  const week: WireTally = { matched: sum('matched'), clipped: sum('clipped'), sampled_out: sum('sampled_out'), due: sum('due'), graded: sum('graded'), spend_micros: sum('spend_micros') };
  const today = w.days[w.days.length - 1];
  const graded = w.recent.items[0];
  return {
    asOf,
    head: headOf(app, w),
    monitor: {
      ...monitorRowOf(w.monitor, week),
      clippedDays: w.days.slice(-7).filter((d) => d.clipped > 0).length,
      spendToday: today?.spend_micros ?? 0,
      ...(graded ? { lastGraded: graded.matched_at } : {}),
    },
    days: w.days.map((d) => ({ day: d.day, ...countsOf(d) })),
    perEval: w.evals.map((e) => ({ eval: e.eval, cell: meanN(e.grade) })),
    due: [...w.due].sort((a, b) => (a.due_at ?? '￿').localeCompare(b.due_at ?? '￿')).map(dueOf),
    // a monitor's grade's key is prefixed with its eval: `<eval>/<session>/…`
    recent: w.recent.items.map((g) => gradeOf(g.key.slice(0, g.key.indexOf('/')), g)),
  };
}

/* view/quality/experiments. */

/** Where an experiment stands, from its status, its current candidate and its runs. */
export function stageOf(x: WireExperimentRow): ExperimentStage {
  if (x.status === 'concluded') return 'concluded';
  if (x.confirmed) return 'ready';
  if (!x.current || x.current.status === 'proposed' || !x.latest) return 'awaiting_run';
  return 'to_read';
}

export function experimentRowOf(x: WireExperimentRow): ExperimentRow {
  return {
    id: x.id,
    question: x.question,
    base: rev(x.base),
    stage: stageOf(x),
    opened: x.created_at,
    ...(x.current ? { current: { id: x.current.name, keys: x.current.keys.length } } : {}),
    dropped: x.dropped,
    cases: { total: x.cases },
    ...(x.latest ? { latest: { run: x.latest.run, best: x.latest.candidate, delta: x.latest.mean_delta, better: x.latest.better, of: x.latest.of } } : {}),
    ...(x.confirmed ? { confirmed: {} } : {}),
    spend: x.cost_micros,
    ...(x.conclusion ? {
      conclusion: {
        ...(x.conclusion.candidate ? { candidate: x.conclusion.candidate } : {}),
        at: x.conclusion.at,
        outcome: x.conclusion.outcome === 'promoted' ? 'promoted' as const : 'abandoned' as const,
      },
    } : {}),
  };
}

export function experimentsViewOf(app: string, w: WireExperimentRows, asOf: string): ExperimentsView {
  const rows = w.items.map(experimentRowOf);
  // newest first, the concluded last
  rows.sort((a, b) => Number(a.stage === 'concluded') - Number(b.stage === 'concluded') || b.opened.localeCompare(a.opened));
  return {
    asOf,
    head: headOf(app, w),
    totals: {
      open: rows.filter((x) => x.stage !== 'concluded').length,
      awaitingRun: rows.filter((x) => x.stage === 'awaiting_run').length,
      ready: rows.filter((x) => x.stage === 'ready').length,
      concluded: rows.filter((x) => x.stage === 'concluded').length,
    },
    experiments: rows,
  };
}

/* view/quality/experiments/{id}: the experiment. */

type WireReportRun = NonNullable<WireExperimentReport['latest']>;

/** A Go duration (domain.Duration: `720h0m0s`) in whole days; absent when it is none. */
const daysOf = (d: unknown): number | undefined => {
  const ms = typeof d === 'string' ? durationMs(d) : 0;
  return ms > 0 ? Math.round(ms / 86_400_000) : undefined;
};

/** A run's grid as the scorecard: rows the deciding evals (heaviest first), columns its arms without the dropped candidates. */
export function scorecardOf(r: WireReportRun, number: number, decides: readonly DecidingEval[], hidden: ReadonlySet<string>): Scorecard {
  const arms = r.arms.filter((a) => !(a.candidate && hidden.has(a.candidate))).map((a) => a.arm);
  const evals = decides.length > 0 ? decides.map((d) => d.eval) : [...new Set(r.grid.map((g) => g.eval))];
  return {
    run: number,
    rows: evals.map((ev) => ({
      eval: ev,
      cells: arms.map((arm): ScoreCell => {
        const g = r.grid.find((x) => x.eval === ev && x.arm === arm);
        return {
          arm,
          cell: meanN(g?.grade),
          ...(g?.delta !== undefined ? { delta: g.delta } : {}),
          measures: Object.entries(g?.measures ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([name, m]) => ({ name, cell: meanN({ mean: m.mean, n: m.count }) })),
        };
      }),
    })),
    cost: r.arms.filter((a) => arms.includes(a.arm)).map((a) => ({ arm: a.arm, cost: a.cost_micros })),
  };
}

/** A run's verdict (the module's delta): the best-ranked candidate, its mean delta over the deciding evals, better on k of n. */
export function verdictOf(r: WireReportRun, evals: readonly string[]): { best: string; delta: number; better: number; of: number } | undefined {
  const best = [...r.arms].filter((a) => a.candidate).sort((a, b) => (a.rank ?? Infinity) - (b.rank ?? Infinity))[0];
  if (!best) return undefined;
  const ds = r.grid.filter((g) => g.arm === best.arm && evals.includes(g.eval) && g.delta !== undefined).map((g) => g.delta!);
  if (ds.length === 0) return undefined;
  return { best: best.arm, delta: Math.round((ds.reduce((a, d) => a + d, 0) / ds.length) * 10_000) / 10_000, better: ds.filter((d) => d > 0).length, of: ds.length };
}

/**
 * The experiment from its report (view/quality/experiments/{id}) and, for the
 * gather's new matches, its cases view (…/cases). The cases themselves are not
 * mapped (a case row carries no number, no slice and no grade value), so
 * `cases` is absent. Runs are numbered by their order in the experiment,
 * oldest first; a run's arms are the base and the candidates that name it.
 */
export function experimentViewOf(app: string, w: WireExperimentReport, cases: WireExperimentCases | undefined, asOf: string): ExperimentView {
  const e = w.experiment;
  const owner: QualityOwner = { kind: 'experiment', id: e.id, name: e.question };
  const ordered = [...w.runs].sort((a, b) => a.created_at.localeCompare(b.created_at));
  const numberOf = new Map(ordered.map((r, i) => [r.run, i + 1]));
  const dropped = new Set(w.candidates.filter((c) => c.status === 'dropped').map((c) => c.name));
  const weights = new Map((e.objective?.evals ?? []).map((t) => [t.eval, t.weight]));
  const names = e.evals?.length ? e.evals : e.objective?.evals.length ? e.objective.evals.map((t) => t.eval) : [...new Set(w.latest?.grid.map((g) => g.eval) ?? [])].sort();
  const decides: DecidingEval[] = names
    .map((ev) => ({ eval: ev, ...(weights.has(ev) ? { weight: weights.get(ev)! } : {}) }))
    .sort((a, b) => (b.weight ?? 0) - (a.weight ?? 0));
  const armsOf = (run: string) => (w.latest?.run === run ? w.latest.arms.map((a) => a.arm) : ['base', ...w.candidates.filter((c) => c.runs?.includes(run)).map((c) => c.name)]);
  const latestVerdict = w.latest ? verdictOf(w.latest, names) : undefined;
  const runs: RunSummary[] = [...ordered].reverse().map((r) => ({
    id: r.run,
    number: numberOf.get(r.run)!,
    owner,
    kind: r.holdout ? 'confirm' as const : 'run' as const,
    arms: armsOf(r.run),
    at: r.created_at,
    ...(r.created_by ? { by: r.created_by } : {}),
    status: r.status,
    cost: r.cost_micros,
    evalVersions: Object.entries(r.evals ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([ev, v]) => ({ eval: ev, version: version(v) })),
    versionsChanged: Boolean(r.differs),
    ...(w.latest?.run === r.run && latestVerdict ? { verdict: latestVerdict } : {}),
  }));
  const candidates: Candidate[] = w.candidates.map((c) => ({
    id: c.name,
    status: c.status,
    at: c.created_at,
    ...(c.created_by ? { by: c.created_by } : {}),
    ...(c.note ? { note: c.note } : {}),
    changes: changesOf(c.overlay),
    runs: (c.runs ?? []).map((id) => numberOf.get(id)).filter((n): n is number => n !== undefined),
    ...(c.best_delta !== undefined ? { best: c.best_delta } : {}),
  }));
  // the newest candidate not dropped, as the listing's row has it
  const current = [...w.candidates].reverse().find((c) => c.status !== 'dropped');
  const holdout = w.holdout[w.holdout.length - 1];
  const holdoutAt = holdout ? holdout.at ?? w.runs.find((r) => r.run === holdout.run)?.created_at : undefined;
  const stage: ExperimentView['experiment']['stage'] = e.status === 'concluded' ? 'concluded'
    : holdout ? 'ready'
      : !current || current.status === 'proposed' || !w.latest ? 'awaiting_run' : 'to_read';
  const g = e.gather;
  const days = daysOf(g?.window);
  const lastAt = g?.last_run ?? cases?.gather_last_run;
  return {
    asOf,
    head: headOf(app, w),
    experiment: {
      id: e.id,
      question: e.question,
      base: rev(e.base),
      stage,
      opened: e.created_at,
      ...(e.created_by ? { by: e.created_by } : {}),
      ...(current ? { current: { id: current.name, keys: Object.keys(current.overlay ?? {}).length } } : {}),
      live: w.candidates.filter((c) => c.status === 'proposed' || c.status === 'run').length,
      dropped: dropped.size,
      // the report counts no cases (the Cases page's view lists them)
      cases: {},
      ...(w.latest && latestVerdict ? { latest: { run: w.latest.run, number: numberOf.get(w.latest.run)!, ...(w.latest.at ? { at: w.latest.at } : {}), ...latestVerdict } } : {}),
      ...(holdout ? { confirmed: holdoutAt ? { at: holdoutAt } : {} } : {}),
      spend: w.runs.reduce((a, r) => a + r.cost_micros, 0),
      ...(e.conclusion ? {
        conclusion: {
          ...(e.conclusion.candidate ? { candidate: e.conclusion.candidate } : {}),
          at: e.conclusion.at,
          outcome: e.conclusion.outcome === 'promoted' ? 'promoted' as const : 'abandoned' as const,
        },
      } : {}),
      ...(g ? {
        gather: {
          eval: g.eval,
          bounds: {
            ...(days !== undefined ? { days } : {}),
            ...(g.revision ? { revisions: [rev(g.revision)] } : {}),
            ...(g.ingress ? { ingresses: [g.ingress] } : {}),
            ...(g.labels && Object.keys(g.labels).length > 0 ? { labels: Object.entries(g.labels).map(([key, value]) => ({ key, value })) } : {}),
          },
          ...(lastAt ? { lastAt } : {}),
          newSince: w.new_matches,
        },
      } : {}),
      decides,
      ...(e.objective?.cost_weight !== undefined ? { costWeight: e.objective.cost_weight } : {}),
    },
    candidates,
    ...(w.latest ? { scorecard: scorecardOf(w.latest, numberOf.get(w.latest.run) ?? 0, decides, dropped) } : {}),
    ...(holdout && holdoutAt ? { confirmation: { ...scorecardOf(holdout, numberOf.get(holdout.run) ?? 0, decides, new Set()), at: holdoutAt } } : {}),
    lineage: decides.map((d) => ({
      eval: d.eval,
      points: ordered.filter((r) => !r.holdout).flatMap((r) => w.lineage
        .filter((p) => p.run === r.run && p.eval === d.eval && p.base)
        .map((p) => ({ run: numberOf.get(r.run)!, baseline: p.base!.mean, best: p.best.mean, candidate: p.candidate }))),
    })),
    runs,
    // the gather's new matches by their session and position (the cases view names no more of them)
    matches: (cases?.matches ?? []).map((m) => ({ id: `${m.session}@${m.from}`, session: { id: m.session, label: m.session }, slice: { from: m.from } })),
  };
}

/* view/quality/benchmarks: the heat map. */

export const bandOf = (b: string | undefined) => (b === 'good' ? 'good' as const : b === 'acceptable' ? 'acceptable' as const : b === 'poor' ? 'below' as const : undefined);

export function benchmarksViewOf(app: string, w: WireHeatmap, asOf: string): BenchmarksView {
  return {
    asOf,
    head: headOf(app, w),
    benchmarks: w.rows.map((r) => ({ id: r.benchmark, name: r.benchmark, bands: r.bands })),
    // the serving revision is the latest label's (quality.Heatmap.Serving)
    revisions: w.revisions.map((r) => ({ revision: rev(r.revision), serving: r.serving ? ['latest'] : [] })),
    cells: w.rows.flatMap((r) => r.cells.map((c) => {
      const band = bandOf(c.band);
      return {
        benchmark: r.benchmark,
        revision: rev(c.revision),
        state: c.state === 'running' ? 'running' as const : c.state === 'done' ? 'done' as const : 'not_run' as const,
        ...(c.score && c.score.n > 0 ? { score: c.score.mean } : {}),
        ...(band ? { band } : {}),
        ...(c.run ? { run: c.run } : {}),
      };
    })),
  };
}

/* view/quality/runs/{run}: the run. */

/** A run's owner as the pages name it (the view gives its kind and id; a benchmark's id is its name). */
const runOwnerOf = (o: { kind: string; id: string }): QualityOwner => (o.kind === 'benchmark' ? { kind: 'benchmark', id: o.id, name: o.id } : { kind: 'experiment', id: o.id, name: o.id });

/** The run's head as the drawer's line (its number is its owner's list's; the run's view alone does not give it). */
export function runHeadOf(h: WireRunView['head'], arms: readonly string[]): RunView['run'] {
  return {
    id: h.id,
    owner: runOwnerOf(h.owner),
    kind: h.holdout ? 'confirm' : 'run',
    arms: [...arms],
    at: h.created_at,
    ...(h.created_by || h.started_by ? { by: (h.created_by || h.started_by)! } : {}),
    status: h.status,
    progress: { done: h.progress.done, of: h.progress.cells },
    cost: h.cost_micros,
    evalVersions: Object.entries(h.evals ?? {}).sort(([a], [b]) => a.localeCompare(b)).map(([ev, v]) => ({ eval: ev, version: version(v) })),
  };
}

export function runViewOf(w: WireRunView, asOf: string): RunView {
  const f = w.footer;
  const base = f.arms.find((a) => a.baseline);
  const scoreOf = (a: (typeof f.arms)[number]) => a.objective ?? a.score?.mean;
  const footer: RunView['footer'] = f.owner === 'benchmark' && f.bands
    ? {
      kind: 'scores',
      bands: { good: f.bands.good, acceptable: f.bands.acceptable },
      arms: f.arms.map((a) => {
        const band = bandOf(a.band);
        return { arm: a.arm, ...(a.score && a.score.n > 0 ? { score: a.score.mean } : {}), ...(band ? { band } : {}), cost: a.cost_micros };
      }),
    }
    : {
      kind: 'ranking',
      arms: f.arms.filter((a) => scoreOf(a) !== undefined).map((a, i) => ({
        arm: a.arm,
        score: scoreOf(a)!,
        delta: base && scoreOf(base) !== undefined ? Math.round((scoreOf(a)! - scoreOf(base)!) * 10_000) / 10_000 : 0,
        cost: a.cost_micros,
        rank: a.rank ?? (f.ranked ? f.ranked.indexOf(a.arm) + 1 : i + 1),
      })),
    };
  const run = runHeadOf(w.head, w.arms.map((a) => a.name));
  const scores = footer.kind === 'scores' ? footer.arms.filter((a) => a.score !== undefined).map((a) => ({ arm: a.arm, score: a.score! })) : [];
  // fired: per replay, the evals it graded, of those plus the ones that matched the original and not it
  let fired = 0;
  let of = 0;
  for (const c of w.cells) {
    if (c.failed) continue;
    const n = new Set(c.grades.map((g) => g.eval)).size;
    fired += n;
    of += n + c.unfired.length;
  }
  return {
    asOf,
    run: { ...run, ...(scores.length > 0 ? { scores } : {}) },
    cases: w.cases.map((id) => ({ id })),
    cells: w.cells.map((c) => ({
      case: c.case,
      arm: c.arm,
      grades: c.grades.map((g) => ({ eval: g.eval, scalar: g.value })),
      didNotFire: c.unfired,
      cost: c.cost_micros,
      ...(c.failed ? { failed: c.end_reason ? { reason: c.end_reason } : {} } : {}),
    })),
    footer,
    fired: { fired, of },
  };
}

/* view/quality/runs/{run}/{case}/{arm}: the cell. */

type WireTranscript = NonNullable<WireCellPage['transcripts']['arm']>;

/** A judge's transcript line (`[1301] front (care.…) step 2 (ends its turn): consumed …`): its position, who, what. */
const TRANSCRIPT_LINE = /^\[(\d+)\] (\S+) \([^)]*\) step \d+[^:]*: (.*)$/;

/**
 * A reading's lines: its steps where the session is kept (position, actor,
 * the step's summary or its slots), else the transcript the row kept, read a
 * line a step, the part judged marked between the module's two rulers.
 */
export function linesOf(t: WireTranscript | null): CaseLine[] {
  if (!t) return [];
  if (t.steps.length > 0) {
    return t.steps.map((st) => ({ step: st.pos, who: st.actor, text: st.summary?.trim() || [...st.consumed, ...st.recorded, ...st.sent].join(' · '), window: st.pos > t.point }));
  }
  const out: CaseLine[] = [];
  let inside = false;
  for (const line of (t.text ?? '').split('\n')) {
    if (line.startsWith('=== The part to judge begins')) { inside = true; continue; }
    if (line.startsWith('=== ')) { inside = false; continue; }
    const m = TRANSCRIPT_LINE.exec(line);
    if (m) out.push({ step: Number(m[1]), who: m[2]!, text: m[3]!, window: inside });
  }
  return out;
}

/** A case row as the cell's drawer reads it: its name, session, fork point as the slice's start, who kept it and when, its role. */
export function caseRowOf(c: WireCellPage['case'], owner: QualityOwner): CellView['case'] {
  return {
    id: c.id,
    name: c.name,
    owner,
    role: c.holdout ? 'confirmation' : 'tuning',
    regression: Boolean(c.regression),
    ...(c.session ? { session: { id: c.session, label: c.session } } : {}),
    ...(c.slice ? { slice: { from: c.slice.from, to: c.slice.to } } : {}),
    at: c.created_at,
    ...(c.created_by ? { by: c.created_by } : {}),
    ...(c.source?.probe ? { foundBy: { kind: 'probe' as const, probe: c.source.probe } } : {}),
  };
}

export function cellViewOf(w: WireCellPage, asOf: string): CellView {
  const owner = runOwnerOf(w.head.owner);
  const graded = w.grades.reduce((a, g) => a + g.cost_micros, 0);
  const divergence = w.first_divergence ?? w.compare?.first_difference;
  return {
    asOf,
    run: { id: w.head.id, owner },
    case: caseRowOf(w.case, owner),
    arm: w.arm.name,
    baseline: w.baseline,
    ...(divergence !== undefined ? { divergence } : {}),
    columns: { baseline: linesOf(w.transcripts.baseline), arm: linesOf(w.transcripts.arm), original: linesOf(w.transcripts.original) },
    grades: w.grades.map((g) => ({
      eval: g.eval,
      version: version(g.version),
      scalar: g.value,
      measures: Object.entries(g.measures ?? {}).map(([name, value]) => ({ name, value })),
      checks: { passed: g.checks.filter((c) => c.status === 'pass').length, failed: g.checks.filter((c) => c.status === 'fail').map((c) => c.name) },
      ...(g.judge?.reason ? { reasoning: g.judge.reason } : g.error ? { reasoning: `The grade could not be taken: ${g.error}.` } : {}),
      cost: g.cost_micros,
    })),
    // the replay's own spend and its judges', as the run's grid counts a cell
    cost: (w.replay.meter?.cost_micros ?? 0) + graded,
  };
}

/* view/quality/benchmarks/{name}: the benchmark. */

/**
 * The benchmark: its note and bands, the evals its history names (their lines
 * are not on the view), the history by revision newest first, its case rows,
 * and its runs numbered in order (oldest first), each with its score per
 * revision from the history.
 */
export function benchmarkViewOf(app: string, w: WireBenchmarkPage, asOf: string): BenchmarkView {
  const b = w.benchmark;
  const owner: QualityOwner = { kind: 'benchmark', id: b.name, name: b.name };
  const evals = [...new Set(w.history.flatMap((h) => h.evals.map((e) => e.eval)))].sort();
  const ordered = [...w.runs].sort((x, y) => x.created_at.localeCompare(y.created_at));
  const numberOf = new Map(ordered.map((r, i) => [r.id, i + 1]));
  return {
    asOf,
    head: headOf(app, w),
    benchmark: {
      id: b.name,
      name: b.name,
      bands: { good: b.bands.good, acceptable: b.bands.acceptable },
      cases: w.cases.length,
      ...(b.note ? { note: b.note } : {}),
      everyRevision: Boolean(b.every_revision),
      ...(b.updated_by ? { by: b.updated_by } : {}),
      at: b.updated_at,
    },
    evals: evals.map((ev) => ({ eval: ev })),
    history: [...w.history].sort((x, y) => y.revision - x.revision).map((h) => {
      const band = bandOf(h.band);
      return {
        revision: rev(h.revision),
        ...(h.score && h.score.n > 0 ? { score: h.score.mean } : {}),
        ...(band ? { band } : {}),
        perEval: evals.map((ev) => ({ eval: ev, cell: meanN(h.evals.find((e) => e.eval === ev)?.grade) })),
        cost: h.cost_micros,
        ...(h.run ? { run: h.run } : {}),
      };
    }),
    cases: w.cases.map((c) => caseRowOf(c, owner)),
    runs: [...ordered].reverse().map((r): RunSummary => {
      const scores = w.history.filter((h) => h.run === r.id && h.score && h.score.n > 0).sort((x, y) => x.revision - y.revision).map((h) => ({ arm: rev(h.revision), score: h.score!.mean }));
      return {
        id: r.id,
        number: numberOf.get(r.id)!,
        owner,
        kind: r.holdout ? 'confirm' : 'run',
        arms: r.arms,
        at: r.created_at,
        ...(r.created_by ? { by: r.created_by } : {}),
        status: r.status,
        progress: { done: r.done, of: r.cells },
        cost: r.cost_micros,
        ...(scores.length > 0 ? { scores } : {}),
      };
    }),
  };
}

/* view/quality/probes. */

/** An overlay's keys as the change's lines: the key and the value it sets (the base's value is not on the row). */
export function changesOf(overlay: Record<string, unknown> | undefined): OverlayChange[] {
  return Object.keys(overlay ?? {}).sort().map((key) => {
    const v = overlay![key];
    return { key, to: typeof v === 'string' ? v : JSON.stringify(v) };
  });
}

/** A case's owner as the pages name it (the views give its id; a benchmark's id is its name). */
export const ownerOf = (k: { experiment?: string; benchmark?: string }): QualityOwner =>
  (k.benchmark ? { kind: 'benchmark', id: k.benchmark, name: k.benchmark } : { kind: 'experiment', id: k.experiment ?? '', name: k.experiment ?? '' });

export function probeRowOf(p: WireProbeRow): ProbeRow {
  const kept = p.kept[0];
  return {
    id: p.id,
    ...(p.created_by ? { by: p.created_by } : {}),
    at: p.created_at,
    status: p.status === 'done' ? 'done' : p.status === 'failed' || p.status === 'cancelled' ? 'failed' : 'running',
    session: sessionOf(p.session),
    position: p.at,
    revision: rev(p.revision),
    changes: changesOf(p.overlay),
    cost: p.cost_micros,
    kept: kept ? { kind: 'case', owner: ownerOf(kept), case: kept.case } : null,
  };
}

export function probesViewOf(app: string, w: WireProbes, asOf: string): ProbesView {
  return { asOf, head: headOf(app, w), probes: w.items.map(probeRowOf) };
}

/* view/quality on a session (GET /v1/apps/{app}/sessions/{id}/view/quality). */

/** A match not graded, as the page reads it: why (sampled out, clipped, due) and when it is due. */
export function ungradedOf(x: WireMatch): UngradedMatch | undefined {
  const reason = x.status === 'sampled_out' || x.status === 'clipped' || x.status === 'due' ? x.status : undefined;
  if (!reason) return undefined;
  return { eval: x.eval, slice: { from: x.slice.from, to: x.slice.to }, monitor: x.monitor, reason, ...(x.due_at ? { dueAt: x.due_at } : {}) };
}

export function sessionQualityOf(w: WireSessionQualityView): SessionQualityView {
  const q = w.quality;
  const head = headFactsOf(w.head, w.labels);
  const session = { id: w.head.id, label: w.head.external_id ?? w.head.id };
  // a session runs one revision: its grades are on the head's
  const revision = rev(w.head.revision);
  const grades = [...q.grades].reverse().map((g) => {
    const reasoning = g.reason || (g.error ? `The grade could not be taken: ${g.error}.` : '');
    return {
      id: g.id,
      eval: g.eval,
      version: version(g.version),
      at: g.matched_at,
      session,
      revision,
      slice: { from: g.slice.from, to: g.slice.to },
      scalar: g.value,
      measures: Object.entries(g.measures ?? {}).map(([name, value]) => ({ name, value })),
      cost: g.cost_micros,
      ...(g.monitor ? { monitor: g.monitor } : {}),
      ...(g.slice.partial ? { partial: true } : {}),
      threshold: g.threshold,
      ...(reasoning ? { reasoning } : {}),
    };
  });
  const cases: SessionCase[] = q.cases.map((c) => ({
    id: c.case,
    ...(c.number > 0 ? { number: c.number } : {}),
    name: c.name,
    owner: ownerOf(c),
    session,
    ...(c.slice ? { slice: { from: c.slice.from, to: c.slice.to } } : {}),
    runs: c.runs.map((r) => ({ id: r.id, number: r.number })),
  }));
  const r = q.replay;
  const replay = r ? {
    run: r.run,
    runNumber: r.run_number,
    owner: { kind: r.owner.kind, id: r.owner.id },
    case: r.case,
    ...(r.case_number ? { caseNumber: r.case_number } : {}),
    arm: r.arm,
    ...(r.repeat ? { repeat: r.repeat } : {}),
  } : undefined;
  const holders: QualityOwner[] = [];
  for (const c of cases) if (!holders.some((h) => h.kind === c.owner.kind && h.id === c.owner.id)) holders.push(c.owner);
  return {
    asOf: w.as_of,
    head,
    labels: w.labels,
    steps: { count: w.steps.count },
    app: w.head.app,
    grades,
    ungraded: [...q.not_graded, ...q.due].map(ungradedOf).filter((u): u is UngradedMatch => u !== undefined),
    evals: q.evals,
    probes: q.probes.map(probeRowOf),
    cases,
    holders,
    ...(replay ? { replay } : {}),
  };
}

/* The loaders. The list views carry no instant of their own: as of the read. */

const now = () => new Date().toISOString();

export async function qualityHub(app: string): Promise<QualityHubView> {
  return qualityHubOf(app, await api<WireHub>(root(app)));
}

export async function evalsMatrix(app: string, window: QualityWindow): Promise<EvalsMatrixView> {
  return evalsMatrixOf(app, await api<WireEvalsMatrix>(`${root(app)}/evals?window=${WIRE_WINDOW[window]}`));
}

/** The page names a revision `r3`; the route takes its number. */
const revisionNumber = (r: string) => r.replace(/^r/, '');

export async function evalGrades(app: string, ev: string, revision: string, window: QualityWindow): Promise<EvalGradesView> {
  const q = `revision=${encodeURIComponent(revisionNumber(revision))}&window=${WIRE_WINDOW[window]}&limit=50`;
  return evalGradesOf(await api<WireCellGrades>(`${root(app)}/evals/${encodeURIComponent(ev)}/grades?${q}`));
}

export async function evalView(app: string, ev: string): Promise<EvalView> {
  return evalViewOf(app, await api<WireEvalPage>(`${root(app)}/evals/${encodeURIComponent(ev)}?limit=50`));
}

export async function monitorsView(app: string): Promise<MonitorsView> {
  return monitorsViewOf(app, await api<WireMonitors>(`${root(app)}/monitors`), now());
}

export async function monitorView(app: string, id: string): Promise<MonitorView> {
  return monitorViewOf(app, await api<WireMonitorPage>(`${root(app)}/monitors/${encodeURIComponent(id)}?days=30&limit=50`), now());
}

export async function experimentsView(app: string): Promise<ExperimentsView> {
  return experimentsViewOf(app, await api<WireExperimentRows>(`${root(app)}/experiments`), now());
}

export async function benchmarksView(app: string): Promise<BenchmarksView> {
  return benchmarksViewOf(app, await api<WireHeatmap>(`${root(app)}/benchmarks`), now());
}

export async function probesView(app: string): Promise<ProbesView> {
  return probesViewOf(app, await api<WireProbes>(`${root(app)}/probes`), now());
}

export async function sessionQuality(app: string, id: string): Promise<SessionQualityView> {
  return sessionQualityOf(await api<WireSessionQualityView>(`/v1/apps/${encodeURIComponent(app)}/sessions/${encodeURIComponent(id)}/view/quality`));
}

export async function experimentView(app: string, id: string): Promise<ExperimentView> {
  const path = `${root(app)}/experiments/${encodeURIComponent(id)}`;
  const [report, cases] = await Promise.all([api<WireExperimentReport>(path), api<WireExperimentCases>(`${path}/cases`)]);
  return experimentViewOf(app, report, cases, now());
}

export async function runView(app: string, run: string): Promise<RunView> {
  return runViewOf(await api<WireRunView>(`${root(app)}/runs/${encodeURIComponent(run)}`), now());
}

export async function cellView(app: string, run: string, kase: string, arm: string): Promise<CellView> {
  return cellViewOf(await api<WireCellPage>(`${root(app)}/runs/${encodeURIComponent(run)}/${encodeURIComponent(kase)}/${encodeURIComponent(arm)}`), now());
}

export async function benchmarkView(app: string, name: string): Promise<BenchmarkView> {
  return benchmarkViewOf(app, await api<WireBenchmarkPage>(`${root(app)}/benchmarks/${encodeURIComponent(name)}`), now());
}
